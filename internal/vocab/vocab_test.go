package vocab

import (
	"strings"
	"testing"

	"notekeeper/internal/store"
)

func find(terms []Term, key string) *Term {
	for i := range terms {
		if terms[i].Key == key {
			return &terms[i]
		}
	}
	return nil
}

func keys(terms []Term) []string {
	var out []string
	for _, t := range terms {
		out = append(out, t.Key)
	}
	return out
}

var corpus = struct {
	notes  []store.Note
	slides []store.Slide
}{
	notes: []store.Note{
		{ID: "n1", Title: "Threads and locks", Course: "CS 110", Body: "A mutex is a lock that lets only one thread into a critical section.\n" +
			"Every thread waits on the mutex. The critical section must be short.\nThe CPU runs one thread at a time per core."},
		{ID: "n2", Title: "Supply and demand", Course: "BUS 101", Body: "Demand curve slopes down. The demand curve shifts when income changes.\n" +
			"Every student should read chapter 2. Thread the needle on pricing."},
	},
	slides: []store.Slide{
		{ID: "s1", Title: "Lecture 5", Course: "CS 110", Pages: []string{
			"Processes\nfork creates a new process. Each process has a file descriptor table.",
			"File descriptors\nA file descriptor is an index into the descriptor table. Close every file descriptor you open.",
			"Context switch\nThe CPU performs a context switch between threads.",
		}},
	},
}

func TestDetectsTermsAndPhrases(t *testing.T) {
	cs := func(c string) bool { return c == "CS 110" }
	terms := Compute(corpus.notes, corpus.slides, Options{InScope: cs})
	Sort(terms, "important")

	for _, want := range []string{"mutex", "critical section", "file descriptor", "context switch", "thread"} {
		if find(terms, want) == nil {
			t.Errorf("missing %q in %v", want, keys(terms))
		}
	}
	// Stopwords and lecture filler never become terms.
	for _, bad := range []string{"the", "every", "lecture", "one", "time"} {
		if find(terms, bad) != nil {
			t.Errorf("unexpected term %q", bad)
		}
	}
	// "descriptor" alone is covered by "file descriptor".
	if find(terms, "descriptor") != nil && find(terms, "descriptor").Count <= find(terms, "file descriptor").Count {
		t.Errorf("descriptor should be subsumed")
	}
	// Out-of-scope course text is excluded.
	if find(terms, "demand curve") != nil {
		t.Error("BUS 101 term leaked into CS 110")
	}
	// Definitions become the context.
	m := find(terms, "mutex")
	if !m.Defined || !strings.HasPrefix(m.Context, "A mutex is a lock") {
		t.Errorf("mutex context = %q defined=%v", m.Context, m.Defined)
	}
	// Places point at the right page.
	fd := find(terms, "file descriptor")
	if len(fd.Places) != 1 || fd.Places[0].ID != "s1" || fd.Places[0].Pages[0] != 1 {
		t.Errorf("file descriptor places = %+v", fd.Places)
	}
	// Display keeps acronyms.
	if c := find(terms, "cpu"); c == nil || c.Term != "CPU" {
		t.Errorf("CPU display = %+v", c)
	}
}

func TestImportanceUsesOtherCourses(t *testing.T) {
	terms := Compute(corpus.notes, corpus.slides, Options{InScope: func(c string) bool { return c == "CS 110" }})
	Sort(terms, "important")
	// "thread" also appears in BUS 101, "mutex" only in CS 110: with similar
	// counts, the course-specific term should rank higher.
	if idx(terms, "mutex") > idx(terms, "thread") {
		t.Errorf("mutex should outrank thread: %v", keys(terms))
	}
	Sort(terms, "common")
	if terms[0].Count < terms[len(terms)-1].Count {
		t.Error("common sort not by count")
	}
}

func idx(terms []Term, key string) int {
	for i, t := range terms {
		if t.Key == key {
			return i
		}
	}
	return 1 << 30
}

