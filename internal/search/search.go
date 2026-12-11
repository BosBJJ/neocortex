// Package search ranks notes and slide decks against a free-text query.
//
// The index is never written to disk: it is computed from the decrypted
// vault held in memory, so search terms and extracted slide text stay
// encrypted at rest.
//
// Query syntax:
//
//	photosynthesis light      every term must appear (prefix match: "photo" finds "photosynthesis")
//	"krebs cycle"             exact phrase
//	-exam                     exclude results containing the term
//	krebs cycle, ATP          comma-separated parts must each appear; a multi-word
//	                          part is matched as a phrase ("krebs cycle" AND "ATP")
//	oct 3, 10/3, monday       a date limits results to that class date (see ExtractDate);
//	                          a date on its own lists everything from that day
package search

import (
	"math"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"notekeeper/internal/store"
	"notekeeper/internal/vocab"
)

type PageHit struct {
	Page    int    `json:"page"` // 1-based
	Snippet string `json:"snippet"`
	Score   int    `json:"score"`
	// InNote: the match is (also) in the student's own note on this page;
	// the snippet then comes from the note.
	InNote bool `json:"in_note,omitempty"`
}

type Result struct {
	Type      string    `json:"type"` // "note" | "slide"
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Course    string    `json:"course"`
	Subject   string    `json:"subject,omitempty"`
	Tags      []string  `json:"tags"`
	Snippet   string    `json:"snippet"`
	Score     float64   `json:"score"`
	Pages     []PageHit `json:"pages,omitempty"`
	Kind      string    `json:"kind,omitempty"`
	ClassDate string    `json:"class_date"`
	// Exact: the words appear together, in the order typed (only for
	// searches of several plain words; listed before the other results).
	Exact bool `json:"exact,omitempty"`
}

type Response struct {
	Terms   []string    `json:"terms"` // for client-side highlighting
	Results []Result    `json:"results"`
	Date    *DateFilter `json:"date,omitempty"` // date read from the query, if any
	// Phrase is set when results are split into exact-phrase matches first,
	// then the rest ("is the" → "is the"). Empty for comma or quoted searches.
	Phrase string `json:"phrase,omitempty"`
	// CommonWords: every search word is an everyday word ("is the"), so it's
	// not worth offering as a vocab term.
	CommonWords bool `json:"common_words,omitempty"`
}

// Options for Run. The zero value searches everything and reads no dates.
type Options struct {
	InScope   func(course, subject string) bool // class / subject filter (nil = all); subject is the item's own
	Range     DateFilter                        // explicit From/To class-date range (Filters panel)
	ReadDates bool                              // read dates typed in the query ("oct 3")
	DayFirst  bool                              // 3/10 is 3 October
	Now       time.Time                         // for "today", "monday"; zero = time.Now()
	Cache     *Cache                            // lower-cased text kept between searches (nil = none)
}

type query struct {
	terms    []string   // single words (prefix match)
	phrases  [][]string // multi-word phrases (consecutive tokens)
	excluded []string
}

func (q query) empty() bool { return len(q.terms) == 0 && len(q.phrases) == 0 }

func parse(raw string) query {
	return parseTokens(withCommaPhrases(raw))
}

// withCommaPhrases turns each multi-word, comma-separated part into a quoted
// phrase, so "krebs cycle, atp" means the phrase "krebs cycle" AND "atp".
// Parts that already use quotes or exclusions are left as written.
func withCommaPhrases(raw string) string {
	if !strings.Contains(raw, ",") {
		return raw
	}
	var parts []string
	inQuote, start := false, 0
	for i, r := range raw {
		switch {
		case r == '"':
			inQuote = !inQuote
		case r == ',' && !inQuote:
			parts = append(parts, raw[start:i])
			start = i + 1
		}
	}
	parts = append(parts, raw[start:])
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		hasSyntax := strings.Contains(p, `"`) || strings.HasPrefix(p, "-") || strings.Contains(p, " -")
		if !hasSyntax && len(tokens(p)) > 1 {
			p = `"` + p + `"`
		}
		out = append(out, p)
	}
	return strings.Join(out, " ")
}

