package review

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dshills/prism/internal/cache"
	"github.com/dshills/prism/internal/config"
	"github.com/dshills/prism/internal/diffutil"
	"github.com/dshills/prism/internal/gitctx"
	"github.com/dshills/prism/internal/providers"
	"github.com/dshills/prism/internal/redact"
)

// newProvider creates the provider a review sends its prompts to. Tests
// replace it to review without a real provider.
var newProvider = providers.New

// newReviewer is the reviewer for cfg: its provider, wrapped with cfg's
// fallback provider when one is set (providers.Fallback). With a fallback, a
// primary that cannot even be created (a missing API key) is not an error:
// the fallback reviews from the start.
func newReviewer(cfg config.Config) (providers.Reviewer, error) {
	primary, err := newProvider(cfg.Provider, cfg.Model)
	if cfg.Fallback == "" {
		if err != nil {
			return nil, fmt.Errorf("creating provider: %w", err)
		}
		return primary, nil
	}
	fbProvider, fbModel, perr := parseModelSpec(cfg.Fallback)
	if perr != nil {
		return nil, fmt.Errorf("fallback: %w", perr)
	}
	create := func() (providers.Reviewer, error) { return newProvider(fbProvider, fbModel) }
	return providers.NewFallback(primary, err, cfg.Provider+":"+cfg.Model, cfg.Fallback, create), nil
}

// noteFallback records in cov that reviewer switched to its fallback, if it
// did.
func noteFallback(cov *Coverage, reviewer providers.Reviewer) {
	fb, ok := reviewer.(*providers.Fallback)
	if !ok {
		return
	}
	label, reason, used := fb.FellBack()
	if !used {
		return
	}
	provider, model, _ := strings.Cut(label, ":")
	r := Reviewer{Provider: provider, Model: model}
	if !containsReviewer(cov.Reviewer, r) {
		cov.Reviewer = append(cov.Reviewer, r)
	}
	cov.Fallback = &FallbackUse{Reviewer: r, Reason: reason}
}

// reviewOpts controls differences between Run() and RunCodebase() pipelines.
type reviewOpts struct {
	builder     PromptBuilder             // nil = default diff prompts
	sharedSysFn SharedSystemPromptBuilder // nil when builder != nil unless set
	alwaysChunk bool                      // true = skip NeedsChunking() check
}

// DiffOptionsFromConfig derives gitctx.DiffOptions from cfg so CLI, SDK, and
// eval runners construct identical diff settings from one place.
func DiffOptionsFromConfig(cfg config.Config) gitctx.DiffOptions {
	return gitctx.DiffOptions{
		ContextLines:    cfg.ContextLines,
		MaxDiffBytes:    cfg.MaxDiffBytes,
		Include:         cfg.Include,
		Exclude:         cfg.Exclude,
		NoAutoExclude:   !cfg.ShouldAutoExclude(),
		FunctionContext: cfg.ShouldFunctionContext(),
		NoUntracked:     !cfg.ShouldUntracked(),
		NoGuidelines:    !cfg.ShouldRepoRules(),
	}
}

// Run executes a review using the given diff result and configuration.
func Run(ctx context.Context, diff gitctx.DiffResult, cfg config.Config) (*Report, error) {
	return reviewPipeline(ctx, diff, cfg, reviewOpts{})
}

