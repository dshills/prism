package eval

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dshills/prism/internal/config"
	"github.com/dshills/prism/internal/gitctx"
	"github.com/dshills/prism/internal/providers"
	"github.com/dshills/prism/internal/review"
)

// Spec is a model to evaluate, at a reasoning effort ("" for the model's
// own default).
type Spec struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Effort   string `json:"effort,omitempty"`
	// Confirm is the provider:model that checks the model's findings; ""
	// for none.
	Confirm string `json:"confirm,omitempty"`
}

// String is the spec as ParseSpec reads it:
// provider:model[@effort][+provider:model].
func (s Spec) String() string {
	out := s.Provider + ":" + s.Model
	if s.Effort != "" {
		out += "@" + s.Effort
	}
	if s.Confirm != "" {
		out += "+" + s.Confirm
	}
	return out
}

// ParseSpec reads "provider:model" or "provider:model@effort". The provider
// ends at the first ':' (OpenRouter ids such as "x/y:free" keep theirs) and
// the effort starts at the last '@'. A second "+provider:model" checks the
// first model's findings, at the same effort.
func ParseSpec(s string) (Spec, error) {
	if i := strings.LastIndex(s, "+"); i >= 0 && strings.Contains(s[i:], ":") {
		checker, err := ParseSpec(s[i+1:])
		if err != nil {
			return Spec{}, err
		}
		if checker.Effort != "" {
			return Spec{}, fmt.Errorf("model %q: the checker runs at the first model's effort, so it takes no @effort", s)
		}
		spec, err := ParseSpec(s[:i])
		if spec.Confirm != "" {
			return Spec{}, fmt.Errorf("model %q: want one checker", s)
		}
		spec.Confirm = checker.String()
		return spec, err
	}
	provider, model, ok := strings.Cut(strings.TrimSpace(s), ":")
	if !ok || provider == "" || model == "" {
		return Spec{}, fmt.Errorf("model %q: want provider:model or provider:model@effort", s)
	}
	spec := Spec{Provider: strings.ToLower(provider), Model: model}
	if i := strings.LastIndex(model, "@"); i >= 0 {
		spec.Model, spec.Effort = model[:i], strings.ToLower(model[i+1:])
		if spec.Model == "" || spec.Effort == "" {
			return Spec{}, fmt.Errorf("model %q: want provider:model@effort", s)
		}
		if err := config.CheckEffort(spec.Effort); err != nil {
			return Spec{}, fmt.Errorf("model %q: %w", s, err)
		}
	}
	return spec, nil
}

// Options is what to evaluate and how.
type Options struct {
	Specs []Spec
	// Cases are the case IDs to run; empty runs them all.
	Cases []string
	// Tier limits the cases to one tier (Tiers); empty is all.
	Tier string
	// Runs is how many times each model reviews each case (default 1).
	Runs int
	// Parallel is how many reviews are in flight at once (default 4).
	Parallel int
	// Timeout bounds each review; one that runs over fails, so a stalled
	// model cannot hold up the rest. 0 is no limit.
	Timeout time.Duration
	// RelatedCode reviews with code from outside the change shown
	// (config.RelatedCode).
	RelatedCode bool
	// Config is the base configuration: prices, limits and diff settings.
	// Each review sets its own provider, model and effort, and leaves out
	// what would change what is measured (see reviewConfig).
	Config config.Config
	// Progress, when set, is told of each review as it finishes, one call
	// at a time.
	Progress func(done, total int, r Result)
	// review runs one review; nil is review.Run. Tests replace it.
	review func(context.Context, gitctx.DiffResult, config.Config) (*review.Report, error)
}

