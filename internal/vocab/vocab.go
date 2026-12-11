// Package vocab finds the common and important terms in a set of notes and
// slides. Everything runs locally on the decrypted vault in memory.
//
// Candidates are single words and 2–3 word phrases. A term's "importance" is
// how frequent it is in the courses being viewed, weighted by how specific it
// is to them compared with the student's other courses (TF-IDF over courses),
// and boosted when it appears in a title/heading or is defined ("X is ...",
// "X: ...").
package vocab

import (
	"fmt"
	"math"
	"runtime"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"notekeeper/internal/store"
)

// Place is one note or slide deck where a term appears.
type Place struct {
	Type  string `json:"type"` // "note" | "slide"
	ID    string `json:"id"`
	Title string `json:"title"`
	Pages []int  `json:"pages,omitempty"` // 1-based, slides only
	Count int    `json:"count"`
}

// Term is one vocabulary entry.
type Term struct {
	Key     string  `json:"key"`  // lower-case, single-spaced
	Term    string  `json:"term"` // display form, e.g. "CPU", "file descriptor"
	Count   int     `json:"count"`
	Score   float64 `json:"score"`
	Context string  `json:"context,omitempty"` // a sentence where it appears, ideally its definition
	Defined bool    `json:"defined,omitempty"` // Context looks like a definition
	// AutoDefinition is the text after the term in a defining sentence
	// ("Deadlock: two threads each wait…" → "two threads each wait…").
	AutoDefinition string   `json:"auto_definition,omitempty"`
	Source         *Place   `json:"source,omitempty"` // where Context comes from (one page)
	Places         []Place  `json:"places"`
	Courses        []string `json:"courses"` // courses in scope that use the term
}

// Options control a computation.
type Options struct {
	InScope func(course string) bool // which courses are being viewed (nil = all)
	Extra   []string                 // terms to report even if not detected (starred / added)
	Limit   int                      // max detected terms returned (default 300)
	// Cache keeps work between calls for one student (nil = none).
	Cache *Cache
	// Reuse: keep results in Cache and give them again until a note, slide,
	// starred term or the courses in view change.
	Reuse bool
}

const maxN = 3 // longest detected phrase

type place struct {
	typ, id, title string
	pages          map[int]bool
	pageCount      int // pages in the deck (for boilerplate detection)
	count          int
}

type stats struct {
	n       int
	count   int
	heading int
	defined bool
	ctx     context
	courses map[string]string // lower -> display
	casing  map[string]int
	places  map[string]*place // "type:id"
	order   []string          // place keys in first-seen order
}

// context is the best sentence found for a term.
type context struct {
	score int
	text  string
	def   string // text after the term when the sentence defines it
	src   *Place
}

// doc is one unit of text: a note, or one page of a slide deck.
type doc struct {
	typ, id, title, course string
	page, pageCount        int
	lines                  []line
}

type line struct {
	text    string
	heading bool
}

