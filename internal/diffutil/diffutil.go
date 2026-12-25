package diffutil

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
)

const (
	fileHeaderPrefix = "=== FILE: "
	fileHeaderSuffix = " ==="
)

// FormatFileSection formats a whole source file as a plain file section for
// codebase mode, avoiding synthetic unified-diff headers and '+' line prefixes.
func FormatFileSection(path string, data []byte) string {
	if len(data) == 0 {
		return ""
	}
	hasTrailingNewline := data[len(data)-1] == '\n'
	lineCount := bytes.Count(data, []byte("\n"))
	if !hasTrailingNewline {
		lineCount++
	}
	hdrPath := encodeHeaderPath(path)
	var b strings.Builder
	b.Grow(len(data) + len(hdrPath) + 40)
	fmt.Fprintf(&b, "%s%s (lines 1-%d)%s\n", fileHeaderPrefix, hdrPath, lineCount, fileHeaderSuffix)
	b.Write(data)
	if !hasTrailingNewline {
		b.WriteByte('\n')
	}
	return b.String()
}

// FormatFileLines formats a partial slice of lines starting at 1-based
// startLine as a plain file section (marked partial so IsNewFile knows it is
// not the whole file).
func FormatFileLines(path string, startLine int, lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	endLine := startLine + len(lines) - 1
	var b strings.Builder
	fmt.Fprintf(&b, "%s%s (lines %d-%d, partial)%s\n", fileHeaderPrefix, encodeHeaderPath(path), startLine, endLine, fileHeaderSuffix)
	for _, l := range lines {
		b.WriteString(l)
		b.WriteByte('\n')
	}
	return b.String()
}

func encodeHeaderPath(p string) string {
	if strings.ContainsAny(p, "\r\n") || strings.HasPrefix(p, `"`) {
		return strconv.Quote(p)
	}
	return p
}

func decodeHeaderPath(p string) string {
	if len(p) >= 2 && p[0] == '"' && p[len(p)-1] == '"' {
		if unq, err := strconv.Unquote(p); err == nil {
			return unq
		}
	}
	return p
}

// ParseFileHeader parses a plain file section header of the form
// "=== FILE: <path> (lines <start>-<end>) ===" or
// "=== FILE: <path> (lines <start>-<end>, partial) ===".
func ParseFileHeader(line string) (path string, startLine, endLine int, ok bool) {
	p, s, e, _, ok := parseFileHeaderFull(line)
	return p, s, e, ok
}

func parseFileHeaderFull(line string) (path string, startLine, endLine int, partial, ok bool) {
	line = strings.TrimSuffix(line, "\r")
	rest, found := strings.CutPrefix(line, fileHeaderPrefix)
	if !found {
		return "", 0, 0, false, false
	}
	rest, found = strings.CutSuffix(rest, fileHeaderSuffix)
	if !found {
		return "", 0, 0, false, false
	}
	idx := strings.LastIndex(rest, " (lines ")
	if idx <= 0 || !strings.HasSuffix(rest, ")") {
		return "", 0, 0, false, false
	}
	p := decodeHeaderPath(rest[:idx])
	span := rest[idx+len(" (lines ") : len(rest)-1]
	if trimmed, isPartial := strings.CutSuffix(span, ", partial"); isPartial {
		partial = true
		span = trimmed
	}
	a, b, found := strings.Cut(span, "-")
	if !found {
		return "", 0, 0, false, false
	}
	start, err1 := strconv.Atoi(a)
	end, err2 := strconv.Atoi(b)
	if err1 != nil || err2 != nil || start < 1 || end < start {
		return "", 0, 0, false, false
	}
	return p, start, end, partial, true
}

