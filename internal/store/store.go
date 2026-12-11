// Package store persists accounts and per-user encrypted vaults on disk.
//
// Layout under the data directory:
//
//	accounts.json              usernames, salts, Argon2id params, verifiers, wrapped DEKs
//	                           (by the password and by the recovery key)
//	users/<id>/vault.enc       AES-GCM encrypted, gzip-compressed JSON: notes, slide details,
//	                           subjects, vocab edits (not slide text)
//	users/<id>/blobs/<sid>.enc AES-GCM encrypted original slide files (byte for byte), in
//	                           1 MiB chunks so large books can be read piece by piece
//	users/<id>/blobs/<sid>.text.enc  AES-GCM encrypted, gzip-compressed page text of a deck
//
// Nothing a student writes or uploads is stored unencrypted. Usernames are the
// only plaintext user data (they are needed to look up the salt before login).
package store

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	vc "notekeeper/internal/vaultcrypto"
)

var (
	ErrUserExists   = errors.New("username already taken")
	ErrBadLogin     = errors.New("invalid username or password")
	ErrBadUsername  = errors.New("username must be 3-32 characters: letters, digits, . _ -")
	ErrWeakPassword = errors.New("password must be at least 10 characters")
	ErrNotFound     = errors.New("not found")
	ErrPlaceTooLong = errors.New("class and subject names must be at most 80 characters")
)

var usernameRe = regexp.MustCompile(`^[a-z0-9._-]{3,32}$`)

type account struct {
	ID         string    `json:"id"`
	Salt       []byte    `json:"salt"`
	Params     vc.Params `json:"params"`
	Verifier   []byte    `json:"verifier"`
	WrappedDEK []byte    `json:"wrapped_dek"`
	Created    time.Time `json:"created"`
	// The same DEK wrapped with a key derived from the recovery key (recovery.go).
	RecoverySalt    []byte    `json:"recovery_salt,omitempty"`
	RecoveryDEK     []byte    `json:"recovery_dek,omitempty"`
	RecoveryCreated time.Time `json:"recovery_created,omitzero"`
}

type accountsFile struct {
	Users map[string]*account `json:"users"`
}

// Store manages the accounts file. Vault contents live in *Vault.
type Store struct {
	dir string
	mu  sync.Mutex
}

func New(dir string) (*Store, error) {
	if err := os.MkdirAll(filepath.Join(dir, "users"), 0o700); err != nil {
		return nil, err
	}
	return &Store{dir: dir}, nil
}

func NormalizeUsername(u string) string { return strings.ToLower(strings.TrimSpace(u)) }

func (s *Store) loadAccounts() (*accountsFile, error) {
	af := &accountsFile{Users: map[string]*account{}}
	b, err := os.ReadFile(filepath.Join(s.dir, "accounts.json"))
	if errors.Is(err, os.ErrNotExist) {
		return af, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, af); err != nil {
		return nil, err
	}
	if af.Users == nil {
		af.Users = map[string]*account{}
	}
	return af, nil
}

func (s *Store) saveAccounts(af *accountsFile) error {
	b, err := json.MarshalIndent(af, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(s.dir, "accounts.json"), b)
}

