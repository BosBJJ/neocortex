package extract

import (
	"archive/zip"
	"bytes"
	"testing"
)

func TestCleanTitle(t *testing.T) {
	cases := map[string]string{
		"  Thermodynamics   Lecture 3 ":              "Thermodynamics Lecture 3",
		"Microsoft PowerPoint - Week 4 Alkenes.pptx": "Week 4 Alkenes",
		"PowerPoint Presentation":                    "",
		"Slide 1":                                    "",
		"Untitled":                                   "",
		"Click to edit Master title style":           "",
		"":                                           "",
	}
	for in, want := range cases {
		if got := CleanTitle(in); got != want {
			t.Errorf("CleanTitle(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPPTXFirstSlideTitle(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("ppt/slides/slide1.xml")
	w.Write([]byte(`<p:sld xmlns:p="p" xmlns:a="a"><p:cSld><p:spTree>
<p:sp><p:nvSpPr><p:nvPr><p:ph type="body"/></p:nvPr></p:nvSpPr><p:txBody><a:p><a:r><a:t>Dr Smith</a:t></a:r></a:p></p:txBody></p:sp>
<p:sp><p:nvSpPr><p:nvPr><p:ph type="ctrTitle"/></p:nvPr></p:nvSpPr><p:txBody><a:p><a:r><a:t>Organic</a:t></a:r><a:r><a:t> Chemistry</a:t></a:r></a:p><a:p><a:r><a:t>Lecture 5</a:t></a:r></a:p></p:txBody></p:sp>
</p:spTree></p:cSld></p:sld>`))
	zw.Close()
	if got := Title("pptx", buf.Bytes()); got != "Organic Chemistry Lecture 5" {
		t.Fatalf("got %q", got)
	}
}
