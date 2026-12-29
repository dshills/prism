package prism

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dshills/prism/internal/config"
	"github.com/dshills/prism/internal/gitctx"
	"github.com/dshills/prism/internal/output"
	"github.com/dshills/prism/internal/providers"
	"github.com/dshills/prism/internal/review"
)

const Version = "0.11.0"

type Report = review.Report
type Finding = review.Finding
type Severity = review.Severity
type Category = review.Category
type Location = review.Location
type LineRange = review.LineRange
type Provenance = review.Provenance
type RepoInfo = review.RepoInfo
type InputInfo = review.InputInfo
type Summary = review.Summary
type Timing = review.Timing
type Coverage = review.Coverage
type Reviewer = review.Reviewer
type Skip = review.Skip
type Discard = review.Discard

type ReviewMode string

const (
	ModeRawDiff  ReviewMode = "raw_diff"
	ModeSnippet  ReviewMode = "snippet"
	ModeUnstaged ReviewMode = "unstaged"
	ModeStaged   ReviewMode = "staged"
	ModeCommit   ReviewMode = "commit"
	ModeRange    ReviewMode = "range"
	ModeCodebase ReviewMode = "codebase"
)

type ReviewOptions struct {
	Mode               ReviewMode
	RepoPath           string
	Diff               string
	Files              []string
	Snippet            string
	SnippetPath        string
	SnippetLang        string
	SnippetBase        string
	Revision           string
	Parent             string
	MergeBase          bool
	PerCommit          bool
	Provider           string
	Model              string
	Compare            []string
	Format             string
	FailOn             string
	MinSeverity        string
	ReasoningEffort    string
	ConfirmBlocking    string
	Confirm            string
	MaxFindings        int
	MaxFindingsPerFile int
	ContextLines       int
	Include            []string
	Exclude            []string
	MaxDiffBytes       int
	RulesFile          string
	// Intent is what was asked for (a spec, a plan, an issue). When set, the
	// change is also checked against it. It needs a change to check: not
	// ModeCodebase, nor PerCommit.
	Intent string
	// Untracked reviews files git does not track yet with the working tree's
	// other changes; nil means true.
	Untracked *bool
	// RepoRules gives the reviewer the repository's own guidelines
	// (REVIEW.md, AGENTS.md, CLAUDE.md); nil means true.
	RepoRules *bool
	// RelatedCode shows the reviewer code from outside the change: the
	// definitions of what it uses, and the users of what it alters. nil means
	// true.
	RelatedCode     *bool
	CacheEnabled    *bool
	CacheDir        string
	CacheTTLSeconds int
	RedactSecrets   *bool
	RedactPaths     []string
}

type ReviewResult struct {
	Report *Report
}

type ModelInfo = providers.ModelInfo

func DefaultReviewOptions() ReviewOptions {
	cfg := config.Default()
	return ReviewOptions{
		Mode:            ModeRawDiff,
		Provider:        cfg.Provider,
		Model:           cfg.Model,
		Format:          cfg.Format,
		FailOn:          cfg.FailOn,
		MaxFindings:     cfg.MaxFindings,
		ContextLines:    cfg.ContextLines,
		Include:         append([]string(nil), cfg.Include...),
		Exclude:         append([]string(nil), cfg.Exclude...),
		MaxDiffBytes:    cfg.MaxDiffBytes,
		CacheDir:        cfg.Cache.Dir,
		CacheTTLSeconds: cfg.Cache.TTLSeconds,
		RedactPaths:     append([]string(nil), cfg.Privacy.RedactPaths...),
		MergeBase:       true,
	}
}

func Review(ctx context.Context, opts ReviewOptions) (*ReviewResult, error) {
	cfg := configFromOptions(opts)
	if opts.Intent != "" && (opts.Mode == ModeCodebase || opts.PerCommit) {
		return nil, errors.New("intent needs one change to check: it does not go with ModeCodebase or PerCommit")
	}
	if opts.Mode == ModeRange && opts.PerCommit {
		report, err := runPerCommit(ctx, opts, cfg)
		if err != nil {
			return nil, err
		}
		return &ReviewResult{Report: report}, nil
	}
	diff, err := diffFromOptions(ctx, opts, cfg)
	if err != nil {
		return nil, err
	}
	diff.Intent = opts.Intent
	report, err := runReview(ctx, diff, cfg, opts)
	if err != nil {
		return nil, err
	}
	return &ReviewResult{Report: report}, nil
}