// promptFingerprint hashes everything builder puts into a prompt besides the
// reviewed text: the system prompt, and the user prompt rendered around an
// empty diff of one file in each language with guidance (guideProbeFiles).
// That covers maxFindings, failOn, the rules section, the language guidance
// and any input a builder adds later. The reasoning effort is in it too: it is not
// prompt text, but it changes the review the model gives. Every cache key
// includes it, so changing what the model is asked is a cache miss, never a
// replay of a review that was asked something else.
func promptFingerprint(builder PromptBuilder, cfg config.Config, rules *Rules) string {
	sys, user := builder("", guideProbeFiles(), cfg, rules)
	key := sys + "\x00" + user
	if cfg.ReasoningEffort != "" { // unset keeps the keys from before effort existed
		key += "\x00effort=" + cfg.ReasoningEffort
	}
	if rules != nil && len(rules.Sets) > 0 {
		// Rule sets render only for the files they match, so the probe
		// prompt may leave them out: they are keyed whole instead.
		sets, _ := json.Marshal(rules.Sets)
		key += "\x00sets=" + string(sets)
	}
	if rules != nil && len(rules.guidelines) > 0 {
		// So do the guidelines of a directory.
		guidelines, _ := json.Marshal(rules.guidelines)
		key += "\x00guidelines=" + string(guidelines)
	}
	h := sha256.Sum256([]byte(key))
	return fmt.Sprintf("%x", h[:16])
}

// codebaseCachePrompt folds cfg.Privacy.RedactPaths and the set of excluded
// sibling paths into the per-file codebase cache key using unambiguous
// length-prefixed encoding, so changing path-redaction rules or moving a
// sibling into a redacted path invalidates cached findings.
func codebaseCachePrompt(prompt string, redactPaths []string, redactedExcluded []gitctx.Excluded) string {
	if len(redactPaths) == 0 && len(redactedExcluded) == 0 {
		return prompt
	}
	var b strings.Builder
	b.WriteString(prompt)
	if len(redactPaths) > 0 {
		rp := slices.Clone(redactPaths)
		slices.Sort(rp)
		b.WriteString("\x00redactPaths=")
		for _, p := range rp {
			fmt.Fprintf(&b, "%d:%s;", len(p), p)
		}
	}
	if len(redactedExcluded) > 0 {
		ep := make([]string, len(redactedExcluded))
		for i, e := range redactedExcluded {
			ep[i] = e.Path
		}
		slices.Sort(ep)
		b.WriteString("\x00excluded=")
		for _, p := range ep {
			fmt.Fprintf(&b, "%d:%s;", len(p), p)
		}
	}
	h := sha256.Sum256([]byte(b.String()))
	return fmt.Sprintf("%x", h[:16])
}

// reviewCacheKey keys a cached review of content, shared by diff and
// codebase reviews. Besides the prompt it carries chunkerVersion, which
// covers what the fingerprint cannot see: how a diff is split, and the
// per-part note that lists the other parts' files.
func reviewCacheKey(provider, model, prompt, content string) string {
	return cache.BuildCacheKey(provider, model,
		fmt.Sprintf("chunker=%d,prompt=%s\n%s", chunkerVersion, prompt, content))
}

// diffCacheKey keys a diff review's cached result. How the diff is chunked is
// part of the key, both the size and the algorithm (chunkerVersion): the same
// diff reviewed in different chunks is a different review, and results cached
// under older chunking must not be replayed as current.
func diffCacheKey(cfg config.Config, prompt, diff string) string {
	return reviewCacheKey(cfg.Provider, cfg.Model, prompt,
		fmt.Sprintf("chunkBytes=%d\n%s", effectiveChunkBytes(cfg.ChunkBytes), diff))
}

// chunkCacheKey keys one chunk's cached findings in a chunked diff review.
// It is the chunk's own text, not the whole diff, so an edit misses only the
// chunks it touches. The note listing the other parts' files is left out:
// otherwise adding or removing any file would miss every chunk, and the
// prompt tells the model not to report on code it can only see named there.
func chunkCacheKey(cfg config.Config, prompt, chunkDiff string) string {
	return reviewCacheKey(cfg.Provider, cfg.Model, prompt, "chunk\n"+chunkDiff)
}

// fileCacheKey keys one file's cached findings in a codebase review.
func fileCacheKey(provider, model, prompt, section string) string {
	return reviewCacheKey(provider, model, prompt, section)
}

