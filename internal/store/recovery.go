package store

import (
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base32"
	"errors"
	"strings"
	"time"

	vc "notekeeper/internal/vaultcrypto"
)

// Recovery keys.
//
// A recovery key is 160 random bits, shown to the student once as 8 groups of
// 4 characters (base32, e.g. "K7QM-2XWA-…"). It unlocks the account the same
// way the password does: a key derived from it wraps the same data key (DEK),
// so nothing is re-encrypted and files stay encrypted. Because the key is
// random and long, guessing it is hopeless, so a fast KDF (HKDF) is enough.
// The alphabet is Crockford's base32: digits and letters without I, L, O and
// U, so nothing can be misread when it's copied by hand.
//
// Using it to set a new password also replaces it with a new one, since the
// old one may have been seen.

var ErrBadRecovery = errors.New("invalid username or recovery key")

const recoveryBytes = 20 // 160 bits -> 32 base32 characters

var recoveryEnc = base32.NewEncoding("0123456789ABCDEFGHJKMNPQRSTVWXYZ").WithPadding(base32.NoPadding)

func recoveryAAD(id string) []byte { return []byte("dek-recovery:" + id) }

// NormalizeRecoveryKey uppercases a typed key and drops spaces and dashes.
// O is read as 0, and I and L as 1 (the key has no O, I, L or U).
func NormalizeRecoveryKey(k string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(k) {
		switch {
		case r == 'O':
			b.WriteRune('0')
		case r == 'I', r == 'L':
			b.WriteRune('1')
		case r >= '0' && r <= '9', r >= 'A' && r <= 'Z':
			b.WriteRune(r)
		}
	}
	return b.String()
}

func formatRecoveryKey(raw []byte) string {
	s := recoveryEnc.EncodeToString(raw)
	var groups []string
	for i := 0; i < len(s); i += 4 {
		groups = append(groups, s[i:min(i+4, len(s))])
	}
	return strings.Join(groups, "-")
}

func recoveryKEK(raw, salt []byte) ([]byte, error) {
	return hkdf.Key(sha256.New, raw, salt, "neocortex recovery key v1", vc.KeySize)
}

// setRecovery gives acc a new recovery key for dek and returns it, formatted.
func setRecovery(acc *account, dek []byte) (string, error) {
	raw := vc.RandomBytes(recoveryBytes)
	defer vc.Zero(raw)
	salt := vc.RandomBytes(vc.SaltSize)
	kek, err := recoveryKEK(raw, salt)
	if err != nil {
		return "", err
	}
	defer vc.Zero(kek)
	wrapped, err := vc.Seal(kek, dek, recoveryAAD(acc.ID))
	if err != nil {
		return "", err
	}
	acc.RecoverySalt, acc.RecoveryDEK, acc.RecoveryCreated = salt, wrapped, time.Now().UTC()
	return formatRecoveryKey(raw), nil
}

// openWithRecovery unwraps the DEK with a typed recovery key.
func openWithRecovery(acc *account, key string) ([]byte, error) {
	if len(acc.RecoveryDEK) == 0 {
		return nil, ErrBadRecovery
	}
	raw, err := recoveryEnc.DecodeString(NormalizeRecoveryKey(key))
	if err != nil || len(raw) != recoveryBytes {
		return nil, ErrBadRecovery
	}
	defer vc.Zero(raw)
	kek, err := recoveryKEK(raw, acc.RecoverySalt)
	if err != nil {
		return nil, ErrBadRecovery
	}
	defer vc.Zero(kek)
	dek, err := vc.Open(kek, acc.RecoveryDEK, recoveryAAD(acc.ID))
	if err != nil {
		return nil, ErrBadRecovery
	}
	return dek, nil
}

// HasRecoveryKey reports whether the account has a recovery key.
func (s *Store) HasRecoveryKey(username string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	af, err := s.loadAccounts()
	if err != nil {
		return false
	}
	acc := af.Users[NormalizeUsername(username)]
	return acc != nil && len(acc.RecoveryDEK) > 0
}

// NewRecoveryKey checks the password and gives the account a new recovery
// key, replacing any old one.
func (s *Store) NewRecoveryKey(username, password string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	af, err := s.loadAccounts()
	if err != nil {
		return "", err
	}
	acc := af.Users[NormalizeUsername(username)]
	if acc == nil {
		return "", ErrBadLogin
	}
	verifier, kek := vc.DeriveKeys(password, acc.Salt, acc.Params)
	defer vc.Zero(kek)
	if !vc.VerifierMatches(verifier, acc.Verifier) {
		return "", ErrBadLogin
	}
	dek, err := vc.Open(kek, acc.WrappedDEK, []byte("dek:"+acc.ID))
	if err != nil {
		return "", ErrBadLogin
	}
	defer vc.Zero(dek)
	key, err := setRecovery(acc, dek)
	if err != nil {
		return "", err
	}
	return key, s.saveAccounts(af)
}

// Recover sets a new password using the recovery key, and replaces the
// recovery key with a new one, which it returns.
func (s *Store) Recover(username, recoveryKey, newPassword string) (string, error) {
	if len([]rune(newPassword)) < 10 {
		return "", ErrWeakPassword
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	af, err := s.loadAccounts()
	if err != nil {
		return "", err
	}
	acc := af.Users[NormalizeUsername(username)]
	if acc == nil {
		return "", ErrBadRecovery
	}
	dek, err := openWithRecovery(acc, recoveryKey)
	if err != nil {
		return "", err
	}
	defer vc.Zero(dek)
	salt := vc.RandomBytes(vc.SaltSize)
	verifier, kek := vc.DeriveKeys(newPassword, salt, vc.DefaultParams)
	defer vc.Zero(kek)
	wrapped, err := vc.Seal(kek, dek, []byte("dek:"+acc.ID))
	if err != nil {
		return "", err
	}
	next := *acc
	next.Salt, next.Params, next.Verifier, next.WrappedDEK = salt, vc.DefaultParams, verifier, wrapped
	key, err := setRecovery(&next, dek)
	if err != nil {
		return "", err
	}
	af.Users[NormalizeUsername(username)] = &next
	return key, s.saveAccounts(af)
}
