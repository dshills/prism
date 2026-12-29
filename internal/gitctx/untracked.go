package gitctx

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/dshills/prism/internal/diffutil"
)

// untracked is the working tree's new files, those git neither tracks nor
// ignores, as sections of a diff.
type untracked struct {
	sections []string
	excluded []Excluded
	// unread is the size of the files left unread once the ones before them
	// filled the diff's size limit.
	unread int
}

// comparesWorkingTree reports whether a review in mode compares something
// with the working tree, whose new files git diff leaves out.
func comparesWorkingTree(mode, rangeStr string) bool {
	switch mode {
	case "unstaged":
		return true
	case "range":
		_, hasTip := RangeTip(rangeStr)
		return !hasTip
	}
	return false
}

// readUntracked reads the new files under root that opts keeps. git diff says
// nothing about them, so without this a change made only of new files looks
// like no change at all. budget is how many bytes to read before the rest are
// only counted (0: no limit).
func readUntracked(ctx context.Context, root string, opts DiffOptions, budget int) (untracked, error) {
	var u untracked
	// ":/" lists the whole repository from any directory in it.
	out, err := gitOutputCtx(ctx, "ls-files", "--others", "--exclude-standard", "--full-name", "-z", "--", ":/")
	if err != nil {
		return u, fmt.Errorf("git ls-files --others: %w", err)
	}
	paths := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	slices.Sort(paths)
	size := 0
	for _, p := range paths {
		// A nested repository is listed as a directory, "sub/".
		if p == "" || strings.HasSuffix(p, "/") || !pathSelected(p, opts) {
			continue
		}
		if !opts.NoAutoExclude {
			if reason := pathReason(p); reason != "" {
				u.excluded = append(u.excluded, Excluded{Path: p, Reason: reason})
				continue
			}
		}
		name := filepath.Join(root, filepath.FromSlash(p))
		info, err := os.Lstat(name)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			continue
		}
		if info.Size() > maxFileBytes {
			u.excluded = append(u.excluded, Excluded{Path: p, Reason: ReasonTooLarge})
			continue
		}
		if budget > 0 && size > budget {
			u.unread += int(info.Size())
			continue
		}
		data, ok := readSourceFile(name)
		if !ok {
			u.excluded = append(u.excluded, Excluded{Path: p, Reason: ReasonNoText})
			continue
		}
		if !opts.NoAutoExclude && isGenerated(string(data[:min(len(data), headBytes)])) {
			u.excluded = append(u.excluded, Excluded{Path: p, Reason: ReasonGenerated})
			continue
		}
		sec := newFileSection(p, string(data), info.Mode()&0o100 != 0)
		size += len(sec)
		u.sections = append(u.sections, sec)
	}
	return u, nil
}

// addTo is diff with the new files' sections in it. They go in path order,
// where git would put them, so a new file is reviewed beside its directory's
// other changes; when the whole is over maxBytes they go last, so it is not
// the tracked changes that are cut.
func (u untracked) addTo(diff string, maxBytes int) string {
	if len(u.sections) == 0 {
		return diff
	}
	size := len(diff)
	for _, s := range u.sections {
		size += len(s)
	}
	if maxBytes > 0 && size > maxBytes {
		return diff + strings.Join(u.sections, "")
	}
	all := append(diffutil.SplitSections(diff), u.sections...)
	slices.SortStableFunc(all, func(a, b string) int {
		return strings.Compare(headerPath(a, true), headerPath(b, true))
	})
	return strings.Join(all, "")
}

// newFileSection is the diff section for a file whose every line is new, as
// git would write it.
func newFileSection(path, content string, executable bool) string {
	mode := "100644"
	if executable {
		mode = "100755"
	}
	body, newline := strings.CutSuffix(content, "\n")
	lines := strings.Split(body, "\n")
	a, b, tab := "a/"+path, "b/"+path, ""
	switch {
	case strings.ContainsFunc(path, func(r rune) bool { return r < ' ' || r == 0x7f || r == '"' || r == '\\' }):
		a, b = quotePath(a), quotePath(b)
	case strings.Contains(path, " "):
		tab = "\t" // git ends an unquoted path that has a space with a tab
	}
	count := "" // git leaves out a count of 1
	if len(lines) != 1 {
		count = fmt.Sprintf(",%d", len(lines))
	}
	var s strings.Builder
	fmt.Fprintf(&s, "diff --git %s %s\nnew file mode %s\n--- /dev/null\n+++ %s%s\n@@ -0,0 +1%s @@\n", a, b, mode, b, tab, count)
	for _, line := range lines {
		s.WriteString("+" + line + "\n")
	}
	if !newline {
		s.WriteString("\\ No newline at end of file\n")
	}
	return s.String()
}

// quotePath quotes a path as git does: C escapes, and octal for the other
// control characters.
func quotePath(p string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(p); i++ {
		switch c := p[i]; {
		case c == '"' || c == '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		case c == '\n' || c == '\t' || c == '\r':
			q := strconv.QuoteRune(rune(c))
			b.WriteString(q[1 : len(q)-1])
		case c < ' ' || c == 0x7f:
			fmt.Fprintf(&b, "\\%03o", c)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}