func RenderReport(report *Report, format string) ([]byte, error) {
	if format == "" {
		format = "json"
	}
	writer, err := output.GetWriter(format)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := writer.Write(&buf, report); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func FilterReportBySeverity(report *Report, threshold string) *Report {
	if report == nil || threshold == "" || threshold == "none" {
		return report
	}
	filtered := cloneReport(report)
	findings := filtered.Findings[:0]
	for _, finding := range filtered.Findings {
		if review.MeetsThreshold(finding.Severity, threshold) {
			findings = append(findings, finding)
		}
	}
	filtered.Findings = findings
	filtered.Summary = review.ComputeSummary(findings)
	filtered.Provenance = review.CollectProvenance(findings)
	return filtered
}

func FailOnMet(report *Report, threshold string) bool {
	if report == nil || threshold == "" || threshold == "none" {
		return false
	}
	for _, finding := range report.Findings {
		if review.MeetsThreshold(finding.Severity, threshold) {
			return true
		}
	}
	return false
}

func KnownModels() []ModelInfo {
	return providers.KnownModels()
}

func IsSupportedProvider(provider string) bool {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "anthropic", "openai", "gemini", "google", "ollama", "lmstudio", "wafer", "openrouter":
		return true
	default:
		return false
	}
}

func ProviderForModel(model string) string {
	model = strings.ToLower(strings.TrimSpace(model))
	if strings.HasPrefix(model, "hf.co/") || strings.HasPrefix(model, "huggingface.co/") {
		return "ollama"
	}
	if vendor, rest, ok := strings.Cut(model, "/"); ok && vendor != "" && rest != "" && !strings.Contains(vendor, ".") && !strings.Contains(rest, "/") {
		return "openrouter"
	}
	switch {
	case strings.HasPrefix(model, "claude"):
		return "anthropic"
	case strings.HasPrefix(model, "gpt"), strings.HasPrefix(model, "chatgpt-"), strings.HasPrefix(model, "o1"), strings.HasPrefix(model, "o3"), strings.HasPrefix(model, "o4"):
		return "openai"
	case strings.HasPrefix(model, "gemini"):
		return "gemini"
	// The generations Wafer serves. Ollama's tags of earlier ones (glm-4.6,
	// kimi-k2, deepseek-v3, deepseek-coder) stay local.
	case strings.HasPrefix(model, "glm-5"), strings.HasPrefix(model, "kimi-k3"), strings.HasPrefix(model, "deepseek-v4"):
		return "wafer"
	case strings.Contains(model, "llama"), strings.Contains(model, "qwen"), strings.Contains(model, "codellama"), strings.Contains(model, "deepseek"):
		return "ollama"
	default:
		return ""
	}
}

func configFromOptions(opts ReviewOptions) config.Config {
	cfg := config.Default()
	if opts.Provider != "" {
		cfg.Provider = opts.Provider
	}
	if opts.Model != "" {
		cfg.Model = opts.Model
	}
	if len(opts.Compare) > 0 {
		cfg.Compare = append([]string(nil), opts.Compare...)
	}
	if opts.Format != "" {
		cfg.Format = opts.Format
	}
	if opts.FailOn != "" {
		cfg.FailOn = opts.FailOn
	}
	if opts.MinSeverity != "" {
		cfg.MinSeverity = opts.MinSeverity
	}
	if opts.ReasoningEffort != "" {
		cfg.ReasoningEffort = opts.ReasoningEffort
	}
	if opts.Confirm != "" {
		cfg.Confirm = opts.Confirm
	}
	if opts.ConfirmBlocking != "" {
		cfg.ConfirmBlocking = opts.ConfirmBlocking
	}
	if opts.MaxFindings > 0 {
		cfg.MaxFindings = opts.MaxFindings
	}
	if opts.ContextLines > 0 {
		cfg.ContextLines = opts.ContextLines
	}
	if len(opts.Include) > 0 {
		cfg.Include = append([]string(nil), opts.Include...)
	}
	if len(opts.Exclude) > 0 {
		cfg.Exclude = append([]string(nil), opts.Exclude...)
	}
	if opts.MaxDiffBytes > 0 {
		cfg.MaxDiffBytes = opts.MaxDiffBytes
	}
	if opts.RulesFile != "" {
		cfg.RulesFile = opts.RulesFile
	}
	if opts.Untracked != nil {
		cfg.Untracked = config.Bool(*opts.Untracked)
	}
	if opts.RelatedCode != nil {
		cfg.RelatedCode = config.Bool(*opts.RelatedCode)
	}
	if opts.RepoRules != nil {
		cfg.RepoRules = config.Bool(*opts.RepoRules)
	}
	if opts.CacheEnabled != nil {
		cfg.Cache.Enabled = config.Bool(*opts.CacheEnabled)
	}
	if opts.CacheDir != "" {
		cfg.Cache.Dir = opts.CacheDir
	}
	if opts.CacheTTLSeconds > 0 {
		cfg.Cache.TTLSeconds = opts.CacheTTLSeconds
	}
	if opts.RedactSecrets != nil {
		cfg.Privacy.RedactSecrets = config.Bool(*opts.RedactSecrets)
	}
	if len(opts.RedactPaths) > 0 {
		cfg.Privacy.RedactPaths = append([]string(nil), opts.RedactPaths...)
	}
	return cfg
}

