package server

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"notekeeper/internal/store"
)

type client struct {
	t    *testing.T
	base string
	http *http.Client
}

func (c *client) do(method, path string, body any, csrf bool) (*http.Response, []byte) {
	c.t.Helper()
	var rd io.Reader
	ctype := ""
	switch b := body.(type) {
	case nil:
	case *multipartBody:
		rd, ctype = &b.buf, b.ctype
	default:
		j, _ := json.Marshal(b)
		rd, ctype = bytes.NewReader(j), "application/json"
	}
	req, _ := http.NewRequest(method, c.base+path, rd)
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	if csrf {
		req.Header.Set(csrfHeader, "1")
	}
	res, err := c.http.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	return res, data
}

func (c *client) expect(status int, method, path string, body any) []byte {
	c.t.Helper()
	res, data := c.do(method, path, body, true)
	if res.StatusCode != status {
		c.t.Fatalf("%s %s: got %d want %d: %s", method, path, res.StatusCode, status, data)
	}
	return data
}

type multipartBody struct {
	buf   bytes.Buffer
	ctype string
}

func upload(filename string, data []byte, fields map[string]string) *multipartBody {
	mb := &multipartBody{}
	w := multipart.NewWriter(&mb.buf)
	for k, v := range fields {
		w.WriteField(k, v)
	}
	fw, _ := w.CreateFormFile("file", filename)
	fw.Write(data)
	w.Close()
	mb.ctype = w.FormDataContentType()
	return mb
}

func makePPTX(slides ...string) []byte { return makePPTXTitled("", slides...) }

func makePPTXTitled(coreTitle string, slides ...string) []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	if coreTitle != "" {
		w, _ := zw.Create("docProps/core.xml")
		fmt.Fprintf(w, `<?xml version="1.0"?><cp:coreProperties xmlns:cp="cp" xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>%s</dc:title></cp:coreProperties>`, coreTitle)
	}
	for i, s := range slides {
		w, _ := zw.Create(fmt.Sprintf("ppt/slides/slide%d.xml", i+1))
		fmt.Fprintf(w, `<?xml version="1.0"?><p:sld xmlns:p="p" xmlns:a="a"><p:cSld><p:spTree><p:sp><p:txBody><a:p><a:r><a:t>%s</a:t></a:r></a:p></p:txBody></p:sp></p:spTree></p:cSld></p:sld>`, s)
	}
	zw.Close()
	return buf.Bytes()
}

// makePDF builds a minimal valid PDF with one page of text per argument.
func makePDF(pages ...string) []byte { return makePDFTitled("", pages...) }

