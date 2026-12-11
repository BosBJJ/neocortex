// Package server exposes the JSON API and serves the embedded web UI.
package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"notekeeper/internal/extract"
	"notekeeper/internal/search"
	"notekeeper/internal/store"
	vc "notekeeper/internal/vaultcrypto"
)

const (
	cookieName      = "nk_session"
	idleTimeout     = 30 * time.Minute
	absoluteTimeout = 12 * time.Hour
	maxUpload       = 2 << 30 // 2 GiB per slide deck (stored in encrypted chunks)
	maxUploadText   = "2 GB"
	maxJSON         = 10 << 20
	csrfHeader      = "X-NoteKeeper"
)

type session struct {
	userID   string
	created  time.Time
	lastSeen time.Time
}

type openVault struct {
	v    *store.Vault
	refs int
}

type Server struct {
	store  *store.Store
	static fs.FS

	mu       sync.Mutex
	sessions map[string]*session // key: sha256(token)
	vaults   map[string]*openVault
	failures map[string]*failure

	kdfSlots chan struct{} // bounds concurrent Argon2id runs (64 MiB each)
}

type failure struct {
	count int
	until time.Time
}

func New(st *store.Store, static fs.FS) *Server {
	s := &Server{
		store:    st,
		static:   static,
		sessions: map[string]*session{},
		vaults:   map[string]*openVault{},
		failures: map[string]*failure{},
		kdfSlots: make(chan struct{}, 2),
	}
	go s.janitor()
	return s
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/register", s.handleRegister)
	mux.HandleFunc("POST /api/login", s.handleLogin)
	mux.HandleFunc("POST /api/restore", s.handleRestore)
	mux.HandleFunc("GET /api/backup", s.auth(s.handleBackup))
	mux.HandleFunc("POST /api/logout", s.handleLogout)
	mux.HandleFunc("GET /api/me", s.auth(s.handleMe))
	mux.HandleFunc("POST /api/password", s.auth(s.handlePassword))
	mux.HandleFunc("POST /api/recovery-key", s.auth(s.handleNewRecoveryKey))
	mux.HandleFunc("POST /api/recover", s.handleRecover)

	mux.HandleFunc("GET /api/notes", s.auth(s.handleListNotes))
	mux.HandleFunc("GET /api/counts", s.auth(s.handleCounts))
	mux.HandleFunc("POST /api/notes", s.auth(s.handleSaveNote))
	mux.HandleFunc("GET /api/notes/{id}", s.auth(s.handleGetNote))
	mux.HandleFunc("PUT /api/notes/{id}", s.auth(s.handleSaveNote))
	mux.HandleFunc("DELETE /api/notes/{id}", s.auth(s.handleDeleteNote))

	mux.HandleFunc("GET /api/slides", s.auth(s.handleListSlides))
	mux.HandleFunc("POST /api/slides", s.auth(s.handleUploadSlide))
	mux.HandleFunc("GET /api/slides/{id}", s.auth(s.handleGetSlide))
	mux.HandleFunc("PUT /api/slides/{id}", s.auth(s.handleUpdateSlide))
	mux.HandleFunc("DELETE /api/slides/{id}", s.auth(s.handleDeleteSlide))
	mux.HandleFunc("GET /api/slides/{id}/file", s.auth(s.handleSlideFile))
	mux.HandleFunc("PUT /api/slides/{id}/notes/{page}", s.auth(s.handleSetPageNote))
	mux.HandleFunc("GET /api/slide-notes", s.auth(s.handleListPageNotes))

	mux.HandleFunc("GET /api/courses", s.auth(s.handleCourses))
	mux.HandleFunc("PUT /api/courses/subject", s.auth(s.handleSetSubject))
	mux.HandleFunc("GET /api/subjects", s.auth(s.handleSubjects))
	mux.HandleFunc("GET /api/search", s.auth(s.handleSearch))
	mux.HandleFunc("GET /api/vocab", s.auth(s.handleVocab))
	mux.HandleFunc("PUT /api/vocab/term", s.auth(s.handleSetVocab))
	mux.HandleFunc("GET /api/flashcards", s.auth(s.handleFlashcards))
	mux.HandleFunc("POST /api/flashcards/review", s.auth(s.handleReviewCard))
	mux.HandleFunc("POST /api/flashcards/reset", s.auth(s.handleResetCards))

	mux.Handle("/", http.FileServerFS(s.static))
	return s.guard(mux)
}

