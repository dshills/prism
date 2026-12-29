package output

import (
	"io"
	"strings"

	"github.com/dshills/prism/internal/review"
)

// MarkdownWriter outputs a PR-comment-friendly markdown report.
type MarkdownWriter struct{}

func (m *MarkdownWriter) Write(w io.Writer, report *review.Report) error {
	ew := &errWriter{w: w}
	total := report.Summary.Counts.High + report.Summary.Counts.Medium + report.Summary.Counts.Low

	// Heading — surface AI provenance so PR readers can distinguish these
	// findings from deterministic-analyzer output at a glance.
	ew.printf("## Prism Code Review%s\n\n", provenanceSuffix(report.Provenance))

	// Summary table
	ew.printf("| Severity | Count |\n")
	ew.printf("|----------|-------|\n")
	ew.printf("| High     | %d    |\n", report.Summary.Counts.High)
	ew.printf("| Medium   | %d    |\n", report.Summary.Counts.Medium)
	ew.printf("| Low      | %d    |\n", report.Summary.Counts.Low)
	ew.printf("| **Total** | **%d** |\n\n", total)

	// FR-2: what was reviewed, always.
	if line := report.Coverage.Describe(report.Timing.LLMMs); line != "" {
		ew.printf("_%s_\n\n", line)
	}
	if line := report.Coverage.TokensLine(); line != "" {
		ew.printf("_%s_\n\n", line)
	}
	if line := report.Coverage.GuidelinesLine(); line != "" {
		ew.printf("_%s_\n\n", line)
	}
	if line := report.Coverage.ConfirmLine(); line != "" {
		ew.printf("_%s_\n\n", line)
	}
	if line := report.Coverage.IntentLine(); line != "" {
		ew.printf("_%s_\n\n", line)
	}
	if line := report.Coverage.ExcludedLine(); line != "" {
		ew.printf("_%s_\n\n", line)
	}
	if line := report.Coverage.IncompleteLine(); line != "" {
		ew.printf("**%s**\n\n", line)
	}

	if total == 0 {
		if report.Coverage.Incomplete() {
			ew.println("No issues found in what was reviewed. :warning:")
		} else {
			ew.println("No issues found. :white_check_mark:")
		}
		writeMarkdownDiscarded(ew, report)
		writeMarkdownDelta(ew, report)
		writeMarkdownSuppressed(ew, report)
		return ew.err
	}

	// Collapsible sections by severity
	grouped := groupBySeverity(report.Findings)
	for _, sev := range []review.Severity{review.SeverityHigh, review.SeverityMedium, review.SeverityLow} {
		findings := grouped[sev]
		if len(findings) == 0 {
			continue
		}

		icon := mdSeverityIcon(sev)
		label := strings.ToUpper(string(sev))

		ew.printf("<details>\n<summary>%s %s (%d)</summary>\n\n", icon, label, len(findings))

		for _, f := range findings {
			loc := primaryLocation(f)
			ew.printf("### %s%s\n\n", f.Title, deltaMark(f))
			commit := ""
			if loc.Commit != "" {
				commit = " | Commit: `" + loc.Commit + "`"
			}
			ew.printf("**`%s`** | %s | Confidence: %.0f%%%s | ID: `%s`\n\n",
				formatLocation(loc), f.Category, f.Confidence*100, commit, f.ID)
			ew.printf("%s\n\n", f.Message)

			if f.Suggestion != "" {
				ew.printf("**Suggestion:**\n\n")
				// Wrap suggestion in code fence if it looks like code
				if looksLikeCode(f.Suggestion) {
					lang := inferLang(loc.Path)
					ew.printf("%s\n\n", CodeFence(lang, f.Suggestion))
				} else {
					ew.printf("> %s\n\n", strings.ReplaceAll(f.Suggestion, "\n", "\n> "))
				}
			}

			if f.Fix != nil {
				ew.printf("**Fix** (exact replacement):\n\n%s\n\n",
					CodeFence("diff", prefixLines(f.Fix.Before, "-")+"\n"+prefixLines(f.Fix.After, "+")))
			}

			ew.printf("---\n\n")
		}

		ew.printf("</details>\n\n")
	}

	// Timing footer
	ew.printf("*Reviewed in %dms (git: %dms, LLM: %dms)*\n",
		report.Timing.TotalMs, report.Timing.GitMs, report.Timing.LLMMs)

	writeMarkdownDiscarded(ew, report)
	writeMarkdownDelta(ew, report)
	writeMarkdownSuppressed(ew, report)
	return ew.err
}

