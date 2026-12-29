// Package guideline finds the review guidelines a repository keeps for its
// contributors and coding agents: REVIEW.md, and the parts of AGENTS.md and
// CLAUDE.md that say how code should be. It works on names and text; reading
// the files, always as they were before the change under review, is the
// caller's.
package guideline

import (
	"path"
	"regexp"
	"slices"
	"strings"
)

// Guideline is what one file asks of the code in its directory and below.
type Guideline struct {
	Path string
	Text string
	// Cut is set when the text was shortened to the size limit.
	Cut bool
}

// Dir is the directory the guideline covers; "." is the whole repository.
func (g Guideline) Dir() string { return path.Dir(g.Path) }

// AppliesTo reports whether the guideline covers file.
func (g Guideline) AppliesTo(file string) bool {
	return g.Dir() == "." || strings.HasPrefix(file, g.Dir()+"/")
}

// Limits on the text sent with every prompt.
const (
	maxFileBytes  = 12 << 10
	maxTotalBytes = 16 << 10
	// ReadLimit is how much of a file is worth reading: a long AGENTS.md can
	// have its relevant section anywhere.
	ReadLimit = 256 << 10
)

// reviewFile is written for reviews, so all of it counts. The others are
// instructions for coding agents, most of them about working in the
// repository.
const reviewFile = "REVIEW.md"

var names = []string{reviewFile, "AGENTS.md", "CLAUDE.md"}

// Candidates are the paths where guidelines for files may be: each name at
// the root and in every directory above a file, the most important first.
func Candidates(files []string) []string {
	dirs := []string{"."}
	for _, f := range files {
		for d := path.Dir(f); d != "." && d != "/" && !slices.Contains(dirs, d); d = path.Dir(d) {
			dirs = append(dirs, d)
		}
	}
	slices.SortStableFunc(dirs[1:], func(a, b string) int { return strings.Compare(a, b) })
	var out []string
	for _, name := range names {
		for _, d := range dirs {
			out = append(out, path.Join(d, name))
		}
	}
	return out
}

// Select is the guidelines in the files read, given as text by path, in the
// order of paths (Candidates).
func Select(paths []string, text map[string]string) []Guideline {
	var out []Guideline
	left := maxTotalBytes
	for _, p := range paths {
		t := strings.TrimSpace(text[p])
		if path.Base(p) != reviewFile {
			t = relevant(t)
		}
		// Without a space it is a symbolic link's target, not prose.
		if !strings.ContainsAny(t, " \t\n") || slices.ContainsFunc(out, func(g Guideline) bool { return g.Dir() == path.Dir(p) && g.Text == t }) {
			continue
		}
		g := Guideline{Path: p, Text: t}
		if limit := min(left, maxFileBytes); len(t) > limit {
			i := strings.LastIndexByte(t[:limit], '\n')
			if i <= 0 {
				continue
			}
			g.Text, g.Cut = t[:i], true
		}
		left -= len(g.Text)
		out = append(out, g)
	}
	return out
}

var (
	heading = regexp.MustCompile(`^(#{1,6})\s+(.*)`)
	// about matches the headings of sections that say how code should be.
	about = regexp.MustCompile(`(?i)\b(review(s|ing|ers?)?|conventions?|styles?|standards?|guidelines?|principles?|rules?|quality|security|invariants?)\b`)
)

// relevant is the sections of a Markdown file whose headings are about how
// code should be, each with its subsections.
func relevant(text string) string {
	var out []string
	titles := 0 // headings of level 1 so far
	in := 0     // the level of the section being kept; 0 when none is
	fence := ""
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case fence != "":
			if strings.HasPrefix(trimmed, fence) {
				fence = ""
			}
		case strings.HasPrefix(trimmed, "```"), strings.HasPrefix(trimmed, "~~~"):
			fence = trimmed[:3]
		default:
			m := heading.FindStringSubmatch(line)
			if m == nil {
				break
			}
			level := len(m[1])
			if in > 0 && level > in {
				break // a subsection
			}
			in = 0
			// A first heading of level 1 is the title of the whole file, and says
			// nothing about its sections. Later ones are sections.
			if level == 1 {
				titles++
			}
			if (level > 1 || titles > 1) && about.MatchString(m[2]) {
				in = level
			}
		}
		if in > 0 {
			out = append(out, line)
		}
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