// Compute returns detected terms (unsorted importance order is applied by
// the caller via Sort) plus entries for every Extra term.
//
// Each course is scanned on its own (several at once), then the results are
// merged in course order. Which words each course uses (for "how specific is
// this term to the courses in view") is kept in opt.Cache and only worked out
// again for courses whose notes or slides changed, so a single class's vocab
// doesn't need every textbook in every other class read again.
func Compute(notes []store.Note, slides []store.Slide, opt Options) []Term {
	if opt.Limit <= 0 {
		opt.Limit = 300
	}
	inScope := opt.InScope
	if inScope == nil {
		inScope = func(string) bool { return true }
	}
	extra := map[string]string{} // key -> display
	for _, e := range opt.Extra {
		if k := Key(e); k != "" {
			extra[k] = strings.Join(strings.Fields(e), " ")
		}
	}
	cache := opt.Cache
	if cache == nil {
		cache = NewCache()
	}

	groups := groupByCourse(notes, slides)
	global, view := fnvOffset, fnvOffset
	for _, g := range groups {
		g.in = inScope(g.disp)
		global = fnvMix(fnvMix(global, g.ck), fmt.Sprint(g.fp))
		if g.in {
			view = fnvMix(fnvMixByte(view, 0), g.ck)
		}
	}
	scopeKey := fmt.Sprintf("%x|%x", global, view)

	var resultKey string
	if opt.Reuse {
		ex := make([]string, 0, len(extra))
		for k := range extra {
			ex = append(ex, k)
		}
		sort.Strings(ex)
		resultKey = fmt.Sprintf("%s|%d|%s", scopeKey, opt.Limit, strings.Join(ex, "\x00"))
		if t, ok := cache.result(resultKey); ok {
			return t
		}
	}

	// Only starred terms the scan wouldn't find by itself (four words, or
	// starting with "the") change what it finds. Starring a found term
	// doesn't, so the scan below is reused when only stars change.
	scanExtra := map[string]string{}
	scanFirst := map[string]bool{}
	maxLen := maxN
	var scanKeys []string
	for k, disp := range extra {
		ws := strings.Fields(k)
		if len(ws) <= maxN && eligible(ws) {
			continue
		}
		scanExtra[k], scanFirst[ws[0]] = disp, true
		maxLen = max(maxLen, len(ws))
		scanKeys = append(scanKeys, k)
	}
	sort.Strings(scanKeys)
	scanKey := ""
	if opt.Reuse {
		scanKey = scopeKey + "|" + strings.Join(scanKeys, "\x00")
	}
	sr, ok := cache.scanned(scanKey)
	if !ok {
		sr = scanAll(groups, cache, scanExtra, scanFirst, maxLen)
		if scanKey != "" {
			cache.storeScan(scanKey, sr)
		}
	}
	// The scan is shared: work on copies (mergePlurals clones what it changes).
	scoped := make(map[string]*stats, len(sr.scoped))
	for k, st := range sr.scoped {
		scoped[k] = st
	}
	df := make(map[string]int, len(sr.df))
	for k, n := range sr.df {
		df[k] = n
	}
	nCourses := float64(len(groups))

	mergePlurals(scoped, df, extra)

	var out []Term
	for key, st := range scoped {
		_, forced := extra[key]
		if !forced && !keep(st) {
			continue
		}
		idf := math.Log(1 + nCourses/float64(df[key]))
		score := (1 + math.Log(float64(st.count))) * idf
		score *= 1 + 0.5*math.Min(float64(st.heading), 3)
		if st.defined {
			score *= 1.6
		}
		if st.n > 1 {
			score *= 1.25
		}
		out = append(out, Term{
			Key: key, Term: displayForm(st.casing), Count: st.count, Score: score,
			Context: st.ctx.text, Defined: st.defined, AutoDefinition: st.ctx.def, Source: st.ctx.src,
			Places: places(st), Courses: courseList(st.courses),
		})
	}
	out = dropSubsumed(out, extra)

	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].Key < out[j].Key
	})
	if len(out) > opt.Limit {
		// Never cut a starred/added term.
		kept := out[:0:0]
		for i, t := range out {
			if _, forced := extra[t.Key]; i < opt.Limit || forced {
				kept = append(kept, t)
			}
		}
		out = kept
	}
	// Extra terms that never appear in scope still get an entry.
	present := map[string]bool{}
	for _, t := range out {
		present[t.Key] = true
	}
	for k, disp := range extra {
		if !present[k] {
			out = append(out, Term{Key: k, Term: disp, Places: []Place{}, Courses: []string{}})
		}
	}
	if resultKey != "" {
		cache.store(resultKey, out)
		out = copyTerms(out)
	}
	return out
}

// scanResult is the merged scan of the courses in view.
type scanResult struct {
	scoped map[string]*stats
	df     map[string]int // courses using each term (all courses, not just in view)
}

