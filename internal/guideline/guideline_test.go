package guideline

import (
	"slices"
	"strings"
	"testing"
)

func TestCandidates(t *testing.T) {
	got := Candidates([]string{"b/x/f.go", "main.go", "a/g.go", "a/h.go"})
	want := []string{
		"REVIEW.md", "a/REVIEW.md", "b/REVIEW.md", "b/x/REVIEW.md",
		"AGENTS.md", "a/AGENTS.md", "b/AGENTS.md", "b/x/AGENTS.md",
		"CLAUDE.md", "a/CLAUDE.md", "b/CLAUDE.md", "b/x/CLAUDE.md",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %v", got)
	}
}

const agents = `# Rules for agents
Be nice.

## Build
make

## Code style
Wrap errors.

### Naming
Short names.

` + "```sh\n# Build\n```" + `
Still style.

## Deploy
Ask first.
`

func TestSelect(t *testing.T) {
	got := Select(Candidates([]string{"a/g.go"}), map[string]string{
		"REVIEW.md":   "Check every SQL query.\n",
		"AGENTS.md":   agents,
		"CLAUDE.md":   "AGENTS.md", // a symbolic link
		"a/CLAUDE.md": agents,
	})
	if len(got) != 3 || got[0].Path != "REVIEW.md" || got[1].Path != "AGENTS.md" || got[2].Path != "a/CLAUDE.md" {
		t.Fatalf("got %+v", got)
	}
	text := got[1].Text
	for _, want := range []string{"Wrap errors", "Short names", "Still style"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q", want)
		}
	}
	for _, not := range []string{"Be nice", "make", "Ask first"} {
		if strings.Contains(text, not) {
			t.Errorf("has %q", not)
		}
	}
	if !got[1].AppliesTo("x.go") || !got[2].AppliesTo("a/b/x.go") || got[2].AppliesTo("ab/x.go") {
		t.Error("scope")
	}
}

func TestSelect_Limits(t *testing.T) {
	long := strings.Repeat("a rule of the house\n", 2000)
	got := Select(Candidates([]string{"a/g.go", "b/g.go"}), map[string]string{"REVIEW.md": long, "a/REVIEW.md": long, "b/REVIEW.md": long})
	total := 0
	for _, g := range got {
		total += len(g.Text)
		if !g.Cut || !strings.HasSuffix(g.Text, "house") {
			t.Errorf("%s: not cut at a line", g.Path)
		}
	}
	if len(got) < 2 || total > maxTotalBytes {
		t.Errorf("%d guidelines, %d bytes", len(got), total)
	}
}

// Of several headings of level 1, only the first is the file's title.
func TestRelevant_TopLevelSections(t *testing.T) {
	got := relevant("# Rules for agents\nintro\n# Build\nmake\n# Code style\nTabs.\n## Names\nShort.\n# Deploy\nno\n")
	if got != "# Code style\nTabs.\n## Names\nShort." {
		t.Errorf("got %q", got)
	}
}
