package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dshills/prism/internal/config"
	"github.com/dshills/prism/internal/gitctx"
	"github.com/dshills/prism/internal/output"
	"github.com/dshills/prism/internal/providers"
	"github.com/dshills/prism/internal/review"
	"github.com/spf13/cobra"
)

// Shared review flags
var (
	flagPaths        string
	flagExclude      string
	flagContextLines int
	flagMaxDiffBytes int
	flagChunkBytes   int
	// flagAllowIncomplete keeps exit 0 for an incomplete review (FR-3).
	flagAllowIncomplete bool
	// flagNoVerifyFindings turns off evidence and compile checks (FR-7).
	flagNoVerifyFindings  bool
	flagNoAutoExclude     bool
	flagNoFunctionContext bool
	flagNoUntracked       bool
	flagNoRepoRules       bool
	flagNoRelatedCode     bool
	flagProvider          string
	flagModel             string
	flagCompare           string
	flagFormat            string
	flagOut               string
	flagFailOn            string
	flagMinSeverity       string
	flagReasoningEffort   string
	flagConfirmBlocking   string
	flagConfirm           string
	flagMaxFindings       int
	flagRules             string
	flagBaseline          string
	flagFallback          string
	flagNoRedact          bool
	flagCompact           bool
	flagSlim              bool
	flagVerbose           bool
)

func addReviewFlags(cmd *cobra.Command) {
	addDeltaFlags(cmd)
	cmd.Flags().StringVar(&flagPaths, "paths", "", "Include file path globs (comma-separated)")
	cmd.Flags().StringVar(&flagExclude, "exclude", "", "Exclude file path globs (comma-separated)")
	cmd.Flags().IntVar(&flagContextLines, "context-lines", 0, "Number of context lines in diff")
	cmd.Flags().IntVar(&flagMaxDiffBytes, "max-diff-bytes", 0, "Maximum diff size in bytes")
	cmd.Flags().IntVar(&flagChunkBytes, "chunk-bytes", 0, "Target size in bytes of each chunk a large diff is split into for review (default 24000)")
	cmd.Flags().BoolVar(&flagAllowIncomplete, "allow-incomplete", false, "Exit 0 even when part of the input was not reviewed (truncated diff, skipped commit or chunk)")
	cmd.Flags().BoolVar(&flagNoFunctionContext, "no-function-context", false, "Keep plain hunks instead of widening them to their enclosing functions")
	cmd.Flags().BoolVar(&flagNoUntracked, "no-untracked", false, "Leave out new files git does not track yet when reviewing the working tree")
	cmd.Flags().BoolVar(&flagNoRelatedCode, "no-related-code", false, "Do not show the reviewer code from outside the change: definitions of what it uses, and users of what it alters")
	cmd.Flags().BoolVar(&flagNoRepoRules, "no-repo-rules", false, "Do not give the reviewer the repository's own guidelines (REVIEW.md, AGENTS.md, CLAUDE.md)")
	cmd.Flags().BoolVar(&flagNoAutoExclude, "no-auto-exclude", false, "Review lockfiles, generated code, minified assets, snapshots and deletions too")
	cmd.Flags().BoolVar(&flagNoVerifyFindings, "no-verify-findings", false, "Report findings without checking their quoted evidence or Go compile claims against the code")
	cmd.Flags().StringVar(&flagProvider, "provider", "", "LLM provider (anthropic, openai, gemini, ollama, wafer, openrouter)")
	cmd.Flags().StringVar(&flagModel, "model", "", "Model name")
	cmd.Flags().StringVar(&flagCompare, "compare", "", "Compare mode: comma-separated provider:model pairs")
	cmd.Flags().StringVar(&flagFormat, "format", "", "Output format (text, json, markdown, sarif)")
	cmd.Flags().StringVar(&flagOut, "out", "", "Output file path (default: stdout)")
	cmd.Flags().StringVar(&flagFailOn, "fail-on", "", "Fail on severity threshold (none, low, medium, high)")
	cmd.Flags().StringVar(&flagMinSeverity, "min-severity", "", "Lowest severity to report (none, low, medium, high); the model is told not to write anything below it")
	cmd.Flags().IntVar(&flagMaxFindings, "max-findings", 0, "Maximum number of findings")
	cmd.Flags().StringVar(&flagConfirm, "confirm", "", "provider:model asked for a second opinion on every finding; wrong and minor ones are discarded")
	cmd.Flags().StringVar(&flagConfirmBlocking, "confirm-blocking", "", "provider:model asked for a second opinion on each finding at or above --fail-on; refuted ones are discarded")
	cmd.Flags().StringVar(&flagReasoningEffort, "reasoning-effort", "", "How hard a reasoning model thinks (none, minimal, low, medium, high, xhigh, max); default: the model's own")
	cmd.Flags().StringVar(&flagRules, "rules", "", "Rules file path")
	cmd.Flags().StringVar(&flagFallback, "fallback", "", "provider:model to review with when the primary provider fails (auth, retries exhausted, unreachable)")
	cmd.Flags().StringVar(&flagBaseline, "baseline", "", "Baseline of accepted findings (default .prism-baseline.json at the repo root; \"none\" to report them all)")
	cmd.Flags().BoolVar(&flagNoRedact, "no-redact", false, "Disable secret redaction (use with caution)")
	cmd.Flags().BoolVar(&flagCompact, "compact", false, "Emit compact single-line JSON output")
	cmd.Flags().BoolVar(&flagSlim, "slim", false, "Slim discarded/suppressed/resolved JSON entries to compact summaries")
	cmd.Flags().BoolVar(&flagVerbose, "verbose", false, "Emit indented JSON with full finding payloads")
}