// scanAll scans the courses in view (and courses whose word list is out of
// date), several at once, and merges them in course order.
func scanAll(groups []*group, cache *Cache, extra map[string]string, extraFirst map[string]bool, maxLen int) scanResult {
	nIn := 0
	for _, g := range groups {
		if g.in {
			nIn++
		}
	}
	need := make([]bool, len(groups))
	stale := make([]bool, len(groups))
	cache.mu.Lock()
	for i, g := range groups {
		e := cache.courses[g.ck]
		stale[i] = e == nil || e.fp != g.fp
		need[i] = g.in || stale[i]
	}
	cache.mu.Unlock()

	prune := nIn > 1
	scoped := map[string]*stats{}
	forcedDF := map[string]int{} // in-view courses using a starred term the scan can't find alone
	sem := make(chan struct{}, runtime.GOMAXPROCS(0))
	outs := make([]chan *courseScan, len(groups))
	for i := range outs {
		outs[i] = make(chan *courseScan, 1)
	}
	go func() {
		for i, g := range groups {
			if !need[i] {
				outs[i] <- nil
				continue
			}
			sem <- struct{}{}
			go func(i int, g *group) {
				outs[i] <- scanCourse(g, stale[i], extra, extraFirst, maxLen, prune)
			}(i, g)
		}
	}()
	for i, g := range groups {
		cs := <-outs[i]
		if cs == nil {
			continue
		}
		<-sem
		if stale[i] {
			cache.update(g.ck, g.fp, cs.hashes)
		}
		for k := range cs.forced {
			forcedDF[k]++
		}
		for k, st := range cs.scoped {
			if dst := scoped[k]; dst != nil {
				mergeStats(dst, st)
			} else {
				scoped[k] = st
			}
		}
	}
	live := map[string]bool{}
	for _, g := range groups {
		live[g.ck] = true
	}
	df := make(map[string]int, len(scoped))
	cache.mu.Lock()
	for ck, e := range cache.courses {
		if !live[ck] {
			cache.drop(ck, e)
		}
	}
	for k := range scoped {
		df[k] = max(int(cache.counts[hashKey(k)]), forcedDF[k], 1)
	}
	cache.mu.Unlock()
	return scanResult{scoped: scoped, df: df}
}

// group is the notes and slides of one course ("" = unlisted).
type group struct {
	ck, disp string
	notes    []store.Note
	slides   []store.Slide
	fp       uint64 // changes whenever any of its notes or slides change
	in       bool
}

func groupByCourse(notes []store.Note, slides []store.Slide) []*group {
	byKey := map[string]*group{}
	var groups []*group
	get := func(c string) *group {
		ck := strings.ToLower(strings.TrimSpace(c))
		g := byKey[ck]
		if g == nil {
			g = &group{ck: ck, disp: c, fp: fnvOffset}
			byKey[ck] = g
			groups = append(groups, g)
		}
		return g
	}
	for _, n := range notes {
		g := get(n.Course)
		g.notes = append(g.notes, n)
		g.fp = fnvMix(g.fp, fmt.Sprintf("n%s|%d|%s", n.ID, n.Updated.UnixNano(), n.Title))
	}
	for _, s := range slides {
		g := get(s.Course)
		g.slides = append(g.slides, s)
		g.fp = fnvMix(g.fp, fmt.Sprintf("s%s|%d|%d|%d|%s", s.ID, s.Updated.UnixNano(), s.TextVersion, len(s.Pages), s.Title))
	}
	return groups
}

// courseScan is what one course contributes.
type courseScan struct {
	hashes []uint64          // every candidate term it uses (when its word list is stale)
	scoped map[string]*stats // its terms, if in scope
	forced map[string]bool   // starred terms it uses, if in scope
}

// pruneTo bounds how many candidate terms one course brings to a view of
// several courses. Only courses with a lot of text (whole textbooks) reach it.
const pruneTo = 1500

// occurrence is one use of a candidate term on a line.
type occurrence struct {
	d       *doc
	ln      *line
	words   []word
	i, n    int // words[i : i+n]
	subj    int // where the sentence's subject starts
	key     string
	elig    bool // a term the scan finds by itself (not only because it's starred)
	forced  bool // a starred term
	lineCtx *int // contextScore of a non-defining use of this line (-1 until worked out)
}

