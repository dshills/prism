package review

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/dshills/prism/internal/config"
	"github.com/dshills/prism/internal/diffutil"
	"github.com/dshills/prism/internal/gitctx"
	"github.com/dshills/prism/internal/providers"
	"github.com/dshills/prism/internal/redact"
)

const (
	// maxConfirmations and maxConfirmationsAll cap the second-opinion calls
	// of one review, of its blocking findings or of them all; the most
	// severe are checked first, the rest kept as they are.
	maxConfirmations    = 20
	maxConfirmationsAll = 50
	// confirmConcurrency is how many checks run at once.
	confirmConcurrency = 4
	// maxConfirmContext is the most code sent with a finding, around its
	// evidence.
	maxConfirmContext = 12000
	// confirmVersion is part of a cached verdict's key: a change to the
	// prompt or its parsing must not replay verdicts given to the old one.
	// 2: place shared code block before the variable finding for prefix caching.
	// 3: a check of every finding also turns down minor ones.
	confirmVersion = 3
)

const confirmSystemPrompt = "You are a senior engineer checking one finding from an automated code review before it blocks a change.\n" + confirmTask

// confirmAllSystemPrompt is for a check of every finding, most of which
// block nothing. Reviewers are seldom wrong about the code; what they report
// too much of is true but of no use, so this asks about that too.
const confirmAllSystemPrompt = `You are a senior engineer checking one finding from an automated code review before it is reported. The author should hear only about real defects in this change.

Work out the situation in which the finding would bite: who does what, with which values. Then give one verdict:
- "refute": the finding is wrong. The code does not do what it claims, or the code shown already handles it.
- "minor": the finding may be true, but it is not worth the author's time. Its situation is one that nothing here suggests will happen: a caller misusing the code (such as passing nil where a value is plainly expected), numbers far beyond what the data would hold, a dependency behaving oddly. Or it asks for more than the change sets out to do: hardening, tuning, a stricter check, a nicer error, another design. Or the change did not introduce it.
- "confirm": the code is used as intended, with ordinary inputs, load and failures, and the result is wrong: bad output, lost or duplicated data, a crash, a deadlock, a leak, or access that should be denied. Breaking a rule that the code, its comments or its callers state is also a confirm.

Where the finding relies on code you are not shown, take its description of that code as true. Severity and confident wording are no evidence. When you are torn between minor and confirm, ask whether the author would fix it before merging: if so, confirm.

Respond with only a JSON object: {"reason": "one or two sentences", "verdict": "confirm", "minor" or "refute"}.`

const confirmTask = `

Read the code and decide whether the finding is correct: the problem it describes exists in this code and matters.
- Refute it when the code does not do what the finding claims, the problem is handled in the code shown, or the claim rests on an assumption the code contradicts.
- Confirm it when it holds, or when the code shown is not enough to tell. Refute only what the code shows to be wrong.

Respond with only a JSON object: {"verdict": "confirm" or "refute", "reason": "one or two sentences"}.`

// confirmOutput is the verdict's schema, for providers with structured
// output.
var confirmOutput = &providers.Output{
	Name:        "verdict",
	Description: "Whether the review finding is correct.",
	Schema: &providers.Schema{Type: "object", Properties: []providers.Property{
		{Name: "verdict", Schema: &providers.Schema{Type: "string", Enum: []string{"confirm", "refute"}}},
		{Name: "reason", Schema: &providers.Schema{Type: "string"}},
	}},
}

// confirmAllOutput is the same for confirmAllSystemPrompt. The reason comes
// first, so that the verdict follows from it.
var confirmAllOutput = &providers.Output{
	Name:        "verdict",
	Description: "Whether the review finding is correct and worth reporting.",
	Schema: &providers.Schema{Type: "object", Properties: []providers.Property{
		{Name: "reason", Schema: &providers.Schema{Type: "string"}},
		{Name: "verdict", Schema: &providers.Schema{Type: "string", Enum: []string{"confirm", "minor", "refute"}}},
	}},
}

// ConfirmUse records the second-opinion check of findings: the blocking ones
// (confirmBlocking) or all of them (confirm).
type ConfirmUse struct {
	Reviewer Reviewer `json:"reviewer"`
	// Checked is how many findings were checked; Refuted how many
	// of them were discarded. Failed checks keep their finding.
	Checked int `json:"checked"`
	Refuted int `json:"refuted"`
	Failed  int `json:"failed,omitempty"`
	// Unchecked is the findings left unchecked, and kept as they
	// are: over the limit of checks, or in a file too large to send whole
	// whose code at the finding could not be located.
	Unchecked int `json:"unchecked,omitempty"`
}

type verdict struct {
	Verdict string `json:"verdict"`
	Reason  string `json:"reason"`
}

// confirmation is a configured second opinion: whom to ask, and about what.
type confirmation struct {
	setting, spec string
	system        string
	output        *providers.Output
	limit         int
	applies       func(Finding) bool
}

