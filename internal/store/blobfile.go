package store

import (
	"bytes"
	"crypto/cipher"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	vc "notekeeper/internal/vaultcrypto"
)

// Slide files are stored in encrypted chunks so that a 2 GB textbook never
// has to be in memory at once, and the PDF viewer can jump to any page by
// decrypting only the chunks it needs.
//
// File layout (blobs/<id>.enc):
//
//	header  "NCKCHNK1" | chunk size (uint32, big-endian)            12 bytes
//	chunk 0 nonce (12) | AES-256-GCM ciphertext of ≤ chunk size bytes | tag (16)
//	chunk 1 …
//
// Each chunk's additional data binds it to the slide id, the header, its
// position and whether it is the last chunk, so chunks can't be reordered,
// dropped, swapped between files, or the file cut short, without the
// decryption failing. An empty file is one empty, final chunk.
//
// Files from before chunking (one AES-GCM seal of the whole file) are still
// read; they start with a random nonce instead of the magic.

const (
	chunkMagic    = "NCKCHNK1"
	chunkHdrLen   = len(chunkMagic) + 4
	chunkSize     = 1 << 20
	chunkOverhead = 12 + 16
	chunkCache    = 8 // decrypted chunks kept per open reader
)

var ErrDamagedFile = errors.New("the encrypted file is damaged")

func chunkHeader(size int) []byte {
	h := make([]byte, chunkHdrLen)
	copy(h, chunkMagic)
	binary.BigEndian.PutUint32(h[len(chunkMagic):], uint32(size))
	return h
}

func chunkAAD(id string, hdr []byte, index uint64, final bool) []byte {
	aad := make([]byte, 0, 6+len(id)+1+len(hdr)+9)
	aad = append(aad, "slide:"...)
	aad = append(aad, id...)
	aad = append(aad, '|')
	aad = append(aad, hdr...)
	aad = binary.BigEndian.AppendUint64(aad, index)
	if final {
		return append(aad, 1)
	}
	return append(aad, 0)
}

func isChunked(head []byte) bool { return bytes.HasPrefix(head, []byte(chunkMagic)) }

// ---------------------------------------------------------------------------
// Writing

// chunkWriter encrypts what is written to it into chunks. A full chunk is
// only sealed once more data arrives, because the last chunk is marked.
type chunkWriter struct {
	w     io.Writer
	gcm   cipher.AEAD
	id    string
	hdr   []byte
	buf   []byte
	index uint64
	n     int64
	err   error
}

func newChunkWriter(w io.Writer, dek []byte, id string) (*chunkWriter, error) {
	gcm, err := vc.NewGCM(dek)
	if err != nil {
		return nil, err
	}
	hdr := chunkHeader(chunkSize)
	if _, err := w.Write(hdr); err != nil {
		return nil, err
	}
	return &chunkWriter{w: w, gcm: gcm, id: id, hdr: hdr, buf: make([]byte, 0, chunkSize)}, nil
}

func (c *chunkWriter) seal(final bool) error {
	nonce := vc.RandomBytes(c.gcm.NonceSize())
	out := c.gcm.Seal(nonce, nonce, c.buf, chunkAAD(c.id, c.hdr, c.index, final))
	vc.Zero(c.buf)
	c.buf = c.buf[:0]
	c.index++
	_, err := c.w.Write(out)
	return err
}

func (c *chunkWriter) Write(p []byte) (int, error) {
	if c.err != nil {
		return 0, c.err
	}
	written := 0
	for len(p) > 0 {
		if len(c.buf) == chunkSize { // more data follows: this chunk isn't the last
			if c.err = c.seal(false); c.err != nil {
				return written, c.err
			}
		}
		k := copy(c.buf[len(c.buf):chunkSize], p)
		c.buf = c.buf[:len(c.buf)+k]
		p = p[k:]
		written += k
		c.n += int64(k)
	}
	return written, nil
}

// Close seals the last chunk.
func (c *chunkWriter) Close() error {
	if c.err != nil {
		return c.err
	}
	c.err = c.seal(true)
	if c.err == nil {
		c.err = errors.New("chunk writer closed")
		return nil
	}
	return c.err
}

