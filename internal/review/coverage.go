package review

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/dshills/prism/internal/gitctx"
)

// Reviewer identifies a model that was asked to review, whether or not it
// produced findings.
type Reviewer struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

// Skip records part of the input that was not reviewed, and why.
type Skip struct {
	Target string `json:"target"`
	Reason string `json:"reason"`
}

// Coverage describes what a review actually covered
// (specs/SPEC-review-integrity.md FR-1).
type Coverage struct {
	Reviewer []Reviewer `json:"reviewer"`
	Files    int        `json:"files"`
	Bytes    int        `json:"bytes"`
	Chunks   int        `json:"chunks"`
	LLMCalls int        `json:"llmCalls"`
	CacheHit bool       `json:"cacheHit"`
	// CachedChunks is how many of Chunks were replayed from cache instead of
	// sent to a model. It equals Chunks on a full cache hit.
	CachedChunks int `json:"cachedChunks"`
	// Tokens is what the review's model calls used, by model, with an
	// estimated cost where the price is known. Empty when nothing was sent.
	Tokens []TokenUsage `json:"tokens"`
	// WidenedFiles counts the files whose hunks were widened to their
	// enclosing function (functionContext).
	WidenedFiles int `json:"widenedFiles,omitempty"`
	// UntrackedFiles counts the reviewed files that git does not track yet.
	UntrackedFiles int `json:"untrackedFiles,omitempty"`
	// Splits counts parts halved and reviewed again because a model's
	// response was cut off at its output limit.
	Splits int `json:"splits,omitempty"`
	// Salvaged counts responses that were not valid JSON and were repaired
	// locally (salvageFindings). Findings lost in one are a skip.
	Salvaged int `json:"salvaged,omitempty"`
	// Excluded lists the files prism's own rules left out (lockfiles,
	// generated code, deletions, ...), and why. Leaving them out is policy,
	// so it does not make the review incomplete.
	Excluded []gitctx.Excluded `json:"excluded"`
	// Fallback is set when the configured provider failed and a fallback
	// provider reviewed instead (all or part of the input).
	Fallback *FallbackUse `json:"fallback,omitempty"`
	// Confirm records the second-opinion check of findings, when one ran.
	Confirm *ConfirmUse `json:"confirm,omitempty"`
	// RelatedExcerpts counts the pieces of code from outside the change that
	// the reviewer was shown (relatedCode).
	RelatedExcerpts int `json:"relatedExcerpts,omitempty"`
	// Guidelines are the files with the repository's own rules that the
	// reviewer was given.
	Guidelines []string `json:"guidelines,omitempty"`
	// Intent records the check of the change against what was asked for,
	// when one was made.
	Intent         *IntentUse `json:"intent,omitempty"`
	TruncatedBytes int        `json:"truncatedBytes"`
	Skipped        []Skip     `json:"skipped"`
	Complete       bool       `json:"complete"`
}

// FallbackUse records that a fallback provider reviewed, and why.
type FallbackUse struct {
	Reviewer Reviewer `json:"reviewer"`
	Reason   string   `json:"reason"`
}

// NewCoverage starts a coverage record for one review of diffText by the given
// reviewers. Truncation is carried over from the git layer and recorded as a
// skip, since the cut bytes were never reviewed.
func NewCoverage(reviewers []Reviewer, files, diffBytes, truncatedBytes int) Coverage {
	c := Coverage{
		Reviewer:       reviewers,
		Files:          files,
		Bytes:          diffBytes,
		TruncatedBytes: truncatedBytes,
		Skipped:        []Skip{},
	}
	if truncatedBytes > 0 {
		c.Skipped = append(c.Skipped, Skip{
			Target: "diff",
			Reason: fmt.Sprintf("truncated at maxDiffBytes (%d bytes not reviewed)", truncatedBytes),
		})
	}
	return c
}

// ConfigReviewer is the single reviewer a non-compare run uses.
func ConfigReviewer(provider, model string) []Reviewer {
	return []Reviewer{{Provider: provider, Model: model}}
}