func makePDFTitled(title string, pages ...string) []byte {
	var objs []string
	n := len(pages)
	// 1: catalog, 2: pages, 3: font, then (page, content) pairs
	kids := []string{}
	for i := range pages {
		kids = append(kids, fmt.Sprintf("%d 0 R", 4+2*i))
	}
	objs = append(objs,
		"<< /Type /Catalog /Pages 2 0 R >>",
		fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), n),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	)
	for i, p := range pages {
		stream := fmt.Sprintf("BT /F1 18 Tf 72 720 Td (%s) Tj ET", p)
		objs = append(objs,
			fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", 5+2*i),
			fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream),
		)
	}
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offsets := []int{}
	for i, o := range objs {
		offsets = append(offsets, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	info := ""
	if title != "" {
		info = fmt.Sprintf(" /Info << /Title (%s) >>", title)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R%s >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, info, xref)
	return b.Bytes()
}

func newTestServer(t *testing.T) (*client, string) {
	dir := t.TempDir()
	st, err := store.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	static := fstest.MapFS{"index.html": {Data: []byte("<!doctype html>")}}
	ts := httptest.NewServer(New(st, static).Handler())
	t.Cleanup(ts.Close)
	jar, _ := cookiejar.New(nil)
	return &client{t: t, base: ts.URL, http: &http.Client{Jar: jar}}, dir
}

func TestEndToEnd(t *testing.T) {
	c, dir := newTestServer(t)
	creds := map[string]string{"username": "Alice", "password": "correct horse battery"}

	// Registration rules
	c.expect(400, "POST", "/api/register", map[string]string{"username": "alice", "password": "short"})
	c.expect(201, "POST", "/api/register", creds)
	c.expect(409, "POST", "/api/register", map[string]string{"username": "ALICE", "password": "another long password"})

	// Must be logged in
	c.expect(401, "GET", "/api/notes", nil)
	c.expect(401, "POST", "/api/login", map[string]string{"username": "alice", "password": "wrong password!!"})
	c.expect(401, "POST", "/api/login", map[string]string{"username": "nobody", "password": "wrong password!!"})
	c.expect(200, "POST", "/api/login", creds)

	// CSRF header required for mutations
	if res, _ := c.do("POST", "/api/notes", map[string]string{"title": "x"}, false); res.StatusCode != 403 {
		t.Fatalf("missing CSRF header accepted: %d", res.StatusCode)
	}

	// Notes CRUD
	secret := "Mitochondria is the powerhouse; my confidential thesis idea zebrafish-42"
	var note store.Note
	json.Unmarshal(c.expect(200, "POST", "/api/notes", map[string]any{
		"title": "Cell biology lecture", "course": "BIO 101", "tags": []string{"Exam", "exam", " week1 "}, "body": secret,
	}), &note)
	if note.ID == "" || len(note.Tags) != 2 {
		t.Fatalf("bad note: %+v", note)
	}
	c.expect(200, "PUT", "/api/notes/"+note.ID, map[string]any{"title": "Cell biology lecture 1", "course": "BIO 101", "body": secret + " ATP synthase"})
	c.expect(404, "PUT", "/api/notes/doesnotexist", map[string]any{"title": "x"})
	tmp := map[string]any{}
	json.Unmarshal(c.expect(200, "POST", "/api/notes", map[string]any{"title": "Throwaway", "body": "delete me"}), &tmp)
	c.expect(204, "DELETE", "/api/notes/"+tmp["id"].(string), nil)

	// Slides: PPTX and PDF
	pptx := makePPTX("Introduction to Thermodynamics", "Entropy always increases", "The Krebs-cycle produces NADH")
	var sl map[string]any
	json.Unmarshal(c.expect(201, "POST", "/api/slides", upload("lecture3.pptx", pptx, map[string]string{"course": "CHEM 200", "tags": "lecture"})), &sl)
	if sl["page_count"].(float64) != 3 || sl["title"] != "lecture3" {
		t.Fatalf("bad pptx summary: %v", sl)
	}
	pptxID := sl["id"].(string)

	pdf := makePDF("Photosynthesis overview", "Light reactions in the chloroplast")
	json.Unmarshal(c.expect(201, "POST", "/api/slides", upload("photo.pdf", pdf, map[string]string{"course": "BIO 101", "title": "Plants"})), &sl)
	if sl["page_count"].(float64) != 2 {
		t.Fatalf("bad pdf summary: %v", sl)
	}
	pdfID := sl["id"].(string)
	c.expect(415, "POST", "/api/slides", upload("evil.exe", []byte("MZ...."), nil))

	// File round-trip is byte-identical
	res, got := c.do("GET", "/api/slides/"+pdfID+"/file", nil, false)
	if res.StatusCode != 200 || !bytes.Equal(got, pdf) || res.Header.Get("Content-Type") != "application/pdf" {
		t.Fatalf("pdf round trip failed: %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}

	// Search
	type resp struct {
		Results []struct {
			Type, ID string
			Pages    []struct{ Page int }
		}
	}
	search := func(q, course string) resp {
		var r resp
		json.Unmarshal(c.expect(200, "GET", "/api/search?q="+urlq(q)+"&course="+urlq(course), nil), &r)
		return r
	}
	if r := search("entropy", ""); len(r.Results) != 1 || r.Results[0].ID != pptxID || r.Results[0].Pages[0].Page != 2 {
		t.Fatalf("entropy search: %+v", r)
	}
	if r := search("chloro", ""); len(r.Results) != 1 || r.Results[0].ID != pdfID || r.Results[0].Pages[0].Page != 2 {
		t.Fatalf("prefix search in PDF: %+v", r)
	}
	if r := search(`"krebs cycle"`, ""); len(r.Results) != 1 || r.Results[0].Pages[0].Page != 3 {
		t.Fatalf("phrase search: %+v", r)
	}
	if r := search("mitochondria", ""); len(r.Results) != 1 || r.Results[0].Type != "note" {
		t.Fatalf("note search: %+v", r)
	}
	if r := search("bio", ""); len(r.Results) != 2 { // matches course on note + pdf
		t.Fatalf("course-term search: %+v", r)
	}
	if r := search("bio -photosynthesis", ""); len(r.Results) != 1 {
		t.Fatalf("exclusion: %+v", r)
	}
	if r := search("entropy", "BIO 101"); len(r.Results) != 0 {
		t.Fatalf("course filter: %+v", r)
	}

	// Data at rest must not contain plaintext
	filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if info.IsDir() {
			return nil
		}
		b, _ := os.ReadFile(p)
		for _, needle := range []string{"zebrafish", "Mitochondria", "Entropy", "Photosynthesis", "Cell biology", "CHEM 200", "lecture3"} {
			if bytes.Contains(b, []byte(needle)) {
				t.Errorf("plaintext %q found in %s", needle, p)
			}
		}
		return nil
	})

	// Password change keeps data readable; old password stops working
	c.expect(401, "POST", "/api/password", map[string]string{"old_password": "nope nope nope", "new_password": "a brand new password"})
	c.expect(200, "POST", "/api/password", map[string]string{"old_password": creds["password"], "new_password": "a brand new password"})
	c.expect(200, "POST", "/api/logout", nil)
	c.expect(401, "GET", "/api/notes", nil)
	c.expect(401, "POST", "/api/login", creds)
	c.expect(200, "POST", "/api/login", map[string]string{"username": "alice", "password": "a brand new password"})
	var notes []store.Note
	json.Unmarshal(c.expect(200, "GET", "/api/notes", nil), &notes)
	if len(notes) != 1 || !strings.Contains(notes[0].Body, "zebrafish") {
		t.Fatalf("notes after password change: %+v", notes)
	}

	// Another user can't see Alice's data
	c2, _ := newTestServerSharing(t, dir)
	c2.expect(201, "POST", "/api/register", map[string]string{"username": "bob", "password": "bob's long password"})
	c2.expect(200, "POST", "/api/login", map[string]string{"username": "bob", "password": "bob's long password"})
	c2.expect(404, "GET", "/api/notes/"+note.ID, nil)
	c2.expect(404, "GET", "/api/slides/"+pdfID+"/file", nil)
}

func TestLoginLockout(t *testing.T) {
	c, _ := newTestServer(t)
	c.expect(201, "POST", "/api/register", map[string]string{"username": "carol", "password": "carol long password"})
	for i := 0; i < 5; i++ {
		c.expect(401, "POST", "/api/login", map[string]string{"username": "carol", "password": "bad password " + fmt.Sprint(i)})
	}
	// Even the right password is refused while locked out.
	c.expect(429, "POST", "/api/login", map[string]string{"username": "carol", "password": "carol long password"})
}

func TestForeignHostRejected(t *testing.T) {
	c, _ := newTestServer(t)
	req, _ := http.NewRequest("GET", c.base+"/", nil)
	req.Host = "evil.example.com"
	res, err := c.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 403 {
		t.Fatalf("foreign Host allowed: %d", res.StatusCode)
	}
}

func newTestServerSharing(t *testing.T, dir string) (*client, string) {
	st, _ := store.New(dir)
	ts := httptest.NewServer(New(st, fstest.MapFS{}).Handler())
	t.Cleanup(ts.Close)
	jar, _ := cookiejar.New(nil)
	return &client{t: t, base: ts.URL, http: &http.Client{Jar: jar}}, dir
}

func urlq(s string) string { return strings.ReplaceAll(urlEscape(s), " ", "%20") }

func urlEscape(s string) string {
	var b strings.Builder
	for _, r := range []byte(s) {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' {
			b.WriteByte(r)
		} else {
			fmt.Fprintf(&b, "%%%02X", r)
		}
	}
	return b.String()
}