// SplitSections splits a unified diff or plain codebase bundle into per-file
// sections. Each section starts with a diff header (isDiffHeader) or a plain file
// header ("=== FILE: <path> (lines <start>-<end>) ==="). While reading a plain
// file section, its declared line count is consumed verbatim so source lines
// starting with "diff --git" or "=== FILE: " cannot split the file.
func SplitSections(diff string) []string {
	if strings.TrimSpace(diff) == "" {
		return nil
	}
	var sections []string
	var current strings.Builder
	plainRemaining := 0
	// TrimSuffix drops the trailing newline so SplitSeq does not yield a
	// spurious empty final element, preserving the original behaviour.
	for line := range strings.SplitSeq(strings.TrimSuffix(diff, "\n"), "\n") {
		if plainRemaining > 0 {
			current.WriteString(line)
			current.WriteString("\n")
			plainRemaining--
			continue
		}
		_, start, end, _, isPlain := parseFileHeaderFull(line)
		isDiffStart := isDiffHeader(line)
		if (isPlain || isDiffStart) && current.Len() > 0 {
			sections = append(sections, current.String())
			current.Reset()
		}
		current.WriteString(line)
		current.WriteString("\n")
		if isPlain {
			plainRemaining = end - start + 1
		}
	}
	if current.Len() > 0 {
		s := current.String()
		if strings.TrimSpace(s) != "" {
			sections = append(sections, s)
		}
	}
	return sections
}

// combinedPrefixes start the header of a merge's combined diff, which names
// one path.
var combinedPrefixes = []string{"diff --cc ", "diff --combined "}

// isDiffHeader reports whether line starts a file's section in git's output:
// "diff --git", or a combined diff's "diff --cc" or "diff --combined", which
// must not be read as more of the file before it.
func isDiffHeader(line string) bool {
	return strings.HasPrefix(line, "diff --git") || combinedPath(line) != ""
}

func combinedPath(line string) string {
	for _, prefix := range combinedPrefixes {
		if p, ok := strings.CutPrefix(line, prefix); ok {
			return unquoteGitPath(p)
		}
	}
	return ""
}

// PathsFromSection returns every distinct file path referenced in a section's
// metadata (including both old and new paths on renames/copies), decoding
// Git's C-quoted path syntax when present.
func PathsFromSection(section string) []string {
	first, _, _ := strings.Cut(section, "\n")
	if p, _, _, ok := ParseFileHeader(first); ok {
		return []string{p}
	}
	var paths []string
	seen := make(map[string]bool)
	add := func(p string) {
		if p == "" || p == "/dev/null" || seen[p] {
			return
		}
		seen[p] = true
		paths = append(paths, p)
	}
	for line := range strings.SplitSeq(SectionMeta(section), "\n") {
		line = strings.TrimSuffix(line, "\r")
		switch {
		case strings.HasPrefix(line, "+++ "):
			if p, ok := parsePrefixedGitPath(strings.TrimPrefix(line, "+++ "), "b/"); ok {
				add(p)
			}
		case strings.HasPrefix(line, "--- "):
			if p, ok := parsePrefixedGitPath(strings.TrimPrefix(line, "--- "), "a/"); ok {
				add(p)
			}
		case strings.HasPrefix(line, "rename from "):
			add(unquoteGitPath(strings.TrimPrefix(line, "rename from ")))
		case strings.HasPrefix(line, "rename to "):
			add(unquoteGitPath(strings.TrimPrefix(line, "rename to ")))
		case strings.HasPrefix(line, "copy from "):
			add(unquoteGitPath(strings.TrimPrefix(line, "copy from ")))
		case strings.HasPrefix(line, "copy to "):
			add(unquoteGitPath(strings.TrimPrefix(line, "copy to ")))
		}
	}
	// Fallback for binary or mode-only sections that omit ---/+++ headers.
	if len(paths) == 0 {
		add(combinedPath(strings.TrimSuffix(first, "\r")))
		if oldP, newP, ok := parseDiffGitHeader(strings.TrimSuffix(first, "\r")); ok {
			add(oldP)
			add(newP)
		}
	}
	return paths
}