// guard applies host checks, CSRF protection and security headers to every request.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// DNS-rebinding defence: only answer to loopback host names.
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		if host != "localhost" && host != "127.0.0.1" && host != "::1" {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "SAMEORIGIN")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Cache-Control", "no-store")
			// A custom header cannot be sent cross-site without a CORS
			// preflight, which this server never approves.
			if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get(csrfHeader) != "1" {
				writeErr(w, http.StatusForbidden, "missing CSRF header")
				return
			}
		} else {
			h.Set("Content-Security-Policy",
				"default-src 'self'; frame-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'self'")
		}
		next.ServeHTTP(w, r)
	})
}

// ---------------------------------------------------------------------------
// Sessions

func hashToken(t string) string {
	h := sha256.Sum256([]byte(t))
	return hex.EncodeToString(h[:])
}

type authedHandler func(w http.ResponseWriter, r *http.Request, v *store.Vault)

func (s *Server) auth(h authedHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(cookieName)
		if err != nil {
			writeErr(w, http.StatusUnauthorized, "not logged in")
			return
		}
		key := hashToken(c.Value)
		now := time.Now()
		s.mu.Lock()
		sess, ok := s.sessions[key]
		if ok && (now.Sub(sess.lastSeen) > idleTimeout || now.Sub(sess.created) > absoluteTimeout) {
			s.endSessionLocked(key)
			ok = false
		}
		var v *store.Vault
		if ok {
			sess.lastSeen = now
			v = s.vaults[sess.userID].v
		}
		s.mu.Unlock()
		if !ok {
			writeErr(w, http.StatusUnauthorized, "session expired")
			return
		}
		h(w, r, v)
	}
}

func (s *Server) endSessionLocked(key string) {
	sess, ok := s.sessions[key]
	if !ok {
		return
	}
	delete(s.sessions, key)
	if ov := s.vaults[sess.userID]; ov != nil {
		ov.refs--
		if ov.refs <= 0 {
			ov.v.Close() // wipe the decryption key from memory
			delete(s.vaults, sess.userID)
		}
	}
}

func (s *Server) janitor() {
	for range time.Tick(time.Minute) {
		now := time.Now()
		s.mu.Lock()
		for k, sess := range s.sessions {
			if now.Sub(sess.lastSeen) > idleTimeout || now.Sub(sess.created) > absoluteTimeout {
				s.endSessionLocked(k)
			}
		}
		for u, f := range s.failures {
			if now.After(f.until.Add(time.Hour)) {
				delete(s.failures, u)
			}
		}
		s.mu.Unlock()
	}
}

// ---------------------------------------------------------------------------
// Auth handlers

type credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (s *Server) withKDFSlot(f func()) {
	s.kdfSlots <- struct{}{}
	defer func() { <-s.kdfSlots }()
	f()
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	var c credentials
	if !readJSON(w, r, &c) {
		return
	}
	var err error
	var recovery string
	s.withKDFSlot(func() { recovery, err = s.store.Register(c.Username, c.Password) })
	switch {
	case errors.Is(err, store.ErrUserExists):
		writeErr(w, http.StatusConflict, err.Error())
	case errors.Is(err, store.ErrBadUsername), errors.Is(err, store.ErrWeakPassword):
		writeErr(w, http.StatusBadRequest, err.Error())
	case err != nil:
		serverErr(w, err)
	default:
		writeJSON(w, http.StatusCreated, map[string]string{"status": "registered", "recovery_key": recovery})
	}
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var c credentials
	if !readJSON(w, r, &c) {
		return
	}
	user := store.NormalizeUsername(c.Username)

	s.mu.Lock()
	if f := s.failures[user]; f != nil && time.Now().Before(f.until) {
		wait := time.Until(f.until).Round(time.Second)
		s.mu.Unlock()
		writeErr(w, http.StatusTooManyRequests, fmt.Sprintf("too many failed attempts, try again in %s", wait))
		return
	}
	s.mu.Unlock()

	var v *store.Vault
	var err error
	s.withKDFSlot(func() { v, err = s.store.Login(c.Username, c.Password) })
	if errors.Is(err, store.ErrBadLogin) {
		s.mu.Lock()
		f := s.failures[user]
		if f == nil {
			f = &failure{}
			s.failures[user] = f
		}
		f.count++
		if f.count >= 5 { // 5 free tries, then 30s, 60s, 120s ... capped at 15 min
			d := 30 * time.Second << min(f.count-5, 5)
			f.until = time.Now().Add(min(d, 15*time.Minute))
		}
		s.mu.Unlock()
		writeErr(w, http.StatusUnauthorized, err.Error())
		return
	}
	if err != nil {
		serverErr(w, err)
		return
	}

	token := hex.EncodeToString(vc.RandomBytes(32))
	now := time.Now()
	s.mu.Lock()
	delete(s.failures, user)
	if ov := s.vaults[v.UserID()]; ov != nil {
		// Already open in another session: share it so edits don't diverge.
		v.Close()
		ov.refs++
	} else {
		s.vaults[v.UserID()] = &openVault{v: v, refs: 1}
		go reindexSlides(v)
	}
	s.sessions[hashToken(token)] = &session{userID: v.UserID(), created: now, lastSeen: now}
	s.mu.Unlock()

	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: token, Path: "/",
		HttpOnly: true, SameSite: http.SameSiteStrictMode,
		MaxAge: int(absoluteTimeout.Seconds()),
	})
	writeJSON(w, http.StatusOK, map[string]any{"username": user, "has_recovery_key": s.store.HasRecoveryKey(user)})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(cookieName); err == nil {
		s.mu.Lock()
		s.endSessionLocked(hashToken(c.Value))
		s.mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	writeJSON(w, http.StatusOK, map[string]string{"status": "logged out"})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request, v *store.Vault) {
	writeJSON(w, http.StatusOK, map[string]any{"username": v.Username(), "has_recovery_key": s.store.HasRecoveryKey(v.Username())})
}