// Result is one review of one case.
type Result struct {
	Spec
	Case     string `json:"case"`
	Tier     string `json:"tier"`
	Run      int    `json:"run"`
	WallMs   int64  `json:"wallMs"`
	LLMCalls int    `json:"llmCalls"`
	providers.Usage
	// CostUSD is the review's cost, reported or estimated from prices; nil
	// when it is not known.
	CostUSD *float64 `json:"costUSD,omitempty"`
	// Caught and Missed are bug IDs; CaughtBlocking are the caught bugs
	// whose finding was medium or high.
	Caught         []string `json:"caught"`
	CaughtBlocking []string `json:"caughtBlocking"`
	Missed         []string `json:"missed"`
	// Extra counts the findings that caught no seeded bug; FalsePositives
	// the medium and high ones on a control case.
	Extra          int `json:"extra"`
	FalsePositives int `json:"falsePositives"`
	// Unchecked is the score before the checker (Spec.Confirm) took out what
	// it refuted; nil without one.
	Unchecked *Unchecked `json:"unchecked,omitempty"`
	// Hits counts the seeded bugs caught: findings that repeat a caught bug
	// are noise to whoever reads the review, so they count against
	// precision.
	Hits      int              `json:"hits"`
	Discarded int              `json:"discarded"`
	Complete  bool             `json:"complete"`
	Skipped   []review.Skip    `json:"skipped,omitempty"`
	Error     string           `json:"error,omitempty"`
	Findings  []review.Finding `json:"findings"`
}

// Unchecked is how a model's findings score without the checker's verdicts.
// It comes from the same reviews, so the difference is the checker's alone.
type Unchecked struct {
	Refuted        int     `json:"refuted"`
	Caught         int     `json:"caught"`
	Hits           int     `json:"hits"`
	BuggyFindings  int     `json:"buggyFindings"`
	FalsePositives int     `json:"falsePositives"`
	Precision      float64 `json:"precision,omitempty"` // of a summary
	F1             float64 `json:"f1,omitempty"`        // of a summary
}

// Failed reports whether the review errored or did not cover the case.
func (r Result) Failed() bool { return r.Error != "" || !r.Complete }

// Summary is one model over every case and run.
type Summary struct {
	Spec
	Reviews        int     `json:"reviews"`
	Failed         int     `json:"failed"`
	Expected       int     `json:"expected"`
	Caught         int     `json:"caught"`
	CaughtBlocking int     `json:"caughtBlocking"`
	Recall         float64 `json:"recall"`
	// Tiers are the catches tier by tier.
	Tiers map[string]TierScore `json:"tiers"`
	// Precision is the seeded bugs caught per finding on buggy cases: a
	// model that flags everything, or one bug many times, scores low.
	// F1 is the harmonic mean of Recall and Precision: high only for a
	// model that catches the bugs without burying them in other findings.
	// Models are ranked by it.
	F1             float64 `json:"f1"`
	Precision      float64 `json:"precision"`
	Hits           int     `json:"hits"`
	BuggyFindings  int     `json:"buggyFindings"`
	Extra          int     `json:"extra"`
	FalsePositives int     `json:"falsePositives"`
	// Unchecked is the same reviews without the checker; nil without one.
	Unchecked *Unchecked `json:"unchecked,omitempty"`
	Controls  int        `json:"controls"`
	MedianMs  int64      `json:"medianMs"`
	MaxMs     int64      `json:"maxMs"`
	providers.Usage
	// CostUSD is the total cost; nil when any review's cost is unknown.
	CostUSD *float64 `json:"costUSD,omitempty"`
	// Missed counts each missed bug's misses over the runs.
	Missed map[string]int `json:"missed"`
}

// TierScore is the bugs caught in one tier.
type TierScore struct {
	Caught   int `json:"caught"`
	Expected int `json:"expected"`
}

// Report is an evaluation's outcome.
type Report struct {
	GeneratedAt time.Time `json:"generatedAt"`
	Cases       []Case    `json:"cases"`
	Runs        int       `json:"runs"`
	RelatedCode bool      `json:"relatedCode"`
	// Summaries are ranked by F1, then bugs caught, precision, fewest false
	// positives and failures, then cheapest.
	Summaries []Summary `json:"summaries"`
	Results   []Result  `json:"results"`
}

// Bugs is how many bugs the evaluated cases seed.
func (r *Report) Bugs() int {
	n := 0
	for _, c := range r.Cases {
		n += len(c.Bugs)
	}
	return n
}