// Register creates an account and an empty encrypted vault, and returns the
// account's recovery key (shown to the student once).
func (s *Store) Register(username, password string) (string, error) {
	username = NormalizeUsername(username)
	if !usernameRe.MatchString(username) {
		return "", ErrBadUsername
	}
	if len([]rune(password)) < 10 {
		return "", ErrWeakPassword
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	af, err := s.loadAccounts()
	if err != nil {
		return "", err
	}
	if _, ok := af.Users[username]; ok {
		return "", ErrUserExists
	}
	acc := &account{
		ID:      hex.EncodeToString(vc.RandomBytes(16)),
		Salt:    vc.RandomBytes(vc.SaltSize),
		Params:  vc.DefaultParams,
		Created: time.Now().UTC(),
	}
	dek := vc.RandomBytes(vc.KeySize)
	defer vc.Zero(dek)
	verifier, kek := vc.DeriveKeys(password, acc.Salt, acc.Params)
	defer vc.Zero(kek)
	acc.Verifier = verifier
	if acc.WrappedDEK, err = vc.Seal(kek, dek, []byte("dek:"+acc.ID)); err != nil {
		return "", err
	}
	recovery, err := setRecovery(acc, dek)
	if err != nil {
		return "", err
	}
	userDir := filepath.Join(s.dir, "users", acc.ID)
	if err := os.MkdirAll(filepath.Join(userDir, "blobs"), 0o700); err != nil {
		return "", err
	}
	v := &Vault{userID: acc.ID, dir: userDir, dek: append([]byte(nil), dek...)}
	if err := v.saveLocked(); err != nil {
		return "", err
	}
	vc.Zero(v.dek)
	af.Users[username] = acc
	return recovery, s.saveAccounts(af)
}

// Login verifies the password and returns the decrypted vault.
func (s *Store) Login(username, password string) (*Vault, error) {
	username = NormalizeUsername(username)
	s.mu.Lock()
	af, err := s.loadAccounts()
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	acc, ok := af.Users[username]
	if !ok {
		// Spend the same Argon2id cost so response time doesn't reveal
		// whether the username exists.
		vc.DeriveKeys(password, make([]byte, vc.SaltSize), vc.DefaultParams)
		return nil, ErrBadLogin
	}
	verifier, kek := vc.DeriveKeys(password, acc.Salt, acc.Params)
	defer vc.Zero(kek)
	if !vc.VerifierMatches(verifier, acc.Verifier) {
		return nil, ErrBadLogin
	}
	dek, err := vc.Open(kek, acc.WrappedDEK, []byte("dek:"+acc.ID))
	if err != nil {
		return nil, ErrBadLogin
	}
	v := &Vault{userID: acc.ID, username: username, dir: filepath.Join(s.dir, "users", acc.ID), dek: dek}
	if err := v.load(); err != nil {
		vc.Zero(dek)
		return nil, err
	}
	return v, nil
}

// ChangePassword re-wraps the user's DEK under a key derived from the new password.
func (s *Store) ChangePassword(username, oldPassword, newPassword string) error {
	username = NormalizeUsername(username)
	if len([]rune(newPassword)) < 10 {
		return ErrWeakPassword
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	af, err := s.loadAccounts()
	if err != nil {
		return err
	}
	acc, ok := af.Users[username]
	if !ok {
		return ErrBadLogin
	}
	verifier, kek := vc.DeriveKeys(oldPassword, acc.Salt, acc.Params)
	defer vc.Zero(kek)
	if !vc.VerifierMatches(verifier, acc.Verifier) {
		return ErrBadLogin
	}
	dek, err := vc.Open(kek, acc.WrappedDEK, []byte("dek:"+acc.ID))
	if err != nil {
		return ErrBadLogin
	}
	defer vc.Zero(dek)
	newSalt := vc.RandomBytes(vc.SaltSize)
	newVerifier, newKEK := vc.DeriveKeys(newPassword, newSalt, vc.DefaultParams)
	defer vc.Zero(newKEK)
	wrapped, err := vc.Seal(newKEK, dek, []byte("dek:"+acc.ID))
	if err != nil {
		return err
	}
	acc.Salt, acc.Params, acc.Verifier, acc.WrappedDEK = newSalt, vc.DefaultParams, newVerifier, wrapped
	return s.saveAccounts(af)
}

// ---------------------------------------------------------------------------
// Vault: the decrypted, in-memory view of one user's data.

type Note struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Course string `json:"course"`
	// Subject is set only for a note attached to a whole subject rather than
	// one class (Course empty). A note with neither is unlisted.
	Subject string   `json:"subject,omitempty"`
	Tags    []string `json:"tags"`
	Body    string   `json:"body"`
	// ClassDate is the day the material is from (YYYY-MM-DD), e.g. the lecture date.
	ClassDate string    `json:"class_date"`
	Created   time.Time `json:"created"`
	Updated   time.Time `json:"updated"`
}

type Slide struct {
	ID       string   `json:"id"`
	Title    string   `json:"title"`
	Course   string   `json:"course"`
	Subject  string   `json:"subject,omitempty"` // as Note.Subject
	Tags     []string `json:"tags"`
	Comment  string   `json:"comment"`
	Filename string   `json:"filename"`
	Kind     string   `json:"kind"` // "pdf" or "pptx"
	Size     int64    `json:"size"`
	Pages    []string `json:"pages"` // extracted text, one entry per page/slide
	// PageNotes are the student's notes on single pages, sorted by page.
	PageNotes []PageNote `json:"page_notes,omitempty"`
	// TextVersion is the extract.TextVersion that produced Pages.
	TextVersion int `json:"text_version,omitempty"`
	// ClassDate is the day the slides are from (YYYY-MM-DD), e.g. the lecture date.
	ClassDate string    `json:"class_date"`
	Created   time.Time `json:"created"`
	Updated   time.Time `json:"updated"`
}

type vaultData struct {
	Notes  []*Note  `json:"notes"`
	Slides []*Slide `json:"slides"`
	// Subjects maps a lower-cased course name to its subject, e.g. "bus 101" -> "Business".
	Subjects map[string]string `json:"subjects,omitempty"`
	// Vocab holds the student's own vocab edits: lower-cased course -> term key -> edit.
	Vocab map[string]map[string]*VocabEdit `json:"vocab,omitempty"`
	// Cards holds flashcard progress: term key -> state.
	Cards map[string]*CardState `json:"cards,omitempty"`
}

// CourseSubjects returns a copy of the course -> subject map (keys lower-cased).
func (v *Vault) CourseSubjects() map[string]string {
	v.mu.RLock()
	defer v.mu.RUnlock()
	out := make(map[string]string, len(v.data.Subjects))
	for k, s := range v.data.Subjects {
		out[k] = s
	}
	return out
}

// SetCourseSubject assigns a subject to a course; an empty subject removes it.
func (v *Vault) SetCourseSubject(course, subject string) error {
	course = strings.ToLower(strings.TrimSpace(course))
	subject = strings.Join(strings.Fields(subject), " ")
	if course == "" {
		return errors.New("course name is required")
	}
	if len([]rune(subject)) > 80 {
		return errors.New("subject must be at most 80 characters")
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.data.Subjects == nil {
		v.data.Subjects = map[string]string{}
	}
	// Reuse an existing subject's spelling so "business" and "Business" stay one subject.
	subject = v.canonSubjectLocked(subject)
	if subject == "" {
		delete(v.data.Subjects, course)
	} else {
		v.data.Subjects[course] = subject
	}
	return v.saveLocked()
}

// Vault is safe for concurrent use.
type Vault struct {
	mu       sync.RWMutex
	userID   string
	username string
	dir      string
	dek      []byte
	data     vaultData
	closed   bool
	memo     sync.Map // per-login caches, see Memo
	// textStored: decks whose page text is in its own file (blobs/<id>.text.enc)
	// and is therefore left out of vault.enc.
	textStored map[string]bool
}

func (v *Vault) Username() string { return v.username }
func (v *Vault) UserID() string   { return v.userID }

// Memo returns the value stored under name for this login, making it with mk
// the first time. Used for caches of decrypted data (search, vocab), which
// are dropped when the vault is closed.
func (v *Vault) Memo(name string, mk func() any) any {
	if x, ok := v.memo.Load(name); ok {
		return x
	}
	x, _ := v.memo.LoadOrStore(name, mk())
	return x
}

// Close wipes the key from memory.
func (v *Vault) Close() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.memo.Clear()
	vc.Zero(v.dek)
	v.data = vaultData{}
	v.closed = true
}

func (v *Vault) vaultAAD() []byte { return []byte("vault:" + v.userID) }

func (v *Vault) load() error {
	b, err := os.ReadFile(filepath.Join(v.dir, "vault.enc"))
	if err != nil {
		return err
	}
	pt, err := vc.Open(v.dek, b, v.vaultAAD())
	if err != nil {
		return err
	}
	defer vc.Zero(pt)
	isGzipVault := isGzip(pt)
	if isGzipVault { // vaults from before compression are plain JSON
		js, err := gunzip(pt)
		if err != nil {
			return err
		}
		defer vc.Zero(js)
		pt = js
	}
	if err := json.Unmarshal(pt, &v.data); err != nil {
		return err
	}
	// Items from before class dates existed: use the day they were added.
	for _, n := range v.data.Notes {
		if n.ClassDate == "" {
			n.ClassDate = n.Created.Local().Format(DateLayout)
		}
	}
	for _, s := range v.data.Slides {
		if s.ClassDate == "" {
			s.ClassDate = s.Created.Local().Format(DateLayout)
		}
	}
	inline := false
	for _, s := range v.data.Slides {
		inline = inline || s.Pages != nil
	}
	if err := v.loadTexts(); err != nil {
		return err
	}
	v.removeStaleUploads()
	if inline || !isGzipVault {
		// Rewrite in the current format: compressed, text in its own files.
		v.mu.Lock()
		err := v.saveLocked()
		v.mu.Unlock()
		if err != nil {
			log.Printf("vault: could not rewrite in the compact format yet: %v", err)
		}
	}
	return nil
}

// ErrInvalidDate is returned for a class date that isn't a real YYYY-MM-DD date.
var ErrInvalidDate = errors.New("class date must be a valid date (YYYY-MM-DD)")

// DateLayout is the format of class dates.
const DateLayout = "2006-01-02"

// Today is the local date, in DateLayout.
func Today() string { return time.Now().Format(DateLayout) }

// CleanClassDate validates a class date; empty means "not given".
func CleanClassDate(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	t, err := time.ParseInLocation(DateLayout, s, time.Local)
	if err != nil || t.Year() < 1900 || t.Year() > 2200 {
		return "", ErrInvalidDate
	}
	return t.Format(DateLayout), nil
}

func (v *Vault) saveLocked() error {
	if v.closed {
		// Never write after Close: the key has been wiped.
		return errors.New("vault is closed")
	}
	js, err := v.vaultJSON()
	if err != nil {
		return err
	}
	defer vc.Zero(js)
	pt := gz(js)
	defer vc.Zero(pt)
	ct, err := vc.Seal(v.dek, pt, v.vaultAAD())
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(v.dir, "vault.enc"), ct)
}

