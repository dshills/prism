package eval

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dshills/prism/internal/config"
	"github.com/dshills/prism/internal/review"
)

// Every case builds into a commit whose diff adds each bug's anchor line,
// and the Go cases vet: a review model's compile claims are checked with go
// vet, so a case that does not build would be judged on the wrong thing.
func TestCorpus(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not found")
	}
	_, goErr := exec.LookPath("go")
	cases, err := LoadCorpus()
	if err != nil {
		t.Fatal(err)
	}
	opts := DiffOptions(config.Default())
	for _, c := range cases {
		t.Run(c.ID, func(t *testing.T) {
			dir := t.TempDir()
			if err := Materialize(t.Context(), c, dir); err != nil {
				t.Fatal(err)
			}
			diff, err := CaseDiff(t.Context(), dir, opts)
			if err != nil {
				t.Fatal(err)
			}
			if len(diff.Files) == 0 {
				t.Fatal("empty diff")
			}
			for _, b := range c.Bugs {
				if !addsLine(diff.Diff, b.Anchor) {
					t.Errorf("%s: the diff does not add the anchor line %q", b.ID, b.Anchor)
				}
			}
			if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
				if goErr != nil {
					t.Skip("go not found: the case's Go code is not vetted")
				}
				cmd := exec.Command("go", "vet", "./...")
				cmd.Dir = dir
				cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=")
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Errorf("go vet: %v\n%s", err, out)
				}
			}
		})
	}
}

// addsLine reports whether diff adds a line containing s.
func addsLine(diff, s string) bool {
	for line := range strings.SplitSeq(diff, "\n") {
		if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++") && strings.Contains(line, s) {
			return true
		}
	}
	return false
}

func TestScore(t *testing.T) {
	c := Case{ID: "c", Bugs: []Bug{
		{ID: "c/a", Path: "x.go", Tolerance: 2, Keywords: []string{"deadlock"}, Line: 10},
		{ID: "c/b", Path: "x.go", Tolerance: 2, Keywords: []string{"leak"}, Line: 20},
	}}
	at := func(path string, start, end int, title string) review.Finding {
		return review.Finding{Title: title, Severity: review.SeverityHigh,
			Locations: []review.Location{{Path: path, Lines: review.LineRange{Start: start, End: end}}}}
	}
	m := Score(c, []review.Finding{
		at("x.go", 11, 0, "Possible DEADLOCK"),  // near a, keyword: caught (End 0 is Start)
		at("x.go", 13, 13, "deadlock"),          // 3 lines away: too far
		at("y.go", 20, 20, "leak"),              // other file
		at("./x.go", 1, 40, "Connection leak"),  // spans b, keyword: caught
		at("x.go", 10, 10, "Unchecked error"),   // near a, no keyword
		at("x.go", 0, 0, "deadlock and a leak"), // no line
	})
	if _, ok := m.Caught["c/a"]; !ok {
		t.Error("c/a not caught")
	}
	if f, ok := m.Caught["c/b"]; !ok || f.Title != "Connection leak" {
		t.Errorf("c/b caught by %+v, %v", f, ok)
	}
	if len(m.Extra) != 4 {
		t.Errorf("extra = %d, want 4", len(m.Extra))
	}
	if n := m.FalsePositives(c); n != 0 {
		t.Errorf("a buggy case has no false positives, got %d", n)
	}

	control := Case{ID: "clean"}
	low := at("x.go", 1, 1, "nit")
	low.Severity = review.SeverityLow
	m = Score(control, []review.Finding{at("x.go", 1, 1, "bug"), low})
	if n := m.FalsePositives(control); n != 1 {
		t.Errorf("control false positives = %d, want 1 (lows don't count)", n)
	}
}