// SelectCases is the corpus cases named by ids (all when empty) in tier
// (every tier when empty), in corpus order.
func SelectCases(ids []string, tier string) ([]Case, error) {
	all, err := LoadCorpus()
	if err != nil {
		return nil, err
	}
	if tier != "" {
		if !slices.Contains(Tiers, tier) {
			return nil, fmt.Errorf("tier %q is not one of %v", tier, Tiers)
		}
		all = slices.DeleteFunc(all, func(c Case) bool { return c.TierName() != tier })
	}
	if len(ids) == 0 {
		if len(all) == 0 {
			return nil, fmt.Errorf("no %s cases in the corpus", tier)
		}
		return all, nil
	}
	var out []Case
	for _, id := range ids {
		i := slices.IndexFunc(all, func(c Case) bool { return c.ID == id })
		if i < 0 {
			if tier != "" {
				return nil, fmt.Errorf("no %s case %q in the corpus", tier, id)
			}
			return nil, fmt.Errorf("no case %q in the corpus", id)
		}
		if !slices.ContainsFunc(out, func(c Case) bool { return c.ID == id }) {
			out = append(out, all[i])
		}
	}
	slices.SortStableFunc(out, func(a, b Case) int {
		return slices.IndexFunc(all, func(c Case) bool { return c.ID == a.ID }) -
			slices.IndexFunc(all, func(c Case) bool { return c.ID == b.ID })
	})
	return out, nil
}

// Run evaluates every spec on every case. It builds each case in a scratch
// repository (removed afterwards) first, then runs the reviews. A review
// that fails is a Result with Error set, not an error; Run returns an error
// only when it cannot evaluate at all. When ctx is canceled the reviews not
// yet finished fail, and the report covers what was done.
func Run(ctx context.Context, opts Options) (*Report, error) {
	if len(opts.Specs) == 0 {
		return nil, fmt.Errorf("no models to evaluate")
	}
	// A model listed twice is evaluated once: twice would double its runs
	// and cost while Runs still said one count.
	var specs []Spec
	for _, s := range opts.Specs {
		if !slices.Contains(specs, s) {
			specs = append(specs, s)
		}
	}
	opts.Specs = specs
	cases, err := SelectCases(opts.Cases, opts.Tier)
	if err != nil {
		return nil, err
	}
	runs, parallel := max(opts.Runs, 1), max(opts.Parallel, 1)
	if opts.Parallel == 0 {
		parallel = 4
	}
	reviewFn := opts.review
	if reviewFn == nil {
		reviewFn = review.Run
	}

	tmp, err := os.MkdirTemp("", "prism-eval-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	// Isolate benchmark diffs from personal include/exclude/context settings
	// in the user's config so every eval run measures the exact same corpus.
	diffOpts := DiffOptions(config.Default())
	diffs := make(map[string]gitctx.DiffResult, len(cases))
	for _, c := range cases {
		dir := filepath.Join(tmp, c.ID)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
		if err := Materialize(ctx, c, dir); err != nil {
			return nil, err
		}
		if diffs[c.ID], err = CaseDiff(ctx, dir, diffOpts); err != nil {
			return nil, fmt.Errorf("%s: %w", c.ID, err)
		}
	}

	opts.Config.RelatedCode = config.Bool(opts.RelatedCode)
	opts.Config.Prices = withCatalogPrices(ctx, opts.Config.Prices, opts.Specs)

	type job struct {
		spec Spec
		c    Case
		run  int
	}
	// Interleave models round-robin per (run, case) so multi-provider evals
	// saturate every provider concurrently while still reaching a second case
	// early for fast auth-refusal detection.
	var jobs []job
	for r := 1; r <= runs; r++ {
		for _, c := range cases {
			for _, s := range opts.Specs {
				jobs = append(jobs, job{s, c, r})
			}
		}
	}
	// One throttle per provider: models on the same provider share its
	// rate limit and its cap on calls in flight, however many run at once.
	throttles := map[string]*review.Throttle{}
	for _, s := range opts.Specs {
		if throttles[s.Provider] == nil {
			throttles[s.Provider] = review.NewThrottle(reviewConfig(opts.Config, s, tmp))
		}
	}
	// A model whose key is refused (an invalid key, or one out of credit
	// or past its spending limit) is refused every later review too.
	// Refusals in two cases with no review succeeding in between stop it:
	// its reviews in flight are cancelled and the rest are not sent. One
	// case isn't enough, since the same status can refuse one request
	// (OpenRouter's 403 for input flagged by moderation), and in every run. Only that model stops, since on a router a refusal can
	// be for one model (one the credit left can't cover, or the key may not
	// use); a key-wide limit costs each other model two refused requests.
	specCtx := map[Spec]context.Context{}
	stopSpec := map[Spec]context.CancelFunc{}
	for _, s := range opts.Specs {
		sctx, cancel := context.WithCancel(ctx)
		defer cancel()
		specCtx[s], stopSpec[s] = sctx, cancel
	}
	evaluateJob := func(pctx context.Context, j job) (Result, error) {
		cfg := reviewConfig(opts.Config, j.spec, tmp)
		// The review's own git calls get the cases' clean environment
		// too; each names its directory itself.
		rctx := review.WithThrottle(gitctx.WithRepo(pctx, "", gitEnv()), throttles[j.spec.Provider])
		if opts.Timeout > 0 {
			var cancel context.CancelFunc
			rctx, cancel = context.WithTimeout(rctx, opts.Timeout)
			defer cancel()
		}
		return evaluate(rctx, reviewFn, cfg, j.spec, j.c, j.run, diffs[j.c.ID])
	}
	results := make([]Result, len(jobs))
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		done    int
		stopped = map[Spec]string{}          // why each stopped model was stopped
		refused = map[Spec]map[string]bool{} // cases each model's key was refused in since its last success
	)
	sem := make(chan struct{}, parallel)
	for i, j := range jobs {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			mu.Lock()
			why := stopped[j.spec]
			mu.Unlock()
			var (
				r   Result
				err error
			)
			if why != "" {
				r = notRun(j.spec, j.c, j.run, "not run: "+why)
			} else {
				r, err = evaluateJob(specCtx[j.spec], j)
			}
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				delete(refused, j.spec)
			case providers.IsAuthError(err):
				if refused[j.spec] == nil {
					refused[j.spec] = map[string]bool{}
				}
				refused[j.spec][j.c.ID] = true
				if len(refused[j.spec]) == stopAfterRefusals {
					stopped[j.spec] = fmt.Sprintf("%s refused the API key earlier in this run", j.spec)
					stopSpec[j.spec]()
				}
			case errors.Is(err, context.Canceled) && stopped[j.spec] != "" && ctx.Err() == nil:
				// Cancelled in flight when the model was stopped; its
				// request may already have been sent.
				r.Error = "cancelled: " + stopped[j.spec]
			}
			results[i] = r
			done++
			if opts.Progress != nil {
				opts.Progress(done, len(jobs), r)
			}
		}()
	}
	wg.Wait()

	return &Report{
		GeneratedAt: time.Now().UTC(),
		Cases:       cases,
		Runs:        runs,
		RelatedCode: opts.RelatedCode,
		Summaries:   Summarize(results, opts.Specs),
		Results:     results,
	}, nil
}

