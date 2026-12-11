package server

import (
	"net/http"
	"sort"
	"strings"

	"notekeeper/internal/store"
	"notekeeper/internal/vocab"
)

// vocabTerm is a detected term merged with the student's own edits.
type vocabTerm struct {
	vocab.Term
	Starred    bool   `json:"starred,omitempty"`
	Definition string `json:"definition,omitempty"`
	Custom     bool   `json:"custom,omitempty"`
}

type hiddenTerm struct {
	Key     string   `json:"key"`
	Term    string   `json:"term"`
	Courses []string `json:"courses"`
}

// GET /api/vocab?course=|subject=&sort=important|common
// Edits are stored per course. Subject and all-courses views merge the edits
// of every course in scope; each term lists its courses so the client can
// apply a change to all of them.
func (s *Server) handleVocab(w http.ResponseWriter, r *http.Request, v *store.Vault) {
	writeJSON(w, http.StatusOK, vocabList(r, v, r.URL.Query().Get("sort")))
}

type vocabResult struct {
	Courses []string     `json:"courses"` // courses in scope, for "Add term"
	Terms   []vocabTerm  `json:"terms"`
	Hidden  []hiddenTerm `json:"hidden"`
}

// vocabList computes the Vocab of the courses in scope (?course=, ?subject=).
func vocabList(r *http.Request, v *store.Vault, sortBy string) vocabResult {
	notes, slides := v.Snapshot()
	sc := scopeOf(r, v)
	sc.knowCourses(notes, slides)
	// Notes and slides attached to a whole subject keep their vocab edits
	// under the subject's name, as if it were a class.
	for i := range notes {
		if notes[i].Course == "" {
			notes[i].Course = notes[i].Subject
		}
	}
	for i := range slides {
		if slides[i].Course == "" {
			slides[i].Course = slides[i].Subject
		}
	}
	inScope := sc.bucket

	// Course display names, for the response and for edits made on courses
	// that no longer have any notes or slides.
	names := map[string]string{}
	for _, n := range notes {
		names[strings.ToLower(n.Course)] = n.Course
	}
	for _, sl := range slides {
		names[strings.ToLower(sl.Course)] = sl.Course
	}
	delete(names, "")

	merged := map[string]*store.VocabEdit{}
	editCourses := map[string]map[string]string{} // term key -> course lower -> display
	for course, terms := range v.VocabEdits() {
		if !inScope(course) {
			continue
		}
		for key, e := range terms {
			if editCourses[key] == nil {
				editCourses[key] = map[string]string{}
			}
			disp := names[course]
			if disp == "" {
				disp = course
			}
			editCourses[key][course] = disp
			m := merged[key]
			if m == nil {
				cp := e
				merged[key] = &cp
				continue
			}
			m.Deleted = m.Deleted || e.Deleted
			m.Starred = m.Starred || e.Starred
			m.Hidden = m.Hidden || e.Hidden
			m.Custom = m.Custom || e.Custom
			if m.Definition == "" {
				m.Definition = e.Definition
			}
		}
	}
	var extra []string
	for _, e := range merged {
		if (e.Starred || e.Custom || e.Definition != "") && !e.Hidden && !e.Deleted {
			extra = append(extra, e.Term)
		}
	}

	cache := v.Memo("vocab", func() any { return vocab.NewCache() }).(*vocab.Cache)
	terms := vocab.Compute(notes, slides, vocab.Options{InScope: inScope, Extra: extra, Cache: cache, Reuse: true})
	vocab.Sort(terms, sortBy)

	out := vocabResult{Courses: []string{}, Terms: []vocabTerm{}, Hidden: []hiddenTerm{}}
	for k, c := range names {
		if inScope(k) {
			out.Courses = append(out.Courses, c)
		}
	}
	sort.Strings(out.Courses)
	withEditCourses := func(courses []string, key string) []string {
		seen := map[string]bool{}
		for _, c := range courses {
			seen[strings.ToLower(c)] = true
		}
		for k, c := range editCourses[key] {
			if !seen[k] {
				courses = append(courses, c)
			}
		}
		sort.Strings(courses)
		return courses
	}
	for _, t := range terms {
		t.Courses = withEditCourses(t.Courses, t.Key)
		vt := vocabTerm{Term: t}
		if e := merged[t.Key]; e != nil {
			if e.Hidden || e.Deleted {
				continue
			}
			vt.Starred, vt.Definition, vt.Custom = e.Starred, e.Definition, e.Custom
		}
		out.Terms = append(out.Terms, vt)
	}
	// Starred terms first, keeping the chosen order otherwise.
	sort.SliceStable(out.Terms, func(i, j int) bool { return out.Terms[i].Starred && !out.Terms[j].Starred })
	for key, e := range merged {
		if e.Hidden && !e.Deleted {
			out.Hidden = append(out.Hidden, hiddenTerm{Key: key, Term: e.Term, Courses: withEditCourses(nil, key)})
		}
	}
	sort.Slice(out.Hidden, func(i, j int) bool { return out.Hidden[i].Key < out.Hidden[j].Key })
	return out
}

// PUT /api/vocab/term {course | courses, term, starred?, definition?, hidden?, deleted?, add?, remove?}
// add: a term typed in by the student (starred, shown even if never used).
// deleted: never list a detected term again. remove: forget all edits.
// With several courses the same change is made in each.
func (s *Server) handleSetVocab(w http.ResponseWriter, r *http.Request, v *store.Vault) {
	var body struct {
		Course     string   `json:"course"`
		Courses    []string `json:"courses"`
		Term       string   `json:"term"`
		Starred    *bool    `json:"starred"`
		Definition *string  `json:"definition"`
		Hidden     *bool    `json:"hidden"`
		Deleted    *bool    `json:"deleted"`
		Add        bool     `json:"add"`
		Remove     bool     `json:"remove"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	ch := store.VocabChange{
		Term: body.Term, Starred: body.Starred, Definition: body.Definition,
		Hidden: body.Hidden, Deleted: body.Deleted, Remove: body.Remove,
	}
	if body.Add {
		yes, no := true, false
		ch.Custom, ch.Starred, ch.Hidden, ch.Deleted = &yes, &yes, &no, &no
	}
	courses := body.Courses
	if body.Course != "" {
		courses = append(courses, body.Course)
	}
	if len(courses) == 0 {
		writeErr(w, http.StatusBadRequest, "course is required")
		return
	}
	if len(courses) > 200 {
		writeErr(w, http.StatusBadRequest, "too many courses")
		return
	}
	var e store.VocabEdit
	for _, c := range courses {
		var err error
		if e, err = v.SetVocab(strings.TrimSpace(c), vocab.Key(body.Term), ch); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	writeJSON(w, http.StatusOK, e)
}
