package search

import (
	"strings"
	"sync"
	"time"

	"notekeeper/internal/store"
)

// Cache keeps the lower-cased text of notes and slide pages between searches,
// so a search only scans text instead of lower-casing every textbook again.
// An entry is refreshed when its item changes. Safe for concurrent use.
type Cache struct {
	mu sync.Mutex
	m  map[string]*lowered
}

type lowered struct {
	updated time.Time
	version int
	n       int // number of pages
	title   string
	body    string   // notes
	pages   []string // slides
}

func NewCache() *Cache { return &Cache{m: map[string]*lowered{}} }

func (c *Cache) note(n *store.Note) field {
	if c == nil {
		return newField(n.Body)
	}
	c.mu.Lock()
	e := c.m["n:"+n.ID]
	c.mu.Unlock()
	if e == nil || !e.updated.Equal(n.Updated) {
		e = &lowered{updated: n.Updated, body: strings.ToLower(n.Body)}
		c.mu.Lock()
		c.m["n:"+n.ID] = e
		c.mu.Unlock()
	}
	return field{s: e.body}
}

func (c *Cache) pages(s *store.Slide) []string {
	if c == nil {
		out := make([]string, len(s.Pages))
		for i, p := range s.Pages {
			out[i] = strings.ToLower(p)
		}
		return out
	}
	c.mu.Lock()
	e := c.m["s:"+s.ID]
	c.mu.Unlock()
	if e == nil || e.version != s.TextVersion || e.n != len(s.Pages) || !e.updated.Equal(s.Updated) {
		e = &lowered{updated: s.Updated, version: s.TextVersion, n: len(s.Pages), pages: make([]string, len(s.Pages))}
		for i, p := range s.Pages {
			e.pages[i] = strings.ToLower(p)
		}
		c.mu.Lock()
		c.m["s:"+s.ID] = e
		c.mu.Unlock()
	}
	return e.pages
}

// keep forgets items that no longer exist. Called with every note and slide.
func (c *Cache) keep(notes []store.Note, slides []store.Slide) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	live := make(map[string]bool, len(notes)+len(slides))
	for _, n := range notes {
		live["n:"+n.ID] = true
	}
	for _, s := range slides {
		live["s:"+s.ID] = true
	}
	for k := range c.m {
		if !live[k] {
			delete(c.m, k)
		}
	}
}