// walk calls fn for every use of a candidate term in a course's notes and
// slides, skipping repeated lines (see below).
func walk(g *group, extra map[string]string, extraFirst map[string]bool, maxLen int, fn func(o *occurrence)) {
	// A line repeated word for word (a deck title, the header on every
	// slide, a footer) counts once: repeats aren't real uses of its words.
	// Lines are compared by their words only, and a line that is just the
	// start of another ("Intro" / "Intro - Quip", a title and the same title
	// in quotes with an author) is a repeat too.
	seenLine := map[uint64]struct{}{}  // words of every line
	seenStart := map[uint64]struct{}{} // first 3+ words of every line
	var prefix []uint64
	repeated := func(lower []string) bool {
		prefix = append(prefix[:0], fnvOffset)
		h := fnvOffset
		for i, w := range lower {
			if i > 0 {
				h = fnvMixByte(h, ' ')
			}
			h = fnvMix(h, w)
			prefix = append(prefix, h)
		}
		full := prefix[len(lower)]
		_, dup := seenLine[full]
		if !dup && len(lower) >= 3 {
			_, dup = seenStart[full]
		}
		for n := 3; n < len(lower) && !dup; n++ {
			_, dup = seenLine[prefix[n]]
		}
		seenLine[full] = struct{}{}
		for n := 3; n < len(lower); n++ {
			seenStart[prefix[n]] = struct{}{}
		}
		return dup
	}
	var lower []string
	var joins []bool
	var info []wordInfo
	docs := buildDocs(g.notes, g.slides)
	for di := range docs {
		d := &docs[di]
		for li := range d.lines {
			ln := &d.lines[li]
			words := tokenize(ln.text)
			lower = lower[:0]
			for _, w := range words {
				lower = append(lower, strings.ToLower(w.text))
			}
			if repeated(lower) {
				continue
			}
			// Index where the "subject" of the sentence starts (skip a/an/the).
			subj := 0
			if len(lower) > 0 && (lower[0] == "a" || lower[0] == "an" || lower[0] == "the") {
				subj = 1
			}
			// A phrase never spans punctuation: "Systems - Quip", "Systems: A".
			joins = joins[:0]
			for k := 0; k < len(words); k++ {
				j := false
				if k+1 < len(words) {
					gap := ln.text[words[k].end:words[k+1].start]
					j = strings.TrimSpace(gap) == "" || gap == "-" || gap == "'" || gap == "’"
				}
				joins = append(joins, j)
			}
			// What eligible needs to know about each word, worked out once.
			info = info[:0]
			for _, w := range lower {
				info = append(info, wordInfoOf(w))
			}
			lineCtx := -1
			o := occurrence{d: d, ln: ln, words: words, subj: subj, lineCtx: &lineCtx}
			for i := range words {
				for n := 1; n <= maxLen && i+n <= len(words); n++ {
					if n > 1 && !joins[i+n-2] {
						break
					}
					ws := lower[i : i+n]
					o.i, o.n = i, n
					o.elig = n <= maxN && eligibleInfo(info[i:i+n])
					o.key, o.forced = "", false
					if len(extraFirst) > 0 && extraFirst[ws[0]] {
						o.key = strings.Join(ws, " ")
						_, o.forced = extra[o.key]
					}
					if !o.elig && !o.forced {
						continue
					}
					if o.key == "" {
						o.key = strings.Join(ws, " ")
					}
					fn(&o)
				}
			}
		}
	}
}

