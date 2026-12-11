package search

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"notekeeper/internal/vocab"
)

// DateFilter limits results to a class date or a range of them. Dates are
// "YYYY-MM-DD" strings, which compare correctly as text.
type DateFilter struct {
	From  string `json:"from,omitempty"`  // inclusive
	To    string `json:"to,omitempty"`    // inclusive
	Month int    `json:"month,omitempty"` // year-less date: month 1–12 in any year
	Day   int    `json:"day,omitempty"`   // ...and day (0 = whole month)
	Label string `json:"label"`           // human-readable, e.g. "Tue, Oct 3, 2026"
	Text  string `json:"text"`            // the words in the query that were read as a date
}

// Match reports whether a class date passes the filter.
func (f *DateFilter) Match(date string) bool {
	if f == nil {
		return true
	}
	if date == "" {
		return false
	}
	if f.From != "" && date < f.From || f.To != "" && date > f.To {
		return false
	}
	if f.Month != 0 {
		t, err := time.Parse(dateLayout, date)
		if err != nil || int(t.Month()) != f.Month || f.Day != 0 && t.Day() != f.Day {
			return false
		}
	}
	return true
}

const dateLayout = "2006-01-02"

var monthNames = map[string]time.Month{}

func init() {
	for m := time.January; m <= time.December; m++ {
		full := strings.ToLower(m.String())
		monthNames[full] = m
		monthNames[full[:3]] = m
	}
	monthNames["sept"] = time.September
}

var weekdays = map[string]time.Weekday{}

func init() {
	for d := time.Sunday; d <= time.Saturday; d++ {
		full := strings.ToLower(d.String())
		weekdays[full] = d
		weekdays[full[:3]] = d
	}
	weekdays["tues"], weekdays["thur"], weekdays["thurs"] = time.Tuesday, time.Thursday, time.Thursday
}

// Words that only make sense around a date ("notes from oct 3"); dropped
// from the text search when a date is found.
var dateFiller = map[string]bool{"on": true, "from": true, "of": true, "the": true, "in": true, "at": true}

// Words that just mean "my stuff" when asking for a date ("did you get the
// notes from monday"); dropped anywhere in the query when a date is found,
// along with everyday words (vocab.IsCommonWord).
var dateGeneric = map[string]bool{
	"notes": true, "note": true, "slides": true, "slide": true, "lecture": true, "lectures": true,
	"class": true, "classes": true, "everything": true, "all": true, "stuff": true, "material": true, "materials": true,
}

type qword struct {
	text       string // lower-case, trailing ",.;" removed
	start, end int    // byte offsets in the query
	quoted     bool
}

func splitWords(raw string) []qword {
	var out []qword
	inQuote := false
	start := -1
	flush := func(end int) {
		if start >= 0 {
			w := strings.ToLower(strings.TrimRight(raw[start:end], ",.;?!"))
			out = append(out, qword{text: w, start: start, end: end, quoted: inQuote})
			start = -1
		}
	}
	for i, r := range raw {
		switch {
		case r == '"':
			flush(i)
			inQuote = !inQuote
		case unicode.IsSpace(r):
			flush(i)
		default:
			if start < 0 {
				start = i
			}
		}
	}
	flush(len(raw))
	return out
}

// ExtractDate finds one date expression in an unquoted part of the query and
// returns the query without it, plus the filter. dayFirst reads 3/10 as
// 3 October instead of March 10. Quoted words are never read as dates.
//
// Understood: 2026-10-03, 10/3, 10/3/26, Oct 3, October 3rd, 3 Oct 2026,
// October (a whole month), today, yesterday, monday, last monday, this week,
// last week; "since"/"after" or "before"/"until" in front make it a range.
func ExtractDate(raw string, now time.Time, dayFirst bool) (string, *DateFilter) {
	ws := splitWords(raw)
	for i := range ws {
		if ws[i].quoted {
			continue
		}
		f, n := dateAt(ws, i, now, dayFirst)
		if f == nil {
			continue
		}
		first, last := i, i+n-1
		// "since oct 3", "before monday"
		if first > 0 && !ws[first-1].quoted {
			switch ws[first-1].text {
			case "since", "after":
				f.To, f.Month, f.Day = "", 0, 0
				if f.From == "" { // year-less: take the most recent one
					return raw, nil
				}
				f.Label = "since " + f.Label
				first--
			case "before", "until", "till":
				if f.To == "" {
					return raw, nil
				}
				f.From = ""
				f.Label = "until " + f.Label
				first--
			}
		}
		// Drop "from", "on", ... right before the date.
		for first > 0 && !ws[first-1].quoted && dateFiller[ws[first-1].text] {
			first--
		}
		f.Text = strings.TrimRight(strings.TrimSpace(raw[ws[first].start:ws[last].end]), ",.;?!")
		var b strings.Builder
		pos := 0
		for k, w := range ws {
			drop := k >= first && k <= last ||
				!w.quoted && (dateGeneric[w.text] || dateFiller[w.text] || vocab.IsCommonWord(w.text))
			if drop {
				b.WriteString(raw[pos:w.start])
				pos = w.end
			}
		}
		b.WriteString(raw[pos:])
		return strings.Join(strings.Fields(b.String()), " "), f
	}
	return raw, nil
}