func outputOpts() output.Options {
	return output.Options{Compact: flagCompact, Slim: flagSlim, Verbose: flagVerbose}
}

func buildOverrides() map[string]string {
	m := make(map[string]string)
	if flagProvider != "" {
		m["provider"] = flagProvider
	}
	if flagModel != "" {
		m["model"] = flagModel
	}
	if flagFormat != "" {
		m["format"] = flagFormat
	}
	if flagFailOn != "" {
		m["failOn"] = flagFailOn
	}
	if flagMinSeverity != "" {
		m["minSeverity"] = flagMinSeverity
	}
	if flagReasoningEffort != "" {
		m["reasoningEffort"] = flagReasoningEffort
	}
	if flagConfirm != "" {
		m["confirm"] = flagConfirm
	}
	if flagConfirmBlocking != "" {
		m["confirmBlocking"] = flagConfirmBlocking
	}
	if flagMaxFindings > 0 {
		m["maxFindings"] = fmt.Sprintf("%d", flagMaxFindings)
	}
	if flagContextLines > 0 {
		m["contextLines"] = fmt.Sprintf("%d", flagContextLines)
	}
	if flagMaxDiffBytes > 0 {
		m["maxDiffBytes"] = fmt.Sprintf("%d", flagMaxDiffBytes)
	}
	if flagChunkBytes > 0 {
		m["chunkBytes"] = fmt.Sprintf("%d", flagChunkBytes)
	}
	if flagNoVerifyFindings {
		m["verifyFindings"] = "false"
	}
	if flagNoAutoExclude {
		m["autoExclude"] = "false"
	}
	if flagNoRelatedCode {
		m["relatedCode"] = "false"
	}
	if flagNoRepoRules {
		m["repoRules"] = "false"
	}
	if flagNoUntracked {
		m["untracked"] = "false"
	}
	if flagNoFunctionContext {
		m["functionContext"] = "false"
	}
	if flagRules != "" {
		m["rulesFile"] = flagRules
	}
	if flagBaseline != "" {
		m["baselineFile"] = flagBaseline
	}
	if flagFallback != "" {
		m["fallback"] = flagFallback
	}
	if flagCompare != "" {
		m["compare"] = flagCompare
	}
	return m
}

