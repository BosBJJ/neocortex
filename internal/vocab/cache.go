package vocab

import "sync"

// Cache keeps, per course, which candidate terms its notes and slides use
// (as hashes), and the last few results. It belongs to one student's login.
// Safe for concurrent use.
type Cache struct {
	mu      sync.Mutex
	courses map[string]*courseWords
	counts  map[uint64]int32 // term hash -> courses using it
	results map[string][]Term
	order   []string
	scans   map[string]scanResult
	sorder  []string
}

type courseWords struct {
	fp     uint64
	hashes []uint64
}

const (
	keptResults = 8
	keptScans   = 3 // a scan of every textbook can be large
)

func NewCache() *Cache {
	return &Cache{courses: map[string]*courseWords{}, counts: map[uint64]int32{}, results: map[string][]Term{}, scans: map[string]scanResult{}}
}

// update replaces a course's word list (if nobody else already did).
func (c *Cache) update(ck string, fp uint64, hashes []uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.courses[ck]; e != nil {
		if e.fp == fp {
			return
		}
		c.drop(ck, e)
	}
	for _, h := range hashes {
		c.counts[h]++
	}
	c.courses[ck] = &courseWords{fp: fp, hashes: hashes}
}

// drop removes a course's word list. Call with c.mu held.
func (c *Cache) drop(ck string, e *courseWords) {
	for _, h := range e.hashes {
		if c.counts[h]--; c.counts[h] <= 0 {
			delete(c.counts, h)
		}
	}
	delete(c.courses, ck)
}

func (c *Cache) result(key string) ([]Term, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t, ok := c.results[key]
	if !ok {
		return nil, false
	}
	return copyTerms(t), true
}

func (c *Cache) store(key string, t []Term) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.results[key]; !ok {
		c.order = append(c.order, key)
	}
	c.results[key] = t
	for len(c.order) > keptResults {
		delete(c.results, c.order[0])
		c.order = c.order[1:]
	}
}

func (c *Cache) scanned(key string) (scanResult, bool) {
	if key == "" {
		return scanResult{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	r, ok := c.scans[key]
	return r, ok
}

func (c *Cache) storeScan(key string, r scanResult) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.scans[key]; !ok {
		c.sorder = append(c.sorder, key)
	}
	c.scans[key] = r
	for len(c.sorder) > keptScans {
		delete(c.scans, c.sorder[0])
		c.sorder = c.sorder[1:]
	}
}

// copyTerms copies the slices a caller might change.
func copyTerms(ts []Term) []Term {
	out := make([]Term, len(ts))
	for i, t := range ts {
		if t.Courses != nil {
			t.Courses = append(make([]string, 0, len(t.Courses)), t.Courses...)
		}
		if t.Places != nil {
			t.Places = append(make([]Place, 0, len(t.Places)), t.Places...)
		}
		out[i] = t
	}
	return out
}

// FNV-1a, for term and fingerprint hashes.
const (
	fnvOffset uint64 = 14695981039346656037
	fnvPrime  uint64 = 1099511628211
)

func fnvMix(h uint64, s string) uint64 {
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= fnvPrime
	}
	return h
}

func fnvMixByte(h uint64, b byte) uint64 {
	h ^= uint64(b)
	return h * fnvPrime
}

func hashKey(k string) uint64 { return fnvMix(fnvOffset, k) }

// hashWords is hashKey(strings.Join(ws, " ")) without building the string.
func hashWords(ws []string) uint64 {
	h := fnvOffset
	for i, w := range ws {
		if i > 0 {
			h = fnvMixByte(h, ' ')
		}
		h = fnvMix(h, w)
	}
	return h
}