// stopAfterRefusals is in how many cases a model's key must be refused to
// stop its reviews.
const stopAfterRefusals = 2

// reviewConfig is base set up to review as spec, and nothing else: no
// cache (every review is a real call), no baseline, rules, fallback,
// compare or severity floor, and no second opinion but spec's own, so the
// spec alone is measured. Calibration reads its feedback log from the cache dir, which is
// a fresh one under tmp.
func reviewConfig(base config.Config, spec Spec, tmp string) config.Config {
	cfg := base
	cfg.Provider, cfg.Model, cfg.ReasoningEffort = spec.Provider, spec.Model, spec.Effort
	cfg.Compare, cfg.Fallback, cfg.ConfirmBlocking, cfg.Confirm = nil, "", "", spec.Confirm
	cfg.MinSeverity, cfg.RulesFile, cfg.BaselineFile = "", "", "none"
	cfg.Include, cfg.Exclude, cfg.Privacy.RedactPaths = nil, nil, nil
	cfg.Cache.Enabled = config.Bool(false)
	cfg.Cache.Dir = filepath.Join(tmp, ".cache")
	return cfg
}

func evaluate(ctx context.Context, reviewFn func(context.Context, gitctx.DiffResult, config.Config) (*review.Report, error),
	cfg config.Config, spec Spec, c Case, run int, diff gitctx.DiffResult) (r Result, err error) {
	start := time.Now()
	report, err := reviewFn(ctx, diff, cfg)
	if err != nil {
		r = notRun(spec, c, run, err.Error())
		r.WallMs = time.Since(start).Milliseconds()
		return r, err
	}
	r = Result{Spec: spec, Case: c.ID, Tier: c.TierName(), Run: run, Caught: []string{}, CaughtBlocking: []string{}, Missed: []string{}, Findings: []review.Finding{}}
	r.WallMs = time.Since(start).Milliseconds()
	known, cost := true, 0.0
	for _, t := range report.Coverage.Tokens {
		r.Add(t.Usage)
		if t.CostUSD == nil {
			known = false
		} else {
			cost += *t.CostUSD
		}
	}
	if len(report.Coverage.Tokens) > 0 && known {
		r.CostUSD = &cost
	}
	r.LLMCalls = report.Coverage.LLMCalls
	r.Complete = report.Coverage.Complete
	r.Skipped = report.Coverage.Skipped
	r.Discarded = len(report.Discarded)
	r.Findings = report.Findings

	m := Score(c, report.Findings)
	for _, b := range c.Bugs {
		f, ok := m.Caught[b.ID]
		if !ok {
			r.Missed = append(r.Missed, b.ID)
			continue
		}
		r.Caught = append(r.Caught, b.ID)
		if review.SeverityRank(f.Severity) >= review.SeverityRank(review.SeverityMedium) {
			r.CaughtBlocking = append(r.CaughtBlocking, b.ID)
		}
	}
	r.Extra = len(m.Extra)
	r.Hits = m.Hits
	r.FalsePositives = m.FalsePositives(c)
	if u := report.Coverage.Confirm; spec.Confirm != "" {
		all := slices.Clone(report.Findings)
		for _, d := range report.Discarded {
			if d.Refuted {
				all = append(all, d.Finding)
			}
		}
		before := Score(c, all)
		r.Unchecked = &Unchecked{Refuted: len(all) - len(report.Findings), Caught: len(before.Caught), Hits: before.Hits, FalsePositives: before.FalsePositives(c)}
		if !c.Control() {
			r.Unchecked.BuggyFindings = len(all)
		}
		if u != nil && u.Failed > 0 {
			r.Complete = false
			r.Skipped = append(slices.Clone(r.Skipped), review.Skip{Target: "confirm", Reason: fmt.Sprintf("%d check(s) of a finding failed", u.Failed)})
		}
	}
	return r, nil
}

