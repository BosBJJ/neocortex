// Command stress fills a running Neocortex server with many years of a
// student's notes, slides and vocab through the HTTP API, checks that every
// feature still gives the right answers, and reports how response times and
// memory change as the account grows.
//
//	./bin/note-keeper -addr 127.0.0.1:8790 -data .gocache/tmp/stress-data &
//	go run ./tools/stress -base http://127.0.0.1:8790 -pid <server pid> -book big.pdf
//	(add -scale 0.02 for a quick run; -finish user:password to finish an account quickly)
package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"math/rand"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	base     = flag.String("base", "http://127.0.0.1:8790", "server URL")
	base2    = flag.String("base2", "", "second, empty server for the restore test")
	pid      = flag.Int("pid", 0, "server process id (for memory readings)")
	dataDir  = flag.String("data", "", "server data directory (for disk usage)")
	bookPath = flag.String("book", "", "the big file to upload many times")
	scale    = flag.Float64("scale", 1, "1 = 8 years × 3 of a student")
	books    = flag.Int("books", 300, "times to upload the big file (before scale)")
	workers  = flag.Int("workers", 4, "parallel uploads")
	outPath  = flag.String("out", "stress-report.md", "report file")
	backupTo = flag.String("backupfile", "", "where to save the backup during the test")
	timeUser = flag.String("timeonly", "", "only time an existing account: username:password")
	finUser  = flag.String("finish", "", "finish an existing account quickly (few actions, all checks): username:password")
)

const password = "stress test password 1"

var report strings.Builder
var failures []string

func logf(format string, a ...any) {
	line := fmt.Sprintf(format, a...)
	log.Print(line)
	report.WriteString(line + "\n")
}

func fail(format string, a ...any) {
	msg := fmt.Sprintf(format, a...)
	failures = append(failures, msg)
	log.Print("FAIL: " + msg)
}

// ---------------------------------------------------------------------------
// HTTP

type client struct {
	base string
	http *http.Client
}

func newClient(b string) *client {
	jar, _ := cookiejar.New(nil)
	return &client{base: b, http: &http.Client{Jar: jar, Timeout: 30 * time.Minute}}
}

func (c *client) do(method, path string, body any, ctype string) (int, []byte, time.Duration) {
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case []byte:
		rd = bytes.NewReader(b)
	case io.Reader:
		rd = b
	default:
		j, _ := json.Marshal(b)
		rd, ctype = bytes.NewReader(j), "application/json"
	}
	req, _ := http.NewRequest(method, c.base+path, rd)
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	req.Header.Set("X-NoteKeeper", "1")
	t := time.Now()
	res, err := c.http.Do(req)
	if err != nil {
		fail("%s %s: %v", method, path, err)
		return 0, nil, time.Since(t)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	return res.StatusCode, data, time.Since(t)
}

func (c *client) must(status int, method, path string, body any, out any) time.Duration {
	got, data, d := c.do(method, path, body, "")
	if got != status {
		fail("%s %s: got %d want %d: %.200s", method, path, got, status, data)
	} else if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			fail("%s %s: bad JSON: %v", method, path, err)
		}
	}
	return d
}

func (c *client) upload(filename string, file []byte, fields map[string]string) (int, []byte, time.Duration) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for k, v := range fields {
		w.WriteField(k, v)
	}
	fw, _ := w.CreateFormFile("file", filename)
	fw.Write(file)
	w.Close()
	return c.do("POST", "/api/slides", buf.Bytes(), w.FormDataContentType())
}

// ---------------------------------------------------------------------------
// Made-up but realistic course material

var subjects = []string{"Biology", "Chemistry", "Physics", "Mathematics", "Computer Science", "History", "Economics",
	"Psychology", "Sociology", "Philosophy", "English Literature", "Political Science", "Statistics", "Business",
	"Marketing", "Accounting", "Nursing", "Anatomy", "Geology", "Astronomy", "Linguistics", "Music Theory", "Art History", "Law"}

var wordBank = strings.Fields(`
cell membrane enzyme protein receptor ligand mitosis meiosis chromosome allele genotype phenotype osmosis diffusion
gradient catalyst equilibrium isotope molecule polymer oxidation reduction titration buffer entropy enthalpy kinetic
potential momentum velocity acceleration torque friction inertia wavelength frequency amplitude resonance quantum
photon electron nucleus integral derivative matrix vector eigenvalue manifold topology theorem lemma proof sequence
series convergence limit function algorithm recursion pointer compiler kernel thread mutex semaphore deadlock cache
latency bandwidth protocol socket packet router encryption hashing database index transaction schema query empire
revolution treaty dynasty colonialism nationalism federalism constitution parliament monarchy feudalism reformation
renaissance enlightenment inflation deflation elasticity monopoly oligopoly tariff subsidy equilibrium recession
liquidity dividend portfolio arbitrage cognition perception memory conditioning reinforcement attachment heuristic
bias schema identity socialization stratification deviance norm institution ethics virtue utilitarianism ontology
epistemology metaphysics syllogism fallacy metaphor allegory sonnet narrative protagonist irony satire stanza rhetoric
sovereignty legislature judiciary jurisdiction precedent tort contract liability negligence plaintiff variance
regression correlation hypothesis sampling distribution probability median quartile outlier branding segmentation
positioning revenue margin ledger accrual depreciation amortization audit dosage triage pathology anatomy artery
vein ventricle neuron synapse cortex hormone sediment magma tectonics erosion mineral galaxy nebula supernova orbit
gravity telescope phoneme morpheme syntax semantics pragmatics dialect harmony cadence chord tempo counterpoint fresco
baroque impressionism perspective chiaroscuro`)

var fillers = strings.Fields(`the a is of and to in that for it as with was on are by this be from at or an which can
when we also not they have one more these other into its how their most each than then them so some only may very
because between during through about after before under over while where both such`)

type course struct {
	name, subject string
	terms         []string
	year, term    int
}

