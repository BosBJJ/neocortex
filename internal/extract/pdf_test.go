package extract

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/ledongthuc/pdf"
)

// buildPDF writes a PDF with one page per content stream. The font has a
// /Widths table (every glyph 500/1000 em) so glyph widths are known.
func buildPDF(streams ...string) []byte {
	widths := strings.TrimSpace(strings.Repeat("500 ", 95))
	return buildPDFFont(fmt.Sprintf("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /FirstChar 32 /LastChar 126 /Widths [%s] >>", widths), streams...)
}

func buildPDFFont(font string, streams ...string) []byte {
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"", // pages, filled below
		font,
	}
	var kids []string
	for i, st := range streams {
		kids = append(kids, fmt.Sprintf("%d 0 R", 4+2*i))
		objs = append(objs,
			fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", 5+2*i),
			fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(st), st))
	}
	objs[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(streams))
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	var offs []int
	for i, o := range objs {
		offs = append(offs, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	x := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, o := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, x)
	return b.Bytes()
}

// perGlyph draws every character in its own BT/ET block at an absolute
// position, like many slide exporters do. Words are separated by a gap
// (no space glyph). size 20 => each glyph advances 10pt.
func perGlyph(lines ...string) string {
	var sb strings.Builder
	y := 700.0
	for _, line := range lines {
		x := 72.0
		for _, r := range line {
			if r == ' ' {
				x += 8 // word gap, no glyph drawn
				continue
			}
			fmt.Fprintf(&sb, "BT /F1 20 Tf %.1f %.1f Td (%c) Tj ET\n", x, y, r)
			x += 10
		}
		y -= 30
	}
	return sb.String()
}

func TestPDFPerGlyphText(t *testing.T) {
	pdf := buildPDF(
		perGlyph("Welcome to CS110", "Principles of Computer Systems"),
		"BT /F1 18 Tf 72 720 Td (Normal text line) Tj 0 -24 Td (Second line) Tj ET",
		// Fake bold: the same text drawn twice, slightly offset.
		"BT /F1 18 Tf 72 720 Td (Bold) Tj ET BT /F1 18 Tf 72.4 720 Td (Bold) Tj ET",
	)
	pages, err := Pages("pdf", pdf)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"Welcome to CS110\nPrinciples of Computer Systems",
		"Normal text line\nSecond line",
		"Bold",
	}
	if len(pages) != len(want) {
		t.Fatalf("got %d pages", len(pages))
	}
	for i := range want {
		if pages[i] != want[i] {
			t.Errorf("page %d:\n got %q\nwant %q", i+1, pages[i], want[i])
		}
	}
}

func TestPDFWithoutWidthsFallsBack(t *testing.T) {
	// Same as buildPDF but the font has no /Widths.
	pdf := buildPDFFont("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		"BT /F1 18 Tf 72 720 Td (Light reactions in the chloroplast) Tj ET")
	pages, err := Pages("pdf", pdf)
	if err != nil {
		t.Fatal(err)
	}
	if pages[0] != "Light reactions in the chloroplast" {
		t.Fatalf("got %q", pages[0])
	}
}

// cidFontPDF builds a PDF whose font is a Type0/CID font with Identity-H
// encoding, /W widths and a ToUnicode map (code == Unicode for simplicity),
// like Chrome/Skia-based exporters (Quip, Google Slides "Download as PDF").
func cidFontPDF(streams ...string) []byte {
	cmap := `/CIDInit /ProcSet findresource begin
12 dict begin
begincmap
/CIDSystemInfo << /Registry (Adobe) /Ordering (UCS) /Supplement 0 >> def
/CMapName /Adobe-Identity-UCS def
/CMapType 2 def
1 begincodespacerange
<0000> <FFFF>
endcodespacerange
1 beginbfrange
<0020> <007E> <0020>
endbfrange
endcmap
CMapName currentdict /CMap defineresource pop
end
end`
	font := "<< /Type /Font /Subtype /Type0 /BaseFont /AAAAAA+Georgia /Encoding /Identity-H " +
		"/DescendantFonts [<< /Type /Font /Subtype /CIDFontType2 /BaseFont /AAAAAA+Georgia " +
		"/CIDSystemInfo << /Registry (Adobe) /Ordering (Identity) /Supplement 0 >> /DW 1000 /W [32 126 500] >>] " +
		"/ToUnicode 99 0 R >>"
	return buildPDFObjects(font, cmap, streams...)
}

// buildPDFObjects is buildPDFFont plus a ToUnicode stream at a fixed object.
func buildPDFObjects(font, cmap string, streams ...string) []byte {
	n := 3 + 2*len(streams) + 1 // object number for the CMap stream
	font = strings.Replace(font, "99 0 R", fmt.Sprintf("%d 0 R", n), 1)
	objs := []string{"<< /Type /Catalog /Pages 2 0 R >>", "", font}
	var kids []string
	for i, st := range streams {
		kids = append(kids, fmt.Sprintf("%d 0 R", 4+2*i))
		objs = append(objs,
			fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", 5+2*i),
			fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(st), st))
	}
	objs[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(streams))
	objs = append(objs, fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(cmap), cmap))
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	var offs []int
	for i, o := range objs {
		offs = append(offs, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	x := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, o := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, x)
	return b.Bytes()
}