func TestDetectedTitles(t *testing.T) {
	c, _ := newTestServer(t)
	creds := map[string]string{"username": "dana", "password": "dana long password"}
	c.expect(201, "POST", "/api/register", creds)
	c.expect(200, "POST", "/api/login", creds)

	cases := []struct {
		name, filename string
		data           []byte
		want           string
	}{
		{"pdf info title", "x.pdf", makePDFTitled("Microsoft PowerPoint - Cell Signalling.pptx", "page one"), "Cell Signalling"},
		{"pdf without title", "y.pdf", makePDF("page one"), ""},
		{"pdf junk title", "z.pdf", makePDFTitled("PowerPoint Presentation", "page one"), ""},
		{"pptx core title", "a.pptx", makePPTXTitled("Quantum Mechanics I", "slide"), "Quantum Mechanics I"},
		{"pptx no title", "b.pptx", makePPTX("slide"), ""},
	}
	for _, tc := range cases {
		var got map[string]any
		json.Unmarshal(c.expect(201, "POST", "/api/slides", upload(tc.filename, tc.data, nil)), &got)
		dt, _ := got["detected_title"].(string)
		if dt != tc.want {
			t.Errorf("%s: detected_title = %q, want %q", tc.name, dt, tc.want)
		}
		if got["title"] != strings.TrimSuffix(tc.filename, filepath.Ext(tc.filename)) {
			t.Errorf("%s: saved title should default to file name, got %v", tc.name, got["title"])
		}
	}
}