func newID() string { return hex.EncodeToString(vc.RandomBytes(12)) }

// Snapshot returns copies of all notes and slides (for listing and search).
func (v *Vault) Snapshot() ([]Note, []Slide) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	notes := make([]Note, len(v.data.Notes))
	for i, n := range v.data.Notes {
		notes[i] = *n
	}
	slides := make([]Slide, len(v.data.Slides))
	for i, s := range v.data.Slides {
		slides[i] = *s
	}
	sort.Slice(notes, func(i, j int) bool { return notes[i].Updated.After(notes[j].Updated) })
	sort.Slice(slides, func(i, j int) bool { return slides[i].Updated.After(slides[j].Updated) })
	return notes, slides
}

func (v *Vault) GetNote(id string) (Note, error) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	for _, n := range v.data.Notes {
		if n.ID == id {
			return *n, nil
		}
	}
	return Note{}, ErrNotFound
}

// SaveNote creates (empty ID) or updates a note.
func (v *Vault) SaveNote(in Note) (Note, error) {
	cd, err := CleanClassDate(in.ClassDate)
	if err != nil {
		return Note{}, err
	}
	in.ClassDate = cd
	v.mu.Lock()
	defer v.mu.Unlock()
	now := time.Now().UTC()
	in.Tags = CleanTags(in.Tags)
	if in.Course, in.Subject, err = v.placeLocked(in.Course, in.Subject); err != nil {
		return Note{}, err
	}
	if strings.TrimSpace(in.Title) == "" {
		in.Title = "Untitled note"
	}
	if in.ID == "" {
		in.ID, in.Created, in.Updated = newID(), now, now
		if in.ClassDate == "" {
			in.ClassDate = Today()
		}
		n := in
		v.data.Notes = append(v.data.Notes, &n)
		return n, v.saveLocked()
	}
	for _, n := range v.data.Notes {
		if n.ID == in.ID {
			n.Title, n.Course, n.Subject, n.Tags, n.Body, n.Updated = in.Title, in.Course, in.Subject, in.Tags, in.Body, now
			if in.ClassDate != "" {
				n.ClassDate = in.ClassDate
			}
			return *n, v.saveLocked()
		}
	}
	return Note{}, ErrNotFound
}

