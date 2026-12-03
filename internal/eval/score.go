package eval

import (
	"path/filepath"
	"strings"

	"github.com/dshills/prism/internal/review"
)

// Match is how a review's findings scored against a case.
type Match struct {
	// Caught maps each caught bug's ID to the first finding that caught it.
	Caught map[string]review.Finding
	// Hits is the most bugs that can be caught by different findings: the
	// size of a one-to-one matching of findings to the bugs they catch. A
	// finding that catches two bugs is one hit, and so are two findings
	// that both catch only the same bug.
	Hits int
	// Extra are the findings that caught no seeded bug. On a buggy case some
	// may be real issues; on a control case they are all false.
	Extra []review.Finding
}

// Score matches findings against the case's bugs.
func Score(c Case, findings []review.Finding) Match {
	m := Match{Caught: map[string]review.Finding{}}
	catches := make([][]int, len(findings)) // finding -> indexes of the bugs it catches
	for i, f := range findings {
		for j, b := range c.Bugs {
			if b.CaughtBy(f) {
				catches[i] = append(catches[i], j)
				if _, ok := m.Caught[b.ID]; !ok {
					m.Caught[b.ID] = f
				}
			}
		}
		if len(catches[i]) == 0 {
			m.Extra = append(m.Extra, f)
		}
	}
	m.Hits = maxMatching(catches, len(c.Bugs))
	return m
}

// maxMatching is the size of a largest one-to-one matching of findings to
// bugs, where catches[i] lists the bugs finding i catches (Kuhn's
// augmenting paths; a case has a handful of each).
func maxMatching(catches [][]int, bugs int) int {
	owner := make([]int, bugs) // bug -> matched finding, or -1
	for j := range owner {
		owner[j] = -1
	}
	var try func(i int, seen []bool) bool
	try = func(i int, seen []bool) bool {
		for _, j := range catches[i] {
			if seen[j] {
				continue
			}
			seen[j] = true
			if owner[j] < 0 || try(owner[j], seen) {
				owner[j] = i
				return true
			}
		}
		return false
	}
	n := 0
	for i := range catches {
		if try(i, make([]bool, bugs)) {
			n++
		}
	}
	return n
}

// FalsePositives is how many extra findings on a control case are medium or
// high: the ones that would have blocked a change or worried someone.
func (m Match) FalsePositives(c Case) int {
	if !c.Control() {
		return 0
	}
	n := 0
	for _, f := range m.Extra {
		if review.SeverityRank(f.Severity) >= review.SeverityRank(review.SeverityMedium) {
			n++
		}
	}
	return n
}

// CaughtBy reports whether finding f catches the bug: near one of its
// places, and naming one of its keywords.
func (b Bug) CaughtBy(f review.Finding) bool {
	near := false
	for _, at := range b.Locs() {
		if near {
			break
		}
		for _, loc := range f.Locations {
			if strings.TrimPrefix(filepath.ToSlash(loc.Path), "./") != at.Path || loc.Lines.Start <= 0 {
				continue
			}
			end := max(loc.Lines.End, loc.Lines.Start)
			if loc.Lines.Start <= at.Line+at.Tolerance && end >= at.Line-at.Tolerance {
				near = true
			}
		}
	}
	if !near {
		return false
	}
	text := strings.ToLower(f.Title + "\n" + f.Message + "\n" + f.Suggestion)
	for _, kw := range b.Keywords {
		if strings.Contains(text, strings.ToLower(kw)) {
			return true
		}
	}
	return false
}