// Finalize sets Complete: the whole input was reviewed when nothing was
// truncated or skipped. It also guarantees non-nil slices for JSON.
func (c *Coverage) Finalize() {
	if c.Skipped == nil {
		c.Skipped = []Skip{}
	}
	if c.Reviewer == nil {
		c.Reviewer = []Reviewer{}
	}
	if c.Excluded == nil {
		c.Excluded = []gitctx.Excluded{}
	}
	if c.Tokens == nil {
		c.Tokens = []TokenUsage{}
	}
	c.Complete = c.TruncatedBytes == 0 && len(c.Skipped) == 0
}

// Add folds another review's coverage into c, as the per-commit range review
// does for each commit. The result is a cache hit only if every part was.
func (c *Coverage) Add(o Coverage, first bool) {
	for _, r := range o.Reviewer {
		if !containsReviewer(c.Reviewer, r) {
			c.Reviewer = append(c.Reviewer, r)
		}
	}
	c.Files += o.Files
	c.Bytes += o.Bytes
	c.Chunks += o.Chunks
	c.LLMCalls += o.LLMCalls
	c.CachedChunks += o.CachedChunks
	c.Splits += o.Splits
	c.Salvaged += o.Salvaged
	c.WidenedFiles += o.WidenedFiles
	c.UntrackedFiles += o.UntrackedFiles
	c.RelatedExcerpts += o.RelatedExcerpts
	c.Tokens = mergeTokens(c.Tokens, o.Tokens)
	c.Excluded = append(c.Excluded, o.Excluded...)
	if c.Fallback == nil {
		c.Fallback = o.Fallback
	}
	c.Confirm = c.Confirm.plus(o.Confirm)
	for _, g := range o.Guidelines {
		if !slices.Contains(c.Guidelines, g) {
			c.Guidelines = append(c.Guidelines, g)
		}
	}
	c.TruncatedBytes += o.TruncatedBytes
	c.Skipped = append(c.Skipped, o.Skipped...)
	if first {
		c.CacheHit = o.CacheHit
	} else {
		c.CacheHit = c.CacheHit && o.CacheHit
	}
}

// plus is the two checks as one; either may be nil. The reviewer is the same:
// both come from one configuration.
func (u *ConfirmUse) plus(o *ConfirmUse) *ConfirmUse {
	if u == nil || o == nil {
		return cmp.Or(u, o)
	}
	return &ConfirmUse{
		Reviewer:  u.Reviewer,
		Checked:   u.Checked + o.Checked,
		Refuted:   u.Refuted + o.Refuted,
		Failed:    u.Failed + o.Failed,
		Unchecked: u.Unchecked + o.Unchecked,
	}
}

func containsReviewer(rs []Reviewer, r Reviewer) bool {
	for _, x := range rs {
		if x == r {
			return true
		}
	}
	return false
}

// Describe is the one-line coverage statement every text and markdown report
// prints (FR-2). llmMs is the report's model time.
func (c Coverage) Describe(llmMs int64) string {
	if len(c.Reviewer) == 0 {
		return "" // coverage was not recorded for this report
	}
	size := fmt.Sprintf("%s (%.1f KB)", plural(c.Files, "file"), float64(c.Bytes)/1000)
	switch {
	case c.Chunks == 0 && !c.CacheHit && len(c.Skipped) == 0:
		return "Nothing to review (empty diff)"
	case c.Chunks == 0 && !c.CacheHit:
		return "Nothing reviewed"
	case c.CacheHit:
		return fmt.Sprintf("Replayed from cache: %s, originally reviewed by %s", size, reviewerLabel(c.Reviewer))
	default:
		chunks := plural(c.Chunks, "chunk")
		if c.CachedChunks > 0 {
			chunks += fmt.Sprintf(" (%d from cache)", c.CachedChunks)
		}
		line := fmt.Sprintf("Reviewed %s in %s by %s — %s, %.1fs",
			size, chunks, reviewerLabel(c.Reviewer),
			plural(c.LLMCalls, "LLM call"), float64(llmMs)/1000)
		if c.Splits > 0 {
			line += fmt.Sprintf(" (%s split after a cut-off response)", plural(c.Splits, "part"))
		}
		if c.Fallback != nil {
			line += fmt.Sprintf(" (fell back to %s/%s: %s)", c.Fallback.Reviewer.Provider, c.Fallback.Reviewer.Model, c.Fallback.Reason)
		}
		return line
	}
}

