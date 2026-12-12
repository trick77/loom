package docgen

import (
	"strings"
	"testing"
)

func TestRenderSlideLayouts(t *testing.T) {
	for _, tc := range []struct {
		slide pptxSlide
		want  []string
	}{
		{pptxSlide{Layout: "bullets", Title: "Phase 1", Bullets: []string{"Plan", "Build"}}, []string{"<p:bg>", "Plan", "Build", `<a:buChar char="`}},
		{pptxSlide{Layout: "nonsense", Title: "T", Bullets: []string{"fallback"}}, []string{"<p:bg>", "fallback"}},
		{pptxSlide{Layout: "title", Title: "Lume", Subtitle: "Q3 Review"}, []string{"Lume", "Q3 Review", `algn="ctr"`}},
		{pptxSlide{Layout: "section", Title: "Part II"}, []string{"Part II", `<a:srgbClr val="C15F3C"/>`}},
		{pptxSlide{Layout: "two-column", Title: "Compare", ColumnsLeft: []string{"Left"}, ColumnsRight: []string{"Right"}}, []string{"Compare", "Left", "Right"}},
		{pptxSlide{Layout: "quote", Quote: "Ship it", Attribution: "Jan"}, []string{"Ship it", "Jan"}},
		{pptxSlide{Layout: "big-number", Title: "Growth", Number: "85%", Caption: "YoY"}, []string{"85%", "YoY"}},
		{pptxSlide{Layout: "table", Title: "Data", Table: [][]string{{"Name", "Value"}, {"A", "1"}}}, []string{"<a:tbl>", "Name", `<a:srgbClr val="C15F3C"/>`}},
	} {
		xml := renderSlide(tc.slide)
		for _, want := range tc.want {
			if !strings.Contains(xml, want) {
				t.Errorf("%s slide lacks %q:\n%s", tc.slide.Layout, want, xml)
			}
		}
	}
}
