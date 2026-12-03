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
				for _, loc := range b.Locs() {
					if !addsLine(diff.Diff, loc.Anchor) {
						t.Errorf("%s: the diff does not add the anchor line %q", b.ID, loc.Anchor)
					}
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
		{ID: "c/a", Loc: Loc{Path: "x.go", Tolerance: 2, Line: 10}, Keywords: []string{"deadlock"}},
		{ID: "c/b", Loc: Loc{Path: "x.go", Tolerance: 2, Line: 20}, Keywords: []string{"leak"}},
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

// A bug that spans files is caught at any of its places.
func TestScore_Also(t *testing.T) {
	b := Bug{ID: "x/sorted", Loc: Loc{Path: "store.go", Tolerance: 2, Line: 30}, Keywords: []string{"sort"},
		Also: []Loc{{Path: "cache.go", Tolerance: 2, Line: 12}}}
	at := func(path string, line int) review.Finding {
		return review.Finding{Title: "Result no longer sorted", Locations: []review.Location{{Path: path, Lines: review.LineRange{Start: line, End: line}}}}
	}
	if !b.CaughtBy(at("store.go", 31)) || !b.CaughtBy(at("cache.go", 13)) {
		t.Error("a finding at either place should catch the bug")
	}
	if b.CaughtBy(at("cache.go", 30)) || b.CaughtBy(at("other.go", 12)) {
		t.Error("a finding elsewhere should not")
	}
}

// Run from a git hook, GIT_DIR points at the hook's repository; the case's
// diff must still be the case's, and the variable comes back afterwards.
func TestCaseDiff_IgnoresGitEnv(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not found")
	}
	cases, err := SelectCases([]string{"prober"}, "")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := Materialize(t.Context(), cases[0], dir); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_DIR", filepath.Join(t.TempDir(), "not-a-repo"))
	wd, _ := os.Getwd()
	diff, err := CaseDiff(t.Context(), dir, DiffOptions(config.Default()))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(diff.Diff, "health/prober.go") {
		t.Errorf("diff is not the case's:\n%.300s", diff.Diff)
	}
	// Neither the process environment nor the working directory changes.
	if now, _ := os.Getwd(); now != wd || !strings.HasSuffix(os.Getenv("GIT_DIR"), "not-a-repo") {
		t.Errorf("process changed: wd %q (was %q), GIT_DIR=%q", now, wd, os.Getenv("GIT_DIR"))
	}
}

// Hits are a one-to-one matching: two findings on bug A and one finding on
// both B and C are two hits, not three.
func TestScore_HitsMatching(t *testing.T) {
	c := Case{ID: "c", Bugs: []Bug{
		{ID: "c/a", Loc: Loc{Path: "x.go", Tolerance: 1, Line: 10}, Keywords: []string{"alpha"}},
		{ID: "c/b", Loc: Loc{Path: "x.go", Tolerance: 1, Line: 30}, Keywords: []string{"beta"}},
		{ID: "c/c", Loc: Loc{Path: "x.go", Tolerance: 1, Line: 32}, Keywords: []string{"gamma"}},
	}}
	at := func(start, end int, title string) review.Finding {
		return review.Finding{Title: title, Locations: []review.Location{{Path: "x.go", Lines: review.LineRange{Start: start, End: end}}}}
	}
	m := Score(c, []review.Finding{at(10, 10, "alpha"), at(10, 10, "alpha again"), at(30, 32, "beta and gamma")})
	if len(m.Caught) != 3 || m.Hits != 2 {
		t.Errorf("caught %d, hits %d; want 3 caught from 2 hits", len(m.Caught), m.Hits)
	}
	if m := Score(c, []review.Finding{at(10, 10, "alpha"), at(30, 30, "beta"), at(32, 32, "gamma")}); m.Hits != 3 {
		t.Errorf("three findings on three bugs: %d hits, want 3", m.Hits)
	}
}
