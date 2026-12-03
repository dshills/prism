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
	// Extra are the findings that caught no seeded bug. On a buggy case some
	// may be real issues; on a control case they are all false.
	Extra []review.Finding
}

// Score matches findings against the case's bugs.
func Score(c Case, findings []review.Finding) Match {
	m := Match{Caught: map[string]review.Finding{}}
	for _, f := range findings {
		hit := false
		for _, b := range c.Bugs {
			if b.CaughtBy(f) {
				hit = true
				if _, ok := m.Caught[b.ID]; !ok {
					m.Caught[b.ID] = f
				}
			}
		}
		if !hit {
			m.Extra = append(m.Extra, f)
		}
	}
	return m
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
