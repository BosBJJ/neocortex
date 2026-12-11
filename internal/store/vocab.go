package store

import (
	"errors"
	"strings"
	"time"
)

// VocabEdit is what the student changed about one term in one course.
type VocabEdit struct {
	Term       string `json:"term"` // display form as the student wrote / saw it
	Starred    bool   `json:"starred,omitempty"`
	Definition string `json:"definition,omitempty"`
	Hidden     bool   `json:"hidden,omitempty"`
	Custom     bool   `json:"custom,omitempty"` // added by hand
	// Deleted removes a detected term for good: it isn't listed, not even
	// among hidden terms. (Hidden terms can be brought back.)
	Deleted bool      `json:"deleted,omitempty"`
	Updated time.Time `json:"updated"`
}

func (e *VocabEdit) empty() bool {
	return !e.Starred && !e.Hidden && !e.Custom && !e.Deleted && e.Definition == ""
}

// VocabChange is a partial update; nil fields are left as they are.
type VocabChange struct {
	Term       string
	Starred    *bool
	Definition *string
	Hidden     *bool
	Custom     *bool
	Deleted    *bool
	Remove     bool // forget every edit of this term
}

const (
	maxVocabTerm = 100
	maxVocabDef  = 2000
)

// VocabEdits returns a copy of the edits, keyed by lower-cased course, then term key.
func (v *Vault) VocabEdits() map[string]map[string]VocabEdit {
	v.mu.RLock()
	defer v.mu.RUnlock()
	out := make(map[string]map[string]VocabEdit, len(v.data.Vocab))
	for c, terms := range v.data.Vocab {
		m := make(map[string]VocabEdit, len(terms))
		for k, e := range terms {
			m[k] = *e
		}
		out[c] = m
	}
	return out
}

// SetVocab applies a change to one term of one course. key is the term's
// normalised form (vocab.Key); the caller computes it.
func (v *Vault) SetVocab(course, key string, ch VocabChange) (VocabEdit, error) {
	course = strings.ToLower(strings.TrimSpace(course))
	ch.Term = strings.Join(strings.Fields(ch.Term), " ")
	switch {
	case course == "":
		return VocabEdit{}, errors.New("course is required")
	case key == "":
		return VocabEdit{}, errors.New("term is required")
	case len([]rune(ch.Term)) > maxVocabTerm || len([]rune(key)) > maxVocabTerm:
		return VocabEdit{}, errors.New("term must be at most 100 characters")
	case ch.Definition != nil && len([]rune(*ch.Definition)) > maxVocabDef:
		return VocabEdit{}, errors.New("definition must be at most 2000 characters")
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.data.Vocab == nil {
		v.data.Vocab = map[string]map[string]*VocabEdit{}
	}
	terms := v.data.Vocab[course]
	if terms == nil {
		terms = map[string]*VocabEdit{}
		v.data.Vocab[course] = terms
	}
	e := terms[key]
	if e == nil {
		e = &VocabEdit{}
	}
	if ch.Remove {
		e = &VocabEdit{}
	} else {
		if ch.Term != "" {
			e.Term = ch.Term
		}
		if ch.Starred != nil {
			e.Starred = *ch.Starred
		}
		if ch.Definition != nil {
			e.Definition = strings.TrimSpace(*ch.Definition)
		}
		if ch.Hidden != nil {
			e.Hidden = *ch.Hidden
		}
		if ch.Custom != nil {
			e.Custom = *ch.Custom
		}
		if ch.Deleted != nil {
			e.Deleted = *ch.Deleted
			if e.Deleted { // a deleted term keeps nothing else
				*e = VocabEdit{Term: e.Term, Deleted: true}
			}
		}
	}
	e.Updated = time.Now().UTC()
	if e.empty() {
		delete(terms, key)
		if len(terms) == 0 {
			delete(v.data.Vocab, course)
		}
	} else {
		if e.Term == "" {
			e.Term = key
		}
		terms[key] = e
	}
	if err := v.saveLocked(); err != nil {
		return VocabEdit{}, err
	}
	return *e, nil
}
