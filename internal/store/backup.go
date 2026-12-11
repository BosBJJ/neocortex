package store

import (
	"archive/tar"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	vc "notekeeper/internal/vaultcrypto"
)

// A backup is a tar archive of the account's files exactly as they are on
// disk — already encrypted — plus a header with the account record (salt,
// Argon2id parameters, verifier and the password-wrapped data key):
//
//	neocortex-backup.json      header (first entry)
//	vault.enc                  notes, slide details, subjects, vocab edits
//	blobs/<sid>.enc            original slide files
//	blobs/<sid>.text.enc       slide page text
//
// Nothing is decrypted to make a backup, and the archive is useless without
// the password. It opens with the password the account had when the backup
// was made. (Like the data folder itself, someone holding the file could try
// to guess that password offline; Argon2id makes each guess expensive.)

const (
	backupHeaderName = "neocortex-backup.json"
	backupFormat     = "neocortex-backup"
	backupVersion    = 1
	maxBackupFiles   = 200_000
	maxBackupFile    = 3 << 30  // largest single file (slide files are ≤ 2 GB)
	maxBackupTotal   = 64 << 30 // whole archive
)

var (
	ErrBadBackup     = errors.New("this isn't a valid Neocortex backup, or it's damaged")
	ErrAccountExists = errors.New("the account in this backup already exists on this computer")
)

type backupHeader struct {
	Format   string    `json:"format"`
	Version  int       `json:"version"`
	Username string    `json:"username"`
	Created  time.Time `json:"created"`
	Account  account   `json:"account"`
}

var backupEntryRe = regexp.MustCompile(`^(vault\.enc|blobs/[0-9a-f]{16,64}(\.text)?\.enc)$`)

// Backup writes the open vault's account as a backup archive to w. Saves wait
// while it runs, so the archive is a consistent snapshot.
func (s *Store) Backup(v *Vault, w io.Writer) error {
	s.mu.Lock()
	af, err := s.loadAccounts()
	s.mu.Unlock()
	if err != nil {
		return err
	}
	var acc *account
	var username string
	for name, a := range af.Users {
		if a.ID == v.userID {
			acc, username = a, name
		}
	}
	if acc == nil {
		return ErrNotFound
	}

	v.mu.RLock()
	defer v.mu.RUnlock()
	if v.closed {
		return errors.New("vault is closed")
	}
	tw := tar.NewWriter(w)
	hdr, _ := json.MarshalIndent(backupHeader{
		Format: backupFormat, Version: backupVersion, Username: username,
		Created: time.Now().UTC(), Account: *acc,
	}, "", "  ")
	if err := writeTarBytes(tw, backupHeaderName, hdr); err != nil {
		return err
	}
	if err := writeTarFile(tw, "vault.enc", filepath.Join(v.dir, "vault.enc")); err != nil {
		return err
	}
	for _, sl := range v.data.Slides {
		for _, name := range []string{sl.ID + ".enc", sl.ID + ".text.enc"} {
			err := writeTarFile(tw, "blobs/"+name, filepath.Join(v.dir, "blobs", name))
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	return tw.Close()
}

func writeTarBytes(tw *tar.Writer, name string, b []byte) error {
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(b)), ModTime: time.Now()}); err != nil {
		return err
	}
	_, err := tw.Write(b)
	return err
}

func writeTarFile(tw *tar.Writer, name, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: st.Size(), ModTime: st.ModTime()}); err != nil {
		return err
	}
	_, err = io.Copy(tw, f)
	return err
}

