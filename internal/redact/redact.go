package redact

import (
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/dshills/prism/internal/pathglob"
)

const placeholder = "[REDACTED]"

// secretPattern is a single alternation of all inline secret heuristics,
// anchored: redactInline runs it only where a secret can start, and an
// alternative that starts with other text than these needs a case in anchorAt. Each alternative uses (?i:...) to scope case-insensitivity to that branch
// only, avoiding flag leakage across alternatives.
var secretPattern = regexp.MustCompile(
	`^(?:` +
		// Generic API keys (long hex/base64 strings after common key patterns)
		`(?i:(?:api[_-]?key|apikey|api[_-]?secret)\s*(?::=|[:=])\s*["']?[A-Za-z0-9/+=_-]{20,}["']?)` + `|` +
		// AWS access key IDs
		`AKIA[0-9A-Z]{16}` + `|` +
		// AWS secret access keys
		`(?i:(?:aws[_-]?secret[_-]?access[_-]?key)\s*(?::=|[:=])\s*["']?[A-Za-z0-9/+=]{40}["']?)` + `|` +
		// Generic secrets/tokens/passwords in assignments (quoted form first to avoid false positives)
		`(?i:(?:secret|token|password|passwd|credential)\s*(?::=|[:=])\s*["'][^"']{8,}["'])` + `|` +
		// Generic secrets/tokens/passwords in assignments (unquoted)
		`(?i:(?:secret|token|password|passwd|credential)\s*(?::=|[:=])\s*[^\s"']{8,})` + `|` +
		// Bearer tokens (including /, +, = in base64 tokens)
		`(?i:Bearer\s+[A-Za-z0-9._/+=-]{20,})` + `|` +
		// JWTs (three base64 segments separated by dots)
		`eyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}` + `|` +
		// Anthropic API keys (before generic sk- to take priority)
		`sk-ant-[A-Za-z0-9_-]{20,}` + `|` +
		// GitHub tokens
		`gh[pousr]_[A-Za-z0-9_]{36,}` + `|` +
		// Slack tokens
		`xox[bporas]-[A-Za-z0-9-]{10,}` + `|` +
		// OpenAI API keys (including sk-proj- and sk-svcacct- keys)
		`sk-[A-Za-z0-9_-]{20,}` + `|` +
		// Database connection strings with credentials
		`(?i:(?:mongodb|postgres|postgresql|mysql|redis|amqp)://[^\s"']+:[^\s"'@]+@[^\s"']+)` + `|` +
		// Generic long hex strings that look like secrets (32+ chars in an assignment)
		`(?i:(?:key|secret|token)\s*(?::=|[:=])\s*["']?[0-9a-f]{32,}["']?)` +
		`)`,
)

var (
	pemBeginRe    = regexp.MustCompile(`-----BEGIN ((?:[A-Z0-9]+ )*PRIVATE KEY(?: BLOCK)?)-----`)
	pemEndRe      = regexp.MustCompile(`-----END ((?:[A-Z0-9]+ )*PRIVATE KEY(?: BLOCK)?)-----`)
	pemHeaderRe   = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]*:\s`)
	pemBodyRe     = regexp.MustCompile(`^(?:[A-Za-z0-9+/=]+|=[A-Za-z0-9+/]{4})$`)
	pemEscapeWSRe = regexp.MustCompile(`(?i)\\(?:[rn]|x0[ad]|u000[ad])`)
)

// Secrets replaces detected secrets in text with [REDACTED].
func Secrets(text string) string {
	return redactInline(redactPEMBlocks(text))
}

// stripArmorPrefixes removes leading comment or blockquote prefixes.
func stripArmorPrefixes(s string) string {
	s = strings.TrimSpace(s)
	for {
		stripped := false
		for _, pfx := range []string{"//", "#", "--", "/*", "*", ">"} {
			if rest, ok := strings.CutPrefix(s, pfx); ok {
				s = strings.TrimSpace(rest)
				stripped = true
				break
			}
		}
		if !stripped {
			break
		}
	}
	return strings.TrimSpace(strings.TrimSuffix(s, "*/"))
}

// extractQuotedStrings scans s (stopping at unquoted //, /*, or # comments)
// and returns the contents of every quoted string literal found on the line,
// regardless of surrounding assignment or function-call wrappers (e.g.
// `parts = append(parts, "MII...")`, `key += "MII..."`, `b"MII..."`).
func extractQuotedStrings(s string) []string {
	var parts []string
	for i := 0; i < len(s); {
		switch s[i] {
		case '/':
			if i+1 < len(s) && (s[i+1] == '/' || s[i+1] == '*') {
				return parts
			}
			i++
		case '#':
			return parts
		case '"', '\'', '`':
			q := s[i]
			i++
			start := i
			for i < len(s) && s[i] != q {
				if q != '`' && s[i] == '\\' && i+1 < len(s) {
					i += 2
					continue
				}
				i++
			}
			parts = append(parts, s[start:i])
			if i < len(s) && s[i] == q {
				i++
			}
		default:
			i++
		}
	}
	return parts
}

