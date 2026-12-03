package eval

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/dshills/prism/internal/config"
	"github.com/dshills/prism/internal/gitctx"
	"github.com/dshills/prism/internal/providers"
	"github.com/dshills/prism/internal/review"
)

func TestParseSpec(t *testing.T) {
	for _, c := range []struct {
		in   string
		want Spec
		err  bool
	}{
		{"wafer:GLM-5.3", Spec{"wafer", "GLM-5.3", ""}, false},
		{"Wafer:GLM-5.3@LOW", Spec{"wafer", "GLM-5.3", "low"}, false},
		{"openrouter:amazon/ergo-1.0@high", Spec{"openrouter", "amazon/ergo-1.0", "high"}, false},
		{"openrouter:meta/llama-4:free", Spec{"openrouter", "meta/llama-4:free", ""}, false},
		{"openrouter:meta/llama-4:free@none", Spec{"openrouter", "meta/llama-4:free", "none"}, false},
		{"GLM-5.3", Spec{}, true},
		{":model", Spec{}, true},
		{"wafer:", Spec{}, true},
		{"wafer:GLM-5.3@", Spec{}, true},
		{"wafer:GLM-5.3@extreme", Spec{}, true},
	} {
		got, err := ParseSpec(c.in)
		if (err != nil) != c.err || got != c.want {
			t.Errorf("ParseSpec(%q) = %+v, %v; want %+v, error %v", c.in, got, err, c.want, c.err)
		}
		if err == nil {
			if back, _ := ParseSpec(got.String()); back != got {
				t.Errorf("%q does not read back: %+v", got.String(), back)
			}
		}
	}
}

// A model that catches every bug ranks above one that errors, and the
// report renders every format.
func TestRun(t *testing.T) {
	good := Spec{"p", "good", "low"}
	bad := Spec{"p", "bad", ""}
	unpriced := Spec{"q", "unpriced", ""}
	cases, err := SelectCases([]string{"prober", "clean-retry"}, "")
	if err != nil {
		t.Fatal(err)
	}
	fake := func(_ context.Context, diff gitctx.DiffResult, cfg config.Config) (*review.Report, error) {
		if cfg.Cache.Enabled || cfg.BaselineFile != "none" || cfg.Fallback != "" {
			t.Errorf("review config not isolated: %+v", cfg)
		}
		if cfg.Model == "bad" {
			return nil, errors.New("401 unauthorized")
		}
		var findings []review.Finding
		for _, c := range cases {
			if !strings.Contains(diff.Diff, "health/prober.go") || c.Control() {
				continue
			}
			for _, b := range c.Bugs {
				findings = append(findings, review.Finding{Title: b.Keywords[0], Severity: review.SeverityHigh,
					Locations: []review.Location{{Path: b.Path, Lines: review.LineRange{Start: b.Line, End: b.Line}}}})
			}
		}
		cost := 0.01
		tok := review.TokenUsage{Provider: cfg.Provider, Model: cfg.Model, Usage: providers.Usage{InputTokens: 100, OutputTokens: 50}, CostUSD: &cost}
		if cfg.Model == "unpriced" {
			tok.CostUSD = nil
		}
		return &review.Report{Findings: findings, Coverage: review.Coverage{Complete: true, LLMCalls: 1, Tokens: []review.TokenUsage{tok}}}, nil
	}
	var progress int
	rep, err := Run(context.Background(), Options{
		Specs:    []Spec{bad, good, unpriced},
		Cases:    []string{"prober", "clean-retry"},
		Runs:     2,
		Parallel: 3,
		Config:   config.Default(),
		Progress: func(done, total int, _ Result) {
			progress++
			if done != progress || total != 12 {
				t.Errorf("progress %d/%d after %d calls", done, total, progress)
			}
		},
		review: fake,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Results) != 12 || progress != 12 {
		t.Fatalf("%d results, %d progress calls; want 12", len(rep.Results), progress)
	}
	if len(rep.Summaries) != 3 || rep.Summaries[0].Spec != good || rep.Summaries[2].Spec != bad {
		t.Fatalf("ranking = %v", rep.Summaries)
	}
	g := rep.Summaries[0]
	if g.Caught != 4 || g.Expected != 4 || g.Recall != 1 || g.Failed != 0 || g.Controls != 2 || g.CostUSD == nil || *g.CostUSD < 0.0399 {
		t.Errorf("good = %+v", g)
	}
	if g.Tiers["easy"] != (TierScore{Caught: 4, Expected: 4}) || g.Precision != 1 || g.Hits != 4 {
		t.Errorf("good tiers %v, precision %v, hits %d", g.Tiers, g.Precision, g.Hits)
	}
	if u := rep.Summaries[1]; u.Spec != unpriced || u.CostUSD != nil {
		t.Errorf("an unknown cost should stay unknown: %+v", u)
	}
	if b := rep.Summaries[2]; b.Failed != 4 || b.Caught != 0 || b.Missed["prober/map-race"] != 2 {
		t.Errorf("bad = %+v", b)
	}

	var text, md, js bytes.Buffer
	if err := rep.WriteText(&text); err != nil {
		t.Fatal(err)
	}
	if err := rep.WriteMarkdown(&md); err != nil {
		t.Fatal(err)
	}
	if err := rep.WriteJSON(&js); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"p:good@low", "1.00", "4/4", "100%", "401 unauthorized", "prober/map-race"} {
		if !strings.Contains(text.String(), want) || !strings.Contains(md.String(), want) {
			t.Errorf("text or markdown lacks %q:\n%s", want, text.String())
		}
	}
	if !strings.Contains(text.String(), "Best overall: p:good@low") || !strings.Contains(md.String(), "**Best overall:** p:good@low") {
		t.Errorf("picks missing:\n%s", md.String())
	}
	var back Report
	if err := json.Unmarshal(js.Bytes(), &back); err != nil || len(back.Results) != 12 {
		t.Errorf("JSON: %v, %d results", err, len(back.Results))
	}
}