// Restore recreates an account from a backup archive. username may be empty
// to keep the one in the backup. kdf runs the (expensive) Argon2id step, so
// the caller can limit how many run at once. Nothing is added to this
// install unless the password is right and every file decrypts.
func (s *Store) Restore(r io.Reader, password, username string, kdf func(func())) (string, error) {
	tr := tar.NewReader(r)
	th, err := tr.Next()
	if err != nil || th.Name != backupHeaderName || th.Size > 64<<10 {
		return "", ErrBadBackup
	}
	var hdr backupHeader
	if err := json.NewDecoder(io.LimitReader(tr, 64<<10)).Decode(&hdr); err != nil ||
		hdr.Format != backupFormat || hdr.Version != backupVersion {
		return "", ErrBadBackup
	}
	acc := hdr.Account
	p := acc.Params
	if _, err := hex.DecodeString(acc.ID); err != nil || len(acc.ID) != 32 || len(acc.Salt) != vc.SaltSize ||
		len(acc.Verifier) != vc.KeySize || len(acc.WrappedDEK) == 0 ||
		// Refuse parameters that would make this server burn memory or CPU.
		p.Time < 1 || p.Time > 10 || p.Memory < 8*1024 || p.Memory > 1<<20 || p.Threads < 1 || p.Threads > 16 {
		return "", ErrBadBackup
	}
	if username == "" {
		username = hdr.Username
	}
	username = NormalizeUsername(username)
	if !usernameRe.MatchString(username) {
		return "", ErrBadUsername
	}

	// Password first: nothing is written for a wrong one.
	var verifier, kek []byte
	kdf(func() { verifier, kek = vc.DeriveKeys(password, acc.Salt, acc.Params) })
	defer vc.Zero(kek)
	if !vc.VerifierMatches(verifier, acc.Verifier) {
		return "", ErrBadLogin
	}
	dek, err := vc.Open(kek, acc.WrappedDEK, []byte("dek:"+acc.ID))
	if err != nil {
		return "", ErrBadLogin
	}
	defer vc.Zero(dek)

	if err := s.restoreConflict(username, acc.ID); err != nil {
		return "", err
	}

	// Unpack into a staging folder next to the real ones.
	staging := filepath.Join(s.dir, "users", ".restore-"+hex.EncodeToString(vc.RandomBytes(8)))
	if err := os.MkdirAll(filepath.Join(staging, "blobs"), 0o700); err != nil {
		return "", err
	}
	committed := false
	defer func() {
		if !committed {
			os.RemoveAll(staging)
		}
	}()
	var total int64
	files := 0
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil || h.Typeflag != tar.TypeReg || !backupEntryRe.MatchString(h.Name) ||
			h.Size < 0 || h.Size > maxBackupFile {
			return "", ErrBadBackup
		}
		files++
		total += h.Size
		if files > maxBackupFiles || total > maxBackupTotal {
			return "", ErrBadBackup
		}
		if err := copyToFile(filepath.Join(staging, filepath.FromSlash(h.Name)), tr, h.Size); err != nil {
			return "", fmt.Errorf("%w (%v)", ErrBadBackup, err)
		}
	}

	// Check every file decrypts before anything becomes visible.
	if err := verifyStaged(staging, acc.ID, dek); err != nil {
		return "", err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	af, err := s.loadAccounts()
	if err != nil {
		return "", err
	}
	if err := conflictIn(af, s.dir, username, acc.ID); err != nil {
		return "", err
	}
	final := filepath.Join(s.dir, "users", acc.ID)
	if err := os.Rename(staging, final); err != nil {
		return "", err
	}
	a := acc
	af.Users[username] = &a
	if err := s.saveAccounts(af); err != nil {
		os.Rename(final, staging) // leave this install as it was
		return "", err
	}
	committed = true
	return username, nil
}

func (s *Store) restoreConflict(username, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	af, err := s.loadAccounts()
	if err != nil {
		return err
	}
	return conflictIn(af, s.dir, username, id)
}

func conflictIn(af *accountsFile, dir, username, id string) error {
	for name, a := range af.Users {
		if a.ID == id {
			return fmt.Errorf("%w (as %q)", ErrAccountExists, name)
		}
	}
	if _, ok := af.Users[username]; ok {
		return ErrUserExists
	}
	if _, err := os.Stat(filepath.Join(dir, "users", id)); err == nil {
		return ErrAccountExists
	}
	return nil
}

func copyToFile(path string, r io.Reader, size int64) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(r, size))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && n != size {
		err = io.ErrUnexpectedEOF
	}
	return err
}

// verifyStaged opens the vault and every slide file and text file with the
// data key: AES-GCM authentication fails on any changed or swapped byte.
func verifyStaged(dir, id string, dek []byte) error {
	v := &Vault{userID: id, dir: dir, dek: append([]byte(nil), dek...)}
	defer v.Close()
	if err := v.load(); err != nil { // also converts an older vault format
		return ErrBadBackup
	}
	for _, sl := range v.data.Slides {
		f, err := v.openBlob(sl.ID, v.blobPath(sl.ID))
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w (a slide file is missing)", ErrBadBackup)
		}
		if err != nil {
			return ErrBadBackup
		}
		err = f.Verify() // decrypts chunk by chunk, so big books stay out of memory
		size := f.Size()
		f.Close()
		if err != nil || (sl.Size != 0 && size != sl.Size) {
			return ErrBadBackup
		}
		if _, err := v.readText(sl.ID); err != nil {
			return fmt.Errorf("%w (slide text is damaged)", ErrBadBackup)
		}
	}
	// Leftover files that no slide refers to aren't needed.
	entries, _ := os.ReadDir(filepath.Join(dir, "blobs"))
	known := map[string]bool{}
	for _, sl := range v.data.Slides {
		known[sl.ID+".enc"], known[sl.ID+".text.enc"] = true, true
	}
	for _, e := range entries {
		if !known[e.Name()] && !strings.HasPrefix(e.Name(), ".") {
			os.Remove(filepath.Join(dir, "blobs", e.Name()))
		}
	}
	return nil
}
