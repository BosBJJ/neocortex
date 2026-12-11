package server

import (
	"net/http"
	"sort"
	"strings"

	"notekeeper/internal/store"
)

// scope is what a page is looking at: ?course=, ?subject= (both may be
// given; both must match), ?unlisted=1 (items with no class or subject), or
// everything.
type scope struct {
	course, subject string
	unlisted        bool
	subjects        map[string]string // lower-cased course -> its subject
	courses         map[string]bool   // lower-cased names of courses in use (for bucket)
}

func scopeOf(r *http.Request, v *store.Vault) *scope {
	q := r.URL.Query()
	return &scope{
		course: q.Get("course"), subject: q.Get("subject"), unlisted: q.Get("unlisted") == "1",
		subjects: v.CourseSubjects(),
	}
}

// item reports whether a note or slide deck with this course and own subject
// is in scope. A class's subject comes from the class.
func (s *scope) item(course, subject string) bool {
	if s.unlisted {
		return course == "" && subject == ""
	}
	if s.course != "" && !strings.EqualFold(course, s.course) {
		return false
	}
	if s.subject != "" {
		if course != "" {
			subject = s.subjects[strings.ToLower(course)]
		}
		return subject != "" && strings.EqualFold(subject, s.subject)
	}
	return true
}

// knowCourses records which names are classes, for bucket.
func (s *scope) knowCourses(notes []store.Note, slides []store.Slide) {
	s.courses = map[string]bool{}
	for _, n := range notes {
		s.courses[strings.ToLower(n.Course)] = true
	}
	for _, sl := range slides {
		s.courses[strings.ToLower(sl.Course)] = true
	}
	for c := range s.subjects {
		s.courses[c] = true
	}
	delete(s.courses, "")
}

// bucket reports whether a vocab bucket is in scope. A bucket is a class
// name, or a subject name for items attached to a whole subject.
func (s *scope) bucket(name string) bool {
	switch {
	case name == "":
		return s.item("", "")
	case s.courses[strings.ToLower(name)]:
		return s.item(name, "")
	default:
		return s.item("", name)
	}
}

// GET /api/subjects: notes and slides attached to a whole subject (not a
// class), per subject, and the unlisted ones.
func (s *Server) handleSubjects(w http.ResponseWriter, r *http.Request, v *store.Vault) {
	notes, slides := v.Snapshot()
	type count struct {
		Name   string `json:"name,omitempty"`
		Notes  int    `json:"notes"`
		Slides int    `json:"slides"`
	}
	bySubject := map[string]*count{}
	unlisted := &count{}
	get := func(course, subject string) *count {
		if course != "" {
			return nil
		}
		if subject == "" {
			return unlisted
		}
		k := strings.ToLower(subject)
		if bySubject[k] == nil {
			bySubject[k] = &count{Name: subject}
		}
		return bySubject[k]
	}
	for _, n := range notes {
		if c := get(n.Course, n.Subject); c != nil {
			c.Notes++
		}
	}
	for _, sl := range slides {
		if c := get(sl.Course, sl.Subject); c != nil {
			c.Slides++
		}
	}
	out := struct {
		Subjects []count `json:"subjects"`
		Unlisted count   `json:"unlisted"`
	}{Subjects: []count{}, Unlisted: *unlisted}
	for _, c := range bySubject {
		out.Subjects = append(out.Subjects, *c)
	}
	sort.Slice(out.Subjects, func(i, j int) bool {
		return strings.ToLower(out.Subjects[i].Name) < strings.ToLower(out.Subjects[j].Name)
	})
	writeJSON(w, http.StatusOK, out)
}