func isFileBoundary(raw string) bool {
	for _, p := range []string{"diff --git ", "diff --cc ", "diff --combined ", "=== FILE: "} {
		if strings.HasPrefix(raw, p) {
			return true
		}
	}
	return false
}

func splitDiffPrefix(rawNoCR string) (diffPfx, body string) {
	if len(rawNoCR) == 0 {
		return "", rawNoCR
	}
	// A deleted PEM marker starts with 6 hyphens ("-" + "-----"); an unprefixed
	// PEM marker starts with 5 hyphens followed by a letter ("-----BEGIN"/"-----END").
	if strings.HasPrefix(rawNoCR, "-----") && !strings.HasPrefix(rawNoCR, "------") {
		return "", rawNoCR
	}
	if rawNoCR[0] == '+' || rawNoCR[0] == '-' || rawNoCR[0] == ' ' {
		return rawNoCR[:1], rawNoCR[1:]
	}
	return "", rawNoCR
}

func cleanLiteralFragment(s string) string {
	s = strings.ReplaceAll(s, `\/`, "/")
	if strings.ContainsRune(s, '\\') {
		if unq, err := strconv.Unquote(`"` + strings.ReplaceAll(s, `"`, `\"`) + `"`); err == nil {
			s = unq
		}
	}
	s = pemEscapeWSRe.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.ReplaceAll(s, "\n", "")
	s = strings.ReplaceAll(s, "\t", " ")
	s = strings.ReplaceAll(s, `\t`, " ")
	return strings.TrimSpace(s)
}

func isPunctWrapperLine(s string) bool {
	if s == "" {
		return false
	}
	allPunct := true
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case ' ', '\t', '(', ')', '[', ']', '{', '}', '+', '.', ',', ';', '\\':
		default:
			allPunct = false
		}
	}
	if allPunct {
		return true
	}
	// Recognize source-code container/builder opener lines that carry no
	// quotes or literals of their own (e.g., `strings.Join([]string{`,
	// `[]string{`, `key := (`) so truncated PEM scans cross them.
	if strings.ContainsAny(s, "\"'`") {
		return false
	}
	t := strings.TrimSpace(stripTrailingComment(s))
	if t == "" {
		return false
	}
	for _, kw := range []string{"func ", "type ", "if ", "for ", "switch ", "select ", "class ", "def "} {
		if strings.HasPrefix(t, kw) {
			return false
		}
	}
	last := t[len(t)-1]
	return last == '{' || last == '(' || last == '['
}

// isCommentOnlyLine reports whether s is purely a source comment line
// (without armor content).
func isCommentOnlyLine(s string) bool {
	s = strings.TrimSpace(s)
	return strings.HasPrefix(s, "//") || strings.HasPrefix(s, "#") ||
		strings.HasPrefix(s, "-- ") || strings.HasPrefix(s, "/*") ||
		strings.HasPrefix(s, "* ") || s == "*" || s == "*/"
}