func TestSelectCases(t *testing.T) {
	all, err := SelectCases(nil, "")
	if err != nil || len(all) < 8 {
		t.Fatalf("all: %d, %v", len(all), err)
	}
	got, err := SelectCases([]string{"prober", "retry-body", "prober"}, "")
	if err != nil || len(got) != 2 || got[0].ID != "retry-body" || got[1].ID != "prober" {
		t.Errorf("SelectCases = %v, %v; want corpus order, each once", got, err)
	}
	if _, err := SelectCases([]string{"nope"}, ""); err == nil {
		t.Error("unknown case: no error")
	}
	easy, err := SelectCases(nil, "easy")
	if err != nil || len(easy) == 0 || slices.ContainsFunc(easy, func(c Case) bool { return c.TierName() != "easy" }) {
		t.Errorf("tier easy: %d cases, %v", len(easy), err)
	}
	if _, err := SelectCases(nil, "medium"); err == nil {
		t.Error("unknown tier: no error")
	}
}

// Wafer models without a configured price take the catalog's; a configured
// one stands, other providers are left alone, and the caller's map is not
// changed.
func TestWithCatalogPrices(t *testing.T) {
	calls := 0
	waferPrices = func(context.Context) (map[string]providers.ModelPrice, error) {
		calls++
		return map[string]providers.ModelPrice{"glm-5.3": {Input: 0.2, Output: 1.8}, "kimi-k3": {Input: 0.6, Output: 15}}, nil
	}
	t.Cleanup(func() { waferPrices = providers.WaferPrices })
	configured := map[string]config.Price{"wafer:Kimi-K3": {Input: 1, Output: 2}}
	got := withCatalogPrices(context.Background(), configured, []Spec{
		{"wafer", "GLM-5.3", "low"}, {"wafer", "Kimi-K3", ""}, {"wafer", "Unlisted", ""}, {"openrouter", "x/y", ""},
	})
	if got["wafer:GLM-5.3"] != (config.Price{Input: 0.2, Output: 1.8}) || got["wafer:Kimi-K3"] != (config.Price{Input: 1, Output: 2}) {
		t.Errorf("prices = %v", got)
	}
	if _, ok := got["wafer:Unlisted"]; ok {
		t.Error("a model the catalog lacks got a price")
	}
	if len(configured) != 1 || calls != 1 {
		t.Errorf("configured changed (%v) or catalog read %d times", configured, calls)
	}
	waferPrices = func(context.Context) (map[string]providers.ModelPrice, error) { return nil, errors.New("offline") }
	if got := withCatalogPrices(context.Background(), nil, []Spec{{"wafer", "GLM-5.3", ""}}); len(got) != 0 {
		t.Errorf("an unreadable catalog should leave costs unknown: %v", got)
	}
}

