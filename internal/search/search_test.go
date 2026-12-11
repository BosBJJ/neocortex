package search

import (
	"testing"

	"notekeeper/internal/store"
)

func titles(r Response) []string {
	var out []string
	for _, x := range r.Results {
		out = append(out, x.Title)
	}
	return out
}

func TestCommaSearch(t *testing.T) {
	notes := []store.Note{
		{ID: "a", Title: "A", Body: "The Krebs cycle produces ATP and NADH."},
		{ID: "b", Title: "B", Body: "One cycle later, Krebs measured ATP."},
		{ID: "c", Title: "C", Body: "The Krebs cycle in detail."},
	}
	cases := []struct {
		q    string
		want int
	}{
		{"krebs cycle atp", 2},   // spaces: all words, any order
		{"krebs cycle, atp", 1},  // comma: phrase "krebs cycle" AND atp
		{"krebs cycle, nadh", 1}, // both parts must match
		{"krebs cycle", 3},
		{"krebs, -nadh", 2},       // exclusion still works inside comma parts
		{`"cycle later", atp`, 1}, // explicit quotes are kept
		{" , ,", 0},
	}
	for _, c := range cases {
		if got := Run(c.q, Options{}, notes, nil); len(got.Results) != c.want {
			t.Errorf("%q: got %v, want %d results", c.q, titles(got), c.want)
		}
	}
}

func TestScopeFilter(t *testing.T) {
	notes := []store.Note{{ID: "a", Title: "Supply", Course: "BUS 101"}, {ID: "b", Title: "Supply", Course: "Bio 101"}}
	got := Run("supply", Options{InScope: func(c, _ string) bool { return c == "BUS 101" }}, notes, nil)
	if len(got.Results) != 1 || got.Results[0].ID != "a" {
		t.Fatalf("scope filter: %v", titles(got))
	}
}

func TestExactPhraseFirst(t *testing.T) {
	notes := []store.Note{
		{ID: "scattered", Title: "Software", Body: "Software is everywhere. The market is huge. Software is important to the world."},
		{ID: "exact", Title: "bio101", Body: "Powerhouse of the cell. Why is the teacher looking at me"},
		{ID: "prefix-only", Title: "Them", Body: "Is there one right way? Isn't it them?"},
	}
	got := Run("is the", Options{}, notes, nil)
	if got.Phrase != "is the" {
		t.Fatalf("phrase = %q", got.Phrase)
	}
	if len(got.Results) != 2 || got.Results[0].ID != "exact" || !got.Results[0].Exact || got.Results[1].Exact {
		t.Fatalf("results = %+v", got.Results)
	}
	// "the" no longer matches "them"/"there", "is" not "isn't".
	for _, r := range got.Results {
		if r.ID == "prefix-only" {
			t.Fatal("short words matched as prefixes")
		}
	}
	// Commas: all of the words, no exact section.
	got = Run("is, the", Options{}, notes, nil)
	if got.Phrase != "" || len(got.Results) != 2 {
		t.Fatalf("comma search = %+v", got)
	}
	// Longer words still prefix-match; short words match plurals.
	if got := Run("photo", Options{}, []store.Note{{ID: "p", Body: "photosynthesis"}}, nil); len(got.Results) != 1 {
		t.Fatal("prefix match lost")
	}
	if got := Run("cpu", Options{}, []store.Note{{ID: "c", Body: "two CPUs"}}, nil); len(got.Results) != 1 {
		t.Fatal("plural of short word not matched")
	}
}