// reviewPipeline is the shared review flow: collect the findings (redact,
// chunk, cache, model, severity overrides), then finalize them (verify,
// suppress, limit) into a report.
func reviewPipeline(ctx context.Context, diff gitctx.DiffResult, cfg config.Config, opts reviewOpts) (*Report, error) {
	startTime := time.Now()
	findings, cov, llmMs, empty, err := collectFindings(ctx, diff, cfg, opts)
	if err != nil {
		return nil, err
	}
	if empty {
		return emptyReport(diff, startTime, cov), nil
	}

	// Verify, suppress and limit after the cache, which holds unverified
	// findings so a changed tree re-verifies (FR-8).
	findings, discarded, suppressed, err := FinalizeFindings(ctx, findings, diff, cfg, &cov)
	if err != nil {
		return nil, err
	}

	report := BuildReport(diff, findings, llmMs, time.Since(startTime).Milliseconds())
	cov.Finalize()
	report.Coverage = cov
	report.Discarded = discarded
	report.Suppressed = suppressed
	return report, nil
}

// redactDiff removes sections where any referenced path (including rename/copy
// old or new paths) matches cfg.Privacy.RedactPaths and redacts inline secrets
// when cfg.ShouldRedactSecrets is enabled.
func redactDiff(diff string, files []string, cfg config.Config) (redacted string, keptFiles []string, excluded []gitctx.Excluded, removedBytes int) {
	text := diff
	keptFiles = files
	if len(cfg.Privacy.RedactPaths) > 0 {
		seenExcluded := make(map[string]bool)
		removedPaths := make(map[string]bool)
		retainedPaths := make(map[string]bool)
		if text != "" {
			sections := diffutil.SplitSections(text)
			// Collect any redacted file names from files so unattributed
			// sections (e.g. headerless diffs) fail closed when a redacted
			// path is present in the input file list.
			redactedInputFile := ""
			for _, f := range files {
				if redact.ShouldRedactPath(f, cfg.Privacy.RedactPaths) {
					redactedInputFile = f
					break
				}
			}
			var b strings.Builder
			b.Grow(len(text))
			anyRemoved := false
			unattributedRemoved := false
			for _, sec := range sections {
				secPaths := diffutil.PathsFromSection(sec)
				matchedPath := ""
				for _, p := range secPaths {
					if redact.ShouldRedactPath(p, cfg.Privacy.RedactPaths) {
						matchedPath = p
						break
					}
				}
				if matchedPath == "" && len(secPaths) == 0 {
					// Fail closed when path redaction is configured and a
					// section cannot be attributed to any file path.
					unattributedRemoved = true
					if redactedInputFile != "" {
						matchedPath = redactedInputFile
					} else {
						matchedPath = "(unattributed)"
					}
				}
				if matchedPath != "" {
					anyRemoved = true
					removedBytes += len(sec)
					for _, p := range secPaths {
						removedPaths[p] = true
					}
					if !seenExcluded[matchedPath] {
						seenExcluded[matchedPath] = true
						excluded = append(excluded, gitctx.Excluded{Path: matchedPath, Reason: gitctx.ReasonRedacted})
					}
					continue
				}
				for _, p := range secPaths {
					retainedPaths[p] = true
				}
				b.WriteString(sec)
			}
			if anyRemoved {
				text = b.String()
			}
			if unattributedRemoved {
				// Files not represented by any retained section were not reviewed.
				for _, f := range files {
					if !retainedPaths[f] {
						removedPaths[f] = true
					}
				}
			}
		}
		if len(files) > 0 {
			filtered := make([]string, 0, len(files))
			for _, f := range files {
				if redact.ShouldRedactPath(f, cfg.Privacy.RedactPaths) {
					if !seenExcluded[f] {
						seenExcluded[f] = true
						excluded = append(excluded, gitctx.Excluded{Path: f, Reason: gitctx.ReasonRedacted})
					}
					continue
				}
				if removedPaths[f] && !retainedPaths[f] {
					if !seenExcluded[f] {
						seenExcluded[f] = true
						excluded = append(excluded, gitctx.Excluded{Path: f, Reason: gitctx.ReasonRedacted})
					}
					continue
				}
				filtered = append(filtered, f)
			}
			keptFiles = filtered
		}
	}
	if cfg.ShouldRedactSecrets() {
		text = redact.Secrets(text)
	}
	return text, keptFiles, excluded, removedBytes
}