// notRun is the result of a review that failed with why before it reviewed
// anything (or was never sent): every bug in c counts as missed.
func notRun(spec Spec, c Case, run int, why string) Result {
	r := Result{Spec: spec, Case: c.ID, Tier: c.TierName(), Run: run, Caught: []string{}, CaughtBlocking: []string{}, Missed: []string{}, Findings: []review.Finding{}, Error: why}
	for _, b := range c.Bugs {
		r.Missed = append(r.Missed, b.ID)
	}
	return r
}

// Summarize totals results by spec, in specs' order before ranking.
func Summarize(results []Result, specs []Spec) []Summary {
	byKey := map[Spec]*Summary{}
	walls := map[Spec][]int64{}
	for _, s := range specs {
		if byKey[s] == nil {
			byKey[s] = &Summary{Spec: s, Missed: map[string]int{}, Tiers: map[string]TierScore{}, CostUSD: new(float64)}
		}
	}
	for _, r := range results {
		s := byKey[r.Spec]
		if s == nil {
			continue
		}
		s.Reviews++
		if r.Failed() {
			s.Failed++
		}
		s.Expected += len(r.Caught) + len(r.Missed)
		if len(r.Caught)+len(r.Missed) == 0 {
			s.Controls++
		}
		s.Caught += len(r.Caught)
		if bugs := len(r.Caught) + len(r.Missed); bugs > 0 {
			t := s.Tiers[r.Tier]
			t.Caught += len(r.Caught)
			t.Expected += bugs
			s.Tiers[r.Tier] = t
			// Every review with findings counts toward precision, an
			// incomplete one too, as its catches count toward recall; a
			// review that errored has neither.
			if r.Error == "" {
				s.Hits += r.Hits
				s.BuggyFindings += len(r.Findings)
			}
		}
		if u := r.Unchecked; u != nil {
			if s.Unchecked == nil {
				s.Unchecked = &Unchecked{}
			}
			s.Unchecked.Refuted += u.Refuted
			s.Unchecked.Caught += u.Caught
			s.Unchecked.Hits += u.Hits
			s.Unchecked.BuggyFindings += u.BuggyFindings
			s.Unchecked.FalsePositives += u.FalsePositives
		}
		s.CaughtBlocking += len(r.CaughtBlocking)
		s.Extra += r.Extra
		s.FalsePositives += r.FalsePositives
		s.MaxMs = max(s.MaxMs, r.WallMs)
		s.Add(r.Usage)
		if s.CostUSD != nil && r.CostUSD != nil {
			*s.CostUSD += *r.CostUSD
		} else {
			s.CostUSD = nil
		}
		for _, id := range r.Missed {
			s.Missed[id]++
		}
		if r.Error == "" || r.WallMs > 0 {
			walls[r.Spec] = append(walls[r.Spec], r.WallMs)
		}
	}
	var out []Summary
	for _, spec := range specs {
		s := byKey[spec]
		if s == nil || s.Reviews == 0 {
			continue
		}
		byKey[spec] = nil // a spec listed twice is summarized once
		s.Recall, s.Precision, s.F1 = rates(s.Caught, s.Expected, s.Hits, s.BuggyFindings)
		if u := s.Unchecked; u != nil {
			_, u.Precision, u.F1 = rates(u.Caught, s.Expected, u.Hits, u.BuggyFindings)
		}
		if w := walls[spec]; len(w) > 0 {
			slices.Sort(w)
			s.MedianMs = w[len(w)/2]
			if len(w)%2 == 0 {
				s.MedianMs = (w[len(w)/2-1] + w[len(w)/2]) / 2
			}
		}
		out = append(out, *s)
	}
	slices.SortStableFunc(out, func(a, b Summary) int {
		return cmp.Or(
			cmp.Compare(b.F1, a.F1),
			cmp.Compare(b.Recall, a.Recall),
			cmp.Compare(b.Precision, a.Precision),
			cmp.Compare(a.FalsePositives, b.FalsePositives),
			cmp.Compare(a.Failed, b.Failed),
			compareCost(a.CostUSD, b.CostUSD),
		)
	})
	return out
}

