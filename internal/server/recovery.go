package server

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"notekeeper/internal/store"
)

// POST /api/recovery-key {password} -> {recovery_key}
// Makes a new recovery key for the logged-in account; the old one stops working.
func (s *Server) handleNewRecoveryKey(w http.ResponseWriter, r *http.Request, v *store.Vault) {
	var body struct {
		Password string `json:"password"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	var key string
	var err error
	s.withKDFSlot(func() { key, err = s.store.NewRecoveryKey(v.Username(), body.Password) })
	switch {
	case errors.Is(err, store.ErrBadLogin):
		writeErr(w, http.StatusUnauthorized, "password is wrong")
	case err != nil:
		serverErr(w, err)
	default:
		writeJSON(w, http.StatusOK, map[string]string{"recovery_key": key})
	}
}

// POST /api/recover {username, recovery_key, new_password} -> {username, recovery_key}
// Sets a new password with the recovery key, and returns a new recovery key.
// Wrong keys count towards the same kind of lockout as wrong passwords.
func (s *Server) handleRecover(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username    string `json:"username"`
		RecoveryKey string `json:"recovery_key"`
		NewPassword string `json:"new_password"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	user := store.NormalizeUsername(body.Username)
	lock := "recover:" + user

	s.mu.Lock()
	if f := s.failures[lock]; f != nil && time.Now().Before(f.until) {
		wait := time.Until(f.until).Round(time.Second)
		s.mu.Unlock()
		writeErr(w, http.StatusTooManyRequests, fmt.Sprintf("too many failed attempts, try again in %s", wait))
		return
	}
	s.mu.Unlock()

	var key string
	var err error
	s.withKDFSlot(func() { key, err = s.store.Recover(user, body.RecoveryKey, body.NewPassword) })
	switch {
	case errors.Is(err, store.ErrBadRecovery):
		s.mu.Lock()
		f := s.failures[lock]
		if f == nil {
			f = &failure{}
			s.failures[lock] = f
		}
		f.count++
		if f.count >= 5 {
			d := 30 * time.Second << min(f.count-5, 5)
			f.until = time.Now().Add(min(d, 15*time.Minute))
		}
		s.mu.Unlock()
		writeErr(w, http.StatusUnauthorized, err.Error())
	case errors.Is(err, store.ErrWeakPassword):
		writeErr(w, http.StatusBadRequest, err.Error())
	case err != nil:
		serverErr(w, err)
	default:
		s.mu.Lock()
		delete(s.failures, lock)
		delete(s.failures, user) // the password lockout no longer applies
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]string{"username": user, "recovery_key": key})
	}
}