func scanCourse(g *group, wantHashes bool, extra map[string]string, extraFirst map[string]bool, maxLen int, prune bool) *courseScan {
	cs := &courseScan{}
	var hs map[uint64]struct{}
	if wantHashes {
		hs = map[uint64]struct{}{}
	}
	addHash := func(o *occurrence) {
		if hs != nil && o.elig {
			hs[hashKey(o.key)] = struct{}{}
		}
	}
	// In a view of several courses, a course that uses a great many terms
	// (a whole textbook) brings only its strongest: count first, then build
	// the full details only for the terms kept.
	var only map[string]bool
	if g.in && prune {
		type tally struct {
			count, heading  int
			defined, forced bool
		}
		counts := map[string]*tally{}
		walk(g, extra, extraFirst, maxLen, func(o *occurrence) {
			t := counts[o.key]
			if t == nil {
				t = &tally{}
				counts[o.key] = t
			}
			t.count++
			if o.ln.heading {
				t.heading++
			}
			if o.forced && !o.elig {
				t.forced = true
			}
			if !t.defined && o.i == o.subj {
				_, t.defined = definitionAfter(o.ln.text, o.words[o.i+o.n-1].end)
			}
		})
		hs = nil // done
		if len(counts) > pruneTo {
			type kv struct {
				k string
				w float64
			}
			all := make([]kv, 0, len(counts))
			only = map[string]bool{}
			for k, t := range counts {
				if t.forced {
					only[k] = true
					continue
				}
				w := float64(t.count) * (1 + 0.5*math.Min(float64(t.heading), 3))
				if t.defined {
					w *= 1.6
				}
				all = append(all, kv{k, w})
			}
			sort.Slice(all, func(i, j int) bool {
				if all[i].w != all[j].w {
					return all[i].w > all[j].w
				}
				return all[i].k < all[j].k
			})
			for _, x := range all[:min(pruneTo, len(all))] {
				only[x.k] = true
			}
		}
		if wantHashes {
			cs.hashes = hashList(counts)
		}
	}
	if !g.in {
		walk(g, extra, extraFirst, maxLen, addHash)
		cs.hashes = hashSet(hs)
		return cs
	}
	cs.scoped, cs.forced = map[string]*stats{}, map[string]bool{}
	walk(g, extra, extraFirst, maxLen, func(o *occurrence) {
		addHash(o)
		if only != nil && !only[o.key] {
			return
		}
		key, d, ln := o.key, o.d, o.ln
		if o.forced && !o.elig {
			cs.forced[key] = true
		}
		st := cs.scoped[key]
		if st == nil {
			st = &stats{n: o.n, casing: map[string]int{}, places: map[string]*place{}, courses: map[string]string{}}
			cs.scoped[key] = st
		}
		st.count++
		if d.course != "" {
			st.courses[g.ck] = d.course
		}
		st.casing[joinWords(o.words[o.i:o.i+o.n])]++
		if ln.heading {
			st.heading++
		}
		pk := d.typ + ":" + d.id
		p := st.places[pk]
		if p == nil {
			p = &place{typ: d.typ, id: d.id, title: d.title, pages: map[int]bool{}, pageCount: d.pageCount}
			st.places[pk] = p
			st.order = append(st.order, pk)
		}
		p.count++
		if d.page > 0 {
			p.pages[d.page] = true
		}
		// Context: prefer a definition, then a readable sentence.
		def, isDef := "", false
		if o.i == o.subj {
			def, isDef = definitionAfter(ln.text, o.words[o.i+o.n-1].end)
		}
		var score int
		if isDef {
			st.defined = true
			score = contextScore(ln.text, true, ln.heading)
		} else {
			if *o.lineCtx < 0 {
				*o.lineCtx = contextScore(ln.text, false, ln.heading)
			}
			score = *o.lineCtx
		}
		if score > st.ctx.score {
			src := &Place{Type: d.typ, ID: d.id, Title: d.title}
			if d.page > 0 {
				src.Pages = []int{d.page}
			}
			st.ctx = context{score: score, text: trimContext(ln.text, o.words[o.i].start), def: def, src: src}
		}
	})
	if hs != nil {
		cs.hashes = hashSet(hs)
	}
	return cs
}

func hashSet(hs map[uint64]struct{}) []uint64 {
	out := make([]uint64, 0, len(hs))
	for h := range hs {
		out = append(out, h)
	}
	return out
}

// hashList hashes the terms a course uses that the scan finds by itself.
func hashList[T any](counts map[string]T) []uint64 {
	out := make([]uint64, 0, len(counts))
	for k := range counts {
		if ws := strings.Fields(k); len(ws) <= maxN && eligible(ws) {
			out = append(out, hashKey(k))
		}
	}
	return out
}

// mergeStats adds one course's numbers for a term to another's.
func mergeStats(dst, src *stats) {
	for form, n := range src.casing {
		dst.casing[form] += n
	}
	mergeUses(dst, src)
}