// provenanceSuffix formats provenance for the markdown heading.
// Returns an empty string when no provenance is recorded (legacy reports,
// empty diffs) so the heading stays clean.
func provenanceSuffix(provenance []review.Provenance) string {
	label := provenanceLabel(provenance)
	if label == "" {
		return ""
	}
	return " (AI-generated: " + label + ")"
}

// CodeFence is code as a fenced markdown block. The fence is longer than any
// run of backticks in code, which would otherwise close it.
func CodeFence(lang, code string) string {
	longest, run := 0, 0
	for i := range len(code) {
		if code[i] != '`' {
			run = 0
			continue
		}
		run++
		longest = max(longest, run)
	}
	fence := strings.Repeat("`", max(3, longest+1))
	return fence + lang + "\n" + code + "\n" + fence
}

func mdSeverityIcon(s review.Severity) string {
	switch s {
	case review.SeverityHigh:
		return ":red_circle:"
	case review.SeverityMedium:
		return ":orange_circle:"
	case review.SeverityLow:
		return ":yellow_circle:"
	default:
		return ":white_circle:"
	}
}

func looksLikeCode(s string) bool {
	codeIndicators := []string{
		"func ", "if ", "for ", "return ", "var ", "const ",
		"def ", "class ", "import ", "from ",
		"{", "}", "=>", "->", ":=", "==",
		"()", "[];",
	}
	for _, indicator := range codeIndicators {
		if strings.Contains(s, indicator) {
			return true
		}
	}
	return false
}

func inferLang(path string) string {
	langMap := map[string]string{
		".go":   "go",
		".py":   "python",
		".js":   "javascript",
		".ts":   "typescript",
		".tsx":  "tsx",
		".jsx":  "jsx",
		".rs":   "rust",
		".java": "java",
		".rb":   "ruby",
		".cpp":  "cpp",
		".c":    "c",
		".cs":   "csharp",
		".php":  "php",
		".sh":   "bash",
		".sql":  "sql",
		".yaml": "yaml",
		".yml":  "yaml",
		".json": "json",
		".tf":   "hcl",
	}
	for ext, lang := range langMap {
		if strings.HasSuffix(path, ext) {
			return lang
		}
	}
	return ""
}

// errWriterMd is provided by text.go's errWriter via same package.
// The errWriter type is shared across the output package since
// both text.go and markdown.go are in package output.
// No need to redeclare it here - it's defined in text.go.

// prefixLines puts prefix before every line of s, as a diff does.
func prefixLines(s, prefix string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = prefix + l
	}
	return strings.Join(lines, "\n")
}

// writeMarkdownDelta states the comparison with an earlier review and lists
// what it resolved.
func writeMarkdownDelta(ew *errWriter, report *review.Report) {
	d := report.Delta
	if d == nil {
		return
	}
	ew.printf("\n%s\n", d.DeltaLine())
	if len(d.Resolved) == 0 {
		return
	}
	ew.printf("\n<details><summary>Resolved %d finding(s)</summary>\n\n", len(d.Resolved))
	for _, f := range d.Resolved {
		loc := primaryLocation(f)
		ew.printf("- `%s` %s\n", formatLocation(loc), f.Title)
	}
	ew.println("\n</details>")
}

// writeMarkdownSuppressed lists findings accepted by the baseline or an
// inline prism:ignore.
func writeMarkdownSuppressed(ew *errWriter, report *review.Report) {
	if len(report.Suppressed) == 0 {
		return
	}
	ew.printf("\n<details><summary>Suppressed %d accepted finding(s)</summary>\n\n", len(report.Suppressed))
	for _, s := range report.Suppressed {
		loc := primaryLocation(s.Finding)
		ew.printf("- `%s` %s — %s%s\n", formatLocation(loc), s.Finding.Title, suppressionSource(s), suppressionReason(s))
	}
	ew.println("\n</details>")
}

// writeMarkdownDiscarded lists findings that failed verification (FR-7).
func writeMarkdownDiscarded(ew *errWriter, report *review.Report) {
	if len(report.Discarded) == 0 {
		return
	}
	ew.printf("\n<details><summary>Discarded %d finding(s) that failed verification</summary>\n\n", len(report.Discarded))
	for _, d := range report.Discarded {
		loc := primaryLocation(d.Finding)
		ew.printf("- `%s` %s — %s\n", formatLocation(loc), d.Finding.Title, d.Reason)
	}
	ew.println("\n</details>")
}
