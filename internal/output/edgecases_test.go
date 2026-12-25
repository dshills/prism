package output

import (
	"strings"
	"testing"

	"github.com/dshills/prism/internal/review"
)

// Code that holds a fence stays inside its own.
func TestMarkdownWriter_FenceAndLocation(t *testing.T) {
	f := review.Finding{Title: "t", Severity: review.SeverityHigh, Suggestion: "```go\nx := f()\n```",
		Fix:       &review.Fix{Before: "a", After: "````"},
		Locations: []review.Location{{Path: "a.md"}}}
	got := render(t, &MarkdownWriter{}, coverageReport(review.Coverage{}, f))
	if !strings.Contains(got, "````\n```go\nx := f()\n```\n````\n") || !strings.Contains(got, "`````diff\n-a\n+````\n`````\n") {
		t.Errorf("fences do not hold:\n%s", got)
	}
	if !strings.Contains(got, "**`a.md`**") || strings.Contains(got, "0-0") {
		t.Errorf("a finding with no lines shows some:\n%s", got)
	}
}

// A path is a URI in SARIF, and a path again when read back.
func TestSARIF_PathIsURI(t *testing.T) {
	path := "docs/my file#1 100%.go"
	f := review.Finding{ID: "aaaaaaaaaaaaaaaa", Title: "only a title", Severity: review.SeverityHigh,
		Locations: []review.Location{{Path: path, Lines: review.LineRange{Start: 1, End: 1}}}}
	got := render(t, &SARIFWriter{}, coverageReport(review.Coverage{}, f))
	if !strings.Contains(got, `"docs/my%20file%231%20100%25.go"`) {
		t.Errorf("uri not escaped:\n%s", got)
	}
	if strings.Contains(got, `"text": ""`) {
		t.Error("empty result message")
	}
	back, err := review.ReportFindings([]byte(got))
	if err != nil || len(back) != 1 || back[0].Locations[0].Path != path {
		t.Errorf("read back %+v, %v", back, err)
	}
}