// cloneUses copies what mergeUses changes, so a shared scan isn't altered.
func cloneUses(st *stats) *stats {
	c := *st
	c.courses = make(map[string]string, len(st.courses))
	for k, v := range st.courses {
		c.courses[k] = v
	}
	c.places = make(map[string]*place, len(st.places))
	for k, p := range st.places {
		cp := *p
		cp.pages = make(map[int]bool, len(p.pages))
		for pg := range p.pages {
			cp.pages[pg] = true
		}
		c.places[k] = &cp
	}
	c.order = append([]string(nil), st.order...)
	return &c
}

// mergeUses adds where and how often a term is used (not its spellings:
// a plural folded into its singular keeps the singular's spelling).
func mergeUses(dst, src *stats) {
	dst.count += src.count
	dst.heading += src.heading
	dst.defined = dst.defined || src.defined
	if src.ctx.score > dst.ctx.score {
		dst.ctx = src.ctx
	}
	for k, c := range src.courses {
		dst.courses[k] = c
	}
	for _, pk := range src.order {
		if tp := dst.places[pk]; tp != nil {
			tp.count += src.places[pk].count
			for pg := range src.places[pk].pages {
				tp.pages[pg] = true
			}
			continue
		}
		dst.places[pk] = src.places[pk]
		dst.order = append(dst.order, pk)
	}
}

// Sort orders terms: "common" by count, anything else by importance.
func Sort(terms []Term, by string) {
	sort.SliceStable(terms, func(i, j int) bool {
		a, b := terms[i], terms[j]
		if by == "common" && a.Count != b.Count {
			return a.Count > b.Count
		}
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		return a.Key < b.Key
	})
}

// Key normalises a term for storage and matching.
func Key(s string) string {
	var parts []string
	for _, w := range tokenize(s) {
		parts = append(parts, strings.ToLower(w.text))
	}
	return strings.Join(parts, " ")
}

// ---------------------------------------------------------------------------

func buildDocs(notes []store.Note, slides []store.Slide) []doc {
	var docs []doc
	for _, n := range notes {
		d := doc{typ: "note", id: n.ID, title: n.Title, course: n.Course}
		d.lines = append(d.lines, line{text: n.Title, heading: true})
		for _, l := range splitLines(n.Body) {
			h := strings.HasPrefix(strings.TrimSpace(l), "#")
			d.lines = append(d.lines, line{text: strings.TrimLeft(strings.TrimSpace(l), "# "), heading: h})
		}
		docs = append(docs, d)
	}
	for _, s := range slides {
		for i, pg := range s.Pages {
			d := doc{typ: "slide", id: s.ID, title: s.Title, course: s.Course, page: i + 1, pageCount: len(s.Pages)}
			if i == 0 {
				d.lines = append(d.lines, line{text: s.Title, heading: true})
			}
			first := true
			for _, l := range splitLines(pg) {
				d.lines = append(d.lines, line{text: l, heading: first}) // a slide's first line is its title
				first = false
			}
			docs = append(docs, d)
		}
	}
	return docs
}

// splitLines splits text into lines, then lines into sentences.
func splitLines(text string) []string {
	var out []string
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), "•●○■▪◦*-–—·>"))
		if l == "" {
			continue
		}
		start := 0
		rs := []rune(l)
		for i := 0; i < len(rs); i++ {
			if (rs[i] == '.' || rs[i] == '!' || rs[i] == '?') && i+1 < len(rs) && rs[i+1] == ' ' && i+2 < len(rs) && unicode.IsUpper(rs[i+2]) {
				out = append(out, strings.TrimSpace(string(rs[start:i+1])))
				start = i + 1
			}
		}
		if s := strings.TrimSpace(string(rs[start:])); s != "" {
			out = append(out, s)
		}
	}
	return out
}

type word struct {
	text       string
	start, end int // byte offsets in the line
}

func tokenize(s string) []word {
	var out []word
	start := -1
	for i, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if start < 0 {
				start = i
			}
			continue
		}
		if start >= 0 {
			out = append(out, word{s[start:i], start, i})
			start = -1
		}
	}
	if start >= 0 {
		out = append(out, word{s[start:], start, len(s)})
	}
	return out
}

