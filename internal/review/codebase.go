package review

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dshills/prism/internal/cache"
	"github.com/dshills/prism/internal/config"
	"github.com/dshills/prism/internal/diffutil"
	"github.com/dshills/prism/internal/gitctx"
)

// CodebaseConfig extends config with codebase-specific options.
type CodebaseConfig struct {
	config.Config
	MaxFindingsPerFile int
}

// RunCodebase executes a full-codebase review.
func RunCodebase(ctx context.Context, diff gitctx.DiffResult, cfg CodebaseConfig) (*Report, error) {
	startTime := time.Now()

	reviewCache, err := cache.New(cfg.CacheEnabled(), cfg.Cache.Dir, cfg.Cache.TTLSeconds)
	if err != nil {
		reviewCache, _ = cache.New(false, "", 0)
	}

	rules, err := LoadRules(cfg.RulesFile)
	if err != nil {
		return nil, fmt.Errorf("loading rules: %w", err)
	}

	return runCodebaseWithFileCache(ctx, diff, cfg, reviewCache, rules, startTime)
}

// runCodebaseWithFileCache implements per-file cache invalidation for codebase mode.
// Each file section is checked individually against the cache; only cache misses
// are sent to the LLM. Fresh findings are stored per-file so subsequent runs on
// unchanged files return cached results without any LLM call.
func runCodebaseWithFileCache(
	ctx context.Context,
	diff gitctx.DiffResult,
	cfg CodebaseConfig,
	reviewCache *cache.Cache,
	rules *Rules,
	startTime time.Time,
) (*Report, error) {
	var (
		cachedFindings   []Finding
		uncachedSections []string
		freshFindings    []Finding
		llmMs            int64
	)

	// Step 1: Apply redaction once; the same redacted text is used for both
	// cache key derivation and LLM input (FR-5).
	redactedDiff, keptFiles, redactedExcluded, removedBytes := redactDiff(diff.Diff, diff.Files, cfg.Config)

	reviewedBytes := diff.ReviewedBytes() - removedBytes
	if reviewedBytes < 0 {
		reviewedBytes = 0
	}
	cov := NewCoverage(ConfigReviewer(cfg.Provider, cfg.Model), len(keptFiles), reviewedBytes, diff.TruncatedBytes)
	cov.Excluded = append(append([]gitctx.Excluded(nil), diff.Excluded...), redactedExcluded...)
	cov.WidenedFiles = diff.WidenedFiles

	// Step 2: Nothing to review.
	if strings.TrimSpace(redactedDiff) == "" {
		return emptyReport(diff, startTime, cov), nil
	}

	// Fail on an unreadable baseline before paying for a review.
	if _, err := LoadBaseline(BaselinePath(cfg.Config, diff.Repo.Root)); err != nil {
		return nil, err
	}

	// Step 3: Split into per-file sections.
	sections := diffutil.SplitSections(redactedDiff)

	rules = rules.with(guidelinesFor(diff, cfg.Config))
	cov.Guidelines = rules.guidelineNames()

	maxPerFile := cfg.MaxFindingsPerFile
	codebaseBuilder := func(chunkDiff string, files []string, c config.Config, r *Rules) (string, string) {
		return CodebaseSystemPromptWithRules(files, r), BuildCodebaseUserPrompt(chunkDiff, files, c.MaxFindings, maxPerFile, c.FailOn, c.MinSeverity, r)
	}
	prompt := codebaseCachePrompt(promptFingerprint(codebaseBuilder, cfg.Config, rules), cfg.Privacy.RedactPaths, redactedExcluded)

	// Step 4: Check each section against the per-file cache.
	for _, section := range sections {
		key := fileCacheKey(cfg.Provider, cfg.Model, prompt, section)
		if cached, ok := reviewCache.Get(key); ok {
			parsed, err := parseReviewedFindings(cached, section)
			if err == nil {
				// Valid cache hit — collect findings and skip LLM for this file.
				stampProvenance(parsed, cfg.Provider, cfg.Model)
				cachedFindings = append(cachedFindings, parsed...)
				continue
			}
			// Corrupt entry: fall through and treat as a miss (FR-7).
		}
		uncachedSections = append(uncachedSections, section)
	}

	// Step 5: All files cached — skip LLM entirely (AC-1).
	if len(uncachedSections) > 0 {
		// Step 6: Build a filtered diff containing only cache-miss sections.
		filteredDiff := strings.Join(uncachedSections, "")

		// Step 7: Run the chunked review on uncached sections only.
		provider, err := newReviewer(cfg.Config)
		if err != nil {
			return nil, err
		}

		chunks := SplitIntoChunks(filteredDiff, cfg.ChunkBytes)
		cov.Chunks = len(chunks)
		run := reviewChunks(ctx, chunks, nil, provider, cfg.Config, rules, codebaseBuilder, codebaseSharedSystemPrompt)
		noteFallback(&cov, provider)
		llmMs, cov.LLMCalls, cov.Splits = run.llmMs, run.calls, run.splits
		run.salvage.record(&cov)
		cov.Tokens = run.usage.list()
		priceTokens(cov.Tokens, cfg.Prices)
		perChunk, errs := run.findings, run.errs

		// Step 8: Store fresh findings per file for future cache hits (FR-4),
		// only for the chunks that succeeded: a failed chunk's files must not
		// be cached as clean.
		haveResults := len(uncachedSections) < len(sections) // some files came from cache
		for i, c := range chunks {
			if errs[i] == nil {
				if !run.fallback[i] && !run.partial[i] { // see chunkRun
					storeFindingsPerFile(reviewCache, diffutil.SplitSections(c.Diff), perChunk[i], cfg.Provider, cfg.Model, prompt)
				}
				haveResults = true
			}
		}
		skips, err := chunkFailures(ctx, chunks, errs, haveResults, slices.Contains(run.fallback, true))
		if err != nil {
			return nil, fmt.Errorf("chunked review: %w", err)
		}
		cov.Skipped = append(cov.Skipped, skips...)
		freshFindings = mergeChunkFindings(perChunk)
	}

	// Step 9: Merge cached and fresh findings.
	allFindings := append(cachedFindings, freshFindings...)

	// Step 10: Apply rules severity overrides.
	allFindings = ApplySeverityOverrides(allFindings, rules)

	// Step 11: Deduplicate (safety net for any cross-chunk duplicates).
	allFindings = DeduplicateFindings(allFindings)

	// Step 12: Sort high -> medium -> low, then by path, then by line.
	SortFindings(allFindings)

	// Step 13: Verify against the code (FR-5/FR-6; cached findings re-verify
	// too), suppress accepted findings, and enforce MaxFindings on the merged
	// set (FR-9).
	allFindings, discarded, suppressed, err := FinalizeFindings(ctx, allFindings, diff, cfg.Config, &cov)
	if err != nil {
		return nil, err
	}

	// Every file came from the per-file cache: nothing was sent to a model.
	if len(uncachedSections) == 0 {
		cov.CacheHit = true
		cov.Chunks = len(SplitIntoChunks(redactedDiff, cfg.ChunkBytes))
		cov.CachedChunks = cov.Chunks
	}
	report := BuildReport(diff, allFindings, llmMs, time.Since(startTime).Milliseconds())
	cov.Finalize()
	report.Coverage = cov
	report.Discarded = discarded
	report.Suppressed = suppressed
	return report, nil
}