func makeCourses(rng *rand.Rand, n int) []course {
	var out []course
	used := map[string]bool{}
	for i := 0; i < n; i++ {
		subj := subjects[i%len(subjects)]
		code := strings.ToUpper(strings.ReplaceAll(subj, " ", ""))
		code = code[:min(4, len(code))]
		var name string
		for {
			name = fmt.Sprintf("%s %d", code, 100+rng.Intn(400))
			if !used[name] {
				break
			}
		}
		used[name] = true
		terms := make([]string, 25)
		for j := range terms {
			terms[j] = wordBank[rng.Intn(len(wordBank))]
			if rng.Intn(3) == 0 {
				terms[j] += " " + wordBank[rng.Intn(len(wordBank))]
			}
		}
		out = append(out, course{name: name, subject: subj, terms: terms, year: 2019 + i*8/n, term: i % 3})
	}
	return out
}

func sentence(rng *rand.Rand, c course) string {
	var w []string
	n := 8 + rng.Intn(12)
	for i := 0; i < n; i++ {
		switch rng.Intn(4) {
		case 0:
			w = append(w, c.terms[rng.Intn(len(c.terms))])
		case 1:
			w = append(w, wordBank[rng.Intn(len(wordBank))])
		default:
			w = append(w, fillers[rng.Intn(len(fillers))])
		}
	}
	s := strings.Join(w, " ")
	return strings.ToUpper(s[:1]) + s[1:] + "."
}

func noteBody(rng *rand.Rand, c course, marker string) string {
	var b strings.Builder
	paras := 3 + rng.Intn(6)
	for p := 0; p < paras; p++ {
		if rng.Intn(3) == 0 {
			fmt.Fprintf(&b, "## %s\n\n", strings.Title(c.terms[rng.Intn(len(c.terms))]))
		}
		for s := 0; s < 3+rng.Intn(5); s++ {
			b.WriteString(sentence(rng, c) + " ")
		}
		b.WriteString("\n\n")
		if rng.Intn(2) == 0 {
			t := c.terms[rng.Intn(len(c.terms))]
			fmt.Fprintf(&b, "%s: %s\n\n", strings.Title(t), strings.TrimSuffix(sentence(rng, c), "."))
		}
		if rng.Intn(4) == 0 {
			fmt.Fprintf(&b, "- %s\n- %s\n- %s\n\n", sentence(rng, c), sentence(rng, c), sentence(rng, c))
		}
	}
	fmt.Fprintf(&b, "Ref %s\n", marker)
	return b.String()
}

func classDate(rng *rand.Rand, c course) string {
	month := []int{1, 5, 8}[c.term] + rng.Intn(4)
	return fmt.Sprintf("%d-%02d-%02d", c.year, month, 1+rng.Intn(28))
}