func parseTokens(raw string) query {
	var q query
	rs := []rune(raw)
	for i := 0; i < len(rs); {
		switch {
		case unicode.IsSpace(rs[i]):
			i++
		case rs[i] == '"':
			j := i + 1
			for j < len(rs) && rs[j] != '"' {
				j++
			}
			toks := tokens(string(rs[i+1 : j]))
			if len(toks) == 1 {
				q.terms = append(q.terms, toks[0])
			} else if len(toks) > 1 {
				q.phrases = append(q.phrases, toks)
			}
			i = j + 1
		default:
			j := i
			for j < len(rs) && !unicode.IsSpace(rs[j]) {
				j++
			}
			word := string(rs[i:j])
			neg := strings.HasPrefix(word, "-")
			for _, t := range tokens(word) {
				if neg {
					q.excluded = append(q.excluded, t)
				} else {
					q.terms = append(q.terms, t)
				}
			}
			i = j
		}
	}
	return q
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// tokens lowercases and splits text into words.
func tokens(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !isWordRune(r) })
}

// field is a lower-cased piece of a document. Words are matched by scanning
// the text (fast, no allocation) with the same rules as splitting it into
// tokens: a token is a run of letters and digits.
type field struct {
	s string // lower case
}

func newField(s string) field { return field{s: strings.ToLower(s)} }

// wordMatch: a search word of 4+ letters matches words starting with it
// ("photo" finds "photosynthesis"); a shorter one only matches itself or its
// plural, so "the" doesn't find "them" and "is" doesn't find "isn't".
func wordMatch(tok, w string) bool {
	if len(w) <= 3 {
		return tok == w || tok == w+"s"
	}
	return strings.HasPrefix(tok, w)
}

// wordStart: a token starts at i.
func wordStart(s string, i int) bool {
	if i == 0 {
		return true
	}
	r, _ := utf8.DecodeLastRuneInString(s[:i])
	return !isWordRune(r)
}

// tokenEnd returns where the token starting at i ends.
func tokenEnd(s string, i int) int {
	for i < len(s) {
		r, n := utf8.DecodeRuneInString(s[i:])
		if !isWordRune(r) {
			return i
		}
		i += n
	}
	return i
}

// nextToken returns the start of the next token at or after i (len(s) if none).
func nextToken(s string, i int) int {
	for i < len(s) {
		r, n := utf8.DecodeRuneInString(s[i:])
		if isWordRune(r) {
			return i
		}
		i += n
	}
	return i
}

// matchAt reports whether the token starting at i matches search word w.
// It returns the token's end.
func matchAt(s string, i int, w string, exact bool) (bool, int) {
	if !strings.HasPrefix(s[i:], w) {
		return false, i
	}
	end := tokenEnd(s, i+len(w))
	tok := s[i:end]
	if exact {
		return tok == w, end
	}
	return wordMatch(tok, w), end
}

// countTerm counts tokens matching a search word.
func (f field) countTerm(t string) int {
	return f.count([]string{t})
}

// countPhrase counts consecutive token runs (last word matched by wordMatch).
func (f field) countPhrase(p []string) int {
	return f.count(p)
}

func (f field) count(p []string) int {
	if len(p) == 0 || p[0] == "" {
		return 0
	}
	s, first := f.s, p[0]
	c := 0
	for off := 0; off < len(s); {
		j := strings.Index(s[off:], first)
		if j < 0 {
			break
		}
		i := off + j
		off = i + len(first)
		if !wordStart(s, i) {
			continue
		}
		ok, end := matchAt(s, i, first, len(p) > 1)
		for k := 1; ok && k < len(p); k++ {
			i = nextToken(s, end)
			ok, end = matchAt(s, i, p[k], k < len(p)-1)
		}
		if ok {
			c++
		}
	}
	return c
}

// doc groups fields with ranking weights.
type doc struct {
	title, meta field // meta = course + tags + comment
	bodies      []field
}

// matchScore returns (score, matchedEverything). Each term/phrase must appear
// in at least one field of the document.
func (d doc) matchScore(q query) (float64, bool) {
	score := 0.0
	check := func(count func(field) int, weight float64) bool {
		t, m := count(d.title), count(d.meta)
		b := 0
		for _, f := range d.bodies {
			b += count(f)
		}
		if t+m+b == 0 {
			return false
		}
		score += weight * (10*math.Min(float64(t), 2) + 6*math.Min(float64(m), 2) + 2*math.Log1p(float64(b)))
		return true
	}
	for _, t := range q.terms {
		t := t
		if !check(func(f field) int { return f.countTerm(t) }, 1) {
			return 0, false
		}
	}
	for _, p := range q.phrases {
		p := p
		if !check(func(f field) int { return f.countPhrase(p) }, 1.5) {
			return 0, false
		}
	}
	for _, x := range q.excluded {
		all := append([]field{d.title, d.meta}, d.bodies...)
		for _, f := range all {
			if f.countTerm(x) > 0 {
				return 0, false
			}
		}
	}
	return score, true
}

