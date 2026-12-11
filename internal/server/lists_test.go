package server

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestBriefListsAndCounts(t *testing.T) {
	c, _ := newTestServer(t)
	creds := map[string]string{"username": "lena", "password": "lena long password"}
	c.expect(201, "POST", "/api/register", creds)
	c.expect(200, "POST", "/api/login", creds)
	long := strings.Repeat("Ünïcode mitochondria ", 100) // multi-byte runes near the cut
	var n struct{ ID string }
	json.Unmarshal(c.expect(200, "POST", "/api/notes", map[string]any{"title": "Long", "course": "BIO 101", "body": long}), &n)
	c.expect(200, "POST", "/api/notes", map[string]any{"title": "Short", "course": "CS 110", "body": "tiny"})
	c.expect(201, "POST", "/api/slides", upload("a.pdf", makePDF("Cell walls", "Plant cells"), map[string]string{"course": "BIO 101"}))
	var sl []struct{ ID string }
	json.Unmarshal(c.expect(200, "GET", "/api/slides", nil), &sl)
	c.expect(200, "PUT", "/api/slides/"+sl[0].ID+"/notes/2", map[string]string{"text": "exam"})

	var brief []struct{ ID, Body string }
	json.Unmarshal(c.expect(200, "GET", "/api/notes?brief=1&course=BIO%20101", nil), &brief)
	if len(brief) != 1 || utf8.RuneCountInString(brief[0].Body) != briefBody || !strings.HasPrefix(long, brief[0].Body) {
		t.Fatalf("brief list: %d notes, body %d runes", len(brief), utf8.RuneCountInString(brief[0].Body))
	}
	var full struct{ Body string }
	json.Unmarshal(c.expect(200, "GET", "/api/notes/"+n.ID, nil), &full)
	if full.Body != long {
		t.Fatal("brief list changed the stored note")
	}
	var cnt map[string]int
	json.Unmarshal(c.expect(200, "GET", "/api/counts", nil), &cnt)
	if cnt["all"] != 3 || cnt["notes"] != 2 || cnt["slides"] != 1 || cnt["slide-notes"] != 1 {
		t.Fatalf("counts: %v", cnt)
	}
	json.Unmarshal(c.expect(200, "GET", "/api/counts?course=CS%20110", nil), &cnt)
	if cnt["all"] != 1 || cnt["notes"] != 1 || cnt["slides"] != 0 || cnt["slide-notes"] != 0 {
		t.Fatalf("class counts: %v", cnt)
	}
}
