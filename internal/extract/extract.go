// Package extract pulls searchable text out of slide files, one string per page/slide.
package extract

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/ledongthuc/pdf"
)

var ErrUnsupported = errors.New("unsupported file type: upload a .pdf or .pptx")

// Kind detects the file type from magic bytes, not just the extension.
func Kind(filename string, data []byte) (string, error) {
	ext := strings.ToLower(path.Ext(filename))
	switch {
	case bytes.HasPrefix(data, []byte("%PDF-")):
		return "pdf", nil
	case bytes.HasPrefix(data, []byte("PK\x03\x04")) && ext == ".pptx":
		return "pptx", nil
	}
	return "", ErrUnsupported
}

// Pages returns the text of each page (PDF) or slide (PPTX).
func Pages(kind string, data []byte) ([]string, error) {
	return PagesFrom(kind, bytes.NewReader(data), int64(len(data)))
}

// PagesFrom is Pages for a file read in pieces (a large stored file).
func PagesFrom(kind string, r io.ReaderAt, size int64) ([]string, error) {
	switch kind {
	case "pdf":
		return pdfPages(r, size)
	case "pptx":
		return pptxPages(r, size)
	}
	return nil, ErrUnsupported
}

const maxPages = 2000

func pdfPages(ra io.ReaderAt, size int64) (pages []string, err error) {
	// The PDF parser can panic on malformed input; never let that crash the server.
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("could not read PDF: %v", r)
		}
	}()
	r, err := pdf.NewReader(ra, size)
	if err != nil {
		return nil, fmt.Errorf("could not read PDF: %w", err)
	}
	n := r.NumPage()
	if n > maxPages {
		n = maxPages
	}
	for i := 1; i <= n; i++ {
		p := r.Page(i)
		if p.V.IsNull() {
			pages = append(pages, "")
			continue
		}
		pages = append(pages, normalizeSpace(pageText(p)))
	}
	return pages, nil
}

// TextVersion identifies the extraction logic. Slides stored with an older
// version are re-extracted from their encrypted originals after login.
//
//	1: pdf GetPlainText (broke into one letter per line on per-glyph PDFs)
//	2: lines rebuilt from the library's glyph positions (simple fonts only)
//	3: own text-position tracking with CID (Type0) font widths, see pdftext.go
//	4: runs on one baseline ordered left to right (bullets drawn after text)
const TextVersion = 4

// pageText rebuilds a page's lines from positioned text runs, falling back to
// the library's plain-text output if the page can't be interpreted.
func pageText(p pdf.Page) (txt string) {
	defer func() {
		if recover() != nil {
			txt = plainText(p)
		}
	}()
	if runs := pageRuns(p); len(runs) > 0 {
		return runsToText(runs)
	}
	return plainText(p)
}

func plainText(p pdf.Page) (txt string) {
	defer func() {
		if recover() != nil {
			txt = ""
		}
	}()
	txt, _ = p.GetPlainText(nil)
	return txt
}

var slideNameRe = regexp.MustCompile(`^ppt/slides/slide(\d+)\.xml$`)

const maxXMLSize = 20 << 20 // per slide, guards against zip bombs

func pptxPages(ra io.ReaderAt, size int64) ([]string, error) {
	zr, err := zip.NewReader(ra, size)
	if err != nil {
		return nil, fmt.Errorf("could not read PPTX: %w", err)
	}
	type slide struct {
		n    int
		text string
	}
	var slides []slide
	for _, f := range zr.File {
		m := slideNameRe.FindStringSubmatch(f.Name)
		if m == nil {
			continue
		}
		n, _ := strconv.Atoi(m[1])
		rc, err := f.Open()
		if err != nil {
			continue
		}
		txt, err := drawingText(io.LimitReader(rc, maxXMLSize))
		rc.Close()
		if err != nil {
			txt = ""
		}
		slides = append(slides, slide{n, txt})
		if len(slides) >= maxPages {
			break
		}
	}
	if len(slides) == 0 {
		return nil, errors.New("no slides found in PPTX")
	}
	// Slide file numbers usually match presentation order; good enough without
	// resolving presentation.xml relationships.
	sort.Slice(slides, func(i, j int) bool { return slides[i].n < slides[j].n })
	out := make([]string, len(slides))
	for i, s := range slides {
		out[i] = s.text
	}
	return out, nil
}

// drawingText collects <a:t> runs, inserting line breaks at paragraph ends.
func drawingText(r io.Reader) (string, error) {
	dec := xml.NewDecoder(r)
	var sb strings.Builder
	inText := false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return normalizeSpace(sb.String()), err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "t" {
				inText = true
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inText = false
			case "p":
				sb.WriteString("\n")
			}
		case xml.CharData:
			if inText {
				sb.Write(t)
			}
		}
	}
	return normalizeSpace(sb.String()), nil
}