// collectFindings is a review of diff with cfg's model, up to its findings:
// redact, chunk, replay or call the model (with repair, cut-off splitting
// and partial results), then apply the rules' severity overrides. The
// findings are not yet verified, suppressed or limited, and the coverage is
// not yet finalized. empty reports a diff with nothing to review. Compare
// mode runs it once per model.
func collectFindings(ctx context.Context, diff gitctx.DiffResult, cfg config.Config, opts reviewOpts) (findings []Finding, cov Coverage, llmMs int64, empty bool, err error) {
	// Redact secrets and policy-excluded paths from diff before sending to provider.
	redactedDiff, keptFiles, redactedExcluded, removedBytes := redactDiff(diff.Diff, diff.Files, cfg)

	// FR-1: coverage is recorded for every outcome, including an empty diff.
	reviewedBytes := diff.ReviewedBytes() - removedBytes
	if reviewedBytes < 0 {
		reviewedBytes = 0
	}
	cov = NewCoverage(ConfigReviewer(cfg.Provider, cfg.Model), len(keptFiles), reviewedBytes, diff.TruncatedBytes)
	cov.Excluded = append(append([]gitctx.Excluded(nil), diff.Excluded...), redactedExcluded...)
	cov.WidenedFiles = diff.WidenedFiles
	cov.UntrackedFiles = diff.UntrackedFiles

	if strings.TrimSpace(redactedDiff) == "" {
		return nil, cov, 0, true, nil
	}

	// A baseline that cannot be read fails the review when its findings are
	// finalized (FinalizeFindings); better before they are paid for.
	if _, err := LoadBaseline(BaselinePath(cfg, diff.Repo.Root)); err != nil {
		return nil, cov, 0, false, err
	}

	// Decide the chunking up front so a cache hit can report it too.
	var chunks []Chunk
	if opts.alwaysChunk || NeedsChunking(redactedDiff, cfg.ChunkBytes) {
		chunks = SplitIntoChunks(redactedDiff, cfg.ChunkBytes)
		cov.Chunks = len(chunks)
	} else {
		cov.Chunks = 1
	}

	// Initialize cache
	reviewCache, cerr := cache.New(cfg.CacheEnabled(), cfg.Cache.Dir, cfg.Cache.TTLSeconds)
	if cerr != nil {
		// Cache failure is non-fatal, just disable it
		reviewCache, _ = cache.New(false, "", 0)
	}

	// Rules and the prompt builder come before the cache: both shape the
	// prompt, so both are part of the key.
	rules, err := LoadRules(cfg.RulesFile)
	if err != nil {
		return nil, cov, 0, false, fmt.Errorf("loading rules: %w", err)
	}
	rules = rules.with(guidelinesFor(diff, cfg))
	cov.Guidelines = rules.guidelineNames()
	builder := opts.builder
	sharedSysFn := opts.sharedSysFn
	if builder == nil {
		builder = defaultPromptBuilder
		if sharedSysFn == nil {
			sharedSysFn = defaultSharedSystemPrompt
		}
	}

	prompt := promptFingerprint(builder, cfg, rules)

	parts := []string{redactedDiff}
	if chunks != nil {
		parts = make([]string, len(chunks))
		for i, c := range chunks {
			parts[i] = c.Diff
		}
	}
	sections, excerpts := relatedCode(ctx, diff, parts, cfg)
	cov.RelatedExcerpts = excerpts
	for i := range chunks {
		chunks[i].related = sections[i]
	}

	if chunks != nil {
		// Chunked: one cache entry per chunk, so a re-review after an edit
		// sends only the chunks that changed.
		findings, llmMs, err = reviewChunksCached(ctx, chunks, cfg, rules, builder, sharedSysFn, prompt, reviewCache, &cov)
	} else {
		findings, llmMs, err = reviewWholeCached(ctx, part{diff: redactedDiff, files: keptFiles, related: sections[0]}, cfg, rules, builder, prompt, reviewCache, &cov)
	}
	if err != nil {
		return nil, cov, llmMs, false, err
	}

	// Apply rules severity overrides and re-sort so downstream limits and
	// confirmBlocking always see the updated severity order.
	findings = ApplySeverityOverrides(findings, rules)
	SortFindings(findings)
	return findings, cov, llmMs, false, nil
}

