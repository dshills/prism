package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"time"

	"github.com/dshills/prism/internal/config"
	"github.com/dshills/prism/internal/eval"
	"github.com/spf13/cobra"
)

var (
	flagEvalModels    string
	flagEvalEfforts   string
	flagEvalConfirm   string
	flagEvalNoRelated bool
	flagEvalCases     string
	flagEvalTier      string
	flagEvalRuns      int
	flagEvalParallel  int
	flagEvalFormat    string
	flagEvalOut       string
	flagEvalDryRun    bool
	flagEvalTimeout   time.Duration
	flagEvalList      bool
)

var evalCmd = &cobra.Command{
	Use:   "eval",
	Short: "Compare review models on a standard corpus of seeded bugs",
	Long: `Review a built-in corpus of changes with seeded bugs, plus correct control
changes, with each model, and rank the models by bugs caught, false
positives, time and cost.

Models are provider:model, optionally @effort:

  prism eval --models openrouter:openai/gpt-6-luna-pro,openrouter:openai/gpt-6.1-terra,wafer:GLM-5.3@low

Cases are tiered: easy ones are small changes with well-known bugs, hard
ones need subtle semantics, a bug that spans files, or finding one bug in a
large diff, and context ones can only be told from code the diff does not
show (see --no-related-code). --tier runs one tier; the report scores each.

A model written provider:model+provider:model has its findings checked by the
second one, as "prism review --confirm" does. The report then also says how
the same reviews score without the check.

--efforts tries each model given without an @effort at each listed effort
("default" is the model's own). With no --models, the configured provider,
model and effort are evaluated.

Every review is a real, billed model call: --dry-run shows how many a run
makes. Each case is built in a scratch git repository and reviewed as
"prism review commit HEAD" would review it, without the cache, baseline,
rules, fallback or severity floor, so the model (with its checker, if it has
one) alone is measured.

Exit codes: 0 when every review completed, 5 when some failed, 4 when all
did, 2 for bad arguments.`,
	Args: cobra.NoArgs,
	RunE: runEval,
}

func init() {
	f := evalCmd.Flags()
	f.StringVar(&flagEvalModels, "models", "", "Models to compare, comma-separated: provider:model[@effort] (default: the configured one)")
	f.StringVar(&flagEvalEfforts, "efforts", "", "Efforts to try each model without an @effort at, comma-separated (none, minimal, low, medium, high, xhigh, max, default)")
	f.StringVar(&flagEvalConfirm, "confirm", "", "provider:model that checks the findings of each model given without a +checker, as --confirm does in a review")
	f.BoolVar(&flagEvalNoRelated, "no-related-code", false, "Review without code from outside the change, as --no-related-code does in a review")
	f.StringVar(&flagEvalCases, "cases", "", "Case IDs to run, comma-separated (default: all; see --list-cases)")
	f.StringVar(&flagEvalTier, "tier", "", "Only the cases of one tier: easy, hard or context (default: all)")
	f.IntVar(&flagEvalRuns, "runs", 1, "Reviews of each case by each model; more runs average out a model's variance")
	f.IntVar(&flagEvalParallel, "parallel", 4, "Reviews in flight at once (each provider's rate limits still apply)")
	f.StringVar(&flagEvalFormat, "format", "text", "Output format: text, json or markdown")
	f.StringVar(&flagEvalOut, "out", "", "Write the report to this file instead of stdout")
	f.DurationVar(&flagEvalTimeout, "timeout", 15*time.Minute, "Longest one review may take before it counts as failed (0: no limit)")
	f.BoolVar(&flagEvalDryRun, "dry-run", false, "Show what would be reviewed, without calling any model")
	f.BoolVar(&flagEvalList, "list-cases", false, "List the corpus's cases and exit")
}

