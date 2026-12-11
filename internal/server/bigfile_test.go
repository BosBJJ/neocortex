package server

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// writeBookPPTX writes a PPTX with two text slides and a stored (not
// compressed) media file of the given size, like a scanned-image-heavy book.
func writeBookPPTX(w io.Writer, media int64) error {
	zw := zip.NewWriter(w)
	for i, s := range []string{"Organic Chemistry, 9th edition", "Chapter 1: Structure and bonding"} {
		f, _ := zw.Create(fmt.Sprintf("ppt/slides/slide%d.xml", i+1))
		fmt.Fprintf(f, `<?xml version="1.0"?><p:sld xmlns:p="p" xmlns:a="a"><p:cSld><p:spTree><p:sp><p:txBody><a:p><a:r><a:t>%s</a:t></a:r></a:p></p:txBody></p:sp></p:spTree></p:cSld></p:sld>`, s)
	}
	f, err := zw.CreateHeader(&zip.FileHeader{Name: "ppt/media/scan.bin", Method: zip.Store})
	if err != nil {
		return err
	}
	block := make([]byte, 64<<10)
	rand.New(rand.NewSource(7)).Read(block)
	for left := media; left > 0; {
		n := min(left, int64(len(block)))
		if _, err := f.Write(block[:n]); err != nil {
			return err
		}
		block[0]++ // no two blocks alike
		left -= n
	}
	return zw.Close()
}

func (c *client) login(name string) {
	creds := map[string]string{"username": name, "password": "correct horse battery"}
	c.expect(201, "POST", "/api/register", creds)
	c.expect(200, "POST", "/api/login", creds)
}

func (c *client) uploadParts(dir string) int {
	m, _ := filepath.Glob(filepath.Join(dir, "users", "*", "blobs", ".*.upload"))
	return len(m)
}