// reviewWholeCached reviews a diff that fits in one prompt, with one cache
// entry for the whole diff.
func reviewWholeCached(ctx context.Context, whole part, cfg config.Config, rules *Rules, builder PromptBuilder, prompt string, rc *cache.Cache, cov *Coverage) ([]Finding, int64, error) {
	cacheKey := diffCacheKey(cfg, prompt, whole.diff+"\x00"+whole.related)
	if cached, ok := rc.Get(cacheKey); ok {
		// A corrupt entry falls through to the LLM.
		if findings, err := parseReviewedFindings(cached, whole.diff); err == nil {
			// Legacy cache entries may lack provenance; stamp from the cache
			// key's (provider, model) since the key itself fixes them.
			cov.CacheHit = true
			cov.CachedChunks = 1
			return stampProvenance(findings, cfg.Provider, cfg.Model), 0, nil
		}
	}

	provider, err := newReviewer(cfg)
	if err != nil {
		return nil, 0, err
	}
	defer noteFallback(cov, provider)

	pr := &partReviewer{provider: provider, cfg: cfg, rules: rules, builder: builder}
	if shared := throttleFrom(ctx); shared != nil {
		// One of several reviews run side by side: it takes its turn.
		if !shared.acquire(ctx) {
			return nil, 0, ctx.Err()
		}
		defer shared.release()
		pr.limiter = shared.limiter
	}
	res, err := pr.review(ctx, whole, 0)
	cov.LLMCalls += res.calls
	cov.Splits += res.splits
	res.salvage.record(cov)
	cov.Tokens = res.usage.list()
	priceTokens(cov.Tokens, cfg.Prices)
	if err != nil {
		return nil, res.llmMs, fmt.Errorf("provider review: %w", err)
	}
	// A part split after a cut-off response returns its halves' findings.
	findings := mergeChunkFindings([][]Finding{res.findings})

	// A fallback's review is not cached as this model's, nor one a local
	// repair lost elements of.
	if !res.fallback && res.salvage.lost == 0 {
		putFindings(rc, cacheKey, findings)
	}
	return findings, res.llmMs, nil
}

// reviewChunksCached reviews a chunked diff with one cache entry per chunk. A
// chunk whose entry hits is replayed rather than sent; the rest are reviewed
// together, their prompts still listing every other part's files. Each chunk
// reviewed is stored even when another one failed, so a rerun sends only the
// chunks that did not succeed. A chunk that fails is a coverage skip, unless
// chunkFailures finds the failure fatal.
func reviewChunksCached(ctx context.Context, chunks []Chunk, cfg config.Config, rules *Rules, builder PromptBuilder, sharedSysFn SharedSystemPromptBuilder, prompt string, rc *cache.Cache, cov *Coverage) ([]Finding, int64, error) {
	keys := make([]string, len(chunks))
	perChunk := make([][]Finding, len(chunks))
	var todo []int
	for i, c := range chunks {
		keys[i] = chunkCacheKey(cfg, prompt, c.Diff+"\x00"+c.related)
		if cached, ok := rc.Get(keys[i]); ok {
			// A corrupt entry is a miss.
			if fs, err := parseReviewedFindings(cached, c.Diff); err == nil {
				perChunk[i] = stampProvenance(fs, cfg.Provider, cfg.Model)
				continue
			}
		}
		todo = append(todo, i)
	}
	cov.CachedChunks = len(chunks) - len(todo)
	if len(todo) == 0 {
		cov.CacheHit = true
		return mergeChunkFindings(perChunk), 0, nil
	}

	provider, err := newReviewer(cfg)
	if err != nil {
		return nil, 0, err
	}
	run := reviewChunks(ctx, chunks, todo, provider, cfg, rules, builder, sharedSysFn)
	noteFallback(cov, provider)
	cov.LLMCalls = run.calls
	cov.Splits = run.splits
	run.salvage.record(cov)
	cov.Tokens = run.usage.list()
	priceTokens(cov.Tokens, cfg.Prices)
	haveResults := cov.CachedChunks > 0
	for _, i := range todo {
		if run.errs[i] == nil {
			// A fallback's review is not cached as this model's, nor one that
			// may have left findings out (chunkRun.partial).
			if !run.fallback[i] && !run.partial[i] {
				putFindings(rc, keys[i], run.findings[i])
			}
			perChunk[i] = run.findings[i]
			haveResults = true
		}
	}
	skips, err := chunkFailures(ctx, chunks, run.errs, haveResults, slices.Contains(run.fallback, true))
	if err != nil {
		return nil, run.llmMs, fmt.Errorf("chunked review: %w", err)
	}
	cov.Skipped = append(cov.Skipped, skips...)
	return mergeChunkFindings(perChunk), run.llmMs, nil
}

