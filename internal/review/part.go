package review

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dshills/prism/internal/config"
	"github.com/dshills/prism/internal/diffutil"
	"github.com/dshills/prism/internal/providers"
	"github.com/dshills/prism/internal/ratelimit"
)

const (
	// defaultMaxTokens is the output limit of a review request.
	defaultMaxTokens = 32768
	// maxSplitDepth is how many times a part whose response was cut off can
	// be halved before it is retried with a larger limit instead.
	maxSplitDepth = 4
)

// part is one review request's input: a chunk, the whole diff, or half of
// either after a response was cut off.
type part struct {
	diff       string
	files      []string
	related    string   // related code, shown to every half
	note       string   // base note (e.g. part position), invariant across splits
	splitOther []string // files moved into sibling halves on truncation splits
}

// partResult is what reviewing a part produced.
type partResult struct {
	findings []Finding
	fallback bool  // a fallback provider answered (any of its requests)
	full     bool  // an answer held as many findings as it was asked for at most
	calls    int   // model calls, repairs and halves included
	llmMs    int64 // time spent waiting on the model
	splits   int   // times a part was halved after a cut-off response
	salvage  salvage
	usage    usageLedger
}

func (r *partResult) add(o partResult) {
	r.usage.merge(o.usage)
	r.findings = append(r.findings, o.findings...)
	r.fallback = r.fallback || o.fallback
	r.full = r.full || o.full
	r.calls += o.calls
	r.llmMs += o.llmMs
	r.splits += o.splits
	r.salvage.add(o.salvage)
}

// partReviewer reviews parts with one provider, prompt builder and limiter.
type partReviewer struct {
	provider        providers.Reviewer
	cfg             config.Config
	rules           *Rules
	builder         PromptBuilder
	limiter         *ratelimit.Limiter // nil: no rate limit
	sharedSys       string             // non-empty: invariant SystemPrompt shared across chunks
	sharedInventory string             // non-empty: untrusted file inventory appended to UserPrompt
}

// review reviews p. A response cut off at its output limit is never parsed:
// the part is halved (by file, or by hunk for a single file) and each half
// reviewed, since a smaller input needs a shorter answer. A part that cannot
// be halved is asked once more with twice the limit; cut off again, it is an
// error, which makes the part a coverage skip rather than a partial list.
func (r *partReviewer) review(ctx context.Context, p part, depth int) (partResult, error) {
	res, err := r.ask(ctx, p, defaultMaxTokens)
	if !providers.IsTruncated(err) {
		return res, err
	}
	if depth < maxSplitDepth {
		if a, b, ok := splitDiff(p.diff); ok {
			res.splits++
			fa, fb := filesOf(a), filesOf(b)
			for _, half := range []part{
				{diff: a, files: fa, related: p.related, note: p.note, splitOther: appendUniqueStrings(p.splitOther, fb)},
				{diff: b, files: fb, related: p.related, note: p.note, splitOther: appendUniqueStrings(p.splitOther, fa)},
			} {
				got, err := r.review(ctx, half, depth+1)
				res.add(got)
				if err != nil {
					return res, err
				}
			}
			return res, nil
		}
	}
	again, err := r.ask(ctx, p, 2*defaultMaxTokens)
	res.add(again)
	if providers.IsTruncated(err) {
		// err names the limit actually used, which a model's own output cap
		// can hold below 2*defaultMaxTokens.
		return res, fmt.Errorf("response cut off again, and the part cannot be split further: %w", err)
	}
	return res, err
}

// ask sends one review request for p, with one repair pass when the answer
// is not valid JSON.
func (r *partReviewer) ask(ctx context.Context, p part, maxTokens int) (partResult, error) {
	var res partResult
	if r.limiter != nil {
		if err := r.limiter.Wait(ctx); err != nil {
			return res, fmt.Errorf("rate limiter: %w", err)
		}
	}
	sysPr, userPr := r.builder(diffutil.CompactDiffForLLM(p.diff), p.files, r.cfg, r.rules)
	if r.sharedSys != "" {
		sysPr = r.sharedSys
	}
	userPr += p.related + r.sharedInventory + p.note + splitNote(p.splitOther, p.files)

	cacheKey := promptCacheKey(sysPr)
	start := time.Now()
	resp, err := r.provider.Review(ctx, providers.ReviewRequest{
		SystemPrompt: sysPr,
		UserPrompt:   userPr,
		MaxTokens:    maxTokens,
		Effort:       r.cfg.ReasoningEffort,
		Output:       findingsOutput,
		CacheKey:     cacheKey,
	})
	res.llmMs += time.Since(start).Milliseconds()
	res.calls += providers.CallsOf(resp)
	res.usage.add(resp.Provider, resp.Model, resp.Usage) // a cut-off answer still cost tokens
	if err != nil {
		return res, err
	}

	// A response that is not valid JSON is first repaired locally
	// (salvageFindings). One that cannot be, or that lost findings on the
	// way, costs a second call asking the model to fix it.
	findings, sv, err := parseReviewedSalvaged(resp.Content, p.diff)
	if err != nil || sv.lost > 0 {
		problem := fmt.Sprintf("%d of the findings in it could not be read", sv.lost)
		if err != nil {
			problem = "the error was: " + err.Error()
		}
		repairPrompt := fmt.Sprintf(
			"Your previous response was not valid JSON; %s\n\nPlease fix it and respond with ONLY a valid JSON array of findings.\n\nYour previous response was:\n%s",
			problem, resp.Content,
		)
		var resp2 providers.ReviewResponse
		var err2 error
		if r.limiter != nil {
			if err2 = r.limiter.Wait(ctx); err2 != nil && ctx.Err() != nil {
				return res, fmt.Errorf("rate limiter: %w", err2)
			}
		}
		if err2 == nil {
			start := time.Now()
			resp2, err2 = r.provider.Review(ctx, providers.ReviewRequest{
				SystemPrompt: sysPr,
				UserPrompt:   repairPrompt,
				MaxTokens:    maxTokens,
				Effort:       repairEffort(r.cfg.ReasoningEffort),
				Output:       findingsOutput,
				CacheKey:     cacheKey,
			})
			res.llmMs += time.Since(start).Milliseconds()
			res.calls += providers.CallsOf(resp2)
			res.usage.add(resp2.Provider, resp2.Model, resp2.Usage)
			if providers.IsTruncated(err2) {
				// The repair was cut off: review() splits the part or asks for
				// a larger limit, rather than settle for the local repair.
				return res, fmt.Errorf("repair: %w", err2)
			}
		}
		var f2 []Finding
		var sv2 salvage
		if err2 == nil {
			f2, sv2, err2 = parseReviewedSalvaged(resp2.Content, p.diff)
		}
		switch {
		case err2 == nil && (err != nil || (sv2.lost <= sv.lost && len(f2) >= len(findings))):
			findings, sv, err, resp = f2, sv2, nil, resp2
		case err == nil:
			// The repair did no better: keep the local repair, losses
			// and all (they make the review incomplete).
		default:
			return res, fmt.Errorf("validation after repair: %w", err2)
		}
	}
	res.salvage.add(sv)
	res.findings = stampProvenance(findings, resp.Provider, resp.Model)
	res.fallback = resp.Fallback
	res.full = r.cfg.MaxFindings > 0 && len(findings) >= r.cfg.MaxFindings
	return res, nil
}