// pageScore is how many query parts a single page matches (for "which slide").
func pageScore(f field, q query) int {
	s := 0
	for _, t := range q.terms {
		if f.countTerm(t) > 0 {
			s += 2
		}
	}
	for _, p := range q.phrases {
		if f.countPhrase(p) > 0 {
			s += 3
		}
	}
	return s
}

// Run searches notes and slides.
func Run(raw string, opt Options, notes []store.Note, slides []store.Slide) Response {
	var typed *DateFilter
	if opt.ReadDates {
		if opt.Now.IsZero() {
			opt.Now = time.Now()
		}
		raw, typed = ExtractDate(raw, opt.Now, opt.DayFirst)
	}
	opt.Cache.keep(notes, slides)
	q := parse(raw)
	resp := Response{Terms: highlightTerms(q), Results: []Result{}, Date: typed}
	resp.CommonWords = len(q.terms)+len(q.phrases) > 0
	for _, w := range append(append([]string{}, q.terms...), flatten(q.phrases)...) {
		if !vocab.IsCommonWord(w) {
			resp.CommonWords = false
		}
	}
	hasRange := opt.Range.From != "" || opt.Range.To != ""
	if q.empty() && typed == nil && !hasRange {
		return resp
	}
	listing := q.empty() // only a date: list everything from it
	// Several plain words, no commas or quotes: matches with the words side
	// by side, in order, come first.
	var phrase []string
	if len(q.terms) >= 2 && len(q.phrases) == 0 && !strings.ContainsAny(raw, `,"`) {
		phrase = q.terms
		resp.Phrase = strings.Join(phrase, " ")
		resp.Terms = append([]string{resp.Phrase}, resp.Terms...)
	}
	hasPhrase := func(fs ...field) bool {
		for _, f := range fs {
			if f.countPhrase(phrase) > 0 {
				return true
			}
		}
		return false
	}
	courseMatch := func(c, subj string) bool { return opt.InScope == nil || opt.InScope(c, subj) }
	dateMatch := func(d string) bool {
		return typed.Match(d) && (!hasRange || opt.Range.Match(d))
	}

	for _, n := range notes {
		if !courseMatch(n.Course, n.Subject) || !dateMatch(n.ClassDate) {
			continue
		}
		d := doc{
			title:  newField(n.Title),
			meta:   newField(n.Course + " " + n.Subject + " " + strings.Join(n.Tags, " ")),
			bodies: []field{opt.Cache.note(&n)},
		}
		if score, ok := d.matchScore(q); ok {
			r := Result{
				Type: "note", ID: n.ID, Title: n.Title, Course: n.Course, Subject: n.Subject, Tags: n.Tags,
				Snippet: snippet(n.Body, q), Score: score, ClassDate: n.ClassDate,
			}
			if phrase != nil && hasPhrase(append([]field{d.title, d.meta}, d.bodies...)...) {
				r.Exact = true
				r.Snippet = snippet(n.Body, query{phrases: [][]string{phrase}})
			}
			resp.Results = append(resp.Results, r)
		}
	}

	one := func(s store.Slide) *Result {
		if !courseMatch(s.Course, s.Subject) || !dateMatch(s.ClassDate) {
			return nil
		}
		d := doc{
			title: newField(s.Title + " " + s.Filename),
			meta:  newField(s.Course + " " + s.Subject + " " + strings.Join(s.Tags, " ") + " " + s.Comment),
		}
		// A page's own note is searched together with the page.
		notes := make([]string, len(s.Pages))
		for _, n := range s.PageNotes {
			if n.Page >= 1 && n.Page <= len(notes) {
				notes[n.Page-1] = n.Text
			}
		}
		for i, p := range opt.Cache.pages(&s) {
			if notes[i] != "" {
				p += "\n" + strings.ToLower(notes[i])
			}
			d.bodies = append(d.bodies, field{s: p})
		}
		score, ok := d.matchScore(q)
		if !ok {
			return nil
		}
		r := Result{
			Type: "slide", ID: s.ID, Title: s.Title, Course: s.Course, Subject: s.Subject, Tags: s.Tags,
			Score: score, Kind: s.Kind, ClassDate: s.ClassDate,
		}
		r.Exact = phrase != nil && hasPhrase(append([]field{d.title, d.meta}, d.bodies...)...)
		for i, f := range d.bodies {
			if ps := pageScore(f, q); ps > 0 {
				hit := PageHit{Page: i + 1, Score: ps}
				if phrase != nil && f.countPhrase(phrase) > 0 {
					hit.Score += 100 // pages with the exact phrase first
				}
				r.Pages = append(r.Pages, hit)
			}
		}
		sort.SliceStable(r.Pages, func(i, j int) bool { return r.Pages[i].Score > r.Pages[j].Score })
		if len(r.Pages) > 8 {
			r.Pages = r.Pages[:8]
		}
		// Snippets only for the pages shown.
		for k := range r.Pages {
			hit := &r.Pages[k]
			i := hit.Page - 1
			text := s.Pages[i]
			if notes[i] != "" && pageScore(newField(notes[i]), q) > 0 {
				text, hit.InNote = notes[i], true
			}
			hit.Snippet = snippet(text, q)
			if hit.Score >= 100 && (!hit.InNote || newField(notes[i]).countPhrase(phrase) > 0) {
				// Snippet around the exact phrase.
				hit.Snippet = snippet(text, query{phrases: [][]string{phrase}})
			}
		}
		switch {
		case len(r.Pages) > 0:
			r.Snippet = r.Pages[0].Snippet
		case s.Comment != "" || len(s.Pages) == 0:
			r.Snippet = snippet(s.Comment, q)
		default:
			r.Snippet = snippet(s.Pages[0], q)
		}
		return &r
	}

	// Slide decks (whole textbooks) are searched on all cores.
	found := make([]*Result, len(slides))
	var next atomic.Int64
	var wg sync.WaitGroup
	for w := 0; w < min(runtime.GOMAXPROCS(0), len(slides)); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := int(next.Add(1)) - 1
				if i >= len(slides) {
					return
				}
				found[i] = one(slides[i])
			}
		}()
	}
	wg.Wait()
	for _, r := range found {
		if r != nil {
			resp.Results = append(resp.Results, *r)
		}
	}

	if listing {
		// Newest class first, then by title.
		sort.SliceStable(resp.Results, func(i, j int) bool {
			a, b := resp.Results[i], resp.Results[j]
			if a.ClassDate != b.ClassDate {
				return a.ClassDate > b.ClassDate
			}
			return strings.ToLower(a.Title) < strings.ToLower(b.Title)
		})
	} else {
		sort.SliceStable(resp.Results, func(i, j int) bool {
			a, b := resp.Results[i], resp.Results[j]
			if a.Exact != b.Exact {
				return a.Exact
			}
			return a.Score > b.Score
		})
	}
	if len(resp.Results) > 100 {
		resp.Results = resp.Results[:100]
	}
	return resp
}