// loadReviewConfig is the configuration of a review, refusing what would only
// fail once the review is done and paid for.
func loadReviewConfig() (config.Config, error) {
	cfg, err := config.Load(buildOverrides())
	if err != nil {
		return cfg, err
	}
	if models := splitComma(flagCompare); flagCompare != "" && len(models) < 2 {
		return cfg, fmt.Errorf("--compare needs at least two provider:model pairs, got %q", flagCompare)
	}
	return cfg, checkOutPath(flagOut)
}

// checkOutPath rejects an --out that no file can be written to.
func checkOutPath(path string) error {
	if path == "" {
		return nil
	}
	if info, err := os.Stat(path); err == nil {
		if info.IsDir() {
			return fmt.Errorf("--out: %s is a directory", path)
		}
		if !info.Mode().IsRegular() {
			return nil // opening a pipe would wait for its reader
		}
		f, err := os.OpenFile(path, os.O_WRONLY, 0)
		if err != nil {
			return fmt.Errorf("--out: %w", err)
		}
		return f.Close()
	}
	dir := filepath.Dir(path)
	if info, err := os.Stat(dir); err != nil {
		return fmt.Errorf("--out: %w", err)
	} else if !info.IsDir() {
		return fmt.Errorf("--out: %s is not a directory", dir)
	}
	// Only creating a file tells whether one can be created.
	f, err := os.CreateTemp(dir, ".prism-out-*")
	if err != nil {
		return fmt.Errorf("--out: cannot write to %s: %w", dir, err)
	}
	_ = f.Close()
	return os.Remove(f.Name())
}

// compareModelsFor is the models to compare, from --compare or the config;
// none for a review by one model.
func compareModelsFor(cfg config.Config) []string {
	if flagCompare != "" {
		return splitComma(flagCompare)
	}
	return cfg.Compare
}

func buildDiffOpts(cfg config.Config) gitctx.DiffOptions {
	opts := review.DiffOptionsFromConfig(cfg)
	if flagPaths != "" {
		opts.Include = splitComma(flagPaths)
	}
	if flagExclude != "" {
		// A new slice: opts.Exclude is cfg's, which commits reviewed side by
		// side share.
		opts.Exclude = slices.Concat(opts.Exclude, splitComma(flagExclude))
	}
	return opts
}

func splitComma(s string) []string {
	parts := strings.Split(s, ",")
	var result []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			result = append(result, p)
		}
	}
	return result
}

func runReview(ctx context.Context, diff gitctx.DiffResult, cfg config.Config) {
	if flagNoRedact {
		cfg.Privacy.RedactSecrets = config.Bool(false)
		fmt.Fprintln(os.Stderr, "WARNING: secret redaction is disabled")
	}

	report, err := reviewDiff(ctx, diff, cfg)
	if err != nil {
		if providers.IsConfigError(err) {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			exitCode = ExitAuthError
			return
		}
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		exitCode = ExitRuntimeError
		return
	}

	shown, derr := withDelta(ctx, report, cfg, diff.Files)
	if derr != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", derr)
		exitCode = ExitRuntimeError
		return
	}
	if err := output.WriteReportWithOptions(shown, cfg.Format, flagOut, outputOpts()); err != nil {
		fmt.Fprintf(os.Stderr, "Error writing output: %v\n", err)
		exitCode = ExitRuntimeError
		return
	}
	rememberReport(report, cfg) // the full report, not a --only-new view
	exitCode = finishExit(shown, cfg.FailOn, flagAllowIncomplete)
}

// reviewDiff reviews diff with the models to compare, or with the configured
// one when there are none.
func reviewDiff(ctx context.Context, diff gitctx.DiffResult, cfg config.Config) (*review.Report, error) {
	if models := compareModelsFor(cfg); len(models) >= 2 {
		return runCompareMode(ctx, diff, cfg, models, review.CompareOptions{})
	}
	return review.Run(ctx, diff, cfg)
}