// putFindings stores findings under key in the rawFinding form parseFindings
// reads back. Cache write errors are ignored: the cache is an optimisation.
func putFindings(rc *cache.Cache, key string, findings []Finding) {
	if rawJSON, err := json.Marshal(findingsToRaw(findings)); err == nil {
		_ = rc.Put(key, string(rawJSON))
	}
}

// GenerateRunID creates a unique run identifier.
func GenerateRunID() string {
	h := sha256.Sum256([]byte(fmt.Sprintf("%d", time.Now().UnixNano())))
	return fmt.Sprintf("%x", h[:16])
}

// BuildReport constructs a Report from diff metadata, findings, and timing info.
// Report.Provenance is derived from the per-finding Provider/Model pairs.
// Callers are expected to pass pre-sorted findings (reviewPipeline and
// RunChunkedWithOptions both sort before calling BuildReport).
func BuildReport(diff gitctx.DiffResult, findings []Finding, llmMs, totalMs int64) *Report {
	if findings == nil {
		findings = []Finding{}
	}
	return &Report{
		Tool:    "prism",
		Version: "1.0",
		RunID:   GenerateRunID(),
		Repo: RepoInfo{
			Root:   diff.Repo.Root,
			Head:   diff.Repo.Head,
			Branch: diff.Repo.Branch,
		},
		Inputs: InputInfo{
			Mode:  diff.Mode,
			Range: diff.Range,
		},
		Summary:  ComputeSummary(findings),
		Findings: findings,
		Timing: Timing{
			LLMMs:   llmMs,
			TotalMs: totalMs,
		},
		Provenance: CollectProvenance(findings),
		Discarded:  []Discard{},
		Suppressed: []Suppression{},
	}
}

// CollectProvenance returns the deduplicated, stably ordered list of
// (provider, model) pairs across all findings. Order follows first appearance.
func CollectProvenance(findings []Finding) []Provenance {
	seen := make(map[string]bool)
	var out []Provenance
	for _, f := range findings {
		if f.Provider == "" && f.Model == "" {
			continue
		}
		key := f.Provider + "\x00" + f.Model
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, Provenance{
			AIGenerated: true,
			Provider:    f.Provider,
			Model:       f.Model,
		})
	}
	return out
}

// emptyReport is the report for a diff with nothing to review. Nothing was
// sent to a model and nothing was missed, so it is complete with no chunks
// (unless the git layer truncated it, which Finalize still reports).
func emptyReport(diff gitctx.DiffResult, startTime time.Time, cov Coverage) *Report {
	r := BuildReport(diff, []Finding{}, 0, time.Since(startTime).Milliseconds())
	cov.Chunks = 0
	cov.Finalize()
	r.Coverage = cov
	return r
}