func (v *Vault) DeleteNote(id string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	for i, n := range v.data.Notes {
		if n.ID == id {
			v.data.Notes = append(v.data.Notes[:i], v.data.Notes[i+1:]...)
			return v.saveLocked()
		}
	}
	return ErrNotFound
}

func (v *Vault) blobPath(id string) string { return filepath.Join(v.dir, "blobs", id+".enc") }
func blobAAD(id string) []byte             { return []byte("slide:" + id) }

// AddSlide encrypts the file to disk and records its metadata and text.
func (v *Vault) AddSlide(meta Slide, file []byte) (Slide, error) {
	up, err := v.BeginSlide()
	if err != nil {
		return Slide{}, err
	}
	defer up.Abort()
	if _, err := up.Write(file); err != nil {
		return Slide{}, err
	}
	return v.CommitSlide(up, meta)
}

// CommitSlide adds an uploaded file as a slide deck with the given metadata
// and extracted text.
func (v *Vault) CommitSlide(up *SlideUpload, meta Slide) (Slide, error) {
	if up.done {
		return Slide{}, errors.New("upload already finished")
	}
	cd, err := CleanClassDate(meta.ClassDate)
	if err != nil {
		return Slide{}, err
	}
	if cd == "" {
		cd = Today()
	}
	meta.ClassDate = cd
	if err := up.finish(); err != nil {
		return Slide{}, err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed {
		return Slide{}, errors.New("vault is closed")
	}
	now := time.Now().UTC()
	meta.ID, meta.Created, meta.Updated = up.id, now, now
	meta.Size = up.Size()
	meta.Tags = CleanTags(meta.Tags)
	if meta.Course, meta.Subject, err = v.placeLocked(meta.Course, meta.Subject); err != nil {
		return Slide{}, err
	}
	if strings.TrimSpace(meta.Title) == "" {
		meta.Title = strings.TrimSuffix(meta.Filename, filepath.Ext(meta.Filename))
	}
	if err := os.Rename(up.path, v.blobPath(meta.ID)); err != nil {
		return Slide{}, err
	}
	up.done = true
	if meta.Pages == nil {
		meta.Pages = []string{}
	}
	if err := v.writeText(meta.ID, meta.Pages); err != nil {
		os.Remove(v.blobPath(meta.ID))
		return Slide{}, err
	}
	s := meta
	v.data.Slides = append(v.data.Slides, &s)
	if err := v.saveLocked(); err != nil {
		os.Remove(v.blobPath(meta.ID))
		os.Remove(v.textPath(meta.ID))
		delete(v.textStored, meta.ID)
		v.data.Slides = v.data.Slides[:len(v.data.Slides)-1]
		return Slide{}, err
	}
	return s, nil
}

func (v *Vault) GetSlide(id string) (Slide, error) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	for _, s := range v.data.Slides {
		if s.ID == id {
			return *s, nil
		}
	}
	return Slide{}, ErrNotFound
}