func flatten(ps [][]string) []string {
	var out []string
	for _, p := range ps {
		out = append(out, p...)
	}
	return out
}

func highlightTerms(q query) []string {
	out := append([]string{}, q.terms...)
	for _, p := range q.phrases {
		out = append(out, strings.Join(p, " "))
	}
	return out
}

const snippetRadius = 90

// snippet returns a short excerpt around the earliest match.
func snippet(text string, q query) string {
	rs := []rune(text)
	if len(rs) == 0 {
		return ""
	}
	lower := make([]rune, len(rs)) // 1:1 rune lowercasing keeps offsets aligned
	for i, r := range rs {
		lower[i] = unicode.ToLower(r)
	}
	needles := highlightTerms(q)
	best := -1
	for _, n := range needles {
		nr := []rune(n)
		for i := 0; i+len(nr) <= len(lower); i++ {
			if (i == 0 || !isWordRune(lower[i-1])) && runesEqualLoose(lower[i:i+len(nr)], nr) {
				if best == -1 || i < best {
					best = i
				}
				break
			}
		}
	}
	if best == -1 {
		best = 0
	}
	start, end := best-snippetRadius/2, best+snippetRadius*3/2
	if start < 0 {
		start = 0
	}
	if end > len(rs) {
		end = len(rs)
	}
	s := strings.Join(strings.Fields(string(rs[start:end])), " ")
	if start > 0 {
		s = "…" + s
	}
	if end < len(rs) {
		s += "…"
	}
	return s
}

// runesEqualLoose treats any run of non-word characters as equal to a space,
// so the phrase "krebs cycle" matches "Krebs-cycle".
func runesEqualLoose(a, b []rune) bool {
	for i := range b {
		if a[i] == b[i] || (b[i] == ' ' && !isWordRune(a[i])) {
			continue
		}
		return false
	}
	return true
}
