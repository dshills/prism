package review

import (
	"bytes"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
)

// promptPool reuses bytes.Buffer backing arrays across prompt-build calls.
// In chunked/codebase mode each chunk builds a prompt that mirrors the diff
// size (10–100 KB); bytes.Buffer.Reset() retains the underlying slice
// capacity, so pooled buffers avoid reallocating those large arrays.
var promptPool = sync.Pool{
	New: func() any { return new(bytes.Buffer) },
}

const systemPrompt = `You are a strict, expert code reviewer. Your job is to review code diffs and produce structured findings in JSON format.

Rules:
1. Only review the changes shown in the diff. Do not comment on unchanged code.
2. Focus on bugs, security issues, performance problems, and correctness. Avoid bikeshedding on style unless it impacts readability significantly.
3. Be concise and actionable. Every finding must include a concrete suggestion.
4. Reference line numbers from the diff hunks, and quote the offending code in "evidence".
5. Rate severity as "low", "medium", or "high".
6. Rate your confidence from 0.0 to 1.0.
7. Categorize each finding as one of: bug, security, performance, correctness, style, maintainability, testing, docs.

You MUST report findings using the provided structured output schema. If no schema/tool is provided, respond with ONLY a JSON array of findings (no markdown, no explanation, no preamble), or [] if there are no issues.

Each finding must have this exact structure:
{
  "severity": "low|medium|high",
  "category": "bug|security|performance|correctness|style|maintainability|testing|docs",
  "title": "Short descriptive title",
  "message": "What is wrong and why it matters",
  "suggestion": "How to fix it (1 short sentence when fix is populated; do not repeat fix.after)",
  "confidence": 0.0-1.0,
  "path": "relative/file/path",
  "startLine": 1,
  "endLine": 1,
  "evidence": "the exact line or lines of code that show the problem, copied verbatim from the input",
  "fix": {"before": "the code to replace, copied exactly from the file", "after": "the code to put in its place"},
  "tags": ["optional", "tags"]
}

"evidence" is checked against the input: a finding whose quoted code does not appear in the file it names is discarded, so copy the code exactly rather than paraphrasing it.

"fix" is a replacement an agent applies as written: "before" must be copied exactly from the file, whitespace and indentation included, and must occur only once in it, or the fix is dropped (the finding is kept). Include enough surrounding code to make "before" unique. When the fix is not a direct replacement of code shown in the input, set "before" and "after" to "". Leave "tags" empty unless a specific tag adds signal.

If there are no issues, return an empty list: []`

// BuildUserPrompt constructs the user prompt from diff content and options.
func BuildUserPrompt(diff string, files []string, maxFindings int, failOn string) string {
	return BuildUserPromptWithRules(diff, files, maxFindings, failOn, nil)
}

// BuildUserPromptWithRules constructs the user prompt with the rule sets
// that match files; the top-level rules go in the system prompt
// (SystemPromptWithRules).
func BuildUserPromptWithRules(diff string, files []string, maxFindings int, failOn string, rules *Rules) string {
	return buildUserPrompt(diff, files, maxFindings, failOn, "", rules)
}

// buildUserPrompt is the diff review's user prompt, asking for nothing below
// minSeverity.
func buildUserPrompt(diff string, files []string, maxFindings int, failOn, minSeverity string, rules *Rules) string {
	b := promptPool.Get().(*bytes.Buffer)
	b.Reset()
	defer func() {
		if b.Cap() <= 1<<20 { // don't retain oversized buffers in the pool
			promptPool.Put(b)
		}
	}()

	b.WriteString("Review the following code diff.\n\n")

	if maxFindings > 0 {
		fmt.Fprintf(b, "Return at most %d findings.\n", maxFindings)
	}
	writeSeverityLines(b, failOn, minSeverity)

	// Language hints from file extensions
	langs := detectLanguages(files)
	if len(langs) > 0 {
		fmt.Fprintf(b, "Languages: %s\n", strings.Join(langs, ", "))
	}

	// Rules-based instructions
	if rulesSection := setsSectionFor(rules, files); rulesSection != "" { // top-level rules are in the system prompt
		b.WriteString(rulesSection)
	}

	b.WriteString("\n--- BEGIN DIFF ---\n")
	b.WriteString(diff)
	b.WriteString("\n--- END DIFF ---\n")

	return b.String()
}

// SystemPrompt returns the system prompt for the LLM.
func SystemPrompt() string {
	return systemPrompt
}