func diffFromOptions(ctx context.Context, opts ReviewOptions, cfg config.Config) (gitctx.DiffResult, error) {
	diffOpts := review.DiffOptionsFromConfig(cfg)
	mode := opts.Mode
	if mode == "" {
		mode = ModeRawDiff
	}
	repoCtx := repoContext(ctx, opts.RepoPath)
	switch mode {
	case ModeRawDiff:
		return rawDiff(opts), nil
	case ModeSnippet:
		path := opts.SnippetPath
		if path == "" {
			path = "snippet"
		}
		return gitctx.Snippet(opts.Snippet, path, opts.SnippetLang, opts.SnippetBase)
	case ModeUnstaged:
		return gitctx.Unstaged(repoCtx, diffOpts)
	case ModeStaged:
		return gitctx.Staged(repoCtx, diffOpts)
	case ModeCommit:
		if opts.Revision == "" {
			return gitctx.DiffResult{}, fmt.Errorf("revision is required for commit mode")
		}
		return gitctx.Commit(repoCtx, opts.Revision, opts.Parent, diffOpts)
	case ModeRange:
		if opts.Revision == "" {
			return gitctx.DiffResult{}, fmt.Errorf("revision is required for range mode")
		}
		return gitctx.Range(repoCtx, opts.Revision, opts.MergeBase, diffOpts)
	case ModeCodebase:
		return gitctx.Codebase(repoCtx, diffOpts)
	default:
		return gitctx.DiffResult{}, fmt.Errorf("unsupported review mode: %s", mode)
	}
}

// rawDiff is the caller's own diff. The caller chose what is in it, so only
// the filters and size limit they set themselves apply. Files defaults to the
// files the diff names.
func rawDiff(opts ReviewOptions) gitctx.DiffResult {
	diff := gitctx.FromDiff(opts.Diff, string(ModeRawDiff), "", gitctx.DiffOptions{
		Include:       opts.Include,
		Exclude:       opts.Exclude,
		MaxDiffBytes:  opts.MaxDiffBytes,
		NoAutoExclude: true,
	})
	if len(opts.Files) > 0 {
		diff.Files = nil
		for _, f := range opts.Files {
			if len(opts.Include) > 0 && !gitctx.MatchesAny(f, opts.Include) || gitctx.MatchesAny(f, opts.Exclude) {
				continue
			}
			diff.Files = append(diff.Files, f)
		}
	}
	return diff
}

func runReview(ctx context.Context, diff gitctx.DiffResult, cfg config.Config, opts ReviewOptions) (*Report, error) {
	if opts.Mode == ModeRange && opts.PerCommit {
		return runPerCommit(ctx, opts, cfg)
	}
	compareModels := cfg.Compare
	if len(compareModels) >= 2 && strings.TrimSpace(diff.Diff) != "" {
		return runCompare(ctx, diff, cfg, compareModels, opts.MaxFindingsPerFile)
	}
	if opts.Mode == ModeCodebase {
		return review.RunCodebase(ctx, diff, review.CodebaseConfig{
			Config:             cfg,
			MaxFindingsPerFile: opts.MaxFindingsPerFile,
		})
	}
	return review.Run(ctx, diff, cfg)
}

func runCompare(ctx context.Context, diff gitctx.DiffResult, cfg config.Config, models []string, maxFindingsPerFile int) (*Report, error) {
	start := time.Now()
	var opts review.CompareOptions
	if diff.Mode == string(ModeCodebase) {
		opts = review.CodebaseCompareOptions(maxFindingsPerFile)
	}
	cr, err := review.RunCompareWithOptions(ctx, diff, models, cfg, opts)
	if err != nil {
		return nil, err
	}
	findings, discarded, suppressed, err := review.FinalizeFindings(ctx, cr.All, diff, cfg, &cr.Coverage)
	if err != nil {
		return nil, err
	}
	report := review.BuildReport(diff, findings, cr.LLMMs, time.Since(start).Milliseconds())
	report.Discarded = discarded
	report.Suppressed = suppressed
	report.Provenance = compareProvenance(models)
	report.Coverage = cr.Coverage
	return report, nil
}