// Findings on buggy cases that catch nothing lower precision; a control
// case's findings and a failed review's missing ones do not count toward it,
// and each tier is scored apart.
func TestSummarize_PrecisionAndTiers(t *testing.T) {
	s := Spec{"p", "m", ""}
	got := Summarize([]Result{
		{Spec: s, Case: "a", Tier: "easy", Complete: true, Caught: []string{"a/1"}, Hits: 1, Extra: 3, Findings: make([]review.Finding, 4)},
		// Two findings on the one bug caught: the repeat counts against precision.
		{Spec: s, Case: "b", Tier: "hard", Complete: true, Caught: []string{"b/1"}, Missed: []string{"b/2"}, Hits: 1, Findings: make([]review.Finding, 2)},
		{Spec: s, Case: "c", Tier: "hard", Error: "timeout", Missed: []string{"c/1"}},
		{Spec: s, Case: "ctl", Tier: "hard", Complete: true, Extra: 9, FalsePositives: 2},
	}, []Spec{s})
	if len(got) != 1 {
		t.Fatalf("summaries = %v", got)
	}
	g := got[0]
	if g.Hits != 2 || g.BuggyFindings != 6 || g.Precision != 2.0/6 {
		t.Errorf("precision %v (%d of %d), want 2 of 6", g.Precision, g.Hits, g.BuggyFindings)
	}
	// Recall 2/4 and precision 1/3: F1 = 2·(1/2)(1/3) / (1/2 + 1/3) = 0.4.
	if math.Abs(g.F1-0.4) > 1e-9 {
		t.Errorf("F1 = %v, want 0.4", g.F1)
	}
	if g.Tiers["easy"] != (TierScore{1, 1}) || g.Tiers["hard"] != (TierScore{1, 3}) {
		t.Errorf("tiers = %v", g.Tiers)
	}
	if g.Caught != 2 || g.Expected != 4 || g.Failed != 1 || g.FalsePositives != 2 || g.Controls != 1 {
		t.Errorf("summary = %+v", g)
	}
}

// A model that catches every bug among a flood of findings ranks below one
// that catches nearly all of them cleanly.
func TestSummarize_RanksByF1(t *testing.T) {
	noisy, clean := Spec{"p", "noisy", ""}, Spec{"p", "clean", ""}
	got := Summarize([]Result{
		{Spec: noisy, Case: "a", Complete: true, Caught: []string{"a/1", "a/2", "a/3", "a/4"}, Hits: 4, Findings: make([]review.Finding, 40)},
		{Spec: clean, Case: "a", Complete: true, Caught: []string{"a/1", "a/2", "a/3"}, Missed: []string{"a/4"}, Hits: 3, Findings: make([]review.Finding, 4)},
	}, []Spec{noisy, clean})
	if got[0].Spec != clean || got[0].F1 <= got[1].F1 || got[1].Recall != 1 {
		t.Errorf("ranking = %s (F1 %.2f), %s (F1 %.2f)", got[0].Spec, got[0].F1, got[1].Spec, got[1].F1)
	}
}

// One finding that matches two nearby bugs is one hit, so precision cannot
// pass 100%.
func TestEvaluate_OneFindingTwoBugs(t *testing.T) {
	cases, err := SelectCases([]string{"prober"}, "")
	if err != nil {
		t.Fatal(err)
	}
	c := cases[0]
	lo, hi := c.Bugs[0].Line, c.Bugs[0].Line
	for _, b := range c.Bugs {
		lo, hi = min(lo, b.Line), max(hi, b.Line)
	}
	both := review.Finding{Title: "Data race on results, and the timeout is in seconds, not milliseconds",
		Locations: []review.Location{{Path: c.Bugs[0].Path, Lines: review.LineRange{Start: lo, End: hi}}}}
	fake := func(context.Context, gitctx.DiffResult, config.Config) (*review.Report, error) {
		return &review.Report{Findings: []review.Finding{both}, Coverage: review.Coverage{Complete: true}}, nil
	}
	r := evaluate(context.Background(), fake, config.Default(), Spec{"p", "m", ""}, c, 1, gitctx.DiffResult{})
	if len(r.Caught) != 2 || r.Hits != 1 {
		t.Errorf("caught %v with %d hit(s); want both bugs from one hit", r.Caught, r.Hits)
	}
}

// An incomplete review's findings count toward precision as its catches
// count toward recall; an errored review has neither.
func TestSummarize_IncompleteCounts(t *testing.T) {
	s := Spec{"p", "m", ""}
	got := Summarize([]Result{
		{Spec: s, Case: "a", Complete: false, Caught: []string{"a/1"}, Hits: 1, Findings: make([]review.Finding, 4)},
		{Spec: s, Case: "b", Error: "boom", Missed: []string{"b/1"}},
	}, []Spec{s})[0]
	if got.Hits != 1 || got.BuggyFindings != 4 || got.Caught != 1 || got.Expected != 2 {
		t.Errorf("summary = hits %d of %d findings, caught %d of %d", got.Hits, got.BuggyFindings, got.Caught, got.Expected)
	}
}

// A model listed twice is reviewed once per case and run.
func TestRun_DuplicateSpecs(t *testing.T) {
	s := Spec{"p", "m", ""}
	fake := func(context.Context, gitctx.DiffResult, config.Config) (*review.Report, error) {
		return &review.Report{Coverage: review.Coverage{Complete: true}}, nil
	}
	rep, err := Run(context.Background(), Options{Specs: []Spec{s, s}, Cases: []string{"prober"}, Config: config.Default(), review: fake})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Results) != 1 || len(rep.Summaries) != 1 || rep.Summaries[0].Reviews != 1 {
		t.Errorf("%d results, %d summaries; want one of each", len(rep.Results), len(rep.Summaries))
	}
}