// shortCommit is a commit SHA cut to seven characters.
func shortCommit(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// finishExit is the exit code for a report that was produced and written:
// findings at or above failOn win, then an incomplete review, then success
// (specs/SPEC-review-integrity.md FR-3).
func finishExit(report *review.Report, failOn string, allowIncomplete bool) int {
	if failOn != "none" && failOn != "" {
		for _, f := range report.Findings {
			if review.MeetsThreshold(f.Severity, failOn) {
				return ExitFindings
			}
		}
	}
	if report.Coverage.Incomplete() && !allowIncomplete {
		return ExitIncomplete
	}
	return ExitSuccess
}

func runCompareMode(ctx context.Context, diff gitctx.DiffResult, cfg config.Config, models []string, opts review.CompareOptions) (*review.Report, error) {
	startTime := time.Now()

	cr, err := review.RunCompareWithOptions(ctx, diff, models, cfg, opts)
	if err != nil {
		return nil, err
	}

	findings, discarded, suppressed, err := review.FinalizeFindings(ctx, cr.All, diff, cfg, &cr.Coverage)
	if err != nil {
		return nil, err
	}

	report := review.BuildReport(diff, findings, cr.LLMMs, time.Since(startTime).Milliseconds())
	report.Discarded = discarded
	report.Suppressed = suppressed
	// Overwrite provenance to enumerate every compared model, even ones that
	// produced zero findings — the list represents who reviewed, not who reported.
	report.Provenance = compareProvenance(models)
	report.Coverage = cr.Coverage

	// Print compare summary to stderr
	fmt.Fprintf(os.Stderr, "Compare mode: %d models, %d consensus findings, %d total\n",
		len(models), len(cr.Consensus), len(cr.All))
	for label, unique := range cr.Unique {
		if len(unique) > 0 {
			fmt.Fprintf(os.Stderr, "  %s: %d unique findings\n", label, len(unique))
		}
	}

	return report, nil
}

// compareProvenance builds a Provenance list from compared "provider:model"
// specs. Invalid specs are skipped silently since they would have errored
// upstream in RunCompareWithOptions.
func compareProvenance(models []string) []review.Provenance {
	out := make([]review.Provenance, 0, len(models))
	for _, spec := range models {
		parts := strings.SplitN(spec, ":", 2)
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			continue
		}
		out = append(out, review.Provenance{
			AIGenerated: true,
			Provider:    parts[0],
			Model:       parts[1],
		})
	}
	return out
}

