package store

import (
	"errors"
	"sort"
	"strings"
	"time"
)

// PageNote is the student's own note on one page (or slide) of a deck,
// shown next to that page. Stored in the encrypted vault with the deck.
type PageNote struct {
	Page    int       `json:"page"` // 1-based
	Text    string    `json:"text"`
	Updated time.Time `json:"updated"`
}

const maxPageNote = 20000

var ErrInvalidPageNote = errors.New("page notes must be on an existing page and at most 20000 characters")

// SetPageNote sets the note on one page of a slide deck. Empty text removes it.
func (v *Vault) SetPageNote(slideID string, page int, text string) (PageNote, error) {
	text = strings.TrimRight(text, " \t\r\n")
	if len([]rune(text)) > maxPageNote {
		return PageNote{}, ErrInvalidPageNote
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, s := range v.data.Slides {
		if s.ID != slideID {
			continue
		}
		if page < 1 || page > len(s.Pages) {
			return PageNote{}, ErrInvalidPageNote
		}
		// Copy on write: snapshots handed out earlier share the old slice.
		notes := make([]PageNote, 0, len(s.PageNotes)+1)
		for _, n := range s.PageNotes {
			if n.Page != page {
				notes = append(notes, n)
			}
		}
		out := PageNote{Page: page, Text: text, Updated: time.Now().UTC()}
		if text != "" {
			notes = append(notes, out)
		}
		sort.Slice(notes, func(i, j int) bool { return notes[i].Page < notes[j].Page })
		old := s.PageNotes
		s.PageNotes = notes
		if len(s.PageNotes) == 0 {
			s.PageNotes = nil
		}
		if err := v.saveLocked(); err != nil {
			s.PageNotes = old
			return PageNote{}, err
		}
		return out, nil
	}
	return PageNote{}, ErrNotFound
}

// PageNoteText returns the note on a page of a deck, or "".
func (s *Slide) PageNoteText(page int) string {
	for _, n := range s.PageNotes {
		if n.Page == page {
			return n.Text
		}
	}
	return ""
}