// confirmationFor is the second opinion cfg asks for; ok is false for none.
func confirmationFor(cfg config.Config) (c confirmation, ok bool) {
	switch {
	case cfg.Confirm != "":
		return confirmation{"confirm", cfg.Confirm, confirmAllSystemPrompt, confirmAllOutput, maxConfirmationsAll,
			func(Finding) bool { return true }}, true
	case cfg.ConfirmBlocking != "" && cfg.FailOn != "" && cfg.FailOn != "none":
		return confirmation{"confirmBlocking", cfg.ConfirmBlocking, confirmSystemPrompt, confirmOutput, maxConfirmations,
			func(f Finding) bool { return MeetsThreshold(f.Severity, cfg.FailOn) }}, true
	}
	return confirmation{}, false
}

// confirmFindings asks a second model about each finding the configuration
// wants checked: all of them, or those that block the agent. A refuted
// finding is discarded with the model's reason; one whose check fails is
// kept, since a broken check must not wave a real problem through. Verdicts
// are cached by the finding and the code shown with it, so a re-review of
// the same code does not pay again. The calls and tokens are added to cov.
func confirmFindings(ctx context.Context, findings []Finding, diff gitctx.DiffResult, cfg config.Config, cov *Coverage) ([]Finding, []Discard, error) {
	want, ok := confirmationFor(cfg)
	if !ok {
		return findings, nil, nil
	}
	var chosen []int
	for i, f := range findings {
		if f.Category == CategoryIntent {
			continue // the checker is not shown what was asked for
		}
		if want.applies(f) {
			chosen = append(chosen, i)
		}
	}
	if len(chosen) == 0 {
		return findings, nil, nil
	}
	providerName, model, err := parseModelSpec(want.spec)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", want.setting, err)
	}
	checker, err := newProvider(providerName, model)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: creating provider: %w", want.setting, err)
	}
	ask := newAsker(Reviewer{Provider: providerName, Model: model}, checker, cfg, confirmConcurrency)

	// The model is shown what the reviewer was: the redacted diff.
	text, _, _, _ := redactDiff(diff.Diff, diff.Files, cfg)
	sections := map[string]string{}
	for _, s := range diffutil.SplitSections(text) {
		sections[diffutil.PathFromSection(s)] += s
	}

	guidelines := (*Rules)(nil).with(guidelinesFor(diff, cfg))

	use := &ConfirmUse{Reviewer: Reviewer{Provider: providerName, Model: model}}
	if len(chosen) > want.limit {
		use.Unchecked = len(chosen) - want.limit
		chosen = chosen[:want.limit] // findings come most severe first
	}

	type result struct {
		answer
		v         verdict
		unlocated bool // the code could not be located; not checked
	}
	results := make([]result, len(chosen))
	var wg sync.WaitGroup
	for n, i := range chosen {
		wg.Add(1)
		go func(n int, f Finding) {
			defer wg.Done()
			user, code, located := confirmPrompt(f, sections[findingPath(f)])
			if !located {
				results[n].unlocated = true
				return
			}
			if cfg.ShouldRedactSecrets() {
				user = redact.Secrets(user) // the finding's own text too
				code = redact.Secrets(code)
			}
			// A finding can rest on a rule of the repository, which the
			// code alone would refute.
			system := want.system + guidelinesSection(guidelines, []string{findingPath(f)})
			r := &results[n]
			r.answer = ask.ask(ctx, question{
				kind:      fmt.Sprintf("confirm=%d", confirmVersion),
				system:    system,
				user:      user,
				prefix:    code,
				maxTokens: confirmMaxTokens(cfg.ReasoningEffort),
				output:    want.output,
			}, func(content string) (err error) {
				r.v, err = parseVerdict(content)
				if err == nil && r.v.Verdict == "minor" && want.setting != "confirm" {
					err = errors.New("minor is not an answer to whether a finding is correct")
				}
				return err
			})
		}(n, findings[i])
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}

	refuted := map[int]string{}
	for n, i := range chosen {
		r := results[n]
		if r.unlocated {
			use.Unchecked++
			continue
		}
		cov.charge(cfg, r.answer)
		if !r.ok {
			use.Failed++
			continue
		}
		use.Checked++
		switch r.v.Verdict {
		case "refute":
			use.Refuted++
			refuted[i] = fmt.Sprintf("refuted by %s: %s", want.spec, r.v.Reason)
		case "minor":
			use.Refuted++
			refuted[i] = fmt.Sprintf("minor according to %s: %s", want.spec, r.v.Reason)
		}
	}
	cov.Confirm = use

	kept := make([]Finding, 0, len(findings))
	var discarded []Discard
	for i, f := range findings {
		if reason, ok := refuted[i]; ok {
			discarded = append(discarded, Discard{Finding: f, Reason: reason, Refuted: true})
			continue
		}
		kept = append(kept, f)
	}
	return kept, discarded, nil
}

// confirmMaxTokens returns a bounded output cap for a two-sentence verdict:
// 1024 tokens when effort is explicitly low/minimal/none, and 4096 otherwise
// so reasoning models (which may think by default even when effort is unset)
// have room for reasoning tokens plus the JSON verdict.
func confirmMaxTokens(effort string) int {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "none", "minimal", "low":
		return 1024
	default:
		return 4096
	}
}