// dateAt tries to read a date starting at word i; returns the filter and how
// many words it used.
func dateAt(ws []qword, i int, now time.Time, dayFirst bool) (*DateFilter, int) {
	w := ws[i].text
	next := func(k int) string {
		if i+k < len(ws) && !ws[i+k].quoted {
			return ws[i+k].text
		}
		return ""
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	day := func(t time.Time) *DateFilter {
		d := t.Format(dateLayout)
		return &DateFilter{From: d, To: d, Label: t.Format("Mon, Jan 2, 2006")}
	}

	switch w {
	case "today":
		return day(today), 1
	case "yesterday":
		return day(today.AddDate(0, 0, -1)), 1
	case "last", "this":
		if wd, ok := weekdays[next(1)]; ok {
			back := (int(today.Weekday()) - int(wd) + 7) % 7
			if w == "last" && back == 0 {
				back = 7
			}
			return day(today.AddDate(0, 0, -back)), 2
		}
		if next(1) == "week" {
			monday := today.AddDate(0, 0, -((int(today.Weekday()) + 6) % 7))
			if w == "last" {
				monday = monday.AddDate(0, 0, -7)
			}
			sunday := monday.AddDate(0, 0, 6)
			return &DateFilter{From: monday.Format(dateLayout), To: sunday.Format(dateLayout),
				Label: "week of " + monday.Format("Jan 2, 2006")}, 2
		}
		return nil, 0
	}
	if wd, ok := weekdays[w]; ok && len(w) >= 3 {
		// Most recent such day, today included.
		back := (int(today.Weekday()) - int(wd) + 7) % 7
		return day(today.AddDate(0, 0, -back)), 1
	}

	// ISO: 2026-10-03 or 2026/10/03
	if t, err := time.ParseInLocation(dateLayout, strings.ReplaceAll(w, "/", "-"), now.Location()); err == nil && len(w) == 10 {
		return day(t), 1
	}

	// Numeric: 10/3, 10/3/26, 10/3/2026 (or day first)
	if parts := strings.Split(w, "/"); len(parts) == 2 || len(parts) == 3 {
		nums := make([]int, len(parts))
		for k, p := range parts {
			n, err := strconv.Atoi(p)
			if err != nil || n <= 0 {
				return nil, 0
			}
			nums[k] = n
		}
		m, d := nums[0], nums[1]
		if dayFirst {
			m, d = d, m
		}
		if len(nums) == 2 {
			return yearless(time.Month(m), d)
		}
		y := nums[2]
		if y < 100 {
			y += 2000
		}
		return exact(y, time.Month(m), d, now.Location(), 1)
	}

	// Month name forms: "oct 3", "october 3rd 2026", "oct 3, 2026", "oct 2026", "october".
	if m, ok := monthNames[w]; ok {
		if d, ok := dayNumber(next(1)); ok {
			if y, ok := yearNumber(next(2)); ok {
				return exact(y, m, d, now.Location(), 3)
			}
			f, _ := yearless(m, d)
			return f, 2
		}
		if y, ok := yearNumber(next(1)); ok {
			first := time.Date(y, m, 1, 0, 0, 0, 0, now.Location())
			return &DateFilter{From: first.Format(dateLayout), To: first.AddDate(0, 1, -1).Format(dateLayout),
				Label: first.Format("January 2006")}, 2
		}
		// A bare month: only full names, and not ones that are also common words.
		if len(w) > 3 && w != "may" && w != "march" && w != "august" {
			return &DateFilter{Month: int(m), Label: m.String()}, 1
		}
		return nil, 0
	}
	// "3 oct", "3rd october 2026"
	if d, ok := dayNumber(w); ok {
		if m, ok := monthNames[next(1)]; ok {
			if y, ok := yearNumber(next(2)); ok {
				return exact(y, m, d, now.Location(), 3)
			}
			f, _ := yearless(m, d)
			return f, 2
		}
	}
	return nil, 0
}

// exact returns a one-day filter, or nil for an impossible date. n is passed
// through as the number of words used.
func exact(y int, m time.Month, d int, loc *time.Location, n int) (*DateFilter, int) {
	t := time.Date(y, m, d, 0, 0, 0, 0, loc)
	if m < 1 || m > 12 || t.Day() != d || y < 1900 || y > 2200 {
		return nil, 0
	}
	return &DateFilter{From: t.Format(dateLayout), To: t.Format(dateLayout), Label: t.Format("Mon, Jan 2, 2006")}, n
}

func yearless(m time.Month, d int) (*DateFilter, int) {
	if m < 1 || m > 12 || d < 1 || d > 31 {
		return nil, 0
	}
	// Feb 29 exists in leap years only; checking against 2024 accepts it.
	if time.Date(2024, m, d, 0, 0, 0, 0, time.UTC).Day() != d {
		return nil, 0
	}
	return &DateFilter{Month: int(m), Day: d, Label: fmt.Sprintf("%s %d (any year)", m.String()[:3], d)}, 1
}

func dayNumber(s string) (int, bool) {
	s = strings.TrimRight(s, ",")
	for _, suf := range []string{"st", "nd", "rd", "th"} {
		s = strings.TrimSuffix(s, suf)
	}
	n, err := strconv.Atoi(s)
	return n, err == nil && n >= 1 && n <= 31
}

func yearNumber(s string) (int, bool) {
	n, err := strconv.Atoi(strings.TrimRight(s, ","))
	return n, err == nil && len(s) == 4 && n >= 1900 && n <= 2200
}
