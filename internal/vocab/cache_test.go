package vocab

import (
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"
	"time"

	"notekeeper/internal/store"
)

// With a cache that is kept between calls, every answer must be exactly what
// working it out from scratch gives, through edits, moves, deletions and
// starring.
func TestCacheMatchesFreshResults(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	words := strings.Fields("mutex thread deadlock enzyme protein membrane demand supply curve elasticity " +
		"photon electron orbit galaxy tariff subsidy cortex neuron synapse ledger audit margin")
	sentence := func() string {
		var w []string
		for i := 0; i < 6+rng.Intn(6); i++ {
			w = append(w, words[rng.Intn(len(words))])
		}
		return strings.Join(w, " ") + "."
	}
	courses := []string{"CS 110", "BIO 200", "ECON 101", "PHYS 300", ""}
	var notes []store.Note
	var slides []store.Slide
	now := time.Unix(1700000000, 0)
	tick := func() time.Time { now = now.Add(time.Second); return now }
	for i := 0; i < 40; i++ {
		notes = append(notes, store.Note{ID: fmt.Sprint("n", i), Title: sentence(), Course: courses[i%len(courses)],
			Body: sentence() + "\n" + words[i%len(words)] + ": " + sentence() + "\n" + sentence(), Updated: tick()})
	}
	for i := 0; i < 8; i++ {
		pages := []string{sentence() + "\n" + sentence(), sentence(), sentence() + " " + sentence()}
		slides = append(slides, store.Slide{ID: fmt.Sprint("s", i), Title: "Deck", Course: courses[i%4], Pages: pages, Updated: tick()})
	}
	cache := NewCache()
	var starred []string
	scopes := []func(string) bool{
		nil,
		func(c string) bool { return c == "CS 110" },
		func(c string) bool { return c == "CS 110" || c == "ECON 101" },
		func(c string) bool { return c == "" },
	}
	for step := 0; step < 60; step++ {
		switch rng.Intn(6) {
		case 0: // edit a note
			i := rng.Intn(len(notes))
			notes[i].Body += "\n" + sentence()
			notes[i].Updated = tick()
		case 1: // move a note to another class
			i := rng.Intn(len(notes))
			notes[i].Course = courses[rng.Intn(len(courses))]
			notes[i].Updated = tick()
		case 2: // delete a note
			i := rng.Intn(len(notes))
			notes = append(notes[:i], notes[i+1:]...)
		case 3: // star a term, sometimes one the scan can't find alone
			if rng.Intn(2) == 0 {
				starred = append(starred, words[rng.Intn(len(words))])
			} else {
				starred = append(starred, "the "+words[rng.Intn(len(words))]+" "+words[rng.Intn(len(words))]+" "+words[rng.Intn(len(words))])
			}
		case 4: // re-extracted slide text
			i := rng.Intn(len(slides))
			slides[i].Pages = append(slides[i].Pages, sentence())
			slides[i].TextVersion++
		case 5: // a whole class removed
			c := courses[rng.Intn(4)]
			kept := notes[:0]
			for _, n := range notes {
				if n.Course != c {
					kept = append(kept, n)
				}
			}
			notes = kept
		}
		for si, sc := range scopes {
			want := Compute(notes, slides, Options{InScope: sc, Extra: starred})
			for rep := 0; rep < 2; rep++ { // second time comes from the result cache
				got := Compute(notes, slides, Options{InScope: sc, Extra: starred, Cache: cache, Reuse: true})
				Sort(want, "important")
				Sort(got, "important")
				if !reflect.DeepEqual(got, want) {
					for i := range got {
						if i < len(want) && !reflect.DeepEqual(got[i], want[i]) {
							t.Logf("first difference:\n got %+v\nwant %+v", got[i], want[i])
							break
						}
					}
					again := Compute(notes, slides, Options{InScope: sc, Extra: starred})
					Sort(again, "important")
					t.Logf("two fresh runs equal: %v", reflect.DeepEqual(again, want))
					t.Fatalf("step %d scope %d rep %d: cached result differs", step, si, rep)
				}
				if len(got) > 0 {
					got[0].Courses = append(got[0].Courses, "changed by caller")
				}
			}
		}
	}
	if len(cache.courses) > len(courses) {
		t.Errorf("cache keeps %d courses", len(cache.courses))
	}
}

func TestEligibleInfoSameAsEligible(t *testing.T) {
	words := strings.Fields("the a of cell 7 x9 ab lecture notes critical section 3d ünïcode é is principles computer upload page table i e 42 ATP")
	rng := rand.New(rand.NewSource(9))
	for i := 0; i < 5000; i++ {
		n := 1 + rng.Intn(3)
		ws := make([]string, n)
		info := make([]wordInfo, n)
		for k := range ws {
			ws[k] = strings.ToLower(words[rng.Intn(len(words))])
			info[k] = wordInfoOf(ws[k])
		}
		if eligible(ws) != eligibleInfo(info) {
			t.Fatalf("%q: eligible %v, eligibleInfo %v", ws, eligible(ws), eligibleInfo(info))
		}
	}
}
