package extract

import (
	"math"
	"sort"
	"strings"

	"github.com/ledongthuc/pdf"
)

// This file rebuilds the text of a PDF page from positioned text runs.
//
// The pdf library's own helpers fall short for slide decks:
//   - GetPlainText starts a new line at every BT block, and many exporters
//     draw each glyph in its own block, giving one letter per line.
//   - Content() only knows glyph widths for simple fonts (/Widths). Embedded
//     CID fonts (Type0, Identity-H), used by Chrome-based exporters such as
//     Quip or Google Slides, get width 0, so positions are wrong.
//
// So we interpret the text operators ourselves, with width lookup for both
// font kinds, and emit one run per shown string with its start and end point.

type matrix [3][3]float64

var identity = matrix{{1, 0, 0}, {0, 1, 0}, {0, 0, 1}}

func (m matrix) mul(n matrix) matrix {
	var r matrix
	for i := 0; i < 3; i++ {
		for j := 0; j < 3; j++ {
			for k := 0; k < 3; k++ {
				r[i][j] += m[i][k] * n[k][j]
			}
		}
	}
	return r
}

func translate(x, y float64) matrix { return matrix{{1, 0, 0}, {0, 1, 0}, {x, y, 1}} }

// textRun is one shown string in page space.
type textRun struct {
	s          string
	x, y       float64 // start point
	endX, endY float64 // pen position after the string
	size       float64 // effective font size
	estimated  bool    // widths were guessed (font had no metrics)
}

// fontInfo decodes a font's codes to text and measures them.
type fontInfo struct {
	enc      pdf.TextEncoding
	twoByte  bool
	widths   map[int]float64 // in 1/1000 em
	defWidth float64
	known    bool // false if the font has no width metrics at all
}

func loadFont(p pdf.Page, name string) *fontInfo {
	f := p.Font(name)
	fi := &fontInfo{enc: f.Encoder(), widths: map[int]float64{}}
	if f.V.Key("Subtype").Name() == "Type0" {
		// CID font: 2-byte codes (Identity-H/V and nearly all others in practice).
		fi.twoByte = true
		desc := f.V.Key("DescendantFonts").Index(0)
		fi.defWidth = 1000
		if dw := desc.Key("DW"); dw.Kind() == pdf.Integer || dw.Kind() == pdf.Real {
			fi.defWidth = dw.Float64()
		}
		// /W: [c [w1 w2 ...]  cFirst cLast w  ...]
		w := desc.Key("W")
		for i := 0; i < w.Len(); {
			first := int(w.Index(i).Int64())
			if i+1 < w.Len() && w.Index(i+1).Kind() == pdf.Array {
				arr := w.Index(i + 1)
				for j := 0; j < arr.Len() && j < 65536; j++ {
					fi.widths[first+j] = arr.Index(j).Float64()
				}
				i += 2
			} else if i+2 < w.Len() {
				last := int(w.Index(i + 1).Int64())
				width := w.Index(i + 2).Float64()
				for c := first; c <= last && c-first < 65536; c++ {
					fi.widths[c] = width
				}
				i += 3
			} else {
				break
			}
		}
		fi.known = true
		return fi
	}
	// Simple font: /FirstChar + /Widths.
	ws := f.V.Key("Widths")
	first := f.FirstChar()
	for i := 0; i < ws.Len(); i++ {
		fi.widths[first+i] = ws.Index(i).Float64()
	}
	fi.known = ws.Len() > 0
	fi.defWidth = 500 // rough average glyph width, used only when metrics are missing
	if fd := f.V.Key("FontDescriptor").Key("MissingWidth"); fi.known && (fd.Kind() == pdf.Integer || fd.Kind() == pdf.Real) {
		fi.defWidth = fd.Float64()
	}
	return fi
}

// codes splits a raw string into character codes.
func (fi *fontInfo) codes(raw string) []int {
	b := []byte(raw)
	if fi.twoByte {
		out := make([]int, 0, len(b)/2)
		for i := 0; i+1 < len(b); i += 2 {
			out = append(out, int(b[i])<<8|int(b[i+1]))
		}
		return out
	}
	out := make([]int, len(b))
	for i, c := range b {
		out[i] = int(c)
	}
	return out
}

func (fi *fontInfo) width(code int) float64 {
	if w, ok := fi.widths[code]; ok && w > 0 {
		return w
	}
	return fi.defWidth
}

type textState struct {
	ctm                    matrix
	font                   *fontInfo
	size, tc, tw, th, lead float64
}