// ---------------------------------------------------------------------------
// Reading

// SlideReader reads a stored slide file: decrypted on demand, with random
// access (io.ReaderAt, io.ReadSeeker) for the PDF viewer and text extraction.
type SlideReader struct {
	mu     sync.Mutex
	f      *os.File
	v      *Vault
	id     string
	hdr    []byte
	chunks int64 // number of chunks
	size   int64 // plaintext size
	pos    int64
	cache  map[int64][]byte
	order  []int64
	whole  *bytes.Reader // old single-seal files
	wholeB []byte
}

// OpenSlideFile opens the stored file of a slide deck for reading.
func (v *Vault) OpenSlideFile(id string) (Slide, *SlideReader, error) {
	s, err := v.GetSlide(id)
	if err != nil {
		return Slide{}, nil, err
	}
	r, err := v.openBlob(id, v.blobPath(id))
	return s, r, err
}

func (v *Vault) openBlob(id, path string) (*SlideReader, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	head := make([]byte, chunkHdrLen)
	n, _ := io.ReadFull(f, head)
	r := &SlideReader{f: f, v: v, id: id}
	if n == chunkHdrLen && isChunked(head) {
		if binary.BigEndian.Uint32(head[len(chunkMagic):]) != chunkSize {
			f.Close()
			return nil, ErrDamagedFile
		}
		body := st.Size() - int64(chunkHdrLen)
		full := int64(chunkSize + chunkOverhead)
		r.hdr, r.cache = head, map[int64][]byte{}
		r.chunks = (body + full - 1) / full
		last := body - (r.chunks-1)*full
		if r.chunks == 0 || last < chunkOverhead {
			f.Close()
			return nil, ErrDamagedFile
		}
		r.size = (r.chunks-1)*chunkSize + last - chunkOverhead
		return r, nil
	}
	// A file from before chunking: one seal of the whole file.
	f.Close()
	ct, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	v.mu.RLock()
	closed := v.closed
	var pt []byte
	if !closed {
		pt, err = vc.Open(v.dek, ct, blobAAD(id))
	}
	v.mu.RUnlock()
	if closed {
		return nil, errors.New("vault is closed")
	}
	if err != nil {
		return nil, ErrDamagedFile
	}
	r.f, r.whole, r.wholeB, r.size = nil, bytes.NewReader(pt), pt, int64(len(pt))
	return r, nil
}

// Size is the size of the original file.
func (r *SlideReader) Size() int64 { return r.size }

// chunk returns the decrypted chunk i (cached).
func (r *SlideReader) chunk(i int64) ([]byte, error) {
	if c, ok := r.cache[i]; ok {
		return c, nil
	}
	full := int64(chunkSize + chunkOverhead)
	n := full
	if i == r.chunks-1 {
		n = r.size - i*chunkSize + chunkOverhead
	}
	ct := make([]byte, n)
	if _, err := r.f.ReadAt(ct, int64(chunkHdrLen)+i*full); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDamagedFile, err)
	}
	r.v.mu.RLock()
	if r.v.closed {
		r.v.mu.RUnlock()
		return nil, errors.New("vault is closed")
	}
	gcm, err := vc.NewGCM(r.v.dek)
	r.v.mu.RUnlock()
	if err != nil {
		return nil, err
	}
	ns := gcm.NonceSize()
	pt, err := gcm.Open(ct[ns:ns], ct[:ns], ct[ns:], chunkAAD(r.id, r.hdr, uint64(i), i == r.chunks-1))
	if err != nil {
		return nil, ErrDamagedFile
	}
	if len(r.order) >= chunkCache {
		old := r.order[0]
		r.order = r.order[1:]
		vc.Zero(r.cache[old])
		delete(r.cache, old)
	}
	r.cache[i] = pt
	r.order = append(r.order, i)
	return pt, nil
}

func (r *SlideReader) ReadAt(p []byte, off int64) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.readAtLocked(p, off)
}

func (r *SlideReader) readAtLocked(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("negative offset")
	}
	if r.whole != nil {
		return r.whole.ReadAt(p, off)
	}
	n := 0
	for n < len(p) {
		if off >= r.size {
			return n, io.EOF
		}
		i := off / chunkSize
		c, err := r.chunk(i)
		if err != nil {
			return n, err
		}
		k := copy(p[n:], c[off-i*chunkSize:])
		n += k
		off += int64(k)
	}
	return n, nil
}