// confirmPrompt is the user prompt for checking f: the shared code block first
// (so multiple findings in the same file share a cacheable prompt prefix), then
// the variable finding. ok is false when the code cannot be located (excerpt).
func confirmPrompt(f Finding, section string) (prompt, code string, ok bool) {
	code, ok = excerpt(section, f.Evidence, findingStartLine(f))
	if !ok {
		return "", "", false
	}
	code = diffutil.CompactDiffForLLM(code)
	var b strings.Builder
	b.WriteString("--- BEGIN CODE ---\n")
	b.WriteString(code)
	b.WriteString("\n--- END CODE ---\n\n")
	b.WriteString("The finding:\n")
	fmt.Fprintf(&b, "- Severity: %s\n- Category: %s\n- Title: %s\n- Message: %s\n", f.Severity, f.Category, f.Title, f.Message)
	if len(f.Locations) > 0 {
		l := f.Locations[0]
		fmt.Fprintf(&b, "- Location: %s lines %d-%d\n", l.Path, l.Lines.Start, l.Lines.End)
	}
	if f.Evidence != "" {
		fmt.Fprintf(&b, "- Evidence:\n%s\n", f.Evidence)
	}
	return b.String(), code, true
}

// excerpt is up to maxConfirmContext bytes of section around the finding's
// line, cut at line ends. The line is found by the hunk headers' line
// numbers, or else by the evidence when it occurs exactly once. ok is false
// when a section too large to send whole has neither: an excerpt of the
// wrong place could refute a real finding, so the finding is not checked.
func excerpt(section, evidence string, line int) (string, bool) {
	if strings.TrimSpace(section) == "" {
		return "", false // no code to show: a verdict would be a guess
	}
	if len(section) <= maxConfirmContext {
		return section, true
	}
	at := lineOffset(section, line)
	if ev := strings.TrimSpace(evidence); at < 0 && ev != "" && strings.Count(section, ev) == 1 {
		at = strings.Index(section, ev)
		at = strings.LastIndexByte(section[:at], '\n') + 1 // its line's start
	}
	if at < 0 {
		return "", false
	}
	lineEnd := len(section)
	if i := strings.IndexByte(section[at:], '\n'); i >= 0 {
		lineEnd = at + i + 1
	}
	if lineEnd-at > maxConfirmContext {
		return "", false // the line alone is too long to show
	}
	// A window around the line, then trimmed to whole lines outside it.
	from := max(0, at-(maxConfirmContext-(lineEnd-at))/2)
	to := min(len(section), from+maxConfirmContext)
	from = max(0, to-maxConfirmContext)
	if from > 0 {
		if i := strings.IndexByte(section[from:at], '\n'); i >= 0 {
			from += i + 1
		} else {
			from = at
		}
	}
	if to < len(section) {
		if i := strings.LastIndexByte(section[lineEnd:to], '\n'); i >= 0 {
			to = lineEnd + i + 1
		} else {
			to = lineEnd
		}
	}
	return section[from:to], true
}

// lineOffset is the offset in a diff or plain file section of the line
// numbered line in the new file, or -1 when no hunk shows it.
func lineOffset(section string, line int) int {
	if line <= 0 {
		return -1
	}
	cur, off := 0, 0
	plainRemaining := 0
	for _, l := range strings.SplitAfter(section, "\n") {
		if plainRemaining > 0 {
			if cur == line {
				return off
			}
			cur++
			plainRemaining--
			off += len(l)
			continue
		}
		headerLine := strings.TrimSuffix(l, "\n")
		if _, start, end, ok := diffutil.ParseFileHeader(headerLine); ok {
			cur = start
			plainRemaining = end - start + 1
			off += len(l)
			continue
		}
		switch {
		case strings.HasPrefix(l, "diff --git "):
			cur = 0 // a file's header lines, "+++ b/..." among them, are not code
		case strings.HasPrefix(l, "@@ "):
			cur = 0
			if _, after, ok := strings.Cut(l, " +"); ok {
				n, _, _ := strings.Cut(after, ",")
				n, _, _ = strings.Cut(n, " ")
				cur, _ = strconv.Atoi(n)
			}
		case cur > 0 && (l == "\n" || strings.HasPrefix(l, "+") || strings.HasPrefix(l, " ")):
			if cur == line {
				return off
			}
			cur++
		}
		off += len(l)
	}
	return -1
}

// parseVerdict reads a verdict object, fenced or not. Anything else is an
// error, including a verdict that is none of confirm, refute and minor.
func parseVerdict(content string) (verdict, error) {
	var v verdict
	if err := json.Unmarshal([]byte(unfence(content)), &v); err != nil {
		return verdict{}, err
	}
	v.Verdict = strings.ToLower(strings.TrimSpace(v.Verdict))
	switch v.Verdict {
	case "confirm", "refute", "minor":
		return v, nil
	}
	return verdict{}, fmt.Errorf("unknown verdict %q", v.Verdict)
}