func runEval(cmd *cobra.Command, _ []string) error {
	if flagEvalList {
		return listEvalCases(cmd.OutOrStdout(), flagEvalTier)
	}
	cfg, err := config.Load(nil)
	if err != nil {
		exitCode = ExitUsageError
		return err
	}
	specs, err := evalSpecs(cfg, flagEvalModels, flagEvalEfforts)
	if err != nil {
		exitCode = ExitUsageError
		return err
	}
	if flagEvalConfirm != "" {
		for i := range specs {
			if specs[i].Confirm == "" {
				if specs[i], err = eval.ParseSpec(specs[i].String() + "+" + flagEvalConfirm); err != nil {
					exitCode = ExitUsageError
					return fmt.Errorf("--confirm: %w", err)
				}
			}
		}
	}
	if !slices.Contains([]string{"text", "json", "markdown"}, flagEvalFormat) {
		exitCode = ExitUsageError
		return fmt.Errorf("--format must be text, json or markdown, got %q", flagEvalFormat)
	}
	if flagEvalRuns < 1 || flagEvalParallel < 1 {
		exitCode = ExitUsageError
		return fmt.Errorf("--runs and --parallel must be at least 1")
	}
	caseIDs := splitComma(flagEvalCases)
	cases, err := eval.SelectCases(caseIDs, flagEvalTier)
	if err != nil {
		exitCode = ExitUsageError
		return err
	}

	bugs := 0
	for _, c := range cases {
		bugs += len(c.Bugs)
	}
	total := len(specs) * len(cases) * flagEvalRuns
	plan := fmt.Sprintf("%d review(s): %d model(s) × %d case(s) (%d seeded bugs) × %d run(s)",
		total, len(specs), len(cases), bugs, flagEvalRuns)
	for _, s := range specs {
		if s.Confirm != "" {
			plan += ", plus the checks of their findings"
			break
		}
	}
	if flagEvalDryRun {
		out := cmd.OutOrStdout()
		_, _ = fmt.Fprintln(out, plan)
		for _, s := range specs {
			_, _ = fmt.Fprintf(out, "  %s\n", s)
		}
		return nil
	}
	_, _ = fmt.Fprintln(os.Stderr, plan)

	// The report file is opened before any model is called, so a bad path
	// fails before the run is paid for.
	w := cmd.OutOrStdout()
	var out *os.File
	if flagEvalOut != "" {
		if out, err = os.Create(flagEvalOut); err != nil {
			exitCode = ExitUsageError
			return err
		}
		defer func() { _ = out.Close() }() // closed and checked below; this covers early returns
		w = out
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	rep, err := eval.Run(ctx, eval.Options{
		Specs:    specs,
		Cases:    caseIDs,
		Tier:     flagEvalTier,
		Runs:     flagEvalRuns,
		Parallel: flagEvalParallel,
		Timeout:  flagEvalTimeout,

		RelatedCode: !flagEvalNoRelated,
		Config:      cfg,
		Progress: func(done, total int, r eval.Result) {
			_, _ = fmt.Fprintf(os.Stderr, "[%d/%d] %s\n", done, total, progressLine(r))
		},
	})
	if err != nil {
		return evalFailed(err)
	}
	if err := writeEvalReport(w, rep); err != nil {
		return evalFailed(err)
	}
	if out != nil {
		// A failed close can lose what was written.
		if err := out.Close(); err != nil {
			return evalFailed(err)
		}
	}

	failed := 0
	for _, r := range rep.Results {
		if r.Failed() {
			failed++
		}
	}
	switch {
	case failed == len(rep.Results):
		exitCode = ExitRuntimeError
	case failed > 0:
		exitCode = ExitIncomplete
	}
	return nil
}

// evalFailed reports a runtime failure with its own exit code: an error
// returned to cobra would exit as a usage error.
func evalFailed(err error) error {
	_, _ = fmt.Fprintf(os.Stderr, "Error: %v\n", err)
	exitCode = ExitRuntimeError
	return nil
}

// writeEvalReport writes rep to w in --format.
func writeEvalReport(w io.Writer, rep *eval.Report) error {
	switch flagEvalFormat {
	case "json":
		return rep.WriteJSON(w)
	case "markdown":
		return rep.WriteMarkdown(w)
	default:
		return rep.WriteText(w)
	}
}

// evalSpecs reads --models (or the configured model) and crosses the specs
// without an @effort with --efforts.
func evalSpecs(cfg config.Config, models, efforts string) ([]eval.Spec, error) {
	var specs []eval.Spec
	if strings.TrimSpace(models) == "" {
		specs = []eval.Spec{{Provider: cfg.Provider, Model: cfg.Model, Effort: cfg.ReasoningEffort}}
		if len(splitComma(efforts)) > 0 {
			specs[0].Effort = ""
		}
	} else {
		for _, m := range splitComma(models) {
			s, err := eval.ParseSpec(m)
			if err != nil {
				return nil, err
			}
			specs = append(specs, s)
		}
	}
	levels := splitComma(efforts)
	if len(levels) == 0 {
		return uniqueSpecs(specs), nil
	}
	for i, e := range levels {
		e = strings.ToLower(e)
		if e == "default" {
			e = ""
		}
		if err := config.CheckEffort(e); err != nil {
			return nil, fmt.Errorf("--efforts: %w", err)
		}
		levels[i] = e
	}
	var out []eval.Spec
	for _, s := range specs {
		if s.Effort != "" {
			out = append(out, s)
			continue
		}
		for _, e := range levels {
			s.Effort = e
			out = append(out, s)
		}
	}
	return uniqueSpecs(out), nil
}

// uniqueSpecs is specs without repeats, in order: a model listed twice is
// reviewed once.
func uniqueSpecs(specs []eval.Spec) []eval.Spec {
	var out []eval.Spec
	for _, s := range specs {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

func progressLine(r eval.Result) string {
	who := r.String() + " " + r.Case
	if r.Run > 1 {
		who += fmt.Sprintf(" (run %d)", r.Run)
	}
	secs := float64(r.WallMs) / 1000
	if r.Error != "" {
		return fmt.Sprintf("%s: error after %.1fs: %s", who, secs, r.Error)
	}
	s := fmt.Sprintf("%s: caught %d/%d, %d other, %.1fs", who, len(r.Caught), len(r.Caught)+len(r.Missed), r.Extra, secs)
	if r.CostUSD != nil {
		s += fmt.Sprintf(", $%.4f", *r.CostUSD)
	}
	if r.FalsePositives > 0 {
		s += fmt.Sprintf(", %d false positive(s)", r.FalsePositives)
	}
	if !r.Complete {
		s += " (incomplete)"
	}
	return s
}

func listEvalCases(w io.Writer, tier string) error {
	cases, err := eval.SelectCases(nil, tier)
	if err != nil {
		return err
	}
	for _, c := range cases {
		kind := fmt.Sprintf("%d bug(s)", len(c.Bugs))
		if c.Control() {
			kind = "control"
		}
		if _, err := fmt.Fprintf(w, "%-22s %-7s %-9s %s\n", c.ID, c.TierName(), kind, c.Description); err != nil {
			return err
		}
	}
	return nil
}
