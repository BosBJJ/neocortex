package server

import (
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"time"

	"notekeeper/internal/store"
)

// GET /api/backup: the account's encrypted files as one archive.
func (s *Server) handleBackup(w http.ResponseWriter, r *http.Request, v *store.Vault) {
	// A big backup can take longer than the server's normal write timeout.
	http.NewResponseController(w).SetWriteDeadline(time.Now().Add(2 * time.Hour))
	name := fmt.Sprintf("neocortex-%s-%s.ncbackup", v.Username(), time.Now().Format("2006-01-02"))
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	if err := s.store.Backup(v, w); err != nil {
		// Headers are already sent; the browser sees a failed download.
		log.Printf("backup failed: %v", err)
	}
}

// POST /api/restore (multipart, fields in this order: password, username, file).
// Creates the account from a backup; the client then logs in as usual.
func (s *Server) handleRestore(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	rc.SetReadDeadline(time.Now().Add(2 * time.Hour))
	r.Body = http.MaxBytesReader(w, r.Body, 64<<30)
	mr, err := r.MultipartReader()
	if err != nil {
		writeErr(w, http.StatusBadRequest, "expected multipart form")
		return
	}
	var password, username string
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			writeErr(w, http.StatusBadRequest, "no backup file uploaded")
			return
		}
		if err != nil {
			writeErr(w, http.StatusBadRequest, "upload malformed")
			return
		}
		switch part.FormName() {
		case "password", "username":
			b, _ := io.ReadAll(io.LimitReader(part, 1024))
			if part.FormName() == "password" {
				password = string(b)
			} else {
				username = string(b)
			}
			continue
		case "file":
		default:
			continue
		}
		// The file streams straight into the restore: it is already
		// encrypted, and is only kept if the password and every file check out.
		user, err := s.store.Restore(part, password, username, s.withKDFSlot)
		// Read whatever is left, so the browser gets the answer instead of a
		// dropped connection while it is still sending the file.
		io.Copy(io.Discard, r.Body)
		switch {
		case errors.Is(err, store.ErrBadLogin):
			writeErr(w, http.StatusUnauthorized, "wrong password for this backup (use the password you had when you made it)")
		case errors.Is(err, store.ErrUserExists):
			writeErr(w, http.StatusConflict, "that username is taken on this computer; choose another one")
		case errors.Is(err, store.ErrAccountExists), errors.Is(err, store.ErrBadBackup), errors.Is(err, store.ErrBadUsername):
			writeErr(w, http.StatusBadRequest, err.Error())
		case err != nil:
			serverErr(w, err)
		default:
			writeJSON(w, http.StatusCreated, map[string]string{"username": user})
		}
		return
	}
}