func hex2(s string) string {
	var sb strings.Builder
	sb.WriteString("<")
	for _, r := range s {
		fmt.Fprintf(&sb, "%04X", r)
	}
	sb.WriteString(">")
	return sb.String()
}

func TestPDFCIDFontText(t *testing.T) {
	// Page 1: every glyph in its own BT block (absolute Td), words split by gaps.
	var perGlyph strings.Builder
	y := 700.0
	for _, line := range []string{"Welcome to CS110", "Principles of Computer Systems"} {
		x := 72.0
		for _, r := range line {
			if r == ' ' {
				x += 6
				continue
			}
			fmt.Fprintf(&perGlyph, "BT /F1 20 Tf %.1f %.1f Td %s Tj ET\n", x, y, hex2(string(r)))
			x += 10 // 500/1000 * 20
		}
		y -= 30
	}
	// Page 2: Chrome/Skia style: flipped CTM, per-word Tm with a negative d,
	// multi-glyph 2-byte strings, and TJ kerning.
	skia := "1 0 0 -1 0 792 cm\n" +
		"BT /F1 18 Tf 1 0 0 -1 72 100 Tm " + hex2("Lecture") + " Tj ET\n" +
		"BT /F1 18 Tf 1 0 0 -1 140 100 Tm " + hex2("Examples") + " Tj ET\n" +
		"BT /F1 18 Tf 1 0 0 -1 72 130 Tm [" + hex2("myth") + " -40 " + hex2("machines") + "] TJ ET\n"
	pages, err := Pages("pdf", cidFontPDF(perGlyph.String(), skia))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"Welcome to CS110\nPrinciples of Computer Systems",
		"Lecture Examples\nmythmachines", // -40 kerning is a tight gap, not a word space
	}
	for i := range want {
		if i >= len(pages) || pages[i] != want[i] {
			t.Errorf("page %d:\n got %q\nwant %q", i+1, pages[i], want[i])
		}
	}
}

// The library's own plain-text path is what produced one letter per line.
func TestOldPathWasBroken(t *testing.T) {
	stream := "BT /F1 20 Tf 72 700 Td " + hex2("C") + " Tj ET BT /F1 20 Tf 82 700 Td " + hex2("S") + " Tj ET"
	r, err := pdf.NewReader(bytes.NewReader(cidFontPDF(stream)), int64(len(cidFontPDF(stream))))
	if err != nil {
		t.Fatal(err)
	}
	old, _ := r.Page(1).GetPlainText(nil)
	if strings.TrimSpace(old) != "C\nS" {
		t.Fatalf("expected the library to split letters, got %q", old)
	}
	if got, _ := Pages("pdf", cidFontPDF(stream)); got[0] != "CS" {
		t.Fatalf("new path: got %q", got[0])
	}
}

func TestBulletDrawnAfterText(t *testing.T) {
	// Text first, then its bullet to the left on the same baseline (as in
	// Quip / Chrome exports), then the next line.
	stream := "BT /F1 15 Tf 100 650 Td (Staff and Students) Tj ET\n" +
		"BT /F1 15 Tf 82 650 Td (*) Tj ET\n" +
		"BT /F1 15 Tf 115 630 Td (445 students) Tj ET\n" +
		"BT /F1 15 Tf 97 630 Td (o) Tj ET\n" +
		// A wrapped item: both lines first, then the bullet for line one.
		"BT /F1 15 Tf 115 610 Td (Each of you should be) Tj ET\n" +
		"BT /F1 15 Tf 115 592 Td (covered in CS107.) Tj ET\n" +
		"BT /F1 15 Tf 97 610 Td (o) Tj ET\n"
	pages, err := Pages("pdf", buildPDF(stream))
	if err != nil {
		t.Fatal(err)
	}
	if want := "* Staff and Students\no 445 students\no Each of you should be\ncovered in CS107."; pages[0] != want {
		t.Fatalf("got %q, want %q", pages[0], want)
	}
}
