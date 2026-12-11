package store

import (
	"errors"
	"time"
)

// CardState is the study progress of one flashcard (a vocab term, by key).
// Leitner boxes: a new or missed card is in box 0 and due at once; each
// "got it" moves it up a box and waits longer before it comes back.
type CardState struct {
	Box     int       `json:"box"`
	Due     string    `json:"due"` // YYYY-MM-DD: studied again on or after this day
	Reviews int       `json:"reviews"`
	Lapses  int       `json:"lapses"` // times missed
	Last    time.Time `json:"last"`
}

// CardIntervals are the days until the next review after a "got it" that
// lands a card in box 1, 2, ….
var CardIntervals = []int{1, 3, 7, 14, 30, 60}

const maxCards = 50000

// CardStates returns a copy of every card's progress, keyed by term key.
func (v *Vault) CardStates() map[string]CardState {
	v.mu.RLock()
	defer v.mu.RUnlock()
	out := make(map[string]CardState, len(v.data.Cards))
	for k, c := range v.data.Cards {
		out[k] = *c
	}
	return out
}

// ReviewCard records one answer for a card. now decides "today".
func (v *Vault) ReviewCard(key string, got bool, now time.Time) (CardState, error) {
	if key == "" || len([]rune(key)) > maxVocabTerm {
		return CardState{}, errors.New("term is required (at most 100 characters)")
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.data.Cards == nil {
		v.data.Cards = map[string]*CardState{}
	}
	c := v.data.Cards[key]
	if c == nil {
		if len(v.data.Cards) >= maxCards {
			return CardState{}, errors.New("too many flashcards")
		}
		c = &CardState{}
	}
	next := *c
	next.Reviews++
	next.Last = now.UTC()
	if got {
		if next.Box < len(CardIntervals) {
			next.Box++
		}
		next.Due = now.AddDate(0, 0, CardIntervals[next.Box-1]).Format(DateLayout)
	} else {
		next.Lapses++
		next.Box = 0
		next.Due = now.Format(DateLayout)
	}
	v.data.Cards[key] = &next
	if err := v.saveLocked(); err != nil {
		if c.Reviews == 0 {
			delete(v.data.Cards, key)
		} else {
			v.data.Cards[key] = c
		}
		return CardState{}, err
	}
	return next, nil
}

// ResetCards forgets the progress of the given cards: they become new again.
func (v *Vault) ResetCards(keys []string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	changed := false
	for _, k := range keys {
		if _, ok := v.data.Cards[k]; ok {
			delete(v.data.Cards, k)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return v.saveLocked()
}
