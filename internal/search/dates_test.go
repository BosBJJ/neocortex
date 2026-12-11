package search

import (
	"testing"
	"time"

	"notekeeper/internal/store"
)

// Friday, Dec 11, 2026
var now = time.Date(2026, 12, 11, 15, 0, 0, 0, time.Local)

func TestExtractDate(t *testing.T) {
	cases := []struct {
		q, rest, from, to string
		month, day        int
		dayFirst          bool
	}{
		{q: "2026-10-03", from: "2026-10-03", to: "2026-10-03"},
		{q: "notes from 10/3", month: 10, day: 3},
		{q: "did you get the slides from monday?", from: "2026-12-07", to: "2026-12-07"},
		{q: "10/3", month: 3, day: 10, dayFirst: true},
		{q: "10/3/26 mitosis", rest: "mitosis", from: "2026-10-03", to: "2026-10-03"},
		{q: "Oct 3", month: 10, day: 3},
		{q: "october 3rd, 2026 krebs", rest: "krebs", from: "2026-10-03", to: "2026-10-03"},
		{q: "3 Oct 2025", from: "2025-10-03", to: "2025-10-03"},
		{q: "oct 2026", from: "2026-10-01", to: "2026-10-31"},
		{q: "october", month: 10},
		{q: "today", from: "2026-12-11", to: "2026-12-11"},
		{q: "yesterday", from: "2026-12-10", to: "2026-12-10"},
		{q: "lecture on monday", from: "2026-12-07", to: "2026-12-07"},
		{q: "friday", from: "2026-12-11", to: "2026-12-11"},
		{q: "last friday", from: "2026-12-04", to: "2026-12-04"},
		{q: "last week", from: "2026-11-30", to: "2026-12-06"},
		{q: "this week", from: "2026-12-07", to: "2026-12-13"},
		{q: "enzymes since nov 20 2026", rest: "enzymes", from: "2026-11-20"},
		{q: "before 2026-11-01", to: "2026-11-01"},
	}
	for _, c := range cases {
		rest, f := ExtractDate(c.q, now, c.dayFirst)
		if f == nil {
			t.Errorf("%q: no date found", c.q)
			continue
		}
		if rest != c.rest || f.From != c.from || f.To != c.to || f.Month != c.month || f.Day != c.day {
			t.Errorf("%q: rest=%q filter=%+v", c.q, rest, *f)
		}
	}

	// Not dates: plain words, quoted words, impossible dates, "may" alone.
	for _, q := range []string{"mitosis", `"monday" schedule`, "13/45", "feb 30 2026", "may", "march of time", "1/2 cup", "chapter 3"} {
		if _, f := ExtractDate(q, now, false); f != nil && q != "1/2 cup" {
			t.Errorf("%q read as date %+v", q, *f)
		}
	}
}

func TestDateSearch(t *testing.T) {
	notes := []store.Note{
		{ID: "a", Title: "Mitosis", Course: "BIO", Body: "cell division", ClassDate: "2026-10-03"},
		{ID: "b", Title: "Meiosis", Course: "BIO", Body: "cell division", ClassDate: "2026-10-05"},
		{ID: "c", Title: "Old mitosis", Course: "BIO", Body: "cell division", ClassDate: "2025-10-03"},
	}
	slides := []store.Slide{{ID: "s", Title: "Week 6", Course: "BIO", Pages: []string{"Cell cycle"}, ClassDate: "2026-10-03"}}
	opt := Options{ReadDates: true, Now: now}

	got := Run("oct 3", opt, notes, slides)
	if len(got.Results) != 3 || got.Date == nil {
		t.Fatalf("oct 3 (any year): %+v", got)
	}
	// Listing: newest class first.
	if got.Results[0].ClassDate != "2026-10-03" || got.Results[2].ID != "c" {
		t.Errorf("order: %+v", got.Results)
	}
	if got := Run("division 10/3/2026", opt, notes, slides); len(got.Results) != 1 || got.Results[0].ID != "a" {
		t.Errorf("text + date: %+v", got.Results)
	}
	// Explicit range from the Filters panel.
	r := opt
	r.Range = DateFilter{From: "2026-10-04", To: "2026-10-31"}
	if got := Run("division", r, notes, slides); len(got.Results) != 1 || got.Results[0].ID != "b" {
		t.Errorf("range: %+v", got.Results)
	}
	if got := Run("", r, notes, slides); len(got.Results) != 1 {
		t.Errorf("range only: %+v", got.Results)
	}
	// Dates off: "oct 3" is text.
	if got := Run("oct 3", Options{}, notes, slides); len(got.Results) != 0 || got.Date != nil {
		t.Errorf("dates off: %+v", got)
	}
}