func runPerCommit(ctx context.Context, opts ReviewOptions, cfg config.Config) (*Report, error) {
	if opts.Revision == "" {
		return nil, fmt.Errorf("revision is required for range mode")
	}
	var (
		allFindings []Finding
		totalLLMMs  int64
		meta        gitctx.RepoMeta
		start       = time.Now()
		cov         = review.NewCoverage(review.ConfigReviewer(cfg.Provider, cfg.Model), 0, 0, 0)
		reviewed    int
		discarded   = []review.Discard{}
		suppressed  = []review.Suppression{}
	)
	repoCtx := repoContext(ctx, opts.RepoPath)
	commits, err := gitctx.ListCommitsCtx(repoCtx, opts.Revision, opts.MergeBase)
	if err != nil {
		return nil, err
	}
	diffOpts := review.DiffOptionsFromConfig(cfg)
	// Commits are reviewed several at once, sharing one rate limit, and
	// their results gathered in commit order.
	results := review.ReviewCommits(repoCtx, commits, cfg,
		func(ctx context.Context, c gitctx.CommitInfo) (gitctx.DiffResult, error) {
			return gitctx.CommitOwn(ctx, c, diffOpts)
		}, nil)
	// An authentication error first: it cancels the other commits,
	// whose errors only say so.
	for _, r := range results {
		if providers.IsAuthError(r.Err) {
			return nil, r.Err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var failed error // the first commit's failure
	for _, r := range results {
		shortSHA := r.Commit.SHA
		if len(shortSHA) > 7 {
			shortSHA = shortSHA[:7]
		}
		if r.DiffErr != nil {
			cov.Skipped = append(cov.Skipped, review.Skip{Target: shortSHA, Reason: "error getting diff: " + r.DiffErr.Error()})
			continue
		}
		if r.Err != nil {
			failed = cmp.Or(failed, r.Err)
			cov.Skipped = append(cov.Skipped, review.Skip{Target: shortSHA, Reason: "review failed: " + r.Err.Error()})
			continue
		}
		report := r.Report
		if report == nil {
			continue // empty diff
		}
		cov.Add(report.Coverage, reviewed == 0)
		reviewed++
		for i := range report.Findings {
			for j := range report.Findings[i].Locations {
				report.Findings[i].Locations[j].Commit = shortSHA
			}
		}
		allFindings = append(allFindings, report.Findings...)
		discarded = append(discarded, review.StampCommit(report.Discarded, shortSHA)...)
		suppressed = append(suppressed, review.StampSuppressedCommit(report.Suppressed, shortSHA)...)
		totalLLMMs += report.Timing.LLMMs
	}
	if failed != nil && reviewed == 0 {
		return nil, failed
	}
	meta, _ = gitctx.GetRepoMeta(repoCtx)
	allFindings = review.DeduplicateFindings(allFindings)
	review.SortFindings(allFindings)
	if cfg.MaxFindings > 0 && len(allFindings) > cfg.MaxFindings {
		allFindings = allFindings[:cfg.MaxFindings]
	}
	report := review.BuildReport(gitctx.DiffResult{Mode: "range", Range: opts.Revision, Repo: meta}, allFindings, totalLLMMs, time.Since(start).Milliseconds())
	cov.Finalize()
	report.Coverage = cov
	report.Discarded = discarded
	report.Suppressed = suppressed
	return report, nil
}

func repoContext(ctx context.Context, repoPath string) context.Context {
	if repoPath == "" {
		return ctx
	}
	return gitctx.WithRepo(ctx, repoPath, nil)
}

func compareProvenance(models []string) []Provenance {
	out := make([]Provenance, 0, len(models))
	for _, spec := range models {
		parts := strings.SplitN(spec, ":", 2)
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			continue
		}
		out = append(out, Provenance{AIGenerated: true, Provider: parts[0], Model: parts[1]})
	}
	return out
}

func cloneReport(report *Report) *Report {
	clone := *report
	clone.Findings = make([]Finding, len(report.Findings))
	for i, f := range report.Findings {
		cf := f
		cf.Locations = append([]Location(nil), f.Locations...)
		cf.Tags = append([]string(nil), f.Tags...)
		cf.References = append([]string(nil), f.References...)
		clone.Findings[i] = cf
	}
	clone.Provenance = append([]Provenance(nil), report.Provenance...)
	return &clone
}

func IsAuthError(err error) bool {
	return providers.IsAuthError(err)
}