// PathFromSection extracts the file path from a unified diff section (reading
// "+++ b/<path>" or quoted "+++ \"b/<path>\"" in its metadata) or a plain file
// section header. Returns empty string if not found.
func PathFromSection(section string) string {
	first, _, _ := strings.Cut(section, "\n")
	if p, _, _, ok := ParseFileHeader(first); ok {
		return p
	}
	for line := range strings.SplitSeq(SectionMeta(section), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if strings.HasPrefix(line, "+++ ") {
			if p, ok := parsePrefixedGitPath(strings.TrimPrefix(line, "+++ "), "b/"); ok {
				return p
			}
		}
	}
	return ""
}

// parsePrefixedGitPath parses a git diff path token that may be C-quoted
// (e.g. `"b/\303\251.go"` or `b/foo.go\t`), strips prefix ("a/" or "b/"), and
// returns the decoded path.
func parsePrefixedGitPath(raw, prefix string) (string, bool) {
	raw = strings.TrimSuffix(raw, "\t")
	if raw == "/dev/null" {
		return "", false
	}
	decoded := unquoteGitPath(raw)
	if rest, ok := strings.CutPrefix(decoded, prefix); ok {
		return rest, true
	}
	return "", false
}

// parseDiffGitHeader extracts (oldPath, newPath) from a "diff --git ..." line,
// handling both C-quoted paths and unquoted paths that may themselves contain
// spaces or " b/".
func parseDiffGitHeader(line string) (oldPath, newPath string, ok bool) {
	rest, found := strings.CutPrefix(line, "diff --git ")
	if !found {
		return "", "", false
	}
	// Quoted first token: `"a/..." "b/..."` or `"a/..." b/...`
	if strings.HasPrefix(rest, `"`) {
		tok1, tail, ok := splitQuotedToken(rest)
		if !ok {
			return "", "", false
		}
		tok2 := strings.TrimSpace(tail)
		p1, ok1 := parsePrefixedGitPath(tok1, "a/")
		p2, ok2 := parsePrefixedGitPath(tok2, "b/")
		if ok1 && ok2 {
			return p1, p2, true
		}
		return "", "", false
	}
	// Unquoted first token, quoted second token: `a/... "b/..."`
	if idx := strings.Index(rest, ` "`); idx > 0 {
		p1, ok1 := parsePrefixedGitPath(rest[:idx], "a/")
		p2, ok2 := parsePrefixedGitPath(strings.TrimSpace(rest[idx+1:]), "b/")
		if ok1 && ok2 {
			return p1, p2, true
		}
	}
	// Both unquoted: `a/<old> b/<new>`. Mode-only and binary sections almost
	// always have identical old and new paths, so check the symmetric midpoint
	// first to avoid misparsing paths containing " b/" (e.g. "foo b/bar").
	afterA, found := strings.CutPrefix(rest, "a/")
	if !found {
		return "", "", false
	}
	// If old == new == P, afterA is `P + " b/" + P` (length 2*len(P) + 3).
	if len(afterA) >= 3 && (len(afterA)-3)%2 == 0 {
		half := (len(afterA) - 3) / 2
		if afterA[half:half+3] == " b/" && afterA[:half] == afterA[half+3:] {
			p := afterA[:half]
			return p, p, true
		}
	}
	if oldP, newP, found := strings.Cut(afterA, " b/"); found {
		return oldP, newP, true
	}
	return "", "", false
}

func splitQuotedToken(s string) (tok, rest string, ok bool) {
	if len(s) < 2 || s[0] != '"' {
		return "", "", false
	}
	for i := 1; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			continue
		}
		if s[i] == '"' {
			return s[:i+1], s[i+1:], true
		}
	}
	return "", "", false
}