// stripTrailingComment removes trailing commentary preceded by horizontal
// whitespace (e.g. ` // note`, ` /* note */`, ` # note`) so base64 sequences
// containing "//" (like `A//B...`) are never truncated as comments.
func stripTrailingComment(s string) string {
	for _, marker := range []string{" //", "\t//", " /*", "\t/*", " #", "\t#"} {
		if idx := strings.Index(s, marker); idx >= 0 {
			s = strings.TrimSpace(s[:idx])
		}
	}
	return s
}

func isBase64Line(s string, allowLowerSpaced bool) bool {
	if !strings.ContainsAny(s, " \t") {
		return s != "" && pemBodyRe.MatchString(s)
	}
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return false
	}
	if allowLowerSpaced {
		for _, f := range fields {
			if !pemBodyRe.MatchString(f) {
				return false
			}
		}
		return true
	}
	// Outside a closed BEGIN..END block, require at least one token to carry
	// an uppercase letter or base64 symbol (+, /, =) so trailing prose/code
	// like "return nil" or "not base64 code line" terminates a truncated scan.
	total := 0
	hasSignal := false
	for _, f := range fields {
		if !pemBodyRe.MatchString(f) {
			return false
		}
		if !hasSignal {
			for i := 0; i < len(f); i++ {
				c := f[i]
				if (c >= 'A' && c <= 'Z') || c == '+' || c == '/' || c == '=' {
					hasSignal = true
					break
				}
			}
		}
		total += len(f)
	}
	return hasSignal && total >= 8
}

