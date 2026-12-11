package store

import (
	"bytes"
	"errors"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	vc "notekeeper/internal/vaultcrypto"
)

func newTestVault(t *testing.T) (*Store, *Vault) {
	t.Helper()
	s, _ := New(t.TempDir())
	if _, err := s.Register("tess", pw); err != nil {
		t.Fatal(err)
	}
	return s, openVault(t, s)
}

func readAll(t *testing.T, v *Vault, id string) ([]byte, error) {
	t.Helper()
	_, r, err := v.OpenSlideFile(id)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	b := make([]byte, r.Size())
	_, err = r.ReadAt(b, 0)
	if err == io.EOF {
		err = nil
	}
	return b, err
}

func TestChunkedRoundTrip(t *testing.T) {
	_, v := newTestVault(t)
	defer v.Close()
	rng := rand.New(rand.NewSource(1))
	for _, n := range []int{0, 1, 100, chunkSize - 1, chunkSize, chunkSize + 1, 3*chunkSize + 5} {
		file := make([]byte, n)
		rng.Read(file)
		sl, err := v.AddSlide(Slide{Filename: "f.pdf", Kind: "pdf"}, file)
		if err != nil {
			t.Fatal(err)
		}
		if sl.Size != int64(n) {
			t.Fatalf("size %d recorded for %d bytes", sl.Size, n)
		}
		got, err := readAll(t, v, sl.ID)
		if err != nil || !bytes.Equal(got, file) {
			t.Fatalf("%d bytes: not byte-identical (err %v)", n, err)
		}
		raw, _ := os.ReadFile(v.blobPath(sl.ID))
		if n > 16 && bytes.Contains(raw, file[:16]) {
			t.Fatal("plaintext visible in stored file")
		}
		// Random access across chunk boundaries, and Read/Seek.
		_, r, _ := v.OpenSlideFile(sl.ID)
		for i := 0; i < 50 && n > 0; i++ {
			off := rng.Int63n(int64(n))
			buf := make([]byte, rng.Intn(3*chunkSize)+1)
			k, err := r.ReadAt(buf, off)
			want := file[off:min(int(off)+len(buf), n)]
			if k != len(want) || !bytes.Equal(buf[:k], want) || (k < len(buf) && err != io.EOF) {
				t.Fatalf("ReadAt(%d, %d) = %d, %v", len(buf), off, k, err)
			}
		}
		r.Seek(int64(n/2), io.SeekStart)
		rest, err := io.ReadAll(r)
		if err != nil || !bytes.Equal(rest, file[n/2:]) {
			t.Fatalf("Seek+Read wrong: %v", err)
		}
		if err := r.Verify(); err != nil {
			t.Fatal(err)
		}
		r.Close()
	}
}

