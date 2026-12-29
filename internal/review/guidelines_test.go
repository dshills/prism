package review

import (
	"context"
	"strings"
	"testing"

	"github.com/dshills/prism/internal/config"
	"github.com/dshills/prism/internal/guideline"
	"github.com/dshills/prism/internal/providers"
)

// systemKeeper keeps the system prompts it is sent.
type systemKeeper struct{ checker }

func (s *systemKeeper) Review(ctx context.Context, req providers.ReviewRequest) (providers.ReviewResponse, error) {
	s.mu.Lock()
	s.prompts = append(s.prompts, req.SystemPrompt)
	s.mu.Unlock()
	return providers.ReviewResponse{Content: "[]", Provider: "mock", Model: "m"}, nil
}

func TestGuidelines_InPromptAndCacheKey(t *testing.T) {
	m := &systemKeeper{}
	useProvider(t, m)
	cfg := chunkTestConfig(t)
	secret := "AKIA" + "ABCDEFGHIJKLMNOP"
	diff := threeChunkDiff("beta")
	diff.Guidelines = []guideline.Guideline{
		{Path: "REVIEW.md", Text: "Check every query, not with " + secret, Cut: true},
		{Path: "d1/CLAUDE.md", Text: "Wrap errors."},
		{Path: "elsewhere/CLAUDE.md", Text: "Not for these files."},
		{Path: "private/AGENTS.md", Text: "Hidden."},
	}
	cfg.Privacy.RedactPaths = []string{"private/**"}
	r, err := Run(context.Background(), diff, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.prompts) != 3 {
		t.Fatalf("%d calls", len(m.prompts))
	}
	for _, p := range m.prompts {
		if p != m.prompts[0] {
			t.Error("the chunks do not share a system prompt")
		}
	}
	p := m.prompts[0]
	if !strings.Contains(p, "Check every query") || !strings.Contains(p, "applies to files under d1/") {
		t.Errorf("prompt: %s", p)
	}
	for _, not := range []string{secret, "Not for these", "Hidden"} {
		if strings.Contains(p, not) {
			t.Errorf("prompt has %q", not)
		}
	}
	if line := r.Coverage.GuidelinesLine(); !strings.Contains(line, "REVIEW.md (shortened), d1/CLAUDE.md") {
		t.Errorf("line %q", line)
	}

	m.calls()
	if _, err := Run(context.Background(), diff, cfg); err != nil || m.calls() != 0 {
		t.Errorf("the same guidelines are a cache hit: %v", err)
	}
	diff.Guidelines[1].Text = "Do not wrap errors."
	if _, err := Run(context.Background(), diff, cfg); err != nil || m.calls() != 3 {
		t.Errorf("changed guidelines must be a miss: %v", err)
	}
	cfg.RepoRules = config.Bool(false)
	if r, err := Run(context.Background(), diff, cfg); err != nil || strings.Contains(m.prompts[0], "wrap errors") || r.Coverage.Guidelines != nil {
		t.Errorf("repoRules false: %v", err)
	}
}
