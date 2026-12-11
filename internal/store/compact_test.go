package store

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	vc "notekeeper/internal/vaultcrypto"
)

const pw = "a long test password"

func openVault(t *testing.T, s *Store) *Vault {
	t.Helper()
	v, err := s.Login("tess", pw)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// bookPages is ~1.4 MB of text, like a textbook's extracted pages.
func bookPages() []string {
	var pages []string
	for i := 0; i < 400; i++ {
		pages = append(pages, fmt.Sprintf("Chapter %d. ", i/20)+strings.Repeat("The mitochondria is the powerhouse of the cell and makes ATP. ", 55))
	}
	return pages
}

func decryptVault(t *testing.T, v *Vault) []byte {
	t.Helper()
	ct, err := os.ReadFile(filepath.Join(v.dir, "vault.enc"))
	if err != nil {
		t.Fatal(err)
	}
	pt, err := vc.Open(v.dek, ct, v.vaultAAD())
	if err != nil {
		t.Fatal(err)
	}
	return pt
}

func TestSlideTextStoredSeparately(t *testing.T) {
	s, _ := New(t.TempDir())
	if _, err := s.Register("tess", pw); err != nil {
		t.Fatal(err)
	}
	v := openVault(t, s)
	file := append([]byte("%PDF-1.7 "), vc.RandomBytes(200<<10)...) // incompressible, like a real PDF
	pages := bookPages()
	sl, err := v.AddSlide(Slide{Title: "Textbook", Filename: "book.pdf", Kind: "pdf", Pages: pages}, file)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.SaveNote(Note{Title: "n", Body: "hello"}); err != nil {
		t.Fatal(err)
	}

	// vault.enc holds no page text and is tiny; the text file is compressed.
	vst, _ := os.Stat(filepath.Join(v.dir, "vault.enc"))
	tst, _ := os.Stat(v.textPath(sl.ID))
	textSize := len(strings.Join(pages, ""))
	if vst.Size() > 4<<10 {
		t.Errorf("vault.enc is %d bytes; page text leaked into it?", vst.Size())
	}
	if tst == nil || tst.Size()*3 > int64(textSize) {
		t.Errorf("text file not compressed: %v for %d bytes of text", tst, textSize)
	}
	if !isGzip(decryptVault(t, v)) {
		t.Error("vault not compressed")
	}
	// The original file costs only a header plus nonce + tag per 1 MiB chunk.
	bst, _ := os.Stat(v.blobPath(sl.ID))
	chunks := (int64(len(file)) + chunkSize - 1) / chunkSize
	if bst.Size() != int64(len(file))+int64(chunkHdrLen)+chunks*chunkOverhead {
		t.Errorf("blob size %d for %d-byte file", bst.Size(), len(file))
	}
	v.Close()

	// After logging in again: same text, same file.
	v = openVault(t, s)
	got, err := v.GetSlide(sl.ID)
	if err != nil || len(got.Pages) != len(pages) || got.Pages[399] != pages[399] {
		t.Fatalf("pages after reopen: %d (%v)", len(got.Pages), err)
	}
	_, data, err := v.SlideFile(sl.ID)
	if err != nil || !bytes.Equal(data, file) {
		t.Fatal("download not byte-for-byte identical")
	}
	// Deleting removes both files.
	if err := v.DeleteSlide(sl.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(v.textPath(sl.ID)); !os.IsNotExist(err) {
		t.Error("text file left behind")
	}
	v.Close()
}

func TestOldVaultMigrated(t *testing.T) {
	s, _ := New(t.TempDir())
	if _, err := s.Register("tess", pw); err != nil {
		t.Fatal(err)
	}
	v := openVault(t, s)
	file := []byte("%PDF-1.4 tiny")
	sl, err := v.AddSlide(Slide{Title: "Deck", Filename: "d.pdf", Kind: "pdf", Pages: []string{"x"}}, file)
	if err != nil {
		t.Fatal(err)
	}
	// Rewrite it the way older versions stored it: plain JSON, text inline,
	// no text file.
	os.Remove(v.textPath(sl.ID))
	v.data.Slides[0].Pages = []string{"Page one about osmosis", "Page two"}
	v.data.Notes = []*Note{{ID: "n1", Title: "Old note", Body: "kept"}}
	js, _ := json.Marshal(&v.data)
	ct, _ := vc.Seal(v.dek, js, v.vaultAAD())
	os.WriteFile(filepath.Join(v.dir, "vault.enc"), ct, 0o600)
	v.Close()

	v = openVault(t, s)
	got, _ := v.GetSlide(sl.ID)
	if len(got.Pages) != 2 || got.Pages[0] != "Page one about osmosis" {
		t.Fatalf("pages after migration: %q", got.Pages)
	}
	if n, err := v.GetNote("n1"); err != nil || n.Body != "kept" {
		t.Fatalf("note after migration: %+v %v", n, err)
	}
	if _, err := os.Stat(v.textPath(sl.ID)); err != nil {
		t.Fatal("text file not created")
	}
	pt := decryptVault(t, v)
	if !isGzip(pt) {
		t.Fatal("vault not rewritten compressed")
	}
	if js, _ := gunzip(pt); bytes.Contains(js, []byte("osmosis")) {
		t.Fatal("page text still inside vault.enc")
	}
	if _, data, _ := v.SlideFile(sl.ID); !bytes.Equal(data, file) {
		t.Fatal("original file changed")
	}
	v.Close()

	// And it opens again in the new format.
	v = openVault(t, s)
	if got, _ := v.GetSlide(sl.ID); len(got.Pages) != 2 {
		t.Fatalf("pages on second open: %q", got.Pages)
	}
	v.Close()
}