func joinWords(ws []word) string {
	parts := make([]string, len(ws))
	for i, w := range ws {
		parts[i] = w.text
	}
	return strings.Join(parts, " ")
}

func hasLetter(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) {
			return true
		}
	}
	return false
}

// eligible: no stopword at either end, edges contain letters, single words
// at least 3 letters long.
func eligible(ws []string) bool {
	first, last := ws[0], ws[len(ws)-1]
	if stop[first] || stop[last] || !hasLetter(first) || !hasLetter(last) {
		return false
	}
	if len(ws) == 1 && len([]rune(first)) < 3 {
		return false
	}
	if filler[first] && filler[last] { // also covers a lone filler word
		return false
	}
	for k, w := range ws {
		if len([]rune(w)) < 2 && !unicode.IsDigit([]rune(w)[0]) {
			return false
		}
		// "principles of computer", "computer to upload": a stopword inside
		// a phrase almost always means it's a fragment of a sentence or title.
		if k > 0 && k < len(ws)-1 && stop[w] {
			return false
		}
	}
	return true
}

// wordInfo is what eligible looks at in one word.
type wordInfo struct {
	stop, filler, letter bool
	runes                int
	digitFirst           bool
}

func wordInfoOf(w string) wordInfo {
	r, _ := utf8.DecodeRuneInString(w)
	return wordInfo{stop: stop[w], filler: filler[w], letter: hasLetter(w), runes: utf8.RuneCountInString(w), digitFirst: unicode.IsDigit(r)}
}

// eligibleInfo is eligible for words already looked up (same rules).
func eligibleInfo(ws []wordInfo) bool {
	first, last := ws[0], ws[len(ws)-1]
	if first.stop || last.stop || !first.letter || !last.letter {
		return false
	}
	if len(ws) == 1 && first.runes < 3 {
		return false
	}
	if first.filler && last.filler {
		return false
	}
	for k, w := range ws {
		if w.runes < 2 && !w.digitFirst {
			return false
		}
		if k > 0 && k < len(ws)-1 && w.stop {
			return false
		}
	}
	return true
}

// keep decides whether a detected candidate is worth listing.
func keep(st *stats) bool {
	if st.count < 2 && !st.defined {
		return false
	}
	// Boilerplate: repeated on most pages of a single deck (footers, headers).
	if len(st.places) == 1 && st.count >= 5 {
		for _, p := range st.places {
			if p.pageCount >= 5 && float64(len(p.pages)) >= 0.8*float64(p.pageCount) {
				return false
			}
		}
	}
	return true
}

// definitionAfter reports whether the text after a term reads like a
// definition ("X is ...", "X: ...", "X - ...", "X refers to ...") and returns
// the defining part. Quoted lines (book titles) and short subtitles
// ("Computer Systems: A Programmer's Perspective") don't count.
func definitionAfter(text string, end int) (string, bool) {
	if t := strings.TrimSpace(text); t == "" || strings.ContainsRune("\"“”'‘(", []rune(t)[0]) {
		return "", false
	}
	rest := strings.TrimSpace(text[end:])
	lower := strings.ToLower(rest)
	for _, p := range []string{":", "- ", "– ", "— ", "= ", "is ", "are ", "refers to ", "means ", "describes ", "stands for "} {
		if !strings.HasPrefix(lower, p) {
			continue
		}
		def := strings.TrimSpace(rest[len(p):])
		words := strings.Fields(def)
		if len(words) < 4 {
			return "", false
		}
		// A subtitle is Title Cased: most words capitalised.
		caps := 0
		for _, w := range words {
			if r := []rune(w)[0]; unicode.IsUpper(r) {
				caps++
			}
		}
		if caps*2 > len(words) {
			return "", false
		}
		if p == "is " || p == "are " {
			def = rest // "is a lock that…" reads better whole
		}
		return trimContext(def, 0), true
	}
	return "", false
}

