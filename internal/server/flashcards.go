package server

import (
	"net/http"
	"sort"
	"time"

	"notekeeper/internal/store"
	"notekeeper/internal/vocab"
)

// flashcard is a vocab term with something to put on the back of the card.
type flashcard struct {
	Key        string           `json:"key"`
	Term       string           `json:"term"`
	Definition string           `json:"definition"`
	Yours      bool             `json:"yours"`              // the student wrote the definition
	Sentence   bool             `json:"sentence,omitempty"` // definition is a whole sentence that names the term
	Source     *vocab.Place     `json:"source,omitempty"`
	Courses    []string         `json:"courses"`
	Starred    bool             `json:"starred"`
	State      *store.CardState `json:"state,omitempty"` // nil: never studied
	DueNow     bool             `json:"due_now"`
}

// GET /api/flashcards?course=|subject=&set=starred|all&from=&to=
// set=starred (default): starred and added terms. set=all: every term in
// Vocab that has a definition. from/to keep terms used in notes or slides
// with a class date in that range.
func (s *Server) handleFlashcards(w http.ResponseWriter, r *http.Request, v *store.Vault) {
	q := r.URL.Query()
	var from, to string
	for _, p := range []struct {
		name string
		dst  *string
	}{{"from", &from}, {"to", &to}} {
		d, err := store.CleanClassDate(q.Get(p.name))
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		*p.dst = d
	}
	all := q.Get("set") == "all"

	// Class date of every note and slide deck, for the date range.
	dates := map[string]string{}
	if from != "" || to != "" {
		notes, slides := v.Snapshot()
		for _, n := range notes {
			dates["note:"+n.ID] = n.ClassDate
		}
		for _, sl := range slides {
			dates["slide:"+sl.ID] = sl.ClassDate
		}
	}
	inRange := func(t vocabTerm) bool {
		if from == "" && to == "" {
			return true
		}
		for _, p := range t.Places {
			d := dates[p.Type+":"+p.ID]
			if d != "" && (from == "" || d >= from) && (to == "" || d <= to) {
				return true
			}
		}
		return false
	}

	states := v.CardStates()
	today := time.Now().Format(store.DateLayout)
	out := struct {
		Today     string      `json:"today"`
		Cards     []flashcard `json:"cards"`
		NoDef     []string    `json:"no_definition"` // starred terms without a definition
		Intervals []int       `json:"intervals"`
	}{Today: today, Cards: []flashcard{}, NoDef: []string{}, Intervals: store.CardIntervals}

	for _, t := range vocabList(r, v, "important").Terms {
		starred := t.Starred || t.Custom
		if (!all && !starred) || !inRange(t) {
			continue
		}
		c := flashcard{Key: t.Key, Term: t.Term.Term, Source: t.Source, Courses: t.Courses, Starred: starred}
		switch {
		case t.Definition != "":
			c.Definition, c.Yours, c.Source = t.Definition, true, nil
		case t.AutoDefinition != "":
			c.Definition = t.AutoDefinition
		case t.Defined && t.Context != "":
			c.Definition, c.Sentence = t.Context, true
		default:
			if starred {
				out.NoDef = append(out.NoDef, t.Term.Term)
			}
			continue
		}
		if st, ok := states[t.Key]; ok {
			c.State = &st
			c.DueNow = st.Due <= today
		} else {
			c.DueNow = true
		}
		out.Cards = append(out.Cards, c)
	}
	// Due cards first (most overdue first, then new ones), then the rest by
	// when they come due.
	sort.SliceStable(out.Cards, func(i, j int) bool {
		a, b := out.Cards[i], out.Cards[j]
		if a.DueNow != b.DueNow {
			return a.DueNow
		}
		if (a.State == nil) != (b.State == nil) {
			return a.State != nil
		}
		if a.State != nil && a.State.Due != b.State.Due {
			return a.State.Due < b.State.Due
		}
		return false
	})
	writeJSON(w, http.StatusOK, out)
}

// POST /api/flashcards/review {term, got}
func (s *Server) handleReviewCard(w http.ResponseWriter, r *http.Request, v *store.Vault) {
	var body struct {
		Term string `json:"term"`
		Got  bool   `json:"got"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	st, err := v.ReviewCard(vocab.Key(body.Term), body.Got, time.Now())
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// POST /api/flashcards/reset {terms: [...]}: those cards become new again.
func (s *Server) handleResetCards(w http.ResponseWriter, r *http.Request, v *store.Vault) {
	var body struct {
		Terms []string `json:"terms"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	if len(body.Terms) > 50000 {
		writeErr(w, http.StatusBadRequest, "too many terms")
		return
	}
	keys := make([]string, 0, len(body.Terms))
	for _, t := range body.Terms {
		keys = append(keys, vocab.Key(t))
	}
	if err := v.ResetCards(keys); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"reset": len(keys)})
}
