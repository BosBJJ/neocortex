package server

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"strings"
	"testing"

	"notekeeper/internal/store"
)

// restoreBody builds the restore form: password and username before the file.
func restoreBody(password, username string, file []byte) *multipartBody {
	mb := &multipartBody{}
	w := multipart.NewWriter(&mb.buf)
	w.WriteField("password", password)
	w.WriteField("username", username)
	fw, _ := w.CreateFormFile("file", "x.ncbackup")
	fw.Write(file)
	w.Close()
	mb.ctype = w.FormDataContentType()
	return mb
}

func TestBackupRestore(t *testing.T) {
	c, _ := newTestServer(t)
	creds := map[string]string{"username": "olive", "password": "olive long password"}
	c.expect(201, "POST", "/api/register", creds)
	c.expect(200, "POST", "/api/login", creds)
	var note store.Note
	json.Unmarshal(c.expect(200, "POST", "/api/notes", map[string]any{"title": "Krebs", "course": "BIO 101", "body": "citric acid cycle zebra-77"}), &note)
	pdf := makePDF("Photosynthesis happens in chloroplasts")
	var sl struct{ ID string }
	json.Unmarshal(c.expect(201, "POST", "/api/slides", upload("ps.pdf", pdf, map[string]string{"course": "BIO 101"})), &sl)
	c.expect(200, "PUT", "/api/vocab/term", map[string]any{"course": "BIO 101", "term": "chloroplast", "add": true, "definition": "where photosynthesis happens"})

	res, backup := c.do("GET", "/api/backup", nil, false)
	if res.StatusCode != 200 || !strings.Contains(res.Header.Get("Content-Disposition"), ".ncbackup") {
		t.Fatalf("backup: %d %v", res.StatusCode, res.Header)
	}
	if bytes.Contains(backup, []byte("zebra-77")) || bytes.Contains(backup, []byte("chloroplasts")) {
		t.Fatal("backup contains plaintext")
	}
	// Logged-out users can't download one.
	c2, _ := newTestServer(t)
	c2.expect(401, "GET", "/api/backup", nil)

	// Restore on a fresh install ("a new computer").
	n, _ := newTestServer(t)
	n.expect(401, "POST", "/api/restore", restoreBody("wrong password!!", "", backup))
	n.expect(401, "POST", "/api/login", creds) // nothing was created
	bad := append([]byte(nil), backup...)
	bad[len(bad)-2000] ^= 1 // flip a bit inside the last file
	n.expect(400, "POST", "/api/restore", restoreBody(creds["password"], "", bad))
	n.expect(400, "POST", "/api/restore", restoreBody(creds["password"], "", []byte("not a backup")))
	n.expect(401, "POST", "/api/login", creds)

	var out map[string]string
	json.Unmarshal(n.expect(201, "POST", "/api/restore", restoreBody(creds["password"], "", backup)), &out)
	if out["username"] != "olive" {
		t.Fatalf("restored as %v", out)
	}
	n.expect(200, "POST", "/api/login", creds)
	var got store.Note
	json.Unmarshal(n.expect(200, "GET", "/api/notes/"+note.ID, nil), &got)
	if got.Body != "citric acid cycle zebra-77" {
		t.Fatalf("note after restore: %+v", got)
	}
	if file := n.expect(200, "GET", "/api/slides/"+sl.ID+"/file", nil); !bytes.Equal(file, pdf) {
		t.Fatal("slide file differs after restore")
	}
	var sr struct{ Results []struct{ ID string } }
	json.Unmarshal(n.expect(200, "GET", "/api/search?q=chloroplasts", nil), &sr)
	if len(sr.Results) != 1 {
		t.Fatalf("slide text not searchable after restore: %+v", sr)
	}
	var v vocabResp
	json.Unmarshal(n.expect(200, "GET", "/api/vocab?course=BIO%20101", nil), &v)
	if i := v.term("chloroplast"); i < 0 || v.Terms[i].Definition != "where photosynthesis happens" {
		t.Fatalf("vocab after restore: %+v", v)
	}

	// Restoring the same account again is refused, also under another name.
	n.expect(400, "POST", "/api/restore", restoreBody(creds["password"], "", backup))
	n.expect(400, "POST", "/api/restore", restoreBody(creds["password"], "olive2", backup))

	// On another install where "olive" is taken, choose a different name.
	m, _ := newTestServer(t)
	m.expect(201, "POST", "/api/register", map[string]string{"username": "olive", "password": "someone else entirely"})
	m.expect(409, "POST", "/api/restore", restoreBody(creds["password"], "", backup))
	m.expect(201, "POST", "/api/restore", restoreBody(creds["password"], "olive-b", backup))
	m.expect(200, "POST", "/api/login", map[string]string{"username": "olive-b", "password": creds["password"]})
}