func runPerCommitReview(ctx context.Context, revRange string, cfg config.Config) {
	if flagNoRedact {
		cfg.Privacy.RedactSecrets = config.Bool(false)
		fmt.Fprintln(os.Stderr, "WARNING: secret redaction is disabled")
	}

	commits, err := gitctx.ListCommitsCtx(ctx, revRange, flagMergeBase)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error listing commits: %v\n", err)
		exitCode = ExitRuntimeError
		return
	}
	if len(commits) == 0 {
		fmt.Fprintln(os.Stderr, "No commits found in range")
		return
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	startTime := time.Now()

	var allFindings []review.Finding
	allDiscarded := []review.Discard{}
	allSuppressed := []review.Suppression{}
	allFiles := []string{} // what the commits covered, for --since
	var totalLLMMs int64
	// FR-1: coverage summed over reviewed commits; a commit that could not be
	// reviewed is a skip, which makes the report incomplete.
	cov := review.NewCoverage(review.ConfigReviewer(cfg.Provider, cfg.Model), 0, 0, 0)
	reviewed := 0

	// Commits are reviewed several at once, sharing one rate limit, and
	// their results gathered in commit order.
	results := review.ReviewCommits(ctx, commits, cfg,
		func(ctx context.Context, c gitctx.CommitInfo) (gitctx.DiffResult, error) {
			return gitctx.CommitOwn(ctx, c, buildDiffOpts(cfg))
		},
		func(i int) {
			fmt.Fprintf(os.Stderr, "Reviewing commit %d/%d: %s %s\n", i+1, len(commits), shortCommit(commits[i].SHA), commits[i].Subject)
		})
	for _, r := range results {
		if providers.IsConfigError(r.Err) {
			fmt.Fprintf(os.Stderr, "Error: %v\n", r.Err)
			exitCode = ExitAuthError
			return
		}
	}
	if ctx.Err() != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", ctx.Err())
		exitCode = ExitRuntimeError
		return
	}

	for _, r := range results {
		shortSHA := shortCommit(r.Commit.SHA)
		switch {
		case r.DiffErr != nil:
			fmt.Fprintf(os.Stderr, "  Skipping %s (error getting diff): %v\n", shortSHA, r.DiffErr)
			cov.Skipped = append(cov.Skipped, review.Skip{Target: shortSHA, Reason: "error getting diff: " + r.DiffErr.Error()})
			continue
		case r.Err != nil:
			fmt.Fprintf(os.Stderr, "  Error reviewing commit %s: %v\n", shortSHA, r.Err)
			cov.Skipped = append(cov.Skipped, review.Skip{Target: shortSHA, Reason: "review failed: " + r.Err.Error()})
			continue
		case r.Report == nil:
			fmt.Fprintf(os.Stderr, "  Skipping %s (empty diff)\n", shortSHA)
			continue
		}
		report := r.Report
		cov.Add(report.Coverage, reviewed == 0)
		reviewed++

		// Stamp commit SHA on each finding's locations
		for j := range report.Findings {
			for k := range report.Findings[j].Locations {
				report.Findings[j].Locations[k].Commit = shortSHA
			}
		}

		allFindings = append(allFindings, report.Findings...)
		allDiscarded = append(allDiscarded, review.StampCommit(report.Discarded, shortSHA)...)
		allSuppressed = append(allSuppressed, review.StampSuppressedCommit(report.Suppressed, shortSHA)...)
		allFiles = append(allFiles, r.Files...)
		totalLLMMs += report.Timing.LLMMs
	}

	// Deduplicate and sort
	allFindings = review.DeduplicateFindings(allFindings)
	review.SortFindings(allFindings)

	// Apply max findings limit
	if cfg.MaxFindings > 0 && len(allFindings) > cfg.MaxFindings {
		allFindings = allFindings[:cfg.MaxFindings]
	}

	// Build a synthetic DiffResult for the aggregate report
	meta, _ := gitctx.GetRepoMeta(ctx)
	synthDiff := gitctx.DiffResult{
		Mode:  "range",
		Range: revRange,
		Repo:  meta,
	}

	report := review.BuildReport(synthDiff, allFindings, totalLLMMs, time.Since(startTime).Milliseconds())
	cov.Finalize()
	report.Coverage = cov
	report.Discarded = allDiscarded
	report.Suppressed = allSuppressed

	shown, derr := withDelta(ctx, report, cfg, allFiles)
	if derr != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", derr)
		exitCode = ExitRuntimeError
		return
	}
	if err := output.WriteReportWithOptions(shown, cfg.Format, flagOut, outputOpts()); err != nil {
		fmt.Fprintf(os.Stderr, "Error writing output: %v\n", err)
		exitCode = ExitRuntimeError
		return
	}
	rememberReport(report, cfg) // the full report, not a --only-new view
	exitCode = finishExit(shown, cfg.FailOn, flagAllowIncomplete)
}

var reviewCmd = &cobra.Command{
	Use:   "review",
	Short: "Review code changes",
	Long:  "Review code changes using an LLM provider. Use subcommands to specify what to review.",
}

var reviewUnstagedCmd = &cobra.Command{
	Use:   "unstaged",
	Short: "Review unstaged changes (working tree vs index), new files included",
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := loadReviewConfig()
		if err != nil {
			return err
		}
		intent, err := intentFor(cmd, "unstaged", "")
		if err != nil {
			return err
		}
		diff, err := gitctx.Unstaged(cmd.Context(), buildDiffOpts(cfg))
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			exitCode = ExitRuntimeError
			return nil
		}
		diff.Intent = intent
		runReview(cmd.Context(), diff, cfg)
		return nil
	},
}