// promptCacheKey derives a short deterministic prompt-cache routing key from
// a shared prompt prefix (e.g., SystemPrompt).
func promptCacheKey(prefix string) string {
	if prefix == "" {
		return ""
	}
	h := sha256.Sum256([]byte(prefix))
	return fmt.Sprintf("prism-%x", h[:8])
}

// splitDiff halves a diff for a shorter answer: between file sections, at
// the byte midpoint, when it has two or more; else between the hunks of its
// one file, each half keeping the file's header. ok is false for a single
// hunk.
func splitDiff(diff string) (a, b string, ok bool) {
	sections := diffutil.SplitSections(diff)
	if len(sections) >= 2 {
		half, size := 0, 0
		for i, s := range sections {
			if size+len(s) > len(diff)/2 && i > 0 {
				half = i
				break
			}
			size += len(s)
			half = i + 1
		}
		half = min(max(half, 1), len(sections)-1)
		return strings.Join(sections[:half], ""), strings.Join(sections[half:], ""), true
	}
	if len(sections) != 1 {
		return "", "", false
	}
	sec := sections[0]
	first, rest, hasRest := strings.Cut(sec, "\n")
	if p, startLine, _, isPlain := diffutil.ParseFileHeader(first); isPlain {
		if !hasRest {
			return "", "", false
		}
		lines := strings.Split(strings.TrimSuffix(rest, "\n"), "\n")
		if len(lines) < 2 {
			return "", "", false
		}
		mid := len(lines) / 2
		return diffutil.FormatFileLines(p, startLine, lines[:mid]),
			diffutil.FormatFileLines(p, startLine+mid, lines[mid:]), true
	}
	meta := diffutil.SectionMeta(sec)
	body := sec[len(meta):] // "\n@@ -a +b @@ ...", one hunk after another
	var starts []int
	for i := 0; ; {
		j := strings.Index(body[i:], "\n@@ -")
		if j < 0 {
			break
		}
		starts = append(starts, i+j)
		i += j + 1
	}
	if len(starts) < 2 {
		return "", "", false
	}
	cut := starts[len(starts)/2]
	return meta + body[:cut] + "\n", meta + body[cut:], true
}

// filesOf lists the files a diff's sections are for.
func filesOf(diff string) []string {
	var files []string
	for _, s := range diffutil.SplitSections(diff) {
		if p := diffutil.PathFromSection(s); p != "" && (len(files) == 0 || files[len(files)-1] != p) {
			files = append(files, p)
		}
	}
	return files
}

// repairEffort caps reasoning effort for mechanical JSON repair passes so
// fixing syntax errors doesn't burn high/xhigh reasoning tokens.
func repairEffort(effort string) string {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "high", "xhigh", "max":
		return "low"
	default:
		return effort
	}
}

// appendUniqueStrings returns base with any elements of extra not already in
// base appended, without mutating base.
func appendUniqueStrings(base, extra []string) []string {
	out := slices.Clone(base)
	for _, s := range extra {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// splitNote tells a half of a split part what the other half holds, so the
// model does not report code as missing because it sits in the other half.
func splitNote(other, mine []string) string {
	if len(other) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\nThis input was split because the answer for all of it was too long. ")
	b.WriteString("The other halves hold the code below, reviewed separately; do not report something as missing only because it is not shown here.\n\n")
	for _, f := range other {
		if slices.Contains(mine, f) {
			fmt.Fprintf(&b, "- other hunks of %s\n", f)
		} else {
			fmt.Fprintf(&b, "- %s\n", f)
		}
	}
	return b.String()
}