var spaceRe = regexp.MustCompile(`[ \t\r\f\v]+`)
var blankLinesRe = regexp.MustCompile(`\n{3,}`)

func normalizeSpace(s string) string {
	s = spaceRe.ReplaceAllString(s, " ")
	s = blankLinesRe.ReplaceAllString(s, "\n\n")
	return strings.TrimSpace(s)
}

// Title returns the document's own title (PDF Info /Title, PPTX core
// properties, or the title placeholder on the first slide), cleaned up.
// It returns "" when the file has no meaningful title.
func Title(kind string, data []byte) string {
	return TitleFrom(kind, bytes.NewReader(data), int64(len(data)))
}

// TitleFrom is Title for a file read in pieces.
func TitleFrom(kind string, r io.ReaderAt, size int64) string {
	switch kind {
	case "pdf":
		return CleanTitle(pdfTitle(r, size))
	case "pptx":
		if t := CleanTitle(pptxCoreTitle(r, size)); t != "" {
			return t
		}
		return CleanTitle(pptxFirstSlideTitle(r, size))
	}
	return ""
}

func pdfTitle(ra io.ReaderAt, size int64) (title string) {
	defer func() {
		if recover() != nil {
			title = ""
		}
	}()
	r, err := pdf.NewReader(ra, size)
	if err != nil {
		return ""
	}
	return r.Trailer().Key("Info").Key("Title").Text()
}

func openZipFile(ra io.ReaderAt, size int64, name string) io.ReadCloser {
	zr, err := zip.NewReader(ra, size)
	if err != nil {
		return nil
	}
	for _, f := range zr.File {
		if f.Name == name {
			rc, err := f.Open()
			if err != nil {
				return nil
			}
			return rc
		}
	}
	return nil
}

func pptxCoreTitle(ra io.ReaderAt, size int64) string {
	rc := openZipFile(ra, size, "docProps/core.xml")
	if rc == nil {
		return ""
	}
	defer rc.Close()
	dec := xml.NewDecoder(io.LimitReader(rc, 1<<20))
	for {
		tok, err := dec.Token()
		if err != nil {
			return ""
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "title" {
			var s string
			if dec.DecodeElement(&s, &se) != nil {
				return ""
			}
			return s
		}
	}
}

// pptxFirstSlideTitle reads the text of the title placeholder on slide 1.
func pptxFirstSlideTitle(ra io.ReaderAt, size int64) string {
	rc := openZipFile(ra, size, "ppt/slides/slide1.xml")
	if rc == nil {
		return ""
	}
	defer rc.Close()
	dec := xml.NewDecoder(io.LimitReader(rc, maxXMLSize))
	depth, spDepth := 0, -1 // spDepth: depth of the current <p:sp>
	isTitle, inText := false, false
	var sb strings.Builder
	for {
		tok, err := dec.Token()
		if err != nil {
			return ""
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			switch t.Name.Local {
			case "sp":
				if spDepth == -1 {
					spDepth, isTitle = depth, false
					sb.Reset()
				}
			case "ph":
				for _, a := range t.Attr {
					if a.Name.Local == "type" && (a.Value == "title" || a.Value == "ctrTitle") {
						isTitle = true
					}
				}
			case "t":
				inText = true
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inText = false
			case "p":
				if spDepth != -1 {
					sb.WriteString(" ")
				}
			case "sp":
				if depth == spDepth {
					if isTitle {
						return sb.String()
					}
					spDepth = -1
				}
			}
			depth--
		case xml.CharData:
			if inText && spDepth != -1 {
				sb.Write(t)
			}
		}
	}
}

var (
	junkTitleRe  = regexp.MustCompile(`(?i)^(untitled|title|slide ?\d*|powerpoint presentation|presentation\d*|document\d*|click to (add|edit) (master )?title( style)?)$`)
	appPrefixRe  = regexp.MustCompile(`(?i)^microsoft (powerpoint|word) - `)
	fileExtRe    = regexp.MustCompile(`(?i)\.(pptx?|pdf|docx?|key|odp)$`)
	whitespaceRe = regexp.MustCompile(`\s+`)
)

// CleanTitle normalises a metadata title and drops placeholder values.
func CleanTitle(t string) string {
	t = whitespaceRe.ReplaceAllString(strings.TrimSpace(t), " ")
	t = appPrefixRe.ReplaceAllString(t, "")
	t = strings.TrimSpace(fileExtRe.ReplaceAllString(t, ""))
	if t == "" || junkTitleRe.MatchString(t) {
		return ""
	}
	if r := []rune(t); len(r) > 200 {
		t = string(r[:200])
	}
	return t
}
