package server

import (
	"encoding/json"
	"sort"
	"strings"
	"testing"
)

func TestSubjectAndUnlistedPlaces(t *testing.T) {
	c, _ := newTestServer(t)
	creds := map[string]string{"username": "pat", "password": "pat long password"}
	c.expect(201, "POST", "/api/register", creds)
	c.expect(200, "POST", "/api/login", creds)

	type note struct{ ID, Title, Course, Subject string }
	save := func(body map[string]any) note {
		var n note
		json.Unmarshal(c.expect(200, "POST", "/api/notes", body), &n)
		return n
	}
	save(map[string]any{"title": "Class note", "course": "BUS 101", "body": "Opportunity cost: what you give up.\nOpportunity cost again."})
	c.expect(200, "PUT", "/api/courses/subject", map[string]string{"course": "BUS 101", "subject": "Business"})
	subj := save(map[string]any{"title": "Subject note", "subject": "business", "body": "Marginal utility: extra satisfaction.\nMarginal utility rises."})
	loose := save(map[string]any{"title": "Loose note", "body": "Random thought"})
	both := save(map[string]any{"title": "Both", "course": "BUS 101", "subject": "Other", "body": "x"})

	if subj.Subject != "Business" || subj.Course != "" {
		t.Fatalf("subject note should reuse the subject's spelling: %+v", subj)
	}
	if both.Subject != "" || both.Course != "BUS 101" {
		t.Fatalf("a class wins over a subject: %+v", both)
	}

	titles := func(path string) string {
		var ns []note
		json.Unmarshal(c.expect(200, "GET", path, nil), &ns)
		var out []string
		for _, n := range ns {
			out = append(out, n.Title)
		}
		sort.Strings(out)
		return strings.Join(out, ",")
	}
	if got := titles("/api/notes?subject=Business"); got != "Both,Class note,Subject note" {
		t.Fatalf("subject page: %s", got)
	}
	if got := titles("/api/notes?course=BUS%20101"); got != "Both,Class note" {
		t.Fatalf("class page: %s", got)
	}
	if got := titles("/api/notes?unlisted=1"); got != "Loose note" {
		t.Fatalf("unlisted: %s", got)
	}

	// Counts for the sidebar.
	var sub struct {
		Subjects []struct {
			Name          string
			Notes, Slides int
		}
		Unlisted struct{ Notes, Slides int }
	}
	json.Unmarshal(c.expect(200, "GET", "/api/subjects", nil), &sub)
	if len(sub.Subjects) != 1 || sub.Subjects[0].Name != "Business" || sub.Subjects[0].Notes != 1 || sub.Unlisted.Notes != 1 {
		t.Fatalf("subjects: %+v", sub)
	}

	// Search scoped to the subject finds the subject note; unlisted scope finds the loose one.
	if b := string(c.expect(200, "GET", "/api/search?q=marginal&subject=Business", nil)); !strings.Contains(b, "Subject note") {
		t.Fatalf("subject search: %s", b)
	}
	if b := string(c.expect(200, "GET", "/api/search?q=marginal&unlisted=1", nil)); strings.Contains(b, "Subject note") {
		t.Fatalf("unlisted search: %s", b)
	}

	// Vocab of the subject includes the subject note's terms, filed under the
	// subject, and they can be starred.
	var v vocabResp
	json.Unmarshal(c.expect(200, "GET", "/api/vocab?subject=Business", nil), &v)
	if v.term("marginal utility") < 0 || v.term("opportunity cost") < 0 {
		t.Fatalf("subject vocab: %+v", v)
	}
	c.expect(200, "PUT", "/api/vocab/term", map[string]any{"courses": []string{"Business"}, "term": "marginal utility", "starred": true})
	json.Unmarshal(c.expect(200, "GET", "/api/vocab?subject=Business", nil), &v)
	if i := v.term("marginal utility"); i < 0 || !v.Terms[i].Starred {
		t.Fatalf("star on subject term: %+v", v)
	}
	json.Unmarshal(c.expect(200, "GET", "/api/vocab?course=BUS%20101", nil), &v)
	if v.term("marginal utility") >= 0 {
		t.Fatalf("subject-only term leaked into the class: %+v", v)
	}

	// Attach the loose note to the class later; it leaves Unlisted.
	c.expect(200, "PUT", "/api/notes/"+loose.ID, map[string]any{"title": "Loose note", "course": "BUS 101", "body": "Random thought"})
	if got := titles("/api/notes?unlisted=1"); got != "" {
		t.Fatalf("still unlisted: %s", got)
	}

	// Slides: upload to a subject, then move to unlisted.
	var sl struct{ ID, Course, Subject string }
	json.Unmarshal(c.expect(201, "POST", "/api/slides", upload("deck.pdf", makePDF("Supply curve"), map[string]string{"subject": "Business"})), &sl)
	if sl.Subject != "Business" || sl.Course != "" {
		t.Fatalf("uploaded slide: %+v", sl)
	}
	c.expect(200, "PUT", "/api/slides/"+sl.ID, map[string]any{"title": "Deck", "course": "", "subject": ""})
	json.Unmarshal(c.expect(200, "GET", "/api/subjects", nil), &sub)
	if sub.Unlisted.Slides != 1 {
		t.Fatalf("slide should be unlisted: %+v", sub)
	}

	// Names are limited.
	c.expect(400, "POST", "/api/notes", map[string]any{"title": "x", "subject": strings.Repeat("s", 81)})
}
