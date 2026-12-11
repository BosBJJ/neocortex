package server

import (
	"encoding/json"
	"testing"

	"notekeeper/internal/store"
)

func TestClassDates(t *testing.T) {
	c, _ := newTestServer(t)
	creds := map[string]string{"username": "dana", "password": "dana long password"}
	c.expect(201, "POST", "/api/register", creds)
	c.expect(200, "POST", "/api/login", creds)

	c.expect(400, "POST", "/api/notes", map[string]any{"title": "x", "class_date": "2026-02-30"})
	c.expect(400, "POST", "/api/notes", map[string]any{"title": "x", "class_date": "yesterday"})

	var n store.Note
	json.Unmarshal(c.expect(200, "POST", "/api/notes", map[string]any{"title": "Untimed", "body": "osmosis"}), &n)
	if n.ClassDate != store.Today() {
		t.Fatalf("default class date = %q", n.ClassDate)
	}
	json.Unmarshal(c.expect(200, "PUT", "/api/notes/"+n.ID, map[string]any{"title": "Untimed", "body": "osmosis", "class_date": "2025-10-03"}), &n)
	if n.ClassDate != "2025-10-03" {
		t.Fatalf("edited class date = %q", n.ClassDate)
	}
	// An update that leaves the date out keeps it.
	json.Unmarshal(c.expect(200, "PUT", "/api/notes/"+n.ID, map[string]any{"title": "Osmosis", "body": "osmosis"}), &n)
	if n.ClassDate != "2025-10-03" {
		t.Fatalf("class date lost on update: %q", n.ClassDate)
	}
	c.expect(200, "POST", "/api/notes", map[string]any{"title": "Diffusion", "body": "osmosis too", "class_date": "2025-10-10"})

	pdf := makePDF("Cell membranes and osmosis")
	var sl struct {
		ID        string `json:"id"`
		ClassDate string `json:"class_date"`
	}
	json.Unmarshal(c.expect(201, "POST", "/api/slides", upload("w6.pdf", pdf, map[string]string{"class_date": "2025-10-03"})), &sl)
	c.expect(400, "POST", "/api/slides", upload("bad.pdf", pdf, map[string]string{"class_date": "10/3"}))

	var res struct {
		Results []struct{ ID, Type string }
		Date    *struct{ Label, Text string }
	}
	search := func(qs string) {
		res.Results, res.Date = nil, nil
		json.Unmarshal(c.expect(200, "GET", "/api/search?"+qs, nil), &res)
	}
	search("q=notes%20from%20oct%203")
	if len(res.Results) != 2 || res.Date == nil || res.Date.Text != "from oct 3" {
		t.Fatalf("oct 3: %+v %+v", res.Results, res.Date)
	}
	search("q=3/10&dmy=1")
	if len(res.Results) != 2 {
		t.Fatalf("day-first 3/10: %+v", res.Results)
	}
	search("q=osmosis&from=2025-10-04")
	if len(res.Results) != 1 {
		t.Fatalf("from range: %+v", res.Results)
	}
	search("from=2025-10-01&to=2025-10-31")
	if len(res.Results) != 3 {
		t.Fatalf("range only: %+v", res.Results)
	}
	search("q=oct%203&dates=0")
	if len(res.Results) != 0 || res.Date != nil {
		t.Fatalf("dates off: %+v", res)
	}
	c.expect(400, "GET", "/api/search?q=x&from=soon", nil)
}