func TestExtraTermsAlwaysReported(t *testing.T) {
	terms := Compute(corpus.notes, corpus.slides, Options{
		InScope: func(c string) bool { return c == "CS 110" },
		Extra:   []string{"gcc", "the CPU", "critical section"},
	})
	if g := find(terms, "gcc"); g == nil || g.Count != 0 {
		t.Errorf("gcc = %+v", g)
	}
	if c := find(terms, "the cpu"); c == nil || c.Count != 2 {
		t.Errorf("forced phrase with stopword: %+v", c)
	}
}

func TestBoilerplateDropped(t *testing.T) {
	var pages []string
	for i := 0; i < 8; i++ {
		pages = append(pages, "Stanford University CS110\nTopic "+string(rune('A'+i))+" scheduling")
	}
	terms := Compute(nil, []store.Slide{{ID: "s", Title: "Deck", Course: "X", Pages: pages}}, Options{})
	if find(terms, "stanford university") != nil {
		t.Errorf("footer kept: %v", keys(terms))
	}
}

func TestPluralsMerged(t *testing.T) {
	notes := []store.Note{{ID: "n", Course: "C", Title: "Processes", Body: "fork makes a process.\nProcesses share nothing.\nThe parent process waits for child processes."}}
	terms := Compute(notes, nil, Options{})
	if find(terms, "processes") != nil {
		t.Errorf("plural kept: %v", keys(terms))
	}
	if p := find(terms, "process"); p == nil || p.Count != 5 {
		t.Errorf("process = %+v", p)
	}
	if find(terms, "class") != nil || len(singulars("class")) != 0 || len(singulars("status")) != 0 {
		t.Error("non-plurals touched")
	}
	if got := singulars("policies"); got[0] != "policy" {
		t.Errorf("policies -> %v", got)
	}
}

func TestNoTitleFragments(t *testing.T) {
	deck := store.Slide{ID: "d", Title: "Welcome to CS110: Principles of Computer Systems - Quip", Course: "CS 110", Pages: []string{
		"Welcome to CS110: Principles of Computer Systems\n\"Computer Systems: A Programmer's Perspective\", by Bryant and O'Hallaron\n\"Principles of Computer System Design: An Introduction\", by Jerome H. Saltzer",
		"Computer Systems: A Programmer's Perspective\nYou need a computer to upload the assignment. Use a computer to upload it.",
		"Deadlock: two threads each wait for a lock that the other thread holds.\nDeadlock is bad.",
	}}
	terms := Compute(nil, []store.Slide{deck, {ID: "e", Title: deck.Title, Course: "CS 110", Pages: []string{"x"}}}, Options{})
	for _, bad := range []string{"principles of computer", "computer systems quip", "systems quip", "computer to upload", "systems a", "welcome", "quip", "cs110"} {
		if find(terms, bad) != nil {
			t.Errorf("fragment %q kept: %v", bad, keys(terms))
		}
	}
	if cs := find(terms, "computer system"); cs == nil || cs.Defined {
		t.Errorf("book title read as definition: %+v", cs)
	}
	d := find(terms, "deadlock")
	if d == nil || !d.Defined || d.AutoDefinition != "two threads each wait for a lock that the other thread holds." ||
		d.Source == nil || d.Source.ID != "d" || d.Source.Pages[0] != 3 {
		t.Errorf("deadlock = %+v", d)
	}
	if len(d.Courses) != 1 || d.Courses[0] != "CS 110" {
		t.Errorf("courses = %v", d.Courses)
	}
}

func TestRepeatedNoteLines(t *testing.T) {
	title := "Welcome to CS110: Principles of Computer Systems - Quip"
	notes := []store.Note{
		{ID: "a", Title: title, Course: "C", Body: "Welcome to CS110: Principles of Computer Systems\n\"Computer Systems: A Programmer's Perspective\", by Bryant"},
		{ID: "b", Title: title, Course: "C", Body: "Computer Systems: A Programmer's Perspective\nA mutex is a lock. A mutex is a lock."},
	}
	terms := Compute(notes, nil, Options{})
	for _, bad := range []string{"welcome", "cs110", "principles", "perspective", "programmer"} {
		if find(terms, bad) != nil {
			t.Errorf("%q kept: %v", bad, keys(terms))
		}
	}
}
