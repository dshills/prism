package eval

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	cases, err := SelectCases([]string{"prober", "clean-retry"})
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
	for _, want := range []string{"p:good@low", "4/4", "100%", "401 unauthorized", "prober/map-race"} {
		if !strings.Contains(text.String(), want) || !strings.Contains(md.String(), want) {
			t.Errorf("text or markdown lacks %q:\n%s", want, text.String())
		}
	}
	if !strings.Contains(text.String(), "Most bugs caught: p:good@low") || !strings.Contains(md.String(), "**Most bugs caught:** p:good@low") {
		t.Errorf("picks missing:\n%s", md.String())
	}
	var back Report
	if err := json.Unmarshal(js.Bytes(), &back); err != nil || len(back.Results) != 12 {
		t.Errorf("JSON: %v, %d results", err, len(back.Results))
	}
}

func TestSelectCases(t *testing.T) {
	all, err := SelectCases(nil)
	if err != nil || len(all) < 8 {
		t.Fatalf("all: %d, %v", len(all), err)
	}
	got, err := SelectCases([]string{"prober", "retry-body", "prober"})
	if err != nil || len(got) != 2 || got[0].ID != "retry-body" || got[1].ID != "prober" {
		t.Errorf("SelectCases = %v, %v; want corpus order, each once", got, err)
	}
	if _, err := SelectCases([]string{"nope"}); err == nil {
		t.Error("unknown case: no error")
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
