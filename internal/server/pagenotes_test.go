package server

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPageNotes(t *testing.T) {
	c, _ := newTestServer(t)
	creds := map[string]string{"username": "nora", "password": "nora long password"}
	c.expect(201, "POST", "/api/register", creds)
	c.expect(200, "POST", "/api/login", creds)

	var bio, cs struct{ ID string }
	json.Unmarshal(c.expect(201, "POST", "/api/slides", upload("cells.pdf", makePDF("Cell membrane", "Ribosomes", "Golgi body"), map[string]string{"course": "BIO 101"})), &bio)
	json.Unmarshal(c.expect(201, "POST", "/api/slides", upload("os.pdf", makePDF("Processes", "Threads"), map[string]string{"course": "CS 110"})), &cs)

	put := func(status int, id string, page string, text string) {
		c.expect(status, "PUT", "/api/slides/"+id+"/notes/"+page, map[string]string{"text": text})
	}
	put(200, bio.ID, "2", "Ribosomes build proteins; remember for the quiz")
	put(200, bio.ID, "1", "Phospholipid bilayer")
	put(200, cs.ID, "2", "Threads share memory")
	// Out of range, not a number, unknown deck, too long.
	put(400, bio.ID, "0", "x")
	put(400, bio.ID, "4", "x")
	put(400, bio.ID, "two", "x")
	put(404, "nope", "1", "x")
	put(400, bio.ID, "1", strings.Repeat("a", 20001))

	// The deck carries its notes, sorted by page.
	var deck struct {
		PageNotes []struct {
			Page int
			Text string
		} `json:"page_notes"`
	}
	json.Unmarshal(c.expect(200, "GET", "/api/slides/"+bio.ID, nil), &deck)
	if len(deck.PageNotes) != 2 || deck.PageNotes[0].Page != 1 || deck.PageNotes[1].Text != "Ribosomes build proteins; remember for the quiz" {
		t.Fatalf("deck notes: %+v", deck.PageNotes)
	}

	// Editing replaces; empty text removes.
	put(200, bio.ID, "1", "Phospholipid bilayer, fluid mosaic")
	put(200, cs.ID, "2", "   ")
	type item struct {
		SlideID     string `json:"slide_id"`
		Title, Text string
		Page        int
	}
	list := func(q string) []item {
		var out []item
		json.Unmarshal(c.expect(200, "GET", "/api/slide-notes"+q, nil), &out)
		return out
	}
	all := list("")
	if len(all) != 2 || all[0].Page != 1 || all[0].Text != "Phospholipid bilayer, fluid mosaic" {
		t.Fatalf("all slide notes (newest first): %+v", all)
	}
	put(200, cs.ID, "1", "Process = program in execution")
	if got := list("?course=CS%20110"); len(got) != 1 || got[0].SlideID != cs.ID {
		t.Fatalf("class scope: %+v", got)
	}
	if got := list("?unlisted=1"); len(got) != 0 {
		t.Fatalf("unlisted scope: %+v", got)
	}

	// Search finds words that are only in a page note, on that page.
	var res struct {
		Results []struct {
			ID    string
			Pages []struct {
				Page    int
				Snippet string
				InNote  bool `json:"in_note"`
			}
		}
	}
	json.Unmarshal(c.expect(200, "GET", "/api/search?q=quiz", nil), &res)
	if len(res.Results) != 1 || res.Results[0].ID != bio.ID || res.Results[0].Pages[0].Page != 2 ||
		!res.Results[0].Pages[0].InNote || !strings.Contains(res.Results[0].Pages[0].Snippet, "quiz") {
		t.Fatalf("search in page notes: %+v", res)
	}
	// A word in the slide text isn't marked as being in the note.
	res.Results = nil
	json.Unmarshal(c.expect(200, "GET", "/api/search?q=golgi", nil), &res)
	if len(res.Results) != 1 || res.Results[0].Pages[0].InNote {
		t.Fatalf("search in page text: %+v", res)
	}

	// Saved in the vault: still there after logging in again.
	c.expect(200, "POST", "/api/logout", nil)
	c.expect(200, "POST", "/api/login", creds)
	if got := list(""); len(got) != 3 {
		t.Fatalf("after login: %+v", got)
	}
	// Deleting the deck removes its notes.
	c.expect(204, "DELETE", "/api/slides/"+bio.ID, nil)
	if got := list(""); len(got) != 1 {
		t.Fatalf("after deleting a deck: %+v", got)
	}
}