// UpdateSlide changes the editable metadata of a slide deck.
func (v *Vault) UpdateSlide(in Slide) (Slide, error) {
	cd, err := CleanClassDate(in.ClassDate)
	if err != nil {
		return Slide{}, err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	course, subject, err := v.placeLocked(in.Course, in.Subject)
	if err != nil {
		return Slide{}, err
	}
	for _, s := range v.data.Slides {
		if s.ID == in.ID {
			if t := strings.TrimSpace(in.Title); t != "" {
				s.Title = t
			}
			s.Course, s.Subject, s.Tags, s.Comment = course, subject, CleanTags(in.Tags), in.Comment
			if cd != "" {
				s.ClassDate = cd
			}
			s.Updated = time.Now().UTC()
			return *s, v.saveLocked()
		}
	}
	return Slide{}, ErrNotFound
}

// SlideFile decrypts and returns the whole original uploaded file. Prefer
// OpenSlideFile for anything that may be large.
func (v *Vault) SlideFile(id string) (Slide, []byte, error) {
	s, r, err := v.OpenSlideFile(id)
	if err != nil {
		return Slide{}, nil, err
	}
	defer r.Close()
	b := make([]byte, r.Size())
	if _, err := r.ReadAt(b, 0); err != nil && err != io.EOF {
		return Slide{}, nil, err
	}
	return s, b, nil
}

func (v *Vault) DeleteSlide(id string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	for i, s := range v.data.Slides {
		if s.ID == id {
			v.data.Slides = append(v.data.Slides[:i], v.data.Slides[i+1:]...)
			if err := v.saveLocked(); err != nil {
				return err
			}
			os.Remove(v.blobPath(id))
			os.Remove(v.textPath(id))
			delete(v.textStored, id)
			return nil
		}
	}
	return ErrNotFound
}

// SetSlideTexts replaces the extracted text of several slides in one save,
// without touching their Updated time. texts maps slide id -> pages.
func (v *Vault) SetSlideTexts(texts map[string][]string, version int) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	changed := false
	for _, s := range v.data.Slides {
		if pages, ok := texts[s.ID]; ok {
			if pages == nil {
				pages = []string{}
			}
			if err := v.writeText(s.ID, pages); err != nil {
				return err
			}
			s.Pages, s.TextVersion = pages, version
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return v.saveLocked()
}

// CleanTags trims, lowercases and de-duplicates tags.
func CleanTags(tags []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, t := range tags {
		t = strings.ToLower(strings.TrimSpace(t))
		if t != "" && !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	return out
}

func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// ---------------------------------------------------------------------------
// Where a note or slide deck belongs: a class (course), a whole subject, or
// nowhere (unlisted).

const maxPlaceName = 80

// placeLocked cleans a course / subject pair. A course wins: its subject comes
// from the course (CourseSubjects), so the item's own subject is dropped.
func (v *Vault) placeLocked(course, subject string) (string, string, error) {
	course = strings.Join(strings.Fields(course), " ")
	subject = strings.Join(strings.Fields(subject), " ")
	if len([]rune(course)) > maxPlaceName || len([]rune(subject)) > maxPlaceName {
		return "", "", ErrPlaceTooLong
	}
	if course != "" {
		return course, "", nil
	}
	return "", v.canonSubjectLocked(subject), nil
}

// canonSubjectLocked returns the spelling already in use for a subject
// (case-insensitively), or s itself.
func (v *Vault) canonSubjectLocked(s string) string {
	if s == "" {
		return s
	}
	for _, existing := range v.data.Subjects {
		if strings.EqualFold(existing, s) {
			return existing
		}
	}
	for _, n := range v.data.Notes {
		if strings.EqualFold(n.Subject, s) {
			return n.Subject
		}
	}
	for _, sl := range v.data.Slides {
		if strings.EqualFold(sl.Subject, s) {
			return sl.Subject
		}
	}
	return s
}