func TestSubjects(t *testing.T) {
	c, dir := newTestServer(t)
	creds := map[string]string{"username": "erin", "password": "erin long password"}
	c.expect(201, "POST", "/api/register", creds)
	c.expect(200, "POST", "/api/login", creds)

	for _, n := range []struct{ title, course string }{
		{"Supply and demand", "BUS 101"},
		{"Marketing mix", "Marketing 200"},
		{"Cell walls", "Bio 101"},
		{"Loose thoughts on supply", ""},
	} {
		c.expect(200, "POST", "/api/notes", map[string]any{"title": n.title, "course": n.course, "body": "supply chain basics"})
	}
	c.expect(400, "PUT", "/api/courses/subject", map[string]string{"course": "", "subject": "X"})
	c.expect(200, "PUT", "/api/courses/subject", map[string]string{"course": "bus 101", "subject": "Business"})
	// Different spelling joins the existing subject.
	var got map[string]string
	json.Unmarshal(c.expect(200, "PUT", "/api/courses/subject", map[string]string{"course": "Marketing 200", "subject": "  business "}), &got)
	if got["subject"] != "Business" {
		t.Fatalf("subject not normalised: %v", got)
	}

	var courses []struct{ Name, Subject string }
	json.Unmarshal(c.expect(200, "GET", "/api/courses", nil), &courses)
	subj := map[string]string{}
	for _, co := range courses {
		subj[co.Name] = co.Subject
	}
	if subj["BUS 101"] != "Business" || subj["Marketing 200"] != "Business" || subj["Bio 101"] != "" {
		t.Fatalf("courses: %+v", courses)
	}

	var notes []store.Note
	json.Unmarshal(c.expect(200, "GET", "/api/notes?subject=business", nil), &notes)
	if len(notes) != 2 {
		t.Fatalf("subject list filter: %d notes", len(notes))
	}
	var res struct{ Results []struct{ Course string } }
	json.Unmarshal(c.expect(200, "GET", "/api/search?q=supply&subject=Business", nil), &res)
	if len(res.Results) != 2 {
		t.Fatalf("subject search filter: %+v", res)
	}
	json.Unmarshal(c.expect(200, "GET", "/api/search?q=supply", nil), &res)
	if len(res.Results) != 4 {
		t.Fatalf("unfiltered search: %+v", res)
	}

	// Clearing a subject removes it.
	c.expect(200, "PUT", "/api/courses/subject", map[string]string{"course": "Marketing 200", "subject": ""})
	json.Unmarshal(c.expect(200, "GET", "/api/notes?subject=Business", nil), &notes)
	if len(notes) != 1 {
		t.Fatalf("after clearing: %d notes", len(notes))
	}

	// Subject names are stored encrypted too.
	b, _ := os.ReadFile(filepath.Join(dir, "accounts.json"))
	if bytes.Contains(b, []byte("Business")) {
		t.Fatal("subject leaked into accounts.json")
	}
}

func TestOldSlidesReindexedAfterLogin(t *testing.T) {
	dir := t.TempDir()
	st, _ := store.New(dir)
	if _, err := st.Register("frank", "frank long password"); err != nil {
		t.Fatal(err)
	}
	// Simulate a deck stored by the old extractor: one letter per line, no version.
	v, err := st.Login("frank", "frank long password")
	if err != nil {
		t.Fatal(err)
	}
	pdf := makePDF("Welcome to CS110")
	old, err := v.AddSlide(store.Slide{Filename: "01-slides.pdf", Kind: "pdf", Pages: []string{"W\ne\nl\nc\no\nm\ne"}}, pdf)
	if err != nil {
		t.Fatal(err)
	}
	v.Close()

	ts := httptest.NewServer(New(st, fstest.MapFS{}).Handler())
	t.Cleanup(ts.Close)
	jar, _ := cookiejar.New(nil)
	c := &client{t: t, base: ts.URL, http: &http.Client{Jar: jar}}
	c.expect(200, "POST", "/api/login", map[string]string{"username": "frank", "password": "frank long password"})

	deadline := time.Now().Add(5 * time.Second)
	for {
		var sl struct{ Pages []string }
		json.Unmarshal(c.expect(200, "GET", "/api/slides/"+old.ID, nil), &sl)
		if len(sl.Pages) == 1 && sl.Pages[0] == "Welcome to CS110" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("slide not re-indexed: %q", sl.Pages)
		}
		time.Sleep(20 * time.Millisecond)
	}
	var res struct{ Results []any }
	json.Unmarshal(c.expect(200, "GET", "/api/search?q=welcome", nil), &res)
	if len(res.Results) != 1 {
		t.Fatalf("re-indexed slide not searchable: %+v", res)
	}
}