// unquoteGitPath decodes Git's C-style quoted path (octal byte escapes such as
// \303\251 and standard C escapes \t, \n, \r, \", \\). Unquoted input is
// returned as-is.
func unquoteGitPath(s string) string {
	if len(s) < 2 || s[0] != '"' || s[len(s)-1] != '"' {
		return s
	}
	inner := s[1 : len(s)-1]
	var out []byte
	out = make([]byte, 0, len(inner))
	for i := 0; i < len(inner); i++ {
		if inner[i] != '\\' || i+1 >= len(inner) {
			out = append(out, inner[i])
			continue
		}
		i++
		switch inner[i] {
		case 'a':
			out = append(out, '\a')
		case 'b':
			out = append(out, '\b')
		case 'f':
			out = append(out, '\f')
		case 'n':
			out = append(out, '\n')
		case 'r':
			out = append(out, '\r')
		case 't':
			out = append(out, '\t')
		case 'v':
			out = append(out, '\v')
		case '\\', '"':
			out = append(out, inner[i])
		default:
			if inner[i] >= '0' && inner[i] <= '7' && i+2 < len(inner) &&
				inner[i+1] >= '0' && inner[i+1] <= '7' &&
				inner[i+2] >= '0' && inner[i+2] <= '7' {
				v := (inner[i]-'0')*64 + (inner[i+1]-'0')*8 + (inner[i+2] - '0')
				out = append(out, byte(v))
				i += 2
			} else {
				out = append(out, '\\', inner[i])
			}
		}
	}
	return string(out)
}

// SectionMeta is a section's metadata: its header lines, before the first
// hunk (or the single header line for a plain file section). Markers such as
// "deleted file mode" or "--- /dev/null" are looked for here only, since a
// hunk's content lines can spell them too (a removed line "-- /dev/null" is
// "--- /dev/null" in the diff).
func SectionMeta(section string) string {
	first, _, _ := strings.Cut(section, "\n")
	if _, _, _, ok := ParseFileHeader(first); ok {
		return first
	}
	meta, _, _ := strings.Cut(section, "\n@@")
	return meta
}

// IsNewFile reports whether a section holds the whole file: a unified diff
// whose old side is /dev/null (a new file or snippet), or a non-partial plain
// file section starting at line 1.
func IsNewFile(section string) bool {
	first, _, _ := strings.Cut(section, "\n")
	if _, start, _, partial, ok := parseFileHeaderFull(first); ok {
		return !partial && start == 1
	}
	return strings.Contains(SectionMeta(section)+"\n", "\n--- /dev/null\n")
}

// Line is one line of a diff section's hunks or a plain file section.
type Line struct {
	// Text is the line without its leading '+', '-' or ' ' marker.
	Text string
	// NewLine is the line's number in the new file; 0 for a removed line,
	// which has no position there.
	NewLine int
	// Removed is true for a '-' line.
	Removed bool
	// Added is true for a '+' line (and every line of a plain file section);
	// a context line is neither.
	Added bool
	// Hunk is the 1-based index of the hunk the line belongs to.
	Hunk int
	// Heading is the text git puts after its hunk's header,
	// "@@ -a,b +c,d @@ heading": the nearest line above the hunk that starts
	// a declaration (for Go, a func or type line), or "" when there is none.
	Heading string
}

// PostImageLines returns the code lines of one file's diff section or plain
// file section, in order, with new-file line numbers. Header lines and
// "\ No newline at end of file" markers are not included.
func PostImageLines(section string) []Line {
	first, rest, hasRest := strings.Cut(section, "\n")
	if _, start, end, ok := ParseFileHeader(first); ok {
		if !hasRest || rest == "" {
			return nil
		}
		trimmed := strings.TrimSuffix(rest, "\n")
		rawLines := strings.Split(trimmed, "\n")
		expected := end - start + 1
		if len(rawLines) > expected {
			rawLines = rawLines[:expected]
		}
		out := make([]Line, len(rawLines))
		for i, raw := range rawLines {
			out[i] = Line{Text: raw, NewLine: start + i, Added: true, Hunk: 1}
		}
		return out
	}

	var out []Line
	newLine := 0
	hunk := 0
	heading := ""
	inHunk := false
	// An empty line is a blank context line written without its leading space
	// (diff.suppressBlankEmpty, or an editor that trims), so it counts in the
	// numbering, unless nothing of the section follows it.
	blanks := 0
	for _, raw := range strings.Split(section, "\n") {
		if inHunk && raw == "" {
			blanks++
			continue
		}
		for ; blanks > 0; blanks-- {
			out = append(out, Line{NewLine: newLine, Hunk: hunk, Heading: heading})
			newLine++
		}
		if strings.HasPrefix(raw, "@@") {
			newLine = hunkNewStart(raw)
			heading = hunkHeading(raw)
			hunk++
			inHunk = true
			continue
		}
		if !inHunk {
			continue
		}
		switch raw[0] {
		case '+', ' ':
			out = append(out, Line{Text: raw[1:], NewLine: newLine, Added: raw[0] == '+', Hunk: hunk, Heading: heading})
			newLine++
		case '-':
			out = append(out, Line{Text: raw[1:], Removed: true, Hunk: hunk, Heading: heading})
		case '\\':
			// "\ No newline at end of file"
		default:
			// Anything else (a truncation marker, the next file's header in
			// malformed input) ends the hunk.
			inHunk = false
		}
	}
	return out
}