// pageRuns interprets the page's content stream and returns its text runs.
func pageRuns(p pdf.Page) []textRun {
	contents := p.V.Key("Contents")
	if contents.Kind() == pdf.Null {
		return nil
	}
	fonts := map[string]*fontInfo{}
	st := textState{ctm: identity, th: 1}
	var stack []textState
	tm, tlm := identity, identity
	var runs []textRun

	show := func(raw string) {
		if st.font == nil {
			return
		}
		m := tm.mul(st.ctm)
		start := m // its translation row is where the string starts
		size := st.size * math.Hypot(m[1][0], m[1][1])
		tx := 0.0
		for _, c := range st.font.codes(raw) {
			adv := st.font.width(c)/1000*st.size + st.tc
			if !st.font.twoByte && c == 32 {
				adv += st.tw
			}
			tx += adv * st.th
		}
		tm = translate(tx, 0).mul(tm)
		end := tm.mul(st.ctm)
		text := st.font.enc.Decode(raw)
		if text == "" {
			return
		}
		runs = append(runs, textRun{
			s: text, x: start[2][0], y: start[2][1], endX: end[2][0], endY: end[2][1],
			size: size, estimated: !st.font.known,
		})
	}
	nextLine := func() {
		tlm = translate(0, -st.lead).mul(tlm)
		tm = tlm
	}
	num := func(v pdf.Value) float64 { return v.Float64() }

	pdf.Interpret(contents, func(stk *pdf.Stack, op string) {
		n := stk.Len()
		args := make([]pdf.Value, n)
		for i := n - 1; i >= 0; i-- {
			args[i] = stk.Pop()
		}
		switch op {
		case "q":
			stack = append(stack, st)
		case "Q":
			if len(stack) > 0 {
				st = stack[len(stack)-1]
				stack = stack[:len(stack)-1]
			}
		case "cm":
			if n == 6 {
				m := matrix{{num(args[0]), num(args[1]), 0}, {num(args[2]), num(args[3]), 0}, {num(args[4]), num(args[5]), 1}}
				st.ctm = m.mul(st.ctm)
			}
		case "BT":
			tm, tlm = identity, identity
		case "Tf":
			if n == 2 {
				name := args[0].Name()
				if fonts[name] == nil {
					fonts[name] = loadFont(p, name)
				}
				st.font, st.size = fonts[name], num(args[1])
			}
		case "Tc":
			if n == 1 {
				st.tc = num(args[0])
			}
		case "Tw":
			if n == 1 {
				st.tw = num(args[0])
			}
		case "Tz":
			if n == 1 {
				st.th = num(args[0]) / 100
			}
		case "TL":
			if n == 1 {
				st.lead = num(args[0])
			}
		case "Td", "TD":
			if n == 2 {
				if op == "TD" {
					st.lead = -num(args[1])
				}
				tlm = translate(num(args[0]), num(args[1])).mul(tlm)
				tm = tlm
			}
		case "Tm":
			if n == 6 {
				tlm = matrix{{num(args[0]), num(args[1]), 0}, {num(args[2]), num(args[3]), 0}, {num(args[4]), num(args[5]), 1}}
				tm = tlm
			}
		case "T*":
			nextLine()
		case "Tj":
			if n == 1 {
				show(args[0].RawString())
			}
		case "'":
			if n == 1 {
				nextLine()
				show(args[0].RawString())
			}
		case "\"":
			if n == 3 {
				st.tw, st.tc = num(args[0]), num(args[1])
				nextLine()
				show(args[2].RawString())
			}
		case "TJ":
			if n == 1 {
				arr := args[0]
				for i := 0; i < arr.Len(); i++ {
					v := arr.Index(i)
					if v.Kind() == pdf.String {
						show(v.RawString())
					} else {
						// Kerning: move left by v/1000 em.
						tm = translate(-v.Float64()/1000*st.size*st.th, 0).mul(tm)
					}
				}
			}
		}
	})
	return runs
}

// runsToText joins runs into lines. Runs on the same baseline as one of the
// last few lines join it and are ordered left to right (exporters often draw a
// bullet after its line's text); anything else starts a new line. Within a
// line, a word-sized horizontal gap becomes a space. A run drawn again on the
// same spot (fake bold, shadows) is dropped.
func runsToText(runs []textRun) string {
	type key struct {
		s    string
		x, y int
	}
	seen := map[key]bool{}
	var lines [][]*textRun
	for i := range runs {
		r := &runs[i]
		kx, ky := int(math.Round(r.x/2)), int(math.Round(r.y/2))
		dup := false
		for dx := -1; dx <= 1 && !dup; dx++ {
			for dy := -1; dy <= 1 && !dup; dy++ {
				dup = seen[key{r.s, kx + dx, ky + dy}]
			}
		}
		if dup && strings.TrimSpace(r.s) != "" {
			continue
		}
		seen[key{r.s, kx, ky}] = true
		// Join the line on this baseline if it is one of the last few (a
		// bullet for a wrapped item is drawn after all of the item's lines).
		joined := false
		for j := len(lines) - 1; j >= 0 && j >= len(lines)-4; j-- {
			first := lines[j][0]
			if math.Abs(r.y-first.y) <= 0.5*math.Max(runSize(r), runSize(first)) {
				lines[j] = append(lines[j], r)
				joined = true
				break
			}
		}
		if !joined {
			lines = append(lines, []*textRun{r})
		}
	}

	var sb strings.Builder
	for li, line := range lines {
		if li > 0 {
			sb.WriteString("\n")
		}
		sort.SliceStable(line, func(a, b int) bool { return line[a].x < line[b].x })
		endsInSpace := true
		for i, r := range line {
			if i > 0 {
				prev := line[i-1]
				size := math.Max(runSize(r), runSize(prev))
				spaceGap := 0.2 * size
				if prev.estimated || r.estimated {
					spaceGap = 0.45 * size // guessed widths are unreliable
				}
				if r.x-prev.endX > spaceGap && !endsInSpace && !strings.HasPrefix(r.s, " ") {
					sb.WriteString(" ")
				}
			}
			sb.WriteString(r.s)
			endsInSpace = strings.HasSuffix(r.s, " ")
		}
	}
	return sb.String()
}

func runSize(r *textRun) float64 {
	if s := math.Abs(r.size); s >= 1 {
		return s
	}
	return 1
}
