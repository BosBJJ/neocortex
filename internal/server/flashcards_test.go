package server

import (
	"encoding/json"
	"testing"
	"time"

	"notekeeper/internal/store"
)

type cardsResp struct {
	Today string
	Cards []struct {
		Key, Term, Definition string
		Yours                 bool
		DueNow                bool `json:"due_now"`
		State                 *store.CardState
	}
	NoDef []string `json:"no_definition"`
}

func (r cardsResp) card(key string) int {
	for i, c := range r.Cards {
		if c.Key == key {
			return i
		}
	}
	return -1
}

func TestFlashcards(t *testing.T) {
	c, _ := newTestServer(t)
	creds := map[string]string{"username": "fran", "password": "fran long password"}
	c.expect(201, "POST", "/api/register", creds)
	c.expect(200, "POST", "/api/login", creds)

	c.expect(200, "POST", "/api/notes", map[string]any{"title": "Locks", "course": "CS 110", "class_date": "2026-10-01",
		"body": "Deadlock: two threads each wait for a lock the other holds.\nAvoid deadlock by ordering locks.\nA mutex guards a critical section.\nTake the mutex first."})
	c.expect(200, "POST", "/api/notes", map[string]any{"title": "Markets", "course": "BUS 101", "class_date": "2026-11-20",
		"body": "Elasticity: how much demand changes with price.\nElasticity matters for pricing."})

	var r cardsResp
	get := func(q string) {
		r = cardsResp{}
		json.Unmarshal(c.expect(200, "GET", "/api/flashcards"+q, nil), &r)
	}

	// Nothing starred yet: no cards, but "all" has the terms defined in the notes.
	get("")
	if len(r.Cards) != 0 {
		t.Fatalf("starred deck should be empty: %+v", r)
	}
	get("?set=all")
	if r.card("deadlock") < 0 || r.card("elasticity") < 0 || r.card("mutex") >= 0 {
		t.Fatalf("all deck: %+v", r)
	}
	if d := r.Cards[r.card("deadlock")].Definition; d != "two threads each wait for a lock the other holds." {
		t.Fatalf("auto definition: %q", d)
	}

	// Star deadlock and mutex (no definition), add a word with its own definition.
	c.expect(200, "PUT", "/api/vocab/term", map[string]any{"course": "CS 110", "term": "deadlock", "starred": true})
	c.expect(200, "PUT", "/api/vocab/term", map[string]any{"course": "CS 110", "term": "mutex", "starred": true})
	c.expect(200, "PUT", "/api/vocab/term", map[string]any{"course": "BUS 101", "term": "Opportunity cost", "add": true, "definition": "What you give up"})
	get("")
	if len(r.Cards) != 2 || r.card("deadlock") < 0 || r.card("opportunity cost") < 0 || len(r.NoDef) != 1 || r.NoDef[0] != "mutex" {
		t.Fatalf("starred deck: %+v", r)
	}
	if oc := r.Cards[r.card("opportunity cost")]; !oc.Yours || oc.Definition != "What you give up" || !oc.DueNow || oc.State != nil {
		t.Fatalf("own card: %+v", oc)
	}
	get("?course=bus%20101")
	if len(r.Cards) != 1 || r.card("opportunity cost") < 0 {
		t.Fatalf("course deck: %+v", r)
	}

	// Date range: only deadlock's note is in October. The added word isn't
	// used in any note, so it has no class date.
	get("?from=2026-10-01&to=2026-10-31")
	if len(r.Cards) != 1 || r.card("deadlock") < 0 {
		t.Fatalf("date deck: %+v", r)
	}
	c.expect(400, "GET", "/api/flashcards?from=nope", nil)

	// Reviews: got it -> box 1, due tomorrow; missed -> box 0, due today.
	var st store.CardState
	json.Unmarshal(c.expect(200, "POST", "/api/flashcards/review", map[string]any{"term": "Deadlock", "got": true}), &st)
	tomorrow := time.Now().AddDate(0, 0, store.CardIntervals[0]).Format(store.DateLayout)
	if st.Box != 1 || st.Due != tomorrow || st.Reviews != 1 {
		t.Fatalf("after got it: %+v", st)
	}
	json.Unmarshal(c.expect(200, "POST", "/api/flashcards/review", map[string]any{"term": "opportunity cost", "got": false}), &st)
	if st.Box != 0 || st.Lapses != 1 || st.Due != time.Now().Format(store.DateLayout) {
		t.Fatalf("after missed: %+v", st)
	}
	get("")
	// The missed card is due; the one answered right isn't, and comes last.
	if r.Cards[0].Key != "opportunity cost" || !r.Cards[0].DueNow || r.Cards[1].Key != "deadlock" || r.Cards[1].DueNow {
		t.Fatalf("order after reviews: %+v", r)
	}
	c.expect(400, "POST", "/api/flashcards/review", map[string]any{"term": "  ", "got": true})

	// Reset makes it new again.
	c.expect(200, "POST", "/api/flashcards/reset", map[string]any{"terms": []string{"deadlock"}})
	get("")
	if i := r.card("deadlock"); r.Cards[i].State != nil || !r.Cards[i].DueNow {
		t.Fatalf("after reset: %+v", r.Cards[i])
	}

	// Progress survives logging out and back in.
	c.expect(200, "POST", "/api/logout", nil)
	c.expect(200, "POST", "/api/login", creds)
	get("")
	if i := r.card("opportunity cost"); r.Cards[i].State == nil || r.Cards[i].State.Lapses != 1 {
		t.Fatalf("after login: %+v", r.Cards[i])
	}
}