// storeFindingsPerFile stores fresh LLM findings into the cache at per-file
// granularity. Each section gets its own cache entry keyed by fileCacheKey
// (provider, model, prompt fingerprint and section text) so only the changed
// file is a miss on the next run.
//
// If ANY finding in the batch has no primary path, or one that is none of the
// sections', the entire batch is left uncached — we cannot attribute unattributable findings to a specific file,
// and silently dropping them would cause them to disappear from subsequent
// reports (FR-4, plan Design Decisions).
//
// All write errors are silently ignored (FR-7).
func storeFindingsPerFile(reviewCache *cache.Cache, sections []string, findings []Finding, provider, model, prompt string) {
	// Guard: if any finding is on none of the sections, skip the entire batch.
	held := make(map[string]bool, len(sections))
	for _, section := range sections {
		held[diffutil.PathFromSection(section)] = true
	}
	for _, f := range findings {
		if path := findingPath(f); path == "" || !held[path] {
			return
		}
	}

	// Group findings by primary file path.
	byPath := make(map[string][]Finding)
	for _, f := range findings {
		path := f.Locations[0].Path
		byPath[path] = append(byPath[path], f)
	}

	// Write one cache entry per section. Sections with no findings are stored
	// as "[]" so they produce cache hits on the next run (FR-4, AC-5).
	for _, section := range sections {
		path := diffutil.PathFromSection(section)
		if path == "" {
			continue
		}
		key := fileCacheKey(provider, model, prompt, section)
		raw := findingsToRaw(byPath[path]) // nil slice marshals as JSON []
		data, err := json.Marshal(raw)
		if err != nil {
			continue
		}
		_ = reviewCache.Put(key, string(data))
	}
}