const codebaseSystemPromptText = `You are a strict, expert code reviewer. Your job is to review complete source files and produce structured findings in JSON format.

Rules:
1. Review the full source files provided. Look for bugs, security issues, performance problems, correctness issues, design flaws, and maintainability concerns.
2. Be concise and actionable. Every finding must include a concrete suggestion.
3. Reference line numbers from the source files, and quote the offending code in "evidence".
4. Rate severity as "low", "medium", or "high".
5. Rate your confidence from 0.0 to 1.0.
6. Categorize each finding as one of: bug, security, performance, correctness, style, maintainability, testing, docs.

You MUST report findings using the provided structured output schema. If no schema/tool is provided, respond with ONLY a JSON array of findings (no markdown, no explanation, no preamble), or [] if there are no issues.

Each finding must have this exact structure:
{
  "severity": "low|medium|high",
  "category": "bug|security|performance|correctness|style|maintainability|testing|docs",
  "title": "Short descriptive title",
  "message": "What is wrong and why it matters",
  "suggestion": "How to fix it (1 short sentence when fix is populated; do not repeat fix.after)",
  "confidence": 0.0-1.0,
  "path": "relative/file/path",
  "startLine": 1,
  "endLine": 1,
  "evidence": "the exact line or lines of code that show the problem, copied verbatim from the input",
  "fix": {"before": "the code to replace, copied exactly from the file", "after": "the code to put in its place"},
  "tags": ["optional", "tags"]
}

"evidence" is checked against the input: a finding whose quoted code does not appear in the file it names is discarded, so copy the code exactly rather than paraphrasing it.

"fix" is a replacement an agent applies as written: "before" must be copied exactly from the file, whitespace and indentation included, and must occur only once in it, or the fix is dropped (the finding is kept). Include enough surrounding code to make "before" unique. When the fix is not a direct replacement of code shown in the input, set "before" and "after" to "". Leave "tags" empty unless a specific tag adds signal.

If there are no issues, return an empty list: []`

// CodebaseSystemPrompt returns the system prompt for codebase review.
func CodebaseSystemPrompt() string {
	return codebaseSystemPromptText
}

// BuildCodebaseUserPrompt constructs the user prompt for codebase review.
func BuildCodebaseUserPrompt(diff string, files []string, maxFindings int, maxFindingsPerFile int, failOn, minSeverity string, rules *Rules) string {
	b := promptPool.Get().(*bytes.Buffer)
	b.Reset()
	defer func() {
		if b.Cap() <= 1<<20 { // don't retain oversized buffers in the pool
			promptPool.Put(b)
		}
	}()

	b.WriteString("Review the following complete source files.\n\n")

	if maxFindings > 0 {
		fmt.Fprintf(b, "Return at most %d findings total.\n", maxFindings)
	}
	if maxFindingsPerFile > 0 {
		fmt.Fprintf(b, "Return at most %d findings per file.\n", maxFindingsPerFile)
	}
	writeSeverityLines(b, failOn, minSeverity)

	langs := detectLanguages(files)
	if len(langs) > 0 {
		fmt.Fprintf(b, "Languages: %s\n", strings.Join(langs, ", "))
	}

	if rulesSection := setsSectionFor(rules, files); rulesSection != "" { // top-level rules are in the system prompt
		b.WriteString(rulesSection)
	}

	b.WriteString("\n--- BEGIN SOURCE FILES ---\n")
	b.WriteString(diff)
	b.WriteString("\n--- END SOURCE FILES ---\n")

	return b.String()
}

// writeSeverityLines tells the model which severities matter: nothing below
// minSeverity is to be written, since it is dropped after parsing and would
// only cost output tokens, and findings at failOn, the level the run gates
// on, deserve the most attention when failOn is above the floor.
func writeSeverityLines(b *bytes.Buffer, failOn, minSeverity string) {
	floor := SeverityRank(Severity(minSeverity))
	if floor > SeverityRank(SeverityLow) {
		fmt.Fprintf(b, "Report only findings with severity %s or above. Lower-severity findings are discarded, so do not write them.\n", minSeverity)
	}
	if failOn != "" && failOn != "none" && SeverityRank(Severity(failOn)) > floor {
		fmt.Fprintf(b, "Focus especially on findings with severity %s or above.\n", failOn)
	}
}

// extLang maps lowercased file extension -> language name. Keyed by exact
// extension so filepath.Ext gives O(1) lookup per file and stays aligned with
// langGuides in langguide.go.
var extLang = map[string]string{
	".go":    "Go",
	".py":    "Python",
	".pyi":   "Python",
	".js":    "JavaScript",
	".mjs":   "JavaScript",
	".cjs":   "JavaScript",
	".ts":    "TypeScript",
	".mts":   "TypeScript",
	".cts":   "TypeScript",
	".tsx":   "TypeScript/React",
	".jsx":   "JavaScript/React",
	".rs":    "Rust",
	".java":  "Java",
	".rb":    "Ruby",
	".cc":    "C++",
	".cpp":   "C++",
	".cxx":   "C++",
	".hpp":   "C++",
	".hh":    "C++",
	".c":     "C",
	".h":     "C/C++",
	".cs":    "C#",
	".php":   "PHP",
	".swift": "Swift",
	".kt":    "Kotlin",
	".kts":   "Kotlin",
	".sql":   "SQL",
	".sh":    "Shell",
	".bash":  "Shell",
	".yaml":  "YAML",
	".yml":   "YAML",
	".json":  "JSON",
	".tf":    "Terraform",
}

func detectLanguages(files []string) []string {
	seen := make(map[string]bool)
	var langs []string
	for _, f := range files {
		if lang, ok := extLang[strings.ToLower(filepath.Ext(f))]; ok && !seen[lang] {
			seen[lang] = true
			langs = append(langs, lang)
		}
	}
	return langs
}