var reviewStagedCmd = &cobra.Command{
	Use:   "staged",
	Short: "Review staged changes (index vs HEAD)",
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := loadReviewConfig()
		if err != nil {
			return err
		}
		intent, err := intentFor(cmd, "staged", "")
		if err != nil {
			return err
		}
		diff, err := gitctx.Staged(cmd.Context(), buildDiffOpts(cfg))
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			exitCode = ExitRuntimeError
			return nil
		}
		diff.Intent = intent
		runReview(cmd.Context(), diff, cfg)
		return nil
	},
}

var (
	flagParent string
)

var reviewCommitCmd = &cobra.Command{
	Use:   "commit <sha>",
	Short: "Review a specific commit",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := loadReviewConfig()
		if err != nil {
			return err
		}
		intent, err := intentFor(cmd, "commit", args[0])
		if err != nil {
			return err
		}
		diff, err := gitctx.Commit(cmd.Context(), args[0], flagParent, buildDiffOpts(cfg))
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			exitCode = ExitRuntimeError
			return nil
		}
		diff.Intent = intent
		runReview(cmd.Context(), diff, cfg)
		return nil
	},
}

var (
	flagMergeBase bool
	flagPerCommit bool
)

var reviewRangeCmd = &cobra.Command{
	Use:   "range <revRange>",
	Short: "Review a revision range (e.g., origin/main..HEAD)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := loadReviewConfig()
		if err != nil {
			return err
		}

		if flagPerCommit && flagCompare != "" {
			fmt.Fprintln(os.Stderr, "Error: --per-commit and --compare are mutually exclusive")
			exitCode = ExitUsageError
			return nil
		}

		if flagPerCommit && flagIntent != "" {
			return errors.New("--intent checks a whole change, so it does not go with --per-commit")
		}
		if flagPerCommit {
			runPerCommitReview(cmd.Context(), args[0], cfg)
			return nil
		}

		intent, err := intentFor(cmd, "range", args[0])
		if err != nil {
			return err
		}
		diff, err := gitctx.Range(cmd.Context(), args[0], flagMergeBase, buildDiffOpts(cfg))
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			exitCode = ExitRuntimeError
			return nil
		}
		diff.Intent = intent
		runReview(cmd.Context(), diff, cfg)
		return nil
	},
}

var (
	flagSnippetPath        string
	flagSnippetLang        string
	flagSnippetBase        string
	flagMaxFindingsPerFile int
)

var reviewSnippetCmd = &cobra.Command{
	Use:   "snippet",
	Short: "Review code from stdin",
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := loadReviewConfig()
		if err != nil {
			return err
		}

		if flagIntent == intentStdin {
			return errors.New("--intent - does not apply here: stdin is the snippet")
		}
		intent, err := intentFor(cmd, "snippet", "")
		if err != nil {
			return err
		}
		content, err := io.ReadAll(os.Stdin)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error reading stdin: %v\n", err)
			exitCode = ExitRuntimeError
			return nil
		}

		var base string
		if flagSnippetBase != "" {
			baseData, err := os.ReadFile(flagSnippetBase)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error reading base file: %v\n", err)
				exitCode = ExitRuntimeError
				return nil
			}
			base = string(baseData)
		}

		path := flagSnippetPath
		if path == "" {
			path = "stdin"
		}

		diff, err := gitctx.Snippet(string(content), path, flagSnippetLang, base)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			exitCode = ExitRuntimeError
			return nil
		}
		diff.Intent = intent
		runReview(cmd.Context(), diff, cfg)
		return nil
	},
}

var reviewCodebaseCmd = &cobra.Command{
	Use:   "codebase",
	Short: "Review all tracked files in the repository",
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := loadReviewConfig()
		if err != nil {
			return err
		}
		diff, err := gitctx.Codebase(cmd.Context(), buildDiffOpts(cfg))
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			exitCode = ExitRuntimeError
			return nil
		}
		runCodebaseReview(cmd.Context(), diff, cfg)
		return nil
	},
}