// Incomplete reports whether part of the input was positively not reviewed:
// something was truncated or skipped. It is defined by those facts rather
// than by !Complete, so a report whose coverage was never recorded (the zero
// value) is not mistaken for an incomplete review.
func (c Coverage) Incomplete() bool {
	return c.TruncatedBytes > 0 || len(c.Skipped) > 0
}

// maxExcludedShown caps how many excluded files the coverage text names.
const maxExcludedShown = 5

// ExcludedLine names the files left out by prism's rules, or is empty when
// there are none.
func (c Coverage) ExcludedLine() string {
	if len(c.Excluded) == 0 {
		return ""
	}
	parts := make([]string, 0, maxExcludedShown)
	for i, e := range c.Excluded {
		if i == maxExcludedShown {
			parts = append(parts, fmt.Sprintf("and %d more", len(c.Excluded)-i))
			break
		}
		parts = append(parts, fmt.Sprintf("%s (%s)", e.Path, e.Reason))
	}
	return fmt.Sprintf("Excluded %s not worth reviewing: %s", plural(len(c.Excluded), "file"), strings.Join(parts, ", "))
}

// IncompleteLine explains what was not reviewed, or is empty when nothing was
// missed.
func (c Coverage) IncompleteLine() string {
	if !c.Incomplete() {
		return ""
	}
	parts := make([]string, 0, len(c.Skipped))
	for _, s := range c.Skipped {
		parts = append(parts, s.Target+": "+s.Reason)
	}
	return "INCOMPLETE: not everything was reviewed — " + strings.Join(parts, "; ")
}

// GuidelinesLine names the repository's guidelines that the reviewer was
// given, or is empty when there were none.
func (c Coverage) GuidelinesLine() string {
	if len(c.Guidelines) == 0 {
		return ""
	}
	return "Repository guidelines applied: " + strings.Join(c.Guidelines, ", ")
}

// ConfirmLine says what became of the second-opinion check, or is empty when
// there was none.
func (c Coverage) ConfirmLine() string {
	u := c.Confirm
	if u == nil {
		return ""
	}
	line := fmt.Sprintf("Second opinion by %s/%s: %d checked, %d refuted", u.Reviewer.Provider, u.Reviewer.Model, u.Checked, u.Refuted)
	if u.Failed > 0 {
		line += fmt.Sprintf(", %d failed", u.Failed)
	}
	if u.Unchecked > 0 {
		line += fmt.Sprintf(", %d not checked", u.Unchecked)
	}
	return line
}

// IntentLine says that the change was checked against what was asked for, or
// is empty when it was not.
func (c Coverage) IntentLine() string {
	if c.Intent == nil {
		return ""
	}
	return fmt.Sprintf("Checked against what was asked: %d not met, %d not asked for", c.Intent.Unmet, c.Intent.Unrequested)
}

func reviewerLabel(rs []Reviewer) string {
	if len(rs) == 0 {
		return "unknown model"
	}
	labels := make([]string, len(rs))
	for i, r := range rs {
		labels[i] = r.Provider + "/" + r.Model
	}
	return strings.Join(labels, ", ")
}

func plural(n int, noun string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", noun)
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// ReviewersFromSpecs turns "provider:model" specs into reviewers, skipping
// malformed specs (those fail earlier, when the provider is created).
func ReviewersFromSpecs(specs []string) []Reviewer {
	out := make([]Reviewer, 0, len(specs))
	for _, spec := range specs {
		parts := strings.SplitN(spec, ":", 2)
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			continue
		}
		out = append(out, Reviewer{Provider: parts[0], Model: parts[1]})
	}
	return out
}