// classifyPEMLine classifies a line inside a PEM/PGP private-key block:
//   - isArmor: the line carries PEM header or base64 payload material and must
//     be redacted.
//   - isNeutral: a blank line, standalone newline string literal (e.g. `"\n" +`),
//     or comment-only line between fragments that should be preserved without
//     terminating the block scan.
func classifyPEMLine(body string, allowLowerSpaced bool) (isArmor, isNeutral bool) {
	trimmed := strings.TrimSpace(body)
	if trimmed == "" {
		return false, true
	}
	s := stripArmorPrefixes(trimmed)
	if s == "" {
		return false, true
	}
	if pemHeaderRe.MatchString(s) || isBase64Line(s, allowLowerSpaced) {
		return true, false
	}
	if strings.ContainsAny(s, "\"'`") {
		lits := extractQuotedStrings(s)
		if len(lits) > 0 {
			allEmpty := true
			for _, lit := range lits {
				cleaned := cleanLiteralFragment(lit)
				if cleaned == "" {
					continue
				}
				allEmpty = false
				if pemHeaderRe.MatchString(cleaned) || isBase64Line(cleaned, allowLowerSpaced) {
					return true, false
				}
			}
			if allEmpty {
				// Every quoted literal on this line was whitespace/newline only (e.g. `"\n" +`).
				return false, true
			}
			if isCommentOnlyLine(trimmed) {
				return false, true
			}
			return false, false
		}
	}
	bare := stripTrailingComment(s)
	if bare == "" {
		return false, true
	}
	// Strip source line-continuation backslashes and escaped newlines (e.g. JS
	// multiline string interior lines like `MIIEvg...\n\`).
	bareClean := cleanLiteralFragment(strings.TrimSpace(strings.TrimSuffix(bare, `\`)))
	if bareClean == "" {
		return false, true
	}
	if pemHeaderRe.MatchString(bare) || pemHeaderRe.MatchString(bareClean) ||
		isBase64Line(bare, allowLowerSpaced) || isBase64Line(bareClean, allowLowerSpaced) {
		return true, false
	}
	if isCommentOnlyLine(trimmed) || isPunctWrapperLine(trimmed) {
		return false, true
	}
	return false, false
}

// redactInlinePEMBlocks replaces all complete single-line PEM/PGP private-key
// blocks on line (e.g. two escaped PEM strings on the same line) and returns
// the rewritten line.
func redactInlinePEMBlocks(line string) string {
	var b strings.Builder
	rest := line
	for {
		loc := pemBeginRe.FindStringSubmatchIndex(rest)
		if loc == nil {
			b.WriteString(rest)
			return b.String()
		}
		keyType := rest[loc[2]:loc[3]]
		endMarker := "-----END " + keyType + "-----"
		afterBegin := rest[loc[1]:]
		endIdx := strings.Index(afterBegin, endMarker)
		if endIdx < 0 {
			// Unclosed on this line; leave for multi-line scanner.
			b.WriteString(rest)
			return b.String()
		}
		b.WriteString(rest[:loc[0]])
		b.WriteString(placeholder)
		rest = afterBegin[endIdx+len(endMarker):]
	}
}

// redactPEMBlocks replaces PEM and PGP private-key armor blocks (complete,
// commented, embedded in raw or multi-fragment concatenated string literals,
// spanning multiple diff hunks, or truncated at either the top or bottom of a
// diff hunk) while preserving line count and diff prefixes.
func redactPEMBlocks(text string) string {
	if !strings.Contains(text, "-----BEGIN ") && !strings.Contains(text, "-----END ") {
		return text
	}
	lines := strings.Split(text, "\n")

	// Precompute file index and sorted BEGIN/END positions per (file, keyType)
	// in O(N) so we know in O(log N) whether a BEGIN has a matching END without
	// an intervening BEGIN.
	type fileKey struct {
		fileIdx int
		keyType string
	}
	fileIdx := make([]int, len(lines))
	beginLines := make(map[fileKey][]int)
	endLines := make(map[fileKey][]int)
	curFile := 0
	for idx, l := range lines {
		if idx > 0 && isFileBoundary(l) {
			curFile++
		}
		fileIdx[idx] = curFile
		if m := pemBeginRe.FindStringSubmatch(l); m != nil {
			k := fileKey{fileIdx: curFile, keyType: m[1]}
			beginLines[k] = append(beginLines[k], idx)
		}
		if m := pemEndRe.FindStringSubmatch(l); m != nil {
			k := fileKey{fileIdx: curFile, keyType: m[1]}
			endLines[k] = append(endLines[k], idx)
		}
	}
	nextPosAfter := func(positions []int, after int) int {
		idx := sort.SearchInts(positions, after+1)
		if idx < len(positions) {
			return positions[idx]
		}
		return -1
	}
	hasMatchingEnd := func(fIdx int, keyType string, after int) bool {
		k := fileKey{fileIdx: fIdx, keyType: keyType}
		endPos := nextPosAfter(endLines[k], after)
		if endPos < 0 {
			return false
		}
		nextBegin := nextPosAfter(beginLines[k], after)
		return nextBegin < 0 || endPos < nextBegin
	}

	out := make([]string, 0, len(lines))
	redactBackwardFromEnd := func() {
		for k := len(out) - 1; k >= 0; k-- {
			prev := out[k]
			if isFileBoundary(prev) {
				break
			}
			if strings.HasPrefix(prev, "@@ ") || strings.HasPrefix(prev, `\ `) {
				continue
			}
			prevNoCR := strings.TrimSuffix(prev, "\r")
			pfx, body := splitDiffPrefix(prevNoCR)
			isArmor, isNeutral := classifyPEMLine(body, false)
			if isNeutral {
				continue
			}
			if isArmor {
				out[k] = pfx + placeholder
				continue
			}
			break
		}
	}

	for i := 0; i < len(lines); i++ {
		rawLine := redactInlinePEMBlocks(strings.TrimSuffix(lines[i], "\r"))
		loc := pemBeginRe.FindStringSubmatchIndex(rawLine)
		endLoc := pemEndRe.FindStringSubmatchIndex(rawLine)

		// If an orphan END appears before a BEGIN on the same line (or with no
		// BEGIN at all), redact the preceding top-truncated payload first.
		if endLoc != nil && (loc == nil || endLoc[0] < loc[0]) {
			redactBackwardFromEnd()
			pfx, body := splitDiffPrefix(rawLine)
			marker := rawLine[endLoc[0]:endLoc[1]]
			if endIdx := strings.Index(body, marker); endIdx >= 0 {
				suffix := redactInlinePEMBlocks(body[endIdx+len(marker):])
				if pemBeginRe.MatchString(suffix) {
					// Rewrite the line with the END part redacted and reprocess
					// for the trailing BEGIN block on the same line.
					lines[i] = pfx + placeholder + suffix
					i--
					continue
				}
				out = append(out, pfx+placeholder+suffix)
			} else {
				out = append(out, pfx+placeholder)
			}
			continue
		}

		if loc == nil {
			if rawLine != strings.TrimSuffix(lines[i], "\r") {
				out = append(out, rawLine)
			} else {
				out = append(out, lines[i])
			}
			continue
		}
		keyType := rawLine[loc[2]:loc[3]]
		endMarker := "-----END " + keyType + "-----"
		closedBlock := hasMatchingEnd(fileIdx[i], keyType, i)
		beginDiffPfx, beginBody := splitDiffPrefix(strings.TrimSuffix(lines[i], "\r"))
		beginIsComment := isCommentOnlyLine(beginBody)
		oldOpen := beginDiffPfx != "+"
		newOpen := beginDiffPfx != "-"

		prefix := rawLine[:loc[0]]
		out = append(out, prefix+placeholder)

		j := i + 1
		var pending []string
		for j < len(lines) {
			raw := lines[j]
			if isFileBoundary(raw) {
				break
			}
			// Preserve hunk headers and git "\ No newline" markers inside the
			// same file so multi-hunk keys continue redacting without losing
			// line alignment.
			if strings.HasPrefix(raw, "@@ ") || strings.HasPrefix(raw, `\ `) {
				pending = append(pending, raw)
				j++
				continue
			}

			rawNoCR := strings.TrimSuffix(raw, "\r")
			diffPfx, body := splitDiffPrefix(rawNoCR)

			if endIdx := strings.Index(body, endMarker); endIdx >= 0 && (beginIsComment || !isCommentOnlyLine(body)) {
				out = append(out, pending...)
				pending = nil
				suffix := redactInlinePEMBlocks(body[endIdx+len(endMarker):])
				if pemBeginRe.MatchString(suffix) {
					// A second multi-line PEM block begins on this same END line;
					// redact this END prefix and let the outer loop handle the new BEGIN.
					lines[j] = diffPfx + placeholder + suffix
					break
				}
				out = append(out, diffPfx+placeholder+suffix)
				j++
				switch diffPfx {
				case "-":
					oldOpen = false
				case "+":
					newOpen = false
				default:
					oldOpen, newOpen = false, false
				}
				if !oldOpen && !newOpen {
					break
				}
				// One side of a diff closed while the other side (e.g. an added
				// replacement key) may still have truncated armor lines ahead.
				closedBlock = false
				continue
			}

			isArmor, isNeutral := classifyPEMLine(body, closedBlock)
			if isNeutral {
				pending = append(pending, raw)
				j++
				continue
			}

			if isArmor {
				out = append(out, pending...)
				pending = nil
				out = append(out, diffPfx+placeholder)
				j++
				continue
			}
			if closedBlock {
				// Inside a closed BEGIN..END block, preserve non-armor wrapper
				// lines (such as `strings.TrimSpace(`) rather than terminating
				// early, so all intervening key fragments up to END are redacted
				// while non-armor code remains visible for review.
				pending = append(pending, raw)
				j++
				continue
			}
			break
		}
		// Any trailing blank lines or hunk headers not followed by armor belong after the block.
		j -= len(pending)
		i = j - 1
	}
	return strings.Join(out, "\n")
}

// ShouldRedactPath checks if a file path matches any of the redaction path
// patterns, as the include and exclude filters match (pathglob.MatchOrUnder):
// "secrets/**" and "secrets/" cover every file beneath secrets/.
func ShouldRedactPath(path string, patterns []string) bool {
	for _, pattern := range patterns {
		if pathglob.MatchOrUnder(pattern, path) {
			return true
		}
	}
	return false
}

// Content redacts secrets from content and optionally redacts entire content
// if the file path matches redaction patterns.
func Content(content, path string, redactPaths []string) string {
	if ShouldRedactPath(path, redactPaths) {
		return placeholder + " (file content redacted by path policy)\n"
	}
	return Secrets(content)
}
