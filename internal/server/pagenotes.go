package server

import (
	"errors"
	"net/http"
	"sort"
	"strconv"
	"time"

	"notekeeper/internal/store"
)

// PUT /api/slides/{id}/notes/{page} {text}: the note on one page; empty text removes it.
func (s *Server) handleSetPageNote(w http.ResponseWriter, r *http.Request, v *store.Vault) {
	page, err := strconv.Atoi(r.PathValue("page"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "page must be a number")
		return
	}
	var body struct {
		Text string `json:"text"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	n, err := v.SetPageNote(r.PathValue("id"), page, body.Text)
	switch {
	case errors.Is(err, store.ErrInvalidPageNote):
		writeErr(w, http.StatusBadRequest, err.Error())
	case err != nil:
		notFoundOr(w, err)
	default:
		writeJSON(w, http.StatusOK, n)
	}
}

// GET /api/slide-notes?course=|subject=|unlisted=1: every page note in the
// slide decks in scope, most recently edited first.
func (s *Server) handleListPageNotes(w http.ResponseWriter, r *http.Request, v *store.Vault) {
	_, slides := v.Snapshot()
	sc := scopeOf(r, v)
	type item struct {
		SlideID   string    `json:"slide_id"`
		Title     string    `json:"title"`
		Kind      string    `json:"kind"`
		Course    string    `json:"course"`
		Subject   string    `json:"subject,omitempty"`
		ClassDate string    `json:"class_date"`
		PageCount int       `json:"page_count"`
		Page      int       `json:"page"`
		Text      string    `json:"text"`
		Updated   time.Time `json:"updated"`
	}
	out := []item{}
	for _, sl := range slides {
		if !sc.item(sl.Course, sl.Subject) {
			continue
		}
		for _, n := range sl.PageNotes {
			out = append(out, item{
				SlideID: sl.ID, Title: sl.Title, Kind: sl.Kind, Course: sl.Course, Subject: sl.Subject,
				ClassDate: sl.ClassDate, PageCount: len(sl.Pages), Page: n.Page, Text: n.Text, Updated: n.Updated,
			})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Updated.After(out[j].Updated) })
	writeJSON(w, http.StatusOK, out)
}
