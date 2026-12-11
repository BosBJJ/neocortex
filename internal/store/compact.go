package store

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"

	vc "notekeeper/internal/vaultcrypto"
)

// Storage layout for extracted slide text:
//
//	users/<id>/blobs/<sid>.text.enc   AES-GCM(gzip(JSON pages)), AAD "slidetext:<sid>"
//
// Keeping each deck's text in its own file keeps vault.enc small, so saving a
// note or a star rewrites a few KB, not every textbook ever uploaded. Text is
// compressed before encryption (encrypted bytes can't be compressed). The
// original files (blobs/<sid>.enc) are never compressed: PDFs and PPTX are
// already compressed, and downloads return them byte for byte.

const maxDecompressed = 512 << 20 // guard against a corrupt/huge gzip stream

func (v *Vault) textPath(id string) string { return filepath.Join(v.dir, "blobs", id+".text.enc") }
func textAAD(id string) []byte             { return []byte("slidetext:" + id) }

// gz compresses b. BestSpeed: text still shrinks 3-5x, and saves stay fast.
// gz compresses. Large inputs (a vault with thousands of notes) are cut into
// pieces compressed on all cores; the pieces together are still one valid
// gzip stream (gzip allows several members, and gunzip reads them all).
func gz(b []byte) []byte {
	const piece = 4 << 20
	one := func(b []byte) []byte {
		var buf bytes.Buffer
		w, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
		w.Write(b)
		w.Close()
		return buf.Bytes()
	}
	if len(b) <= piece {
		return one(b)
	}
	parts := make([][]byte, (len(b)+piece-1)/piece)
	var wg sync.WaitGroup
	for i := range parts {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			parts[i] = one(b[i*piece : min((i+1)*piece, len(b))])
		}(i)
	}
	wg.Wait()
	return bytes.Join(parts, nil)
}

func isGzip(b []byte) bool { return len(b) >= 2 && b[0] == 0x1f && b[1] == 0x8b }

func gunzip(b []byte) ([]byte, error) {
	r, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	out, err := io.ReadAll(io.LimitReader(r, maxDecompressed+1))
	if err != nil {
		return nil, err
	}
	if len(out) > maxDecompressed {
		return nil, errors.New("decompressed data too large")
	}
	return out, nil
}

// writeText stores one deck's page text. Caller holds v.mu.
func (v *Vault) writeText(id string, pages []string) error {
	js, err := json.Marshal(pages)
	if err != nil {
		return err
	}
	defer vc.Zero(js)
	z := gz(js)
	defer vc.Zero(z)
	ct, err := vc.Seal(v.dek, z, textAAD(id))
	if err != nil {
		return err
	}
	if err := writeFileAtomic(v.textPath(id), ct); err != nil {
		return err
	}
	if v.textStored == nil {
		v.textStored = map[string]bool{}
	}
	v.textStored[id] = true
	return nil
}

func (v *Vault) readText(id string) ([]string, error) {
	ct, err := os.ReadFile(v.textPath(id))
	if err != nil {
		return nil, err
	}
	z, err := vc.Open(v.dek, ct, textAAD(id))
	if err != nil {
		return nil, err
	}
	js, err := gunzip(z)
	vc.Zero(z)
	if err != nil {
		return nil, err
	}
	defer vc.Zero(js)
	var pages []string
	return pages, json.Unmarshal(js, &pages)
}

// loadTexts fills in slide text after the vault is opened. Text still inside
// the vault (from before per-deck files) is moved out: the text files are
// written first, and only then is the vault rewritten without it, so a crash
// part-way loses nothing — the next login just tries again.
func (v *Vault) loadTexts() error {
	v.textStored = map[string]bool{}
	migrated := 0
	for _, s := range v.data.Slides {
		if s.Pages != nil {
			if err := v.writeText(s.ID, s.Pages); err != nil {
				log.Printf("vault: keeping text of a deck inside the vault for now: %v", err)
				continue
			}
			migrated++
			continue
		}
		pages, err := v.readText(s.ID)
		if err != nil {
			// Show the deck without text, but leave its text file alone (it
			// stays marked as stored, so nothing empty is written over it).
			log.Printf("vault: could not read the text of a deck: %v", err)
			s.Pages = []string{}
			v.textStored[s.ID] = true
			continue
		}
		s.Pages = pages
		v.textStored[s.ID] = true
	}
	if migrated > 0 {
		log.Printf("vault: moved the text of %d slide deck(s) into their own files", migrated)
	}
	return nil
}

// vaultJSON is what goes into vault.enc: everything except slide text that
// has its own file.
func (v *Vault) vaultJSON() ([]byte, error) {
	out := v.data
	out.Slides = make([]*Slide, len(v.data.Slides))
	for i, s := range v.data.Slides {
		cp := *s
		if v.textStored[s.ID] {
			cp.Pages = nil
		}
		out.Slides[i] = &cp
	}
	return json.Marshal(&out)
}