// Any change to the stored file must be detected, not silently returned.
func TestChunkedTamperDetected(t *testing.T) {
	_, v := newTestVault(t)
	defer v.Close()
	file := vc.RandomBytes(3*chunkSize + 77)
	a, _ := v.AddSlide(Slide{Filename: "a.pdf", Kind: "pdf"}, file)
	b, _ := v.AddSlide(Slide{Filename: "b.pdf", Kind: "pdf"}, vc.RandomBytes(3*chunkSize+77))
	orig, _ := os.ReadFile(v.blobPath(a.ID))
	other, _ := os.ReadFile(v.blobPath(b.ID))
	full := chunkSize + chunkOverhead
	chunk := func(data []byte, i int) []byte { return data[chunkHdrLen+i*full : chunkHdrLen+(i+1)*full] }

	cases := map[string]func() []byte{
		"flipped byte": func() []byte {
			d := bytes.Clone(orig)
			d[chunkHdrLen+full+500] ^= 1
			return d
		},
		"cut after a chunk":    func() []byte { return bytes.Clone(orig[:chunkHdrLen+2*full]) },
		"last chunk shortened": func() []byte { return bytes.Clone(orig[:len(orig)-5]) },
		"chunks swapped": func() []byte {
			d := bytes.Clone(orig)
			copy(d[chunkHdrLen:], chunk(orig, 1))
			copy(d[chunkHdrLen+full:], chunk(orig, 0))
			return d
		},
		"chunk from another file": func() []byte {
			d := bytes.Clone(orig)
			copy(d[chunkHdrLen+full:], chunk(other, 1))
			return d
		},
		"whole file from another slide": func() []byte { return bytes.Clone(other) },
		"extra chunk appended":          func() []byte { return append(bytes.Clone(orig), chunk(orig, 0)...) },
		"chunk size changed": func() []byte {
			d := bytes.Clone(orig)
			d[len(chunkMagic)+3] ^= 1
			return d
		},
	}
	for name, mk := range cases {
		if err := os.WriteFile(v.blobPath(a.ID), mk(), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := readAll(t, v, a.ID)
		if err == nil {
			_, r, _ := v.OpenSlideFile(a.ID)
			err = r.Verify()
			r.Close()
		}
		if err == nil {
			t.Errorf("%s: not detected (read %d bytes, equal=%v)", name, len(got), bytes.Equal(got, file))
		}
	}
	os.WriteFile(v.blobPath(a.ID), orig, 0o600)
	if got, err := readAll(t, v, a.ID); err != nil || !bytes.Equal(got, file) {
		t.Fatal("original no longer reads back")
	}
}

// Files stored before chunking (one seal of the whole file) still work.
func TestLegacyBlobStillReads(t *testing.T) {
	_, v := newTestVault(t)
	defer v.Close()
	file := append([]byte("%PDF-1.4 "), vc.RandomBytes(5000)...)
	sl, _ := v.AddSlide(Slide{Filename: "old.pdf", Kind: "pdf"}, file)
	ct, _ := vc.Seal(v.dek, file, blobAAD(sl.ID))
	os.WriteFile(v.blobPath(sl.ID), ct, 0o600)

	got, err := readAll(t, v, sl.ID)
	if err != nil || !bytes.Equal(got, file) {
		t.Fatalf("legacy file: %v", err)
	}
	_, whole, err := v.SlideFile(sl.ID)
	if err != nil || !bytes.Equal(whole, file) {
		t.Fatalf("SlideFile on legacy file: %v", err)
	}
	ct[len(ct)-1] ^= 1
	os.WriteFile(v.blobPath(sl.ID), ct, 0o600)
	if _, err := readAll(t, v, sl.ID); !errors.Is(err, ErrDamagedFile) {
		t.Fatalf("damaged legacy file: got %v", err)
	}
}

func TestUploadPartsCleanedUp(t *testing.T) {
	s, v := newTestVault(t)
	blobs := filepath.Join(v.dir, "blobs")
	parts := func() int {
		m, _ := filepath.Glob(filepath.Join(blobs, ".*.upload"))
		return len(m)
	}
	up, _ := v.BeginSlide()
	up.Write([]byte("half an upload"))
	if parts() != 1 {
		t.Fatal("expected an upload in progress")
	}
	up.Abort()
	if parts() != 0 {
		t.Fatal("aborted upload left behind")
	}

	// A crash leaves part files: old ones go at the next login, a recent one
	// (maybe another login still uploading) stays.
	up, _ = v.BeginSlide()
	up.Write([]byte("in progress"))
	stale := filepath.Join(blobs, ".deadbeefdeadbeefdeadbeef.upload")
	os.WriteFile(stale, []byte("x"), 0o600)
	old := time.Now().Add(-2 * time.Hour)
	os.Chtimes(stale, old, old)
	v2 := openVault(t, s)
	defer v2.Close()
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatal("stale upload not removed")
	}
	if parts() != 1 {
		t.Fatal("upload in progress was removed")
	}
	sl, err := v.CommitSlide(up, Slide{Filename: "x.pdf", Kind: "pdf"})
	if err != nil || parts() != 0 {
		t.Fatalf("commit: %v, %d parts left", err, parts())
	}
	if _, err := v.CommitSlide(up, Slide{}); err == nil {
		t.Fatal("committed twice")
	}
	if got, _ := readAll(t, v, sl.ID); string(got) != "in progress" {
		t.Fatalf("got %q", got)
	}
	v.Close()
	if _, err := v.BeginSlide(); err == nil {
		t.Fatal("upload started on a closed vault")
	}
}

// go test ./internal/store -run TestSaveCostAtScale -v
func TestSaveCostAtScale(t *testing.T) {
	if testing.Short() {
		t.Skip()
	}
	_, v := newTestVault(t)
	defer v.Close()
	words := strings.Fields("glycolysis glucose pyruvate makes ATP and NADH the of a in mitochondria enzyme membrane protein cell transport gradient during each which into energy")
	rng := rand.New(rand.NewSource(1))
	v.mu.Lock()
	for i := 0; i < 12000; i++ {
		var b strings.Builder
		for b.Len() < 3000 { // ~3 KB of varied text, like real notes
			b.WriteString(words[rng.Intn(len(words))] + " ")
		}
		v.data.Notes = append(v.data.Notes, &Note{ID: newID(), Title: "Lecture", Course: "BIO 101", Body: b.String(), ClassDate: "2024-01-01"})
	}
	v.mu.Unlock()
	for i := 0; i < 3; i++ {
		t0 := time.Now()
		if _, err := v.SaveNote(Note{Title: "one more", Body: "x"}); err != nil {
			t.Fatal(err)
		}
		t.Logf("save with 12,000 notes: %s", time.Since(t0))
	}
	st, _ := os.Stat(filepath.Join(v.dir, "vault.enc"))
	t.Logf("vault.enc %d KB", st.Size()>>10)
}

func TestGzipPiecesRoundTrip(t *testing.T) {
	for _, n := range []int{0, 10, 4 << 20, 4<<20 + 1, 13<<20 + 7} {
		b := make([]byte, n)
		rand.New(rand.NewSource(int64(n))).Read(b[:n/2]) // half random, half zeros
		got, err := gunzip(gz(b))
		if err != nil || !bytes.Equal(got, b) {
			t.Fatalf("%d bytes: round trip failed: %v", n, err)
		}
	}
}