func courseList(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for _, c := range m {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

func contextScore(text string, isDef, heading bool) int {
	n := len([]rune(text))
	switch {
	case isDef:
		return 3
	case !heading && n >= 25 && n <= 300:
		return 2
	default:
		return 1
	}
}

func trimContext(text string, at int) string {
	const max = 240
	if len([]rune(text)) <= max {
		return text
	}
	start := at - 60
	if start < 0 {
		start = 0
	}
	rs := []rune(text[start:])
	if len(rs) > max {
		rs = rs[:max]
	}
	s := strings.TrimSpace(string(rs))
	if start > 0 {
		s = "…" + s
	}
	return s + "…"
}

// displayForm picks how to show a term: lower case if that's common,
// otherwise its most frequent spelling (keeps "CPU", "Linux").
func displayForm(casing map[string]int) string {
	total, best, bestN := 0, "", -1
	for form, n := range casing {
		total += n
		if n > bestN || (n == bestN && form < best) {
			best, bestN = form, n
		}
	}
	low := strings.ToLower(best)
	if casing[low]*4 >= total {
		return low
	}
	return best
}

func places(st *stats) []Place {
	out := make([]Place, 0, len(st.order))
	for _, k := range st.order {
		p := st.places[k]
		pl := Place{Type: p.typ, ID: p.id, Title: p.title, Count: p.count}
		for pg := range p.pages {
			pl.Pages = append(pl.Pages, pg)
		}
		sort.Ints(pl.Pages)
		out = append(out, pl)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Count > out[j].Count })
	if len(out) > 8 {
		out = out[:8]
	}
	return out
}

// singulars returns possible singular forms of a plural word, most likely first.
func singulars(w string) []string {
	if len(w) < 4 || !strings.HasSuffix(w, "s") || strings.HasSuffix(w, "ss") ||
		strings.HasSuffix(w, "us") || strings.HasSuffix(w, "is") {
		return nil
	}
	var out []string
	if strings.HasSuffix(w, "ies") {
		out = append(out, w[:len(w)-3]+"y")
	}
	out = append(out, w[:len(w)-1])
	if strings.HasSuffix(w, "es") {
		out = append(out, w[:len(w)-2])
	}
	return out
}

// mergePlurals folds "processes" into "process", "file descriptors" into
// "file descriptor", when the singular form also appears.
func mergePlurals(scoped map[string]*stats, df map[string]int, extra map[string]string) {
	for key, st := range scoped {
		if _, starred := extra[key]; starred {
			continue
		}
		ws := strings.Fields(key)
		last := ws[len(ws)-1]
		for _, sing := range singulars(last) {
			ws[len(ws)-1] = sing
			tk := strings.Join(ws, " ")
			target := scoped[tk]
			if target == nil {
				continue
			}
			target = cloneUses(target)
			scoped[tk] = target
			mergeUses(target, st)
			df[tk] = max(df[tk], df[key])
			delete(scoped, key)
			break
		}
	}
}

// dropSubsumed removes a term when longer terms containing it account for
// most of its uses ("descriptor" when "file descriptor" covers it).
func dropSubsumed(terms []Term, extra map[string]string) []Term {
	byKey := map[string]*Term{}
	for i := range terms {
		byKey[terms[i].Key] = &terms[i]
	}
	covered := map[string]int{} // uses of a term that are inside longer terms
	best := map[string]int{}    // the most frequent single longer term containing it
	for _, t := range terms {
		ws := strings.Fields(t.Key)
		seen := map[string]bool{}
		for n := 1; n < len(ws); n++ {
			for i := 0; i+n <= len(ws); i++ {
				sub := strings.Join(ws[i:i+n], " ")
				if _, ok := byKey[sub]; ok && !seen[sub] {
					seen[sub] = true
					covered[sub] += t.Count
					if t.Count > best[sub] {
						best[sub] = t.Count
					}
				}
			}
		}
	}
	drop := map[string]bool{}
	for k, t := range byKey {
		c := float64(t.Count)
		if c <= 1.25*float64(best[k]) || c <= float64(covered[k]) {
			drop[k] = true
		}
	}
	out := terms[:0]
	for _, t := range terms {
		if _, forced := extra[t.Key]; !drop[t.Key] || forced {
			out = append(out, t)
		}
	}
	return out
}