func (s *Server) handlePassword(w http.ResponseWriter, r *http.Request, v *store.Vault) {
	var body struct {
		Old string `json:"old_password"`
		New string `json:"new_password"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	var err error
	s.withKDFSlot(func() { err = s.store.ChangePassword(v.Username(), body.Old, body.New) })
	switch {
	case errors.Is(err, store.ErrBadLogin):
		writeErr(w, http.StatusUnauthorized, "current password is wrong")
	case errors.Is(err, store.ErrWeakPassword):
		writeErr(w, http.StatusBadRequest, err.Error())
	case err != nil:
		serverErr(w, err)
	default:
		writeJSON(w, http.StatusOK, map[string]string{"status": "password changed"})
	}
}

// ---------------------------------------------------------------------------
// Notes

// GET /api/notes: the notes in scope, newest first. ?brief=1 cuts each body
// to the start shown on its card (lists of thousands of notes stay small);
// never save a note from a brief list.
func (s *Server) handleListNotes(w http.ResponseWriter, r *http.Request, v *store.Vault) {
	notes, _ := v.Snapshot()
	sc := scopeOf(r, v)
	brief := r.URL.Query().Get("brief") == "1"
	out := []store.Note{}
	for _, n := range notes {
		if sc.item(n.Course, n.Subject) {
			if brief {
				n.Body = cutRunes(n.Body, briefBody)
			}
			out = append(out, n)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

const briefBody = 300

func cutRunes(s string, n int) string {
	i := 0
	for k := range s {
		if i == n {
			return s[:k]
		}
		i++
	}
	return s
}

// GET /api/counts: the numbers on the tabs of a page (notes, slides, page notes).
func (s *Server) handleCounts(w http.ResponseWriter, r *http.Request, v *store.Vault) {
	notes, slides := v.Snapshot()
	sc := scopeOf(r, v)
	var c struct {
		All        int `json:"all"`
		Notes      int `json:"notes"`
		Slides     int `json:"slides"`
		SlideNotes int `json:"slide-notes"`
	}
	for _, n := range notes {
		if sc.item(n.Course, n.Subject) {
			c.Notes++
		}
	}
	for _, sl := range slides {
		if sc.item(sl.Course, sl.Subject) {
			c.Slides++
			c.SlideNotes += len(sl.PageNotes)
		}
	}
	c.All = c.Notes + c.Slides
	writeJSON(w, http.StatusOK, c)
}

func (s *Server) handleGetNote(w http.ResponseWriter, r *http.Request, v *store.Vault) {
	n, err := v.GetNote(r.PathValue("id"))
	if err != nil {
		notFoundOr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, n)
}

func (s *Server) handleSaveNote(w http.ResponseWriter, r *http.Request, v *store.Vault) {
	var n store.Note
	if !readJSON(w, r, &n) {
		return
	}
	n.ID = r.PathValue("id") // empty for POST (create)
	saved, err := v.SaveNote(n)
	if err != nil {
		notFoundOr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) handleDeleteNote(w http.ResponseWriter, r *http.Request, v *store.Vault) {
	if err := v.DeleteNote(r.PathValue("id")); err != nil {
		notFoundOr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---------------------------------------------------------------------------
// Slides

type slideSummary struct {
	store.Slide
	PageCount int `json:"page_count"`
	// DetectedTitle is the title embedded in the uploaded file, returned only
	// by the upload call so the UI can offer it. It is not stored.
	DetectedTitle string `json:"detected_title,omitempty"`
}

func summarize(sl store.Slide) slideSummary {
	sum := slideSummary{Slide: sl, PageCount: len(sl.Pages)}
	sum.Pages = nil
	return sum
}

func (s *Server) handleListSlides(w http.ResponseWriter, r *http.Request, v *store.Vault) {
	_, slides := v.Snapshot()
	sc := scopeOf(r, v)
	out := []slideSummary{}
	for _, sl := range slides {
		if sc.item(sl.Course, sl.Subject) {
			out = append(out, summarize(sl))
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleUploadSlide(w http.ResponseWriter, r *http.Request, v *store.Vault) {
	// A 2 GB book takes a while to send and to read through.
	rc := http.NewResponseController(w)
	rc.SetReadDeadline(time.Now().Add(2 * time.Hour))
	rc.SetWriteDeadline(time.Now().Add(2 * time.Hour))
	r.Body = http.MaxBytesReader(w, r.Body, maxUpload+1<<20)
	// The file streams straight into encrypted chunks on disk. r.ParseMultipartForm
	// would spill large files, unencrypted, into the OS temp directory.
	mr, err := r.MultipartReader()
	if err != nil {
		writeErr(w, http.StatusBadRequest, "expected multipart form")
		return
	}
	var meta store.Slide
	var up *store.SlideUpload
	defer func() {
		if up != nil {
			up.Abort() // no-op once committed
		}
	}()
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			writeErr(w, http.StatusBadRequest, "upload too large or malformed (max "+maxUploadText+")")
			return
		}
		if part.FormName() == "file" {
			if up != nil {
				writeErr(w, http.StatusBadRequest, "upload one file at a time")
				return
			}
			if up, err = v.BeginSlide(); err != nil {
				serverErr(w, err)
				return
			}
			meta.Filename = filepath.Base(part.FileName())
			n, err := io.Copy(up, io.LimitReader(part, maxUpload+1))
			if n > maxUpload {
				writeErr(w, http.StatusRequestEntityTooLarge, "file too large (max "+maxUploadText+")")
				return
			}
			if err != nil {
				writeErr(w, http.StatusBadRequest, "upload too large or interrupted (max "+maxUploadText+")")
				return
			}
			continue
		}
		data, err := io.ReadAll(io.LimitReader(part, 64<<10+1))
		if err != nil || len(data) > 64<<10 {
			writeErr(w, http.StatusRequestEntityTooLarge, "form field too large")
			return
		}
		switch part.FormName() {
		case "title":
			meta.Title = string(data)
		case "course":
			meta.Course = string(data)
		case "subject":
			meta.Subject = string(data)
		case "tags":
			meta.Tags = strings.Split(string(data), ",")
		case "comment":
			meta.Comment = string(data)
		case "class_date":
			meta.ClassDate = string(data)
		}
	}
	if up == nil || up.Size() == 0 {
		writeErr(w, http.StatusBadRequest, "no file uploaded")
		return
	}
	if _, err := store.CleanClassDate(meta.ClassDate); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	fr, err := up.Reader()
	if err != nil {
		serverErr(w, err)
		return
	}
	defer fr.Close()
	head := make([]byte, 8)
	fr.ReadAt(head, 0)
	kind, err := extract.Kind(meta.Filename, head)
	if err != nil {
		writeErr(w, http.StatusUnsupportedMediaType, err.Error())
		return
	}
	meta.Kind = kind
	pages, err := extract.PagesFrom(kind, fr, fr.Size())
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	meta.Pages = pages
	meta.TextVersion = extract.TextVersion
	detected := extract.TitleFrom(kind, fr, fr.Size())
	fr.Close()
	saved, err := v.CommitSlide(up, meta)
	if err != nil {
		notFoundOr(w, err)
		return
	}
	sum := summarize(saved)
	sum.DetectedTitle = detected
	writeJSON(w, http.StatusCreated, sum)
}

func (s *Server) handleGetSlide(w http.ResponseWriter, r *http.Request, v *store.Vault) {
	sl, err := v.GetSlide(r.PathValue("id"))
	if err != nil {
		notFoundOr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, slideSummary{Slide: sl, PageCount: len(sl.Pages)})
}

func (s *Server) handleUpdateSlide(w http.ResponseWriter, r *http.Request, v *store.Vault) {
	var in store.Slide
	if !readJSON(w, r, &in) {
		return
	}
	in.ID = r.PathValue("id")
	saved, err := v.UpdateSlide(in)
	if err != nil {
		notFoundOr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, summarize(saved))
}

func (s *Server) handleDeleteSlide(w http.ResponseWriter, r *http.Request, v *store.Vault) {
	if err := v.DeleteSlide(r.PathValue("id")); err != nil {
		notFoundOr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleSlideFile(w http.ResponseWriter, r *http.Request, v *store.Vault) {
	sl, f, err := v.OpenSlideFile(r.PathValue("id"))
	if err != nil {
		notFoundOr(w, err)
		return
	}
	defer f.Close()
	// Downloading a whole book can outlast the normal write timeout.
	http.NewResponseController(w).SetWriteDeadline(time.Now().Add(2 * time.Hour))
	ctype := "application/vnd.openxmlformats-officedocument.presentationml.presentation"
	disposition := "attachment"
	if sl.Kind == "pdf" {
		ctype = "application/pdf"
		if r.URL.Query().Get("download") == "" {
			disposition = "inline" // lets the browser's PDF viewer show it
		}
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": sl.Filename}))
	// No "sandbox" here: Chrome refuses to render PDFs in a sandboxed document.
	w.Header().Set("Content-Security-Policy", "frame-ancestors 'self'")
	w.Header().Set("Cache-Control", "private, no-store")
	// ServeContent answers range requests, so the PDF viewer can fetch just
	// the pages it shows; only those chunks get decrypted.
	http.ServeContent(w, r, "", time.Time{}, f)
}

// reindexSlides re-extracts text for slides stored by older extraction logic,
// reading their encrypted originals. Runs in the background after login.
func reindexSlides(v *store.Vault) {
	_, slides := v.Snapshot()
	texts := map[string][]string{}
	for _, sl := range slides {
		if sl.TextVersion >= extract.TextVersion {
			continue
		}
		_, f, err := v.OpenSlideFile(sl.ID)
		if err != nil {
			return // vault closed (logout) or unreadable; try again next login
		}
		pages, err := extract.PagesFrom(sl.Kind, f, f.Size())
		f.Close()
		if err != nil {
			pages = sl.Pages
		}
		texts[sl.ID] = pages
	}
	if len(texts) > 0 {
		if err := v.SetSlideTexts(texts, extract.TextVersion); err == nil {
			log.Printf("re-indexed text of %d slide deck(s)", len(texts))
		}
	}
}

// ---------------------------------------------------------------------------
// Courses & search

func (s *Server) handleCourses(w http.ResponseWriter, r *http.Request, v *store.Vault) {
	notes, slides := v.Snapshot()
	subjects := v.CourseSubjects()
	type count struct {
		Name    string `json:"name"`
		Subject string `json:"subject"`
		Notes   int    `json:"notes"`
		Slides  int    `json:"slides"`
	}
	m := map[string]*count{}
	get := func(name string) *count {
		key := strings.ToLower(name)
		if m[key] == nil {
			m[key] = &count{Name: name, Subject: subjects[key]}
		}
		return m[key]
	}
	for _, n := range notes {
		if n.Course != "" {
			get(n.Course).Notes++
		}
	}
	for _, sl := range slides {
		if sl.Course != "" {
			get(sl.Course).Slides++
		}
	}
	out := []count{}
	for _, c := range m {
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request, v *store.Vault) {
	notes, slides := v.Snapshot()
	q := r.URL.Query()
	opt := search.Options{
		InScope:   scopeOf(r, v).item,
		ReadDates: q.Get("dates") != "0", // "0": treat a typed date as plain text
		DayFirst:  q.Get("dmy") == "1",
	}
	for _, p := range []struct {
		name string
		dst  *string
	}{{"from", &opt.Range.From}, {"to", &opt.Range.To}} {
		d, err := store.CleanClassDate(q.Get(p.name))
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		*p.dst = d
	}
	opt.Cache = v.Memo("search", func() any { return search.NewCache() }).(*search.Cache)
	writeJSON(w, http.StatusOK, search.Run(q.Get("q"), opt, notes, slides))
}

func (s *Server) handleSetSubject(w http.ResponseWriter, r *http.Request, v *store.Vault) {
	var body struct {
		Course  string `json:"course"`
		Subject string `json:"subject"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	if err := v.SetCourseSubject(body.Course, body.Subject); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"course": body.Course, "subject": v.CourseSubjects()[strings.ToLower(strings.TrimSpace(body.Course))]})
}

// ---------------------------------------------------------------------------
// Helpers

func readJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxJSON))
	if err := dec.Decode(dst); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func serverErr(w http.ResponseWriter, err error) {
	log.Printf("internal error: %v", err)
	writeErr(w, http.StatusInternalServerError, "internal error")
}

func notFoundOr(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	if errors.Is(err, store.ErrInvalidDate) || errors.Is(err, store.ErrPlaceTooLong) {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	serverErr(w, err)
}
