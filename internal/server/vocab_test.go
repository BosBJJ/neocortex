package server

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

type vocabResp struct {
	Courses []string
	Terms   []struct {
		Key, Term, Definition, Context string
		Count                          int
		Starred, Custom                bool
	}
	Hidden []struct{ Key, Term string }
}

func (r vocabResp) term(key string) int {
	for i, t := range r.Terms {
		if t.Key == key {
			return i
		}
	}
	return -1
}

func TestVocab(t *testing.T) {
	c, dir := newTestServer(t)
	creds := map[string]string{"username": "vic", "password": "vic long password"}
	c.expect(201, "POST", "/api/register", creds)
	c.expect(200, "POST", "/api/login", creds)

	c.expect(200, "POST", "/api/notes", map[string]any{"title": "Locks", "course": "CS 110",
		"body": "A mutex is a lock for a critical section.\nTake the mutex before the critical section.\nThe scheduler picks a thread."})
	c.expect(200, "POST", "/api/notes", map[string]any{"title": "Markets", "course": "BUS 101",
		"body": "Demand curve slopes down.\nThe demand curve shifts."})

	var v vocabResp
	get := func(q string) {
		v = vocabResp{}
		json.Unmarshal(c.expect(200, "GET", "/api/vocab"+q, nil), &v)
	}
	get("?course=cs%20110")
	if len(v.Courses) != 1 || v.term("mutex") < 0 || v.term("critical section") < 0 || v.term("demand curve") >= 0 {
		t.Fatalf("course vocab: %+v", v)
	}
	get("")
	if len(v.Courses) != 2 || v.term("demand curve") < 0 {
		t.Fatalf("all-courses vocab: %+v", v)
	}

	// Validation
	c.expect(400, "PUT", "/api/vocab/term", map[string]any{"course": "", "term": "mutex", "starred": true})
	c.expect(400, "PUT", "/api/vocab/term", map[string]any{"course": "CS 110", "term": "  ", "starred": true})
	c.expect(400, "PUT", "/api/vocab/term", map[string]any{"course": "CS 110", "term": "x", "definition": string(make([]byte, 2001))})

	secretDef := "Only one thread at a time zebra-quokka-77"
	c.expect(200, "PUT", "/api/vocab/term", map[string]any{"course": "CS 110", "term": "Critical Section", "starred": true, "definition": secretDef})
	c.expect(200, "PUT", "/api/vocab/term", map[string]any{"course": "CS 110", "term": "scheduler", "hidden": true})
	c.expect(200, "PUT", "/api/vocab/term", map[string]any{"course": "CS 110", "term": "gcc", "add": true})

	get("?course=CS%20110&sort=common")
	cs := v.term("critical section")
	if cs < 0 || !v.Terms[cs].Starred || v.Terms[cs].Definition != secretDef {
		t.Fatalf("edit not applied: %+v", v)
	}
	if g := v.term("gcc"); g < 0 || !v.Terms[g].Custom || !v.Terms[g].Starred || v.Terms[g].Count != 0 {
		t.Fatalf("added term: %+v", v)
	}
	if !v.Terms[0].Starred || !v.Terms[1].Starred {
		t.Fatalf("starred terms should come first: %+v", v.Terms[:2])
	}
	if v.term("scheduler") >= 0 || len(v.Hidden) != 1 || v.Hidden[0].Key != "scheduler" {
		t.Fatalf("hidden: %+v", v)
	}
	// Edits of one course don't show in another.
	get("?course=BUS%20101")
	if v.term("gcc") >= 0 || len(v.Hidden) != 0 {
		t.Fatalf("edits leaked to BUS 101: %+v", v)
	}
	// ...but do show on the all-courses page, and can be changed there for
	// every course the term is in.
	get("")
	if v.term("gcc") < 0 || v.term("scheduler") >= 0 {
		t.Fatalf("all-courses merge: %+v", v)
	}
	c.expect(200, "PUT", "/api/vocab/term", map[string]any{"courses": []string{"CS 110", "BUS 101"}, "term": "thread", "starred": true})
	get("?course=BUS%20101")
	if i := v.term("thread"); i < 0 || !v.Terms[i].Starred {
		t.Fatalf("multi-course star: %+v", v)
	}
	c.expect(200, "PUT", "/api/vocab/term", map[string]any{"courses": []string{"CS 110", "BUS 101"}, "term": "thread", "starred": false})
	c.expect(400, "PUT", "/api/vocab/term", map[string]any{"courses": []string{}, "term": "thread", "starred": true})

	// Unhide, un-add.
	c.expect(200, "PUT", "/api/vocab/term", map[string]any{"course": "CS 110", "term": "scheduler", "hidden": false})
	c.expect(200, "PUT", "/api/vocab/term", map[string]any{"course": "CS 110", "term": "gcc", "remove": true})
	get("?course=CS%20110")
	if v.term("gcc") >= 0 || len(v.Hidden) != 0 {
		t.Fatalf("after undo: %+v", v)
	}

	// A word you added can be hidden and brought back with its definition.
	c.expect(200, "PUT", "/api/vocab/term", map[string]any{"course": "CS 110", "term": "fork bomb", "add": true, "definition": "a process that forks forever"})
	c.expect(200, "PUT", "/api/vocab/term", map[string]any{"course": "CS 110", "term": "fork bomb", "hidden": true, "starred": false})
	get("?course=CS%20110")
	if v.term("fork bomb") >= 0 || len(v.Hidden) != 1 || v.Hidden[0].Key != "fork bomb" {
		t.Fatalf("hidden custom term: %+v", v)
	}
	c.expect(200, "PUT", "/api/vocab/term", map[string]any{"course": "CS 110", "term": "fork bomb", "hidden": false})
	get("?course=CS%20110")
	if i := v.term("fork bomb"); i < 0 || !v.Terms[i].Custom || v.Terms[i].Definition != "a process that forks forever" {
		t.Fatalf("unhidden custom term: %+v", v)
	}
	c.expect(200, "PUT", "/api/vocab/term", map[string]any{"course": "CS 110", "term": "fork bomb", "remove": true})

	// Delete: gone for good, and not in the hidden list either.
	c.expect(200, "PUT", "/api/vocab/term", map[string]any{"course": "CS 110", "term": "mutex", "deleted": true})
	get("?course=CS%20110")
	if v.term("mutex") >= 0 || len(v.Hidden) != 0 {
		t.Fatalf("deleted term still listed: %+v", v)
	}
	// Typing it in again brings it back, with a definition given at the same time.
	c.expect(200, "PUT", "/api/vocab/term", map[string]any{"course": "CS 110", "term": "mutex", "add": true, "definition": "mutual exclusion lock"})
	get("?course=CS%20110")
	if i := v.term("mutex"); i < 0 || v.Terms[i].Definition != "mutual exclusion lock" || !v.Terms[i].Starred {
		t.Fatalf("re-added term: %+v", v)
	}

	// Edits survive logout/login and are never on disk in plain text.
	c.expect(200, "POST", "/api/logout", nil)
	c.expect(200, "POST", "/api/login", creds)
	get("?course=CS%20110")
	if cs := v.term("critical section"); cs < 0 || v.Terms[cs].Definition != secretDef {
		t.Fatalf("definition lost: %+v", v)
	}
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			b, _ := os.ReadFile(p)
			if bytes.Contains(b, []byte("zebra-quokka")) || bytes.Contains(b, []byte("critical section")) {
				t.Errorf("plaintext vocab in %s", p)
			}
		}
		return nil
	})
}