// hunkHeading returns the text after a hunk header's closing "@@", trimmed.
func hunkHeading(header string) string {
	rest, ok := strings.CutPrefix(header, "@@")
	if !ok {
		return ""
	}
	_, heading, ok := strings.Cut(rest, "@@")
	if !ok {
		return ""
	}
	return strings.TrimSpace(heading)
}

// hunkNewStart parses the new-file start line from a hunk header
// "@@ -a,b +c,d @@ ...". It returns 1 when the header cannot be parsed.
func hunkNewStart(header string) int {
	i := strings.Index(header, " +")
	if i < 0 {
		return 1
	}
	rest := header[i+2:]
	end := strings.IndexAny(rest, ", ")
	if end >= 0 {
		rest = rest[:end]
	}
	n, err := strconv.Atoi(rest)
	if err != nil {
		return 1
	}
	return n
}

// CompactDiffForLLM strips zero-value git diff plumbing lines (redundant
// "diff --git", "index <sha>..<sha>", and "--- a/<p>" when identical to
// "+++ b/<p>") from unified diff metadata before sending to an LLM. Hunk
// bodies, line numbers, semantic metadata (new/deleted/rename/mode lines,
// "--- /dev/null", "+++ b/<path>"), and plain file sections are preserved
// verbatim.
func CompactDiffForLLM(diff string) string {
	if !strings.Contains(diff, "diff --git ") {
		return diff
	}
	sections := SplitSections(diff)
	if len(sections) == 0 {
		return diff
	}
	var b strings.Builder
	b.Grow(len(diff))
	for _, sec := range sections {
		b.WriteString(compactSection(sec))
	}
	return b.String()
}

func compactSection(sec string) string {
	first, _, _ := strings.Cut(sec, "\n")
	if _, _, _, ok := ParseFileHeader(first); ok || !strings.HasPrefix(first, "diff --git ") {
		return sec
	}
	meta, body, hasHunks := strings.Cut(sec, "\n@@")
	metaText := meta
	if !hasHunks {
		metaText = strings.TrimSuffix(meta, "\n")
	}
	var oldPath, newPath string
	hasPlusMinus := false
	for line := range strings.SplitSeq(metaText, "\n") {
		if p, ok := strings.CutPrefix(line, "--- a/"); ok {
			oldPath = strings.TrimSuffix(p, "\t")
			hasPlusMinus = true
		} else if line == "--- /dev/null" {
			hasPlusMinus = true
		} else if p, ok := strings.CutPrefix(line, "+++ b/"); ok {
			newPath = strings.TrimSuffix(p, "\t")
			hasPlusMinus = true
		} else if line == "+++ /dev/null" {
			hasPlusMinus = true
		}
	}
	samePath := oldPath != "" && oldPath == newPath

	var b strings.Builder
	b.Grow(len(sec))
	for line := range strings.SplitSeq(metaText, "\n") {
		switch {
		case hasPlusMinus && strings.HasPrefix(line, "diff --git "):
			continue
		case strings.HasPrefix(line, "index "):
			continue
		case samePath && strings.HasPrefix(line, "--- a/"):
			continue
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	if hasHunks {
		b.WriteString("@@")
		b.WriteString(body)
	}
	return b.String()
}
