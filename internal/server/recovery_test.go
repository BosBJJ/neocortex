package server

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

var recoveryKeyRe = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{4}(-[0-9A-HJKMNP-TV-Z]{4}){7}$`)

func TestRecoveryKey(t *testing.T) {
	c, _ := newTestServer(t)
	creds := map[string]string{"username": "rita", "password": "rita long password"}
	var reg struct {
		RecoveryKey string `json:"recovery_key"`
	}
	json.Unmarshal(c.expect(201, "POST", "/api/register", creds), &reg)
	if !recoveryKeyRe.MatchString(reg.RecoveryKey) {
		t.Fatalf("recovery key format: %q", reg.RecoveryKey)
	}
	var me struct {
		HasRecoveryKey bool `json:"has_recovery_key"`
	}
	json.Unmarshal(c.expect(200, "POST", "/api/login", creds), &me)
	if !me.HasRecoveryKey {
		t.Fatal("new account should have a recovery key")
	}
	c.expect(200, "POST", "/api/notes", map[string]any{"title": "Secret", "body": "kept safe"})
	c.expect(200, "POST", "/api/logout", nil)

	recover := func(status int, user, key, pw string) string {
		var out struct {
			RecoveryKey string `json:"recovery_key"`
		}
		json.Unmarshal(c.expect(status, "POST", "/api/recover",
			map[string]string{"username": user, "recovery_key": key, "new_password": pw}), &out)
		return out.RecoveryKey
	}
	// Wrong key, unknown user, weak password.
	wrong := strings.Repeat("A", 32)
	// Misreadable letters typed for digits still work (O->0, I/L->1).
	sloppy := strings.NewReplacer("0", "o", "1", "l").Replace(reg.RecoveryKey)
	recover(401, "rita", wrong, "brand new password")
	recover(401, "nobody", reg.RecoveryKey, "brand new password")
	recover(400, "rita", reg.RecoveryKey, "short")
	// Typed sloppily: lower case, spaces, no dashes.
	typed := strings.ToLower(strings.ReplaceAll(sloppy, "-", " "))
	next := recover(200, "rita", typed, "brand new password")
	if !recoveryKeyRe.MatchString(next) || next == reg.RecoveryKey {
		t.Fatalf("recovery should hand out a new key: %q", next)
	}
	// Old password and old key no longer work; new password opens the same data.
	c.expect(401, "POST", "/api/login", creds)
	recover(401, "rita", reg.RecoveryKey, "another new password")
	newCreds := map[string]string{"username": "rita", "password": "brand new password"}
	c.expect(200, "POST", "/api/login", newCreds)
	if b := c.expect(200, "GET", "/api/notes", nil); !strings.Contains(string(b), "kept safe") {
		t.Fatalf("notes after recovery: %s", b)
	}

	// A new key from the account menu needs the password and replaces the old one.
	c.expect(401, "POST", "/api/recovery-key", map[string]string{"password": "wrong password!"})
	var made struct {
		RecoveryKey string `json:"recovery_key"`
	}
	json.Unmarshal(c.expect(200, "POST", "/api/recovery-key", map[string]string{"password": "brand new password"}), &made)
	if !recoveryKeyRe.MatchString(made.RecoveryKey) || made.RecoveryKey == next {
		t.Fatalf("menu key: %q", made.RecoveryKey)
	}
	c.expect(200, "POST", "/api/logout", nil)
	recover(401, "rita", next, "third new password")
	recover(200, "rita", made.RecoveryKey, "third new password")

	// Changing the password keeps the recovery key working.
	c.expect(200, "POST", "/api/login", map[string]string{"username": "rita", "password": "third new password"})
	var latest struct {
		RecoveryKey string `json:"recovery_key"`
	}
	json.Unmarshal(c.expect(200, "POST", "/api/recovery-key", map[string]string{"password": "third new password"}), &latest)
	c.expect(200, "POST", "/api/password", map[string]string{"old_password": "third new password", "new_password": "fourth new password"})
	c.expect(200, "POST", "/api/logout", nil)
	recover(200, "rita", latest.RecoveryKey, "fifth new password")

	// Five wrong keys lock recovery for that username for a while.
	for i := 0; i < 5; i++ {
		recover(401, "rita", wrong, "sixth new password")
	}
	recover(429, "rita", wrong, "sixth new password")
}