func (r *SlideReader) Read(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n, err := r.readAtLocked(p, r.pos)
	r.pos += int64(n)
	if err == io.EOF && n > 0 {
		err = nil
	}
	return n, err
}

func (r *SlideReader) Seek(offset int64, whence int) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		offset += r.pos
	case io.SeekEnd:
		offset += r.size
	default:
		return 0, errors.New("bad whence")
	}
	if offset < 0 {
		return 0, errors.New("negative position")
	}
	r.pos = offset
	return offset, nil
}

// Verify decrypts every chunk once (used when restoring backups).
func (r *SlideReader) Verify() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.whole != nil {
		return nil // decrypted (and so checked) when opened
	}
	for i := int64(0); i < r.chunks; i++ {
		if _, err := r.chunk(i); err != nil {
			return err
		}
	}
	return nil
}

func (r *SlideReader) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, c := range r.cache {
		vc.Zero(c)
	}
	r.cache, r.order = nil, nil
	if r.wholeB != nil {
		vc.Zero(r.wholeB)
		r.wholeB, r.whole = nil, nil
	}
	if r.f != nil {
		err := r.f.Close()
		r.f = nil
		return err
	}
	return nil
}

// ---------------------------------------------------------------------------
// Uploads: streamed to an encrypted file, read back for text extraction, then
// added to the vault. Nothing unencrypted touches the disk.

// SlideUpload is a slide file being uploaded.
type SlideUpload struct {
	v    *Vault
	id   string
	path string // blobs/.<id>.upload until committed
	f    *os.File
	w    *chunkWriter
	done bool
}

// BeginSlide starts storing an uploaded file. Write the file to it, then call
// Reader to read it back and Commit to add the slide; Abort discards it.
func (v *Vault) BeginSlide() (*SlideUpload, error) {
	id := newID()
	path := filepath.Join(v.dir, "blobs", "."+id+".upload")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	v.mu.RLock()
	if v.closed {
		v.mu.RUnlock()
		f.Close()
		os.Remove(path)
		return nil, errors.New("vault is closed")
	}
	w, err := newChunkWriter(f, v.dek, id)
	v.mu.RUnlock()
	if err != nil {
		f.Close()
		os.Remove(path)
		return nil, err
	}
	return &SlideUpload{v: v, id: id, path: path, f: f, w: w}, nil
}

func (u *SlideUpload) Write(p []byte) (int, error) { return u.w.Write(p) }

// Size is the number of bytes written so far.
func (u *SlideUpload) Size() int64 { return u.w.n }

// finish seals the last chunk and closes the part file.
func (u *SlideUpload) finish() error {
	if u.f == nil {
		return nil
	}
	err := u.w.Close()
	if err == nil {
		err = u.f.Sync()
	}
	if cerr := u.f.Close(); err == nil {
		err = cerr
	}
	u.f = nil
	return err
}

// Reader finishes writing and opens the stored file for reading.
func (u *SlideUpload) Reader() (*SlideReader, error) {
	if u.done {
		return nil, errors.New("upload already finished")
	}
	if err := u.finish(); err != nil {
		return nil, err
	}
	return u.v.openBlob(u.id, u.path)
}

// Abort discards the upload (no-op after Commit).
func (u *SlideUpload) Abort() {
	if u.done {
		return
	}
	if u.f != nil {
		u.f.Close()
		u.f = nil
	}
	os.Remove(u.path)
	u.done = true
}

// removeStaleUploads deletes uploads left behind by a crash. One still being
// written (from another login of the same account) keeps changing, so only
// files untouched for an hour are removed.
func (v *Vault) removeStaleUploads() {
	entries, _ := os.ReadDir(filepath.Join(v.dir, "blobs"))
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".") || !strings.HasSuffix(e.Name(), ".upload") {
			continue
		}
		if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > time.Hour {
			os.Remove(filepath.Join(v.dir, "blobs", e.Name()))
		}
	}
}