func makePDF(pages []string) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	n := len(pages)
	offs := make([]int, 3+2*n+1)
	obj := func(i int, s string) { offs[i] = b.Len(); fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i, s) }
	kids := make([]string, n)
	for i := range pages {
		kids[i] = fmt.Sprintf("%d 0 R", 4+2*i)
	}
	obj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	obj(2, fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), n))
	obj(3, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	for i, p := range pages {
		var cs strings.Builder
		cs.WriteString("BT /F1 11 Tf 50 750 Td 14 TL\n")
		for _, line := range wrap(p, 90) {
			fmt.Fprintf(&cs, "(%s) Tj T*\n", strings.NewReplacer(`\`, `\\`, "(", `\(`, ")", `\)`).Replace(line))
		}
		cs.WriteString("ET")
		obj(4+2*i, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", 5+2*i))
		obj(5+2*i, fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", cs.Len(), cs.String()))
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(offs))
	for _, o := range offs[1:] {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offs), xref)
	return b.Bytes()
}

func makePPTX(slides []string) []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for i, s := range slides {
		w, _ := zw.Create(fmt.Sprintf("ppt/slides/slide%d.xml", i+1))
		var paras strings.Builder
		for _, line := range wrap(s, 90) {
			fmt.Fprintf(&paras, "<a:p><a:r><a:t>%s</a:t></a:r></a:p>", xmlEsc(line))
		}
		fmt.Fprintf(w, `<?xml version="1.0"?><p:sld xmlns:p="p" xmlns:a="a"><p:cSld><p:spTree><p:sp><p:txBody>%s</p:txBody></p:sp></p:spTree></p:cSld></p:sld>`, paras.String())
	}
	zw.Close()
	return buf.Bytes()
}

func xmlEsc(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

func wrap(s string, width int) []string {
	var lines []string
	var cur strings.Builder
	for _, w := range strings.Fields(s) {
		if cur.Len()+len(w)+1 > width && cur.Len() > 0 {
			lines = append(lines, cur.String())
			cur.Reset()
		}
		if cur.Len() > 0 {
			cur.WriteByte(' ')
		}
		cur.WriteString(w)
	}
	if cur.Len() > 0 {
		lines = append(lines, cur.String())
	}
	return lines
}

// ---------------------------------------------------------------------------
// Measuring

type sample struct {
	name string
	ds   []time.Duration
	size int
}

func (s sample) stats() (time.Duration, time.Duration) {
	ds := append([]time.Duration(nil), s.ds...)
	sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
	return ds[len(ds)/2], ds[len(ds)-1]
}

func rssMB() float64 {
	if *pid == 0 {
		return 0
	}
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", *pid))
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "VmRSS:") {
			var kb float64
			fmt.Sscanf(strings.TrimSpace(strings.TrimPrefix(line, "VmRSS:")), "%f", &kb)
			return kb / 1024
		}
	}
	return 0
}

func diskMB() float64 {
	if *dataDir == "" {
		return 0
	}
	var total int64
	filepath.Walk(*dataDir, func(_ string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			total += info.Size()
		}
		return nil
	})
	return float64(total) / (1 << 20)
}

type world struct {
	slideTotal int // slide decks on the account, when w.decks holds only a sample
	c          *client
	rng        *rand.Rand
	courses    []course
	notes      []noteRef
	decks      []deckRef
	bookIDs    []string
	username   string
	recovery   string
	pw         string
	mu         sync.Mutex
	marks      map[string]string // search marker -> note id
}

type noteRef struct{ id, course, marker string }
type deckRef struct {
	id, course, marker string
	page, pages        int
}

func (w *world) bench(label string) {
	c := w.c
	ci := w.courses[len(w.courses)/2]
	cq := url.QueryEscape(ci.name)
	sq := url.QueryEscape(ci.subject)
	var mark, deckMark string
	if len(w.notes) > 0 {
		mark = w.notes[len(w.notes)/3].marker
	}
	if len(w.decks) > 0 {
		deckMark = w.decks[len(w.decks)/3].marker
	}
	gets := []struct{ name, path string }{
		{"me", "/api/me"},
		{"courses list", "/api/courses"},
		{"subjects list", "/api/subjects"},
		{"all notes (full text)", "/api/notes"},
		{"all notes (library list)", "/api/notes?brief=1"},
		{"tab counts", "/api/counts"},
		{"one class's notes", "/api/notes?course=" + cq},
		{"one subject's notes", "/api/notes?subject=" + sq},
		{"all slides", "/api/slides"},
		{"one class's slides", "/api/slides?course=" + cq},
		{"slide notes list", "/api/slide-notes"},
		{"search: common word", "/api/search?q=equilibrium"},
		{"search: exact note marker", "/api/search?q=" + mark},
		{"search: deck marker", "/api/search?q=" + deckMark},
		{"search: book word (goroutine)", "/api/search?q=goroutine"},
		{"search: phrase", "/api/search?q=" + url.QueryEscape(`"data race"`)},
		{"search: one class", "/api/search?q=enzyme&course=" + cq},
		{"search: date words", "/api/search?q=" + url.QueryEscape("enzyme oct 2022")},
		{"vocab: all classes", "/api/vocab"},
		{"vocab: one class", "/api/vocab?course=" + cq},
		{"vocab: one subject", "/api/vocab?subject=" + sq},
		{"flashcards: starred", "/api/flashcards"},
		{"flashcards: all, one class", "/api/flashcards?set=all&course=" + cq},
	}
	if len(w.bookIDs) > 0 {
		gets = append(gets, struct{ name, path string }{"book: one page range", "/api/slides/" + w.bookIDs[0] + "/file"})
	}
	var rows []sample
	for _, g := range gets {
		s := sample{name: g.name}
		for i := 0; i < 3; i++ {
			req, _ := http.NewRequest("GET", c.base+g.path, nil)
			req.Header.Set("X-NoteKeeper", "1")
			if strings.HasSuffix(g.path, "/file") {
				req.Header.Set("Range", "bytes=4000000-4199999")
			}
			t := time.Now()
			res, err := c.http.Do(req)
			if err != nil {
				fail("%s: %v", g.name, err)
				break
			}
			n, _ := io.Copy(io.Discard, res.Body)
			res.Body.Close()
			s.ds = append(s.ds, time.Since(t))
			s.size = int(n)
			if res.StatusCode/100 != 2 {
				fail("%s: status %d", g.name, res.StatusCode)
			}
		}
		if len(s.ds) > 0 {
			rows = append(rows, s)
		}
	}
	// Writes
	save := sample{name: "save a new note"}
	edit := sample{name: "edit a note"}
	for i := 0; i < 3; i++ {
		var n struct{ ID string }
		save.ds = append(save.ds, c.must(200, "POST", "/api/notes", map[string]any{"title": "Bench", "course": ci.name, "body": noteBody(w.rng, ci, "bench")}, &n))
		edit.ds = append(edit.ds, c.must(200, "PUT", "/api/notes/"+n.ID, map[string]any{"title": "Bench edited", "course": ci.name, "body": "short"}, nil))
		c.must(204, "DELETE", "/api/notes/"+n.ID, nil, nil)
	}
	rows = append(rows, save, edit)

	logf("\n### %s\n", label)
	logf("Server memory %.0f MB, data on disk %.0f MB, %d notes, %d slide decks (%d copies of the book)\n",
		rssMB(), diskMB(), len(w.notes), len(w.decks)+len(w.bookIDs), len(w.bookIDs))
	logf("| Action | median | slowest | response |")
	logf("|---|---:|---:|---:|")
	for _, r := range rows {
		med, max := r.stats()
		logf("| %s | %s | %s | %s |", r.name, ms(med), ms(max), kb(r.size))
	}
}

func ms(d time.Duration) string {
	if d < 10*time.Millisecond {
		return fmt.Sprintf("%.1f ms", float64(d.Microseconds())/1000)
	}
	if d < 10*time.Second {
		return fmt.Sprintf("%d ms", d.Milliseconds())
	}
	return fmt.Sprintf("%.1f s", d.Seconds())
}

func kb(n int) string {
	switch {
	case n == 0:
		return "–"
	case n < 1<<20:
		return fmt.Sprintf("%d KB", (n+1023)/1024)
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
}

// ---------------------------------------------------------------------------
// Load phases

func (w *world) addNotes(count int) {
	t0 := time.Now()
	var slow time.Duration
	var sum time.Duration
	jobs := make(chan int)
	var wg sync.WaitGroup
	var done atomic.Int64
	start := len(w.notes)
	for k := 0; k < *workers; k++ {
		wg.Add(1)
		go func(seed int64) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(seed))
			for i := range jobs {
				c := w.courses[i%len(w.courses)]
				marker := fmt.Sprintf("qz%06dn", start+i)
				body := map[string]any{"title": fmt.Sprintf("%s lecture %d: %s", c.name, i/len(w.courses)+1, strings.Title(c.terms[rng.Intn(len(c.terms))])),
					"course": c.name, "tags": []string{"lecture", fmt.Sprintf("week%d", 1+rng.Intn(15))},
					"body": noteBody(rng, c, marker), "class_date": classDate(rng, c)}
				switch i % 40 { // a few attached to a whole subject, a few unlisted
				case 7:
					body["course"], body["subject"] = "", c.subject
				case 13:
					body["course"] = ""
				}
				var n struct{ ID string }
				d := w.c.must(200, "POST", "/api/notes", body, &n)
				w.mu.Lock()
				w.notes = append(w.notes, noteRef{n.ID, c.name, marker})
				sum += d
				if d > slow {
					slow = d
				}
				w.mu.Unlock()
				if x := done.Add(1); x%1000 == 0 {
					log.Printf("  notes: %d/%d (last avg %s)", x, count, ms(sum/time.Duration(x)))
				}
			}
		}(int64(start + k))
	}
	for i := 0; i < count; i++ {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	logf("Added %d notes in %s (average %s per save, slowest %s)", count, ms(time.Since(t0)), ms(sum/time.Duration(count)), ms(slow))
}

func (w *world) addDecks(count int) {
	t0 := time.Now()
	jobs := make(chan int)
	var wg sync.WaitGroup
	var sum, slow time.Duration
	start := len(w.decks)
	for k := 0; k < *workers; k++ {
		wg.Add(1)
		go func(seed int64) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(seed))
			for i := range jobs {
				c := w.courses[i%len(w.courses)]
				n := 12 + rng.Intn(30)
				pages := make([]string, n)
				for p := range pages {
					var s strings.Builder
					s.WriteString(strings.Title(c.terms[rng.Intn(len(c.terms))]) + " ")
					for k := 0; k < 4+rng.Intn(6); k++ {
						s.WriteString(sentence(rng, c) + " ")
					}
					pages[p] = s.String()
				}
				marker := fmt.Sprintf("qz%06ds", start+i)
				mp := rng.Intn(n)
				pages[mp] += " " + marker
				var file []byte
				name := fmt.Sprintf("%s-lecture-%02d", strings.ReplaceAll(c.name, " ", ""), i/len(w.courses)+1)
				if i%3 == 0 {
					file, name = makePPTX(pages), name+".pptx"
				} else {
					file, name = makePDF(pages), name+".pdf"
				}
				st, data, d := w.c.upload(name, file, map[string]string{"course": c.name, "class_date": classDate(rng, c)})
				if st != 201 {
					fail("upload %s: %d %.200s", name, st, data)
					continue
				}
				var out struct {
					ID        string `json:"id"`
					PageCount int    `json:"page_count"`
				}
				json.Unmarshal(data, &out)
				if out.PageCount != n {
					fail("upload %s: %d pages, want %d", name, out.PageCount, n)
				}
				w.mu.Lock()
				w.decks = append(w.decks, deckRef{out.ID, c.name, marker, mp + 1, n})
				sum += d
				if d > slow {
					slow = d
				}
				if len(w.decks)%500 == 0 {
					log.Printf("  decks: %d", len(w.decks))
				}
				w.mu.Unlock()
			}
		}(int64(1e6 + start + k))
	}
	for i := 0; i < count; i++ {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	logf("Uploaded %d lecture decks in %s (average %s, slowest %s)", count, ms(time.Since(t0)), ms(sum/time.Duration(max(count, 1))), ms(slow))
}

func (w *world) addBooks(book []byte, count int) {
	t0 := time.Now()
	jobs := make(chan int)
	var wg sync.WaitGroup
	var times []time.Duration
	for k := 0; k < *workers; k++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				c := w.courses[(i*7)%len(w.courses)]
				st, data, d := w.c.upload(filepath.Base(*bookPath), book, map[string]string{"course": c.name})
				if st != 201 {
					fail("book upload %d: %d %.200s", i, st, data)
					continue
				}
				var out struct {
					ID string `json:"id"`
				}
				json.Unmarshal(data, &out)
				w.mu.Lock()
				w.bookIDs = append(w.bookIDs, out.ID)
				times = append(times, d)
				if len(w.bookIDs)%25 == 0 {
					log.Printf("  book copies: %d/%d (this one %s, memory %.0f MB)", len(w.bookIDs), count, ms(d), rssMB())
				}
				w.mu.Unlock()
			}
		}()
	}
	for i := 0; i < count; i++ {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	if len(times) == 0 {
		return
	}
	first := sample{ds: times[:min(len(times), 10)]}
	last := sample{ds: times[max(0, len(times)-10):]}
	fm, _ := first.stats()
	lm, _ := last.stats()
	logf("Uploaded the %.1f MB book %d times in %s (first uploads %s each, last uploads %s each, with %d at once)",
		float64(len(book))/(1<<20), len(times), ms(time.Since(t0)), ms(fm), ms(lm), *workers)
}

func (w *world) addVocab(custom, starred int) {
	t0 := time.Now()
	for i := 0; i < custom; i++ {
		c := w.courses[i%len(w.courses)]
		term := fmt.Sprintf("%s %s %d", wordBank[w.rng.Intn(len(wordBank))], wordBank[w.rng.Intn(len(wordBank))], i)
		w.c.must(200, "PUT", "/api/vocab/term", map[string]any{"course": c.name, "term": term, "add": true,
			"definition": strings.TrimSuffix(sentence(w.rng, c), ".")}, nil)
	}
	logf("Added %d custom vocab words with definitions in %s", custom, ms(time.Since(t0)))
	// Star and define auto-found terms, hide some, as a student would.
	t0 = time.Now()
	n := 0
	for _, c := range w.courses {
		if n >= starred {
			break
		}
		var v struct {
			Terms []struct{ Key, Term string }
		}
		w.c.must(200, "GET", "/api/vocab?course="+url.QueryEscape(c.name), nil, &v)
		for j, t := range v.Terms {
			if j >= 20 || n >= starred {
				break
			}
			ch := map[string]any{"course": c.name, "term": t.Term}
			switch j % 5 {
			case 4:
				ch["hidden"] = true
			case 3:
				ch["starred"], ch["definition"] = true, "my own words for "+t.Term
			default:
				ch["starred"] = true
			}
			w.c.must(200, "PUT", "/api/vocab/term", ch, nil)
			n++
		}
	}
	logf("Starred / defined / hid %d found vocab terms in %s", n, ms(time.Since(t0)))
}

func (w *world) addPageNotes(count int) {
	t0 := time.Now()
	for i := 0; i < count && len(w.decks) > 0; i++ {
		d := w.decks[w.rng.Intn(len(w.decks))]
		p := 1 + w.rng.Intn(d.pages)
		w.c.must(200, "PUT", fmt.Sprintf("/api/slides/%s/notes/%d", d.id, p), map[string]string{"text": fmt.Sprintf("remember this for the exam pn%06d", i)}, nil)
	}
	// On some book pages too.
	for i := 0; i < count/10 && len(w.bookIDs) > 0; i++ {
		w.c.must(200, "PUT", fmt.Sprintf("/api/slides/%s/notes/%d", w.bookIDs[w.rng.Intn(len(w.bookIDs))], 1+w.rng.Intn(100)),
			map[string]string{"text": "book margin note"}, nil)
	}
	logf("Added %d notes on slide pages in %s", count+count/10, ms(time.Since(t0)))
}

func (w *world) reviewCards(count int) {
	t0 := time.Now()
	var cards struct {
		Cards []struct{ Key, Term string }
	}
	w.c.must(200, "GET", "/api/flashcards?set=all", nil, &cards)
	if len(cards.Cards) == 0 {
		fail("no flashcards at all")
		return
	}
	for i := 0; i < count; i++ {
		cd := cards.Cards[w.rng.Intn(len(cards.Cards))]
		w.c.must(200, "POST", "/api/flashcards/review", map[string]any{"term": cd.Key, "got": w.rng.Intn(4) != 0}, nil)
	}
	logf("Reviewed %d flashcards (deck of %d) in %s", count, len(cards.Cards), ms(time.Since(t0)))
}

func (w *world) setSubjects() {
	t0 := time.Now()
	for _, c := range w.courses {
		w.c.must(200, "PUT", "/api/courses/subject", map[string]string{"course": c.name, "subject": c.subject}, nil)
	}
	logf("Gave %d classes their subject in %s", len(w.courses), ms(time.Since(t0)))
}

func (w *world) churn(edits, deletes int) {
	t0 := time.Now()
	for i := 0; i < edits; i++ {
		n := w.notes[w.rng.Intn(len(w.notes))]
		var got map[string]any
		w.c.must(200, "GET", "/api/notes/"+n.id, nil, &got)
		got["body"] = fmt.Sprint(got["body"]) + "\n\nAdded later: " + sentence(w.rng, w.courses[0])
		w.c.must(200, "PUT", "/api/notes/"+n.id, got, nil)
	}
	for i := 0; i < deletes; i++ {
		k := w.rng.Intn(len(w.notes))
		w.c.must(204, "DELETE", "/api/notes/"+w.notes[k].id, nil, nil)
		w.notes = append(w.notes[:k], w.notes[k+1:]...)
	}
	for i := 0; i < deletes/2 && len(w.decks) > 0; i++ {
		k := w.rng.Intn(len(w.decks))
		w.c.must(204, "DELETE", "/api/slides/"+w.decks[k].id, nil, nil)
		w.decks = append(w.decks[:k], w.decks[k+1:]...)
	}
	logf("Edited %d notes, deleted %d notes and %d decks in %s", edits, deletes, deletes/2, ms(time.Since(t0)))
}

// ---------------------------------------------------------------------------
// Correctness checks on the full account

type searchRes struct {
	Results []struct {
		Type, ID, Course string
		Pages            []struct {
			Page   int
			InNote bool `json:"in_note"`
		}
	}
}

func (w *world) checkEverything() {
	c := w.c
	logf("\n### Correctness checks on the full account\n")
	start := len(failures)
	// Every 50th note and deck is found by its unique word, at the right page.
	checked := 0
	for i := 0; i < len(w.notes); i += 50 {
		n := w.notes[i]
		var r searchRes
		c.must(200, "GET", "/api/search?q="+n.marker, nil, &r)
		if len(r.Results) != 1 || r.Results[0].ID != n.id {
			fail("search %s: want note %s, got %+v", n.marker, n.id, r.Results)
		}
		checked++
	}
	for i := 0; i < len(w.decks); i += 25 {
		d := w.decks[i]
		var r searchRes
		c.must(200, "GET", "/api/search?q="+d.marker, nil, &r)
		if len(r.Results) != 1 || r.Results[0].ID != d.id || len(r.Results[0].Pages) == 0 || r.Results[0].Pages[0].Page != d.page {
			fail("search %s: want deck %s page %d, got %+v", d.marker, d.id, d.page, r.Results)
		}
		checked++
	}
	logf("- Search found %d of %d sampled notes and decks by a unique word, at the right page", checked-(len(failures)-start), checked)

	// Class filter keeps others out.
	cn := w.notes[0]
	var r searchRes
	c.must(200, "GET", "/api/search?q="+cn.marker+"&course="+url.QueryEscape(w.courses[(indexOf(w.courses, cn.course)+1)%len(w.courses)].name), nil, &r)
	if len(r.Results) != 0 {
		fail("search with another class's filter still found %s", cn.marker)
	}
	// The book: every copy matches.
	if len(w.bookIDs) > 0 {
		c.must(200, "GET", "/api/search?q=goroutine", nil, &r)
		books := 0
		for _, x := range r.Results {
			for _, id := range w.bookIDs {
				if x.ID == id {
					books++
					break
				}
			}
		}
		logf("- Search for \"goroutine\": %d results, %d of them copies of the book (of %d uploaded)", len(r.Results), books, len(w.bookIDs))
		// Download one copy whole: identical to the original.
		book, _ := os.ReadFile(*bookPath)
		st, data, d := c.do("GET", "/api/slides/"+w.bookIDs[len(w.bookIDs)/2]+"/file?download=1", nil, "")
		if st != 200 || !bytes.Equal(data, book) {
			fail("book download differs (%d, %d bytes)", st, len(data))
		} else {
			logf("- A copy of the book downloads byte-for-byte identical (%s)", ms(d))
		}
	}
	// Page notes are searchable.
	c.must(200, "GET", "/api/search?q=pn000010", nil, &r)
	if len(r.Results) != 1 || len(r.Results[0].Pages) == 0 || !r.Results[0].Pages[0].InNote {
		fail("page note not found by search: %+v", r.Results)
	} else {
		logf("- A note written on a slide page is found by search and marked as your note")
	}
	var pn []map[string]any
	c.must(200, "GET", "/api/slide-notes", nil, &pn)
	logf("- Slide notes list: %d page notes", len(pn))
	// Class / subject / unlisted counts add up.
	var subj struct {
		Unlisted map[string]int `json:"unlisted"`
	}
	c.must(200, "GET", "/api/subjects", nil, &subj)
	var all, unl []map[string]any
	c.must(200, "GET", "/api/notes", nil, &all)
	c.must(200, "GET", "/api/notes?unlisted=1", nil, &unl)
	if len(all) != len(w.notes) {
		fail("note count %d, want %d", len(all), len(w.notes))
	}
	logf("- Notes: %d in total, %d unlisted", len(all), len(unl))
	// Attach an unlisted note to a class.
	if len(unl) > 0 {
		u := unl[0]
		u["course"] = w.courses[3].name
		c.must(200, "PUT", "/api/notes/"+fmt.Sprint(u["id"]), u, nil)
		var one []map[string]any
		c.must(200, "GET", "/api/notes?course="+url.QueryEscape(w.courses[3].name), nil, &one)
		found := false
		for _, n := range one {
			found = found || n["id"] == u["id"]
		}
		if !found {
			fail("attached note not in its class")
		} else {
			logf("- Attaching an unlisted note to a class works")
		}
	}
	// Vocab and flashcards.
	var v struct {
		Terms []struct {
			Key, Term, Definition string
			Custom, Starred       bool
		}
	}
	c.must(200, "GET", "/api/vocab?course="+url.QueryEscape(w.courses[0].name), nil, &v)
	custom := 0
	for _, t := range v.Terms {
		if t.Custom {
			custom++
		}
	}
	logf("- Vocab of one class: %d terms, %d added by hand", len(v.Terms), custom)
	if custom == 0 {
		fail("custom vocab missing from %s", w.courses[0].name)
	}
	var fc struct {
		Cards []struct {
			Key   string
			State *struct{ Reviews int }
		}
	}
	c.must(200, "GET", "/api/flashcards", nil, &fc)
	reviewed := 0
	for _, x := range fc.Cards {
		if x.State != nil && x.State.Reviews > 0 {
			reviewed++
		}
	}
	logf("- Flashcards (starred): %d cards, %d with review history", len(fc.Cards), reviewed)
	// Slide details edit + range.
	if len(w.decks) > 0 {
		d := w.decks[0]
		c.must(200, "PUT", "/api/slides/"+d.id, map[string]any{"title": "Renamed deck", "course": d.course, "tags": []string{"exam"}}, nil)
		var s map[string]any
		c.must(200, "GET", "/api/slides/"+d.id, nil, &s)
		if s["title"] != "Renamed deck" {
			fail("slide rename lost")
		}
	}
	if len(failures) == start {
		logf("- All correctness checks passed")
	}
}

func indexOf(cs []course, name string) int {
	for i, c := range cs {
		if c.name == name {
			return i
		}
	}
	return 0
}

// Logging in again loads everything from disk and rebuilds the search index.
func (w *world) relogin(label string) {
	w.c.must(200, "POST", "/api/logout", nil, nil)
	t := time.Now()
	w.c.must(200, "POST", "/api/login", map[string]string{"username": w.username, "password": w.pw}, nil)
	login := time.Since(t)
	t2 := time.Now()
	var r searchRes
	w.c.must(200, "GET", "/api/search?q=equilibrium", nil, &r)
	logf("- %s: log in %s, first search after it %s (memory now %.0f MB)", label, ms(login), ms(time.Since(t2)), rssMB())
}

func (w *world) passwordAndRecovery() {
	c := w.c
	logf("\n### Password and recovery key\n")
	start := len(failures)
	newPW := "a different long password 2"
	d := c.must(200, "POST", "/api/password", map[string]string{"old_password": w.pw, "new_password": newPW}, nil)
	c.must(401, "POST", "/api/password", map[string]string{"old_password": "wrong password!!", "new_password": "whatever long pw"}, nil)
	c.must(200, "POST", "/api/logout", nil, nil)
	c.must(401, "POST", "/api/login", map[string]string{"username": w.username, "password": w.pw}, nil)
	w.pw = newPW
	c.must(200, "POST", "/api/login", map[string]string{"username": w.username, "password": w.pw}, nil)
	var r searchRes
	c.must(200, "GET", "/api/search?q="+w.notes[len(w.notes)-1].marker, nil, &r)
	if len(r.Results) != 1 {
		fail("data not readable after password change")
	}
	logf("- Password change took %s; old password refused, new one opens all data", ms(d))

	// Recovery: forget the password, use the key from sign-up.
	c.must(200, "POST", "/api/logout", nil, nil)
	var out struct {
		RecoveryKey string `json:"recovery_key"`
	}
	t := time.Now()
	c.must(200, "POST", "/api/recover", map[string]string{"username": w.username, "recovery_key": w.recovery, "new_password": "recovered long password 3"}, &out)
	logf("- Recovery with the sign-up key took %s and gave a new key", ms(time.Since(t)))
	c.must(401, "POST", "/api/recover", map[string]string{"username": w.username, "recovery_key": w.recovery, "new_password": "should not work 4"}, nil)
	c.must(401, "POST", "/api/login", map[string]string{"username": w.username, "password": w.pw}, nil)
	w.pw, w.recovery = "recovered long password 3", out.RecoveryKey
	c.must(200, "POST", "/api/login", map[string]string{"username": w.username, "password": w.pw}, nil)
	c.must(200, "GET", "/api/search?q="+w.notes[0].marker, nil, &r)
	if len(r.Results) != 1 {
		fail("data not readable after recovery")
	}
	// New key from the menu replaces the recovered one.
	var made struct {
		RecoveryKey string `json:"recovery_key"`
	}
	c.must(200, "POST", "/api/recovery-key", map[string]string{"password": w.pw}, &made)
	c.must(200, "POST", "/api/logout", nil, nil)
	c.must(401, "POST", "/api/recover", map[string]string{"username": w.username, "recovery_key": w.recovery, "new_password": "should not work 5"}, nil)
	c.must(200, "POST", "/api/recover", map[string]string{"username": w.username, "recovery_key": strings.ToLower(strings.ReplaceAll(made.RecoveryKey, "-", " ")), "new_password": "final long password 6"}, &out)
	w.pw, w.recovery = "final long password 6", out.RecoveryKey
	c.must(200, "POST", "/api/login", map[string]string{"username": w.username, "password": w.pw}, nil)
	if len(failures) == start {
		logf("- Old keys refused after use; a key made in the account menu works typed in lower case with spaces; all data intact")
	}
}

func (w *world) backupRestore() {
	if *backupTo == "" {
		return
	}
	logf("\n### Backup and restore\n")
	t := time.Now()
	req, _ := http.NewRequest("GET", w.c.base+"/api/backup", nil)
	res, err := w.c.http.Do(req)
	if err != nil {
		fail("backup: %v", err)
		return
	}
	f, _ := os.Create(*backupTo)
	n, err := io.Copy(f, res.Body)
	res.Body.Close()
	f.Close()
	if err != nil || res.StatusCode != 200 {
		fail("backup: %d %v", res.StatusCode, err)
		return
	}
	logf("- Backup: %.0f MB in %s (memory %.0f MB)", float64(n)/(1<<20), ms(time.Since(t)), rssMB())
	if *base2 == "" {
		return
	}
	c2 := newClient(*base2)
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		mw.WriteField("password", w.pw)
		mw.WriteField("username", "")
		fw, _ := mw.CreateFormFile("file", "x.ncbackup")
		f, _ := os.Open(*backupTo)
		_, err := io.Copy(fw, f)
		f.Close()
		if err == nil {
			err = mw.Close()
		}
		pw.CloseWithError(err)
	}()
	t = time.Now()
	st, data, _ := c2.do("POST", "/api/restore", pr, mw.FormDataContentType())
	if st != 201 {
		fail("restore: %d %.200s", st, data)
		return
	}
	logf("- Restore on a fresh install: %s", ms(time.Since(t)))
	c2.must(200, "POST", "/api/login", map[string]string{"username": w.username, "password": w.pw}, nil)
	var r searchRes
	ok := 0
	for i := 0; i < len(w.notes); i += 500 {
		c2.must(200, "GET", "/api/search?q="+w.notes[i].marker, nil, &r)
		if len(r.Results) == 1 && r.Results[0].ID == w.notes[i].id {
			ok++
		}
	}
	var all []map[string]any
	c2.must(200, "GET", "/api/notes", nil, &all)
	var sl []map[string]any
	c2.must(200, "GET", "/api/slides", nil, &sl)
	logf("- Restored account: %d notes, %d slide decks, %d/%d sampled notes found by search", len(all), len(sl), ok, (len(w.notes)+499)/500)
	wantSl := len(w.decks) + len(w.bookIDs)
	if w.slideTotal > 0 {
		wantSl = w.slideTotal
	}
	if len(all) != len(w.notes) || len(sl) != wantSl {
		fail("restored counts differ: %d notes (want %d), %d decks (want %d)", len(all), len(w.notes), len(sl), wantSl)
	}
}

// ---------------------------------------------------------------------------

func main() {
	flag.Parse()
	log.SetFlags(log.Ltime)
	book, err := os.ReadFile(*bookPath)
	if err != nil {
		log.Fatal(err)
	}
	s := *scale
	nCourses := max(4, int(240*s))
	if *timeUser != "" {
		timeOnly(nCourses)
		return
	}
	if *finUser != "" {
		finish(nCourses)
		return
	}
	w := &world{c: newClient(*base), rng: rand.New(rand.NewSource(42)), username: fmt.Sprintf("student%d", time.Now().Unix()%100000), pw: password}
	w.courses = makeCourses(w.rng, nCourses)
	var reg struct {
		RecoveryKey string `json:"recovery_key"`
	}
	w.c.must(201, "POST", "/api/register", map[string]string{"username": w.username, "password": w.pw}, &reg)
	w.recovery = reg.RecoveryKey
	w.c.must(200, "POST", "/api/login", map[string]string{"username": w.username, "password": w.pw}, nil)

	T := time.Now()
	logf("# Neocortex load test\n")
	logf("Simulating 8 years × 3 of a student: %d classes in %d subjects. Big file: %s (%.1f MB).\n",
		nCourses, len(subjects), filepath.Base(*bookPath), float64(len(book))/(1<<20))
	logf("\n## Building the account\n")
	w.setSubjects()
	quarter := func(f func(int), total int, i int) { f(total/4 + boolInt(i == 3)*(total%4)) }
	notesTotal, decksTotal, booksTotal := int(12000*s), int(3600*s), int(float64(*books)*s)
	for i := 0; i < 4; i++ {
		logf("\n**Round %d of 4**\n", i+1)
		quarter(w.addNotes, notesTotal, i)
		quarter(w.addDecks, decksTotal, i)
		quarter(func(n int) { w.addBooks(book, n) }, booksTotal, i)
		if i == 0 {
			w.bench("Timings at 25%")
		}
		if i == 1 {
			w.bench("Timings at 50%")
		}
	}
	w.addVocab(int(5000*s), int(2000*s))
	w.addPageNotes(int(3000 * s))
	w.reviewCards(int(10000 * s))
	w.churn(int(2000*s), int(500*s))
	logf("\nBuilt in %s.\n", ms(time.Since(T)))
	logf("\n## Speed\n")
	w.bench("Timings with the full account")
	w.relogin("Log in again with the full account")
	w.checkEverything()
	w.passwordAndRecovery()
	w.relogin("Log in after recovery")
	w.backupRestore()

	logf("\n## Result\n")
	if len(failures) == 0 {
		logf("No failures. Total time %s.", ms(time.Since(T)))
	} else {
		logf("%d failures:", len(failures))
		for _, f := range failures {
			logf("- %s", f)
		}
	}
	os.WriteFile(*outPath, []byte(report.String()), 0o644)
	log.Printf("report written to %s", *outPath)
	if len(failures) > 0 {
		os.Exit(1)
	}
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// timeOnly logs in to an account a full run built and times it again (for
// example after rebuilding the server).
func timeOnly(nCourses int) {
	user, pw, _ := strings.Cut(*timeUser, ":")
	w := &world{c: newClient(*base), rng: rand.New(rand.NewSource(42)), username: user, pw: pw}
	w.courses = makeCourses(w.rng, nCourses) // same seed: same classes as the run
	t := time.Now()
	w.c.must(200, "POST", "/api/login", map[string]string{"username": user, "password": pw}, nil)
	login := time.Since(t)
	var notes []struct{ ID, Course, Body string }
	w.c.must(200, "GET", "/api/notes", nil, &notes)
	for _, n := range notes {
		if i := strings.Index(n.Body, "Ref qz"); i >= 0 {
			w.notes = append(w.notes, noteRef{n.ID, n.Course, strings.TrimSpace(n.Body[i+4:])})
		}
	}
	var slides []struct{ ID, Course, Filename string }
	w.c.must(200, "GET", "/api/slides", nil, &slides)
	for _, sl := range slides {
		if sl.Filename == filepath.Base(*bookPath) {
			w.bookIDs = append(w.bookIDs, sl.ID)
		}
	}
	for i := 100; i < 3600 && len(w.decks) == 0; i += 7 {
		m := fmt.Sprintf("qz%06ds", i)
		var r searchRes
		w.c.must(200, "GET", "/api/search?q="+m, nil, &r)
		if len(r.Results) == 1 {
			w.decks = append(w.decks, deckRef{id: r.Results[0].ID, course: r.Results[0].Course, marker: m})
		}
	}
	for len(w.decks) < len(slides)-len(w.bookIDs) {
		w.decks = append(w.decks, w.decks[0]) // only the counts matter from here
	}
	logf("# Neocortex timings on an existing account\n")
	logf("Logged in in %s (memory %.0f MB)", ms(login), rssMB())
	w.bench("Timings")
	w.relogin("Log in again")
	os.WriteFile(*outPath, []byte(report.String()), 0o644)
	if len(failures) > 0 {
		for _, f := range failures {
			log.Print("FAIL " + f)
		}
		os.Exit(1)
	}
}

// finish takes an account a full run started and does the rest quickly:
// a few hundred of each one-at-a-time action, the timings and every check.
func finish(nCourses int) {
	user, pw, _ := strings.Cut(*finUser, ":")
	w := &world{c: newClient(*base), rng: rand.New(rand.NewSource(42)), username: user, pw: pw}
	w.courses = makeCourses(w.rng, nCourses)
	T := time.Now()
	t := time.Now()
	w.c.must(200, "POST", "/api/login", map[string]string{"username": user, "password": pw}, nil)
	logf("# Neocortex load test: finishing pass on the account built so far\n")
	logf("Logged in (new build) in %s, memory %.0f MB", ms(time.Since(t)), rssMB())
	var notes []struct{ ID, Course, Body string }
	w.c.must(200, "GET", "/api/notes", nil, &notes)
	for _, n := range notes {
		if i := strings.Index(n.Body, "Ref qz"); i >= 0 {
			w.notes = append(w.notes, noteRef{n.ID, n.Course, strings.TrimSpace(n.Body[i+4:])})
		}
	}
	var slides []struct {
		ID, Course, Filename string
		PageCount            int `json:"page_count"`
	}
	w.c.must(200, "GET", "/api/slides", nil, &slides)
	w.slideTotal = len(slides)
	pages := map[string]int{}
	for _, sl := range slides {
		pages[sl.ID] = sl.PageCount
		if sl.Filename == filepath.Base(*bookPath) {
			w.bookIDs = append(w.bookIDs, sl.ID)
		}
	}
	// Lecture decks: find a sample by their unique words (gives the page too).
	for i := 0; i < 2000; i += 23 {
		m := fmt.Sprintf("qz%06ds", i)
		var r searchRes
		w.c.must(200, "GET", "/api/search?q="+m, nil, &r)
		if len(r.Results) == 1 && len(r.Results[0].Pages) > 0 {
			id := r.Results[0].ID
			w.decks = append(w.decks, deckRef{id: id, course: r.Results[0].Course, marker: m, page: r.Results[0].Pages[0].Page, pages: pages[id]})
		}
	}
	logf("Account: %d notes, %d slide decks (%d copies of the book), %d classes; data on disk %.0f MB\n",
		len(w.notes), len(slides), len(w.bookIDs), nCourses, diskMB())
	logf("\n## One-at-a-time actions (sampled)\n")
	w.addVocab(300, 100)
	w.addPageNotes(150)
	w.reviewCards(300)
	w.churn(100, 20)
	w.slideTotal -= 10 // churn deleted 10 sampled decks
	logf("\n## Speed\n")
	w.bench("Timings with the full account (new build)")
	w.relogin("Log in again")
	w.checkEverything()
	// The recovery key from sign-up was in the stopped run's memory: make a new one.
	var made struct {
		RecoveryKey string `json:"recovery_key"`
	}
	w.c.must(200, "POST", "/api/recovery-key", map[string]string{"password": w.pw}, &made)
	w.recovery = made.RecoveryKey
	w.passwordAndRecovery()
	w.relogin("Log in after recovery")
	w.backupRestore()
	logf("\n## Result\n")
	if len(failures) == 0 {
		logf("No failures. Finishing pass took %s.", ms(time.Since(T)))
	} else {
		logf("%d failures:", len(failures))
		for _, f := range failures {
			logf("- %s", f)
		}
	}
	os.WriteFile(*outPath, []byte(report.String()), 0o644)
	if len(failures) > 0 {
		os.Exit(1)
	}
}