// rates are the recall, precision and F1 of the counts.
func rates(caught, expected, hits, findings int) (recall, precision, f1 float64) {
	if expected > 0 {
		recall = float64(caught) / float64(expected)
	}
	if findings > 0 {
		precision = float64(hits) / float64(findings)
	}
	if recall+precision > 0 {
		f1 = 2 * recall * precision / (recall + precision)
	}
	return recall, precision, f1
}

// compareCost orders known costs cheapest first, and unknown ones last.
func compareCost(a, b *float64) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1
	case b == nil:
		return -1
	}
	return cmp.Compare(*a, *b)
}

// waferPrices reads Wafer's catalog; tests replace it.
var waferPrices = providers.WaferPrices

// withCatalogPrices is configured plus the catalog price of each Wafer
// model that has none configured: Wafer reports no cost per call, so
// without it a Wafer model's cost would be unknown. A catalog that cannot
// be read leaves the cost unknown. configured itself is not changed.
func withCatalogPrices(ctx context.Context, configured map[string]config.Price, specs []Spec) map[string]config.Price {
	prices := maps.Clone(configured)
	if prices == nil {
		prices = map[string]config.Price{}
	}
	var catalog map[string]providers.ModelPrice
	var models []Spec
	for _, s := range specs {
		models = append(models, s)
		if checker, err := ParseSpec(s.Confirm); err == nil {
			models = append(models, checker)
		}
	}
	for _, s := range models {
		key := s.Provider + ":" + s.Model
		if _, ok := prices[key]; ok || s.Provider != "wafer" {
			continue
		}
		if catalog == nil {
			var err error
			if catalog, err = waferPrices(ctx); err != nil || catalog == nil {
				return prices
			}
		}
		if p, ok := catalog[strings.ToLower(s.Model)]; ok {
			prices[key] = config.Price{Input: p.Input, Output: p.Output}
		}
	}
	return prices
}