func runCodebaseReview(ctx context.Context, diff gitctx.DiffResult, cfg config.Config) {
	if flagNoRedact {
		cfg.Privacy.RedactSecrets = config.Bool(false)
		fmt.Fprintln(os.Stderr, "WARNING: secret redaction is disabled")
	}

	compareModels := compareModelsFor(cfg)

	var report *review.Report
	var err error

	if len(compareModels) >= 2 {
		report, err = runCompareMode(ctx, diff, cfg, compareModels, review.CodebaseCompareOptions(flagMaxFindingsPerFile))
	} else {
		cbCfg := review.CodebaseConfig{
			Config:             cfg,
			MaxFindingsPerFile: flagMaxFindingsPerFile,
		}
		report, err = review.RunCodebase(ctx, diff, cbCfg)
	}

	if err != nil {
		if providers.IsConfigError(err) {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			exitCode = ExitAuthError
			return
		}
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		exitCode = ExitRuntimeError
		return
	}

	shown, derr := withDelta(ctx, report, cfg, diff.Files)
	if derr != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", derr)
		exitCode = ExitRuntimeError
		return
	}
	if err := output.WriteReportWithOptions(shown, cfg.Format, flagOut, outputOpts()); err != nil {
		fmt.Fprintf(os.Stderr, "Error writing output: %v\n", err)
		exitCode = ExitRuntimeError
		return
	}
	rememberReport(report, cfg) // the full report, not a --only-new view
	exitCode = finishExit(shown, cfg.FailOn, flagAllowIncomplete)
}

func init() {
	// Add review subcommands
	reviewCmd.AddCommand(reviewUnstagedCmd)
	reviewCmd.AddCommand(reviewStagedCmd)
	reviewCmd.AddCommand(reviewCommitCmd)
	reviewCmd.AddCommand(reviewRangeCmd)
	reviewCmd.AddCommand(reviewSnippetCmd)
	reviewCmd.AddCommand(reviewCodebaseCmd)

	// Add shared flags to all review subcommands
	for _, cmd := range []*cobra.Command{
		reviewUnstagedCmd,
		reviewStagedCmd,
		reviewCommitCmd,
		reviewRangeCmd,
		reviewSnippetCmd,
		reviewCodebaseCmd,
	} {
		addReviewFlags(cmd)
	}

	// What was asked for: every mode that reviews a change
	addIntentFlag(reviewUnstagedCmd, "")
	addIntentFlag(reviewStagedCmd, "")
	addIntentFlag(reviewCommitCmd, `, or "commits" for the commit's message`)
	addIntentFlag(reviewRangeCmd, `, or "commits" for the commits' messages`)
	addIntentFlag(reviewSnippetCmd, " (not -)")

	// Codebase-specific flags
	reviewCodebaseCmd.Flags().IntVar(&flagMaxFindingsPerFile, "max-findings-per-file", 10, "Maximum findings per file")

	// Commit-specific flags
	reviewCommitCmd.Flags().StringVar(&flagParent, "parent", "", "Override parent SHA (for merge commits)")

	// Range-specific flags
	reviewRangeCmd.Flags().BoolVar(&flagMergeBase, "merge-base", true, "Use merge base for branch comparisons")
	reviewRangeCmd.Flags().BoolVar(&flagPerCommit, "per-commit", false, "Review each commit separately, several at once under one rate limit, and aggregate findings")

	// Snippet-specific flags
	reviewSnippetCmd.Flags().StringVar(&flagSnippetPath, "path", "", "File path (for language detection and messages)")
	reviewSnippetCmd.Flags().StringVar(&flagSnippetLang, "lang", "", "Language hint")
	reviewSnippetCmd.Flags().StringVar(&flagSnippetBase, "base", "", "Base file to diff against")
}