// peakHeap samples the heap while f runs and returns the growth over the
// starting point.
func peakHeap(f func()) uint64 {
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	base := ms.HeapInuse
	var peak atomic.Uint64
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		var m runtime.MemStats
		for {
			runtime.ReadMemStats(&m)
			if m.HeapInuse > peak.Load() {
				peak.Store(m.HeapInuse)
			}
			select {
			case <-stop:
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
	}()
	f()
	close(stop)
	wg.Wait()
	if peak.Load() < base {
		return 0
	}
	return peak.Load() - base
}

// A textbook-sized upload streams through in small pieces: the server never
// holds the whole file, and the download is byte-for-byte the original.
func TestLargeUploadStreams(t *testing.T) {
	if testing.Short() {
		t.Skip("large file")
	}
	c, dir := newTestServer(t)
	c.login("bigbook")
	const media = 300 << 20

	var sum [32]byte
	var size int64
	var resBody []byte
	var status int
	grew := peakHeap(func() {
		pr, pw := io.Pipe()
		mw := multipart.NewWriter(pw)
		h := sha256.New()
		go func() {
			mw.WriteField("course", "CHEM 300")
			fw, _ := mw.CreateFormFile("file", "orgo.pptx")
			cw := &countWriter{w: io.MultiWriter(fw, h)}
			err := writeBookPPTX(cw, media)
			size = cw.n
			if err == nil {
				err = mw.Close()
			}
			pw.CloseWithError(err)
		}()
		req, _ := http.NewRequest("POST", c.base+"/api/slides", pr)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.Header.Set(csrfHeader, "1")
		res, err := c.http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resBody, _ = io.ReadAll(res.Body)
		res.Body.Close()
		status = res.StatusCode
		copy(sum[:], h.Sum(nil))
	})
	if status != 201 {
		t.Fatalf("upload: %d %s", status, resBody)
	}
	t.Logf("uploaded %d MB, heap grew by %d MB", size>>20, grew>>20)
	if grew > 64<<20 {
		t.Errorf("heap grew by %d MB for a %d MB upload: file held in memory?", grew>>20, size>>20)
	}
	var sl struct {
		ID        string `json:"id"`
		Size      int64  `json:"size"`
		PageCount int    `json:"page_count"`
		Title     string `json:"detected_title"`
	}
	json.Unmarshal(resBody, &sl)
	if sl.Size != size || sl.PageCount != 2 {
		t.Fatalf("bad summary: %+v (sent %d bytes)", sl, size)
	}
	var res struct {
		Results []struct{ ID string } `json:"results"`
	}
	json.Unmarshal(c.expect(200, "GET", "/api/search?q=bonding", nil), &res)
	if len(res.Results) != 1 {
		t.Fatalf("text of the big file not searchable: %+v", res)
	}

	// Download: identical bytes, streamed.
	var got [32]byte
	var n int64
	grew = peakHeap(func() {
		req, _ := http.NewRequest("GET", c.base+"/api/slides/"+sl.ID+"/file", nil)
		r, err := c.http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		h := sha256.New()
		n, _ = io.Copy(h, r.Body)
		r.Body.Close()
		copy(got[:], h.Sum(nil))
	})
	t.Logf("downloaded %d MB, heap grew by %d MB", n>>20, grew>>20)
	if n != size || got != sum {
		t.Fatalf("download differs: %d bytes, want %d", n, size)
	}
	if grew > 64<<20 {
		t.Errorf("heap grew by %d MB for a download", grew>>20)
	}
	if c.uploadParts(dir) != 0 {
		t.Error("upload part file left behind")
	}
}

type countWriter struct {
	w io.Writer
	n int64
}

func (c *countWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// The PDF viewer asks for byte ranges; those must match the original exactly,
// including ranges that cross a 1 MB chunk boundary.
func TestSlideFileRanges(t *testing.T) {
	c, dir := newTestServer(t)
	c.login("ranges")
	var buf bytes.Buffer
	writeBookPPTX(&buf, 3<<20+12345)
	file := buf.Bytes()
	var sl struct {
		ID string `json:"id"`
	}
	json.Unmarshal(c.expect(201, "POST", "/api/slides", upload("book.pptx", file, nil)), &sl)

	get := func(rng string) (*http.Response, []byte) {
		req, _ := http.NewRequest("GET", c.base+"/api/slides/"+sl.ID+"/file", nil)
		if rng != "" {
			req.Header.Set("Range", rng)
		}
		res, err := c.http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res, b
	}
	res, all := get("")
	if res.StatusCode != 200 || !bytes.Equal(all, file) || res.Header.Get("Accept-Ranges") != "bytes" {
		t.Fatalf("full download: %d, %d bytes, equal=%v", res.StatusCode, len(all), bytes.Equal(all, file))
	}
	if res.Header.Get("Content-Security-Policy") == "" || res.Header.Get("Content-Disposition") == "" {
		t.Error("file headers missing")
	}
	for _, r := range [][2]int{{0, 0}, {1<<20 - 10, 1<<20 + 10}, {2 << 20, 3<<20 + 5}, {len(file) - 100, len(file) - 1}} {
		res, b := get(fmt.Sprintf("bytes=%d-%d", r[0], r[1]))
		if res.StatusCode != 206 || !bytes.Equal(b, file[r[0]:r[1]+1]) {
			t.Fatalf("range %v: %d, %d bytes", r, res.StatusCode, len(b))
		}
	}
	if res, b := get("bytes=-500"); res.StatusCode != 206 || !bytes.Equal(b, file[len(file)-500:]) {
		t.Fatal("suffix range wrong")
	}
	if res, _ := get(fmt.Sprintf("bytes=%d-", len(file)+10)); res.StatusCode != 416 {
		t.Fatalf("range past the end: %d", res.StatusCode)
	}

	// Rejected uploads leave nothing behind.
	two := &multipartBody{}
	mw := multipart.NewWriter(&two.buf)
	for _, n := range []string{"a.pptx", "b.pptx"} {
		fw, _ := mw.CreateFormFile("file", n)
		fw.Write(file[:1000])
	}
	mw.Close()
	two.ctype = mw.FormDataContentType()
	c.expect(400, "POST", "/api/slides", two)
	c.expect(415, "POST", "/api/slides", upload("notes.txt", []byte("just text"), nil))
	c.expect(400, "POST", "/api/slides", upload("empty.pdf", nil, nil))
	c.expect(400, "POST", "/api/slides", upload("x.pptx", file, map[string]string{"class_date": "nope"}))
	if c.uploadParts(dir) != 0 {
		t.Error("rejected upload left a part file")
	}
	m, _ := filepath.Glob(filepath.Join(dir, "users", "*", "blobs", "*.enc"))
	if len(m) != 2 { // the one deck: file + text
		t.Errorf("stored files: %v", m)
	}
}
