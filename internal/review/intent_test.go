package review

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/dshills/prism/internal/config"
	"github.com/dshills/prism/internal/gitctx"
	"github.com/dshills/prism/internal/providers"
)

// intentModel answers the intent check with content and a review with no
// findings.
type intentModel struct {
	content string
	err     error
	prompts []string // of the intent checks
}

func (m *intentModel) Name() string { return "mock" }

func (m *intentModel) Review(_ context.Context, req providers.ReviewRequest) (providers.ReviewResponse, error) {
	resp := providers.ReviewResponse{Content: "[]", Provider: "mock", Model: "m", Usage: providers.Usage{InputTokens: 10, OutputTokens: 1}}
	if req.SystemPrompt == intentSystemPrompt {
		m.prompts = append(m.prompts, req.UserPrompt)
		resp.Content = m.content
		return resp, m.err
	}
	return resp, nil
}

const intentAnswerJSON = "```json\n" + `{
 "unmet": [
  {"quote": "Reject negative  amounts", "title": "Negative amounts are accepted", "message": "Nothing checks the sign.", "severity": "high"},
  {"quote": "write it in Rust", "title": "Made up", "message": "", "severity": "high"}],
 "unrequested": [
  {"path": "a.go", "startLine": 1, "evidence": "x := load()", "title": "Loads x", "message": "Nobody asked.", "severity": "high"},
  {"path": "a.go", "startLine": 1, "evidence": "not in the diff", "title": "Invented", "message": "", "severity": "low"}]
}` + "\n```"

func intentDiff() gitctx.DiffResult {
	return gitctx.DiffResult{Diff: fileDiff("a.go", "x := load()"), Files: []string{"a.go"}, Intent: "- **Reject negative amounts**\n- Log each call"}
}

func intentConfig(t *testing.T) config.Config {
	cfg := chunkTestConfig(t)
	cfg.BaselineFile, cfg.VerifyFindings = "none", nil
	return cfg
}

func TestIntent(t *testing.T) {
	m := &intentModel{content: intentAnswerJSON}
	useProvider(t, m)
	cfg := intentConfig(t)
	cfg.FailOn, cfg.ConfirmBlocking = "high", "mock:checker" // which is not asked about these
	r, err := Run(context.Background(), intentDiff(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Findings) != 2 {
		t.Fatalf("findings: %v", titlesOf(r.Findings))
	}
	unmet, extra := r.Findings[0], r.Findings[1]
	if unmet.Category != CategoryIntent || unmet.Severity != SeverityHigh || len(unmet.Locations) != 0 || !strings.Contains(unmet.Message, "Reject negative") {
		t.Errorf("unmet: %+v", unmet)
	}
	if extra.Title != "Loads x" || extra.Severity != SeverityMedium || extra.ID == "" || extra.ID == unmet.ID {
		t.Errorf("unrequested: %+v", extra)
	}
	if len(r.Discarded) != 1 || r.Discarded[0].Finding.Title != "Invented" {
		t.Errorf("discarded: %+v", r.Discarded)
	}
	if u := r.Coverage.Intent; u == nil || u.Unmet != 1 || r.Coverage.Confirm != nil || r.Coverage.LLMCalls != 2 || !r.Coverage.Complete {
		t.Errorf("coverage: %+v", r.Coverage)
	}

	again, err := Run(context.Background(), intentDiff(), cfg)
	if err != nil || len(again.Findings) != 2 || again.Findings[0].ID != unmet.ID || len(m.prompts) != 1 {
		t.Errorf("a repeat is replayed: %d checks, err %v", len(m.prompts), err)
	}
	d := ApplyDelta(&Report{Coverage: Coverage{Intent: &IntentUse{Request: "r"}}}, &PriorReview{Findings: []Finding{unmet}, Request: "r"}, "last", []string{"a.go"}, false)
	if len(d.Delta.Resolved) != 1 {
		t.Errorf("a requirement met since is resolved: %+v", d.Delta)
	}
	d = ApplyDelta(&Report{Coverage: Coverage{Intent: &IntentUse{Request: "other"}}}, &PriorReview{Findings: []Finding{unmet}, Request: "r"}, "last", []string{"a.go"}, false)
	if d.Delta.OutOfScope != 1 {
		t.Errorf("checked against another request it is not known: %+v", d.Delta)
	}
	d = ApplyDelta(&Report{}, &PriorReview{Findings: []Finding{unmet}, Request: "r"}, "last", []string{"a.go"}, false)
	if d.Delta.OutOfScope != 1 {
		t.Errorf("without the check it is not known: %+v", d.Delta)
	}
}

// Without a request nothing more is asked.
func TestIntent_NotAsked(t *testing.T) {
	m := &intentModel{content: intentAnswerJSON}
	useProvider(t, m)
	d := intentDiff()
	d.Intent = " "
	if r, err := Run(context.Background(), d, intentConfig(t)); err != nil || len(m.prompts) != 0 || r.Coverage.Intent != nil {
		t.Errorf("%d checks, err %v", len(m.prompts), err)
	}
}

// A failed check leaves the review standing, but incomplete.
func TestIntent_Failure(t *testing.T) {
	for name, m := range map[string]*intentModel{
		"error":    {err: errors.New("unavailable")},
		"not JSON": {content: "Looks good!"},
	} {
		useProvider(t, m)
		r, err := Run(context.Background(), intentDiff(), intentConfig(t))
		if err != nil || r.Coverage.Complete || len(r.Coverage.Skipped) != 1 || r.Coverage.Skipped[0].Target != "intent" {
			t.Errorf("%s: err %v, %+v", name, err, r)
		}
	}
}

// What a cut diff does not show may be what meets the requirement. Secrets in
// the request are not sent.
func TestIntent_TruncatedAndRedacted(t *testing.T) {
	m := &intentModel{content: intentAnswerJSON}
	useProvider(t, m)
	d := intentDiff()
	secret := "AKIA" + "ABCDEFGHIJKLMNOP"
	d.TruncatedBytes = 10
	d.Intent += "\nuse key " + secret
	d.Excluded = []gitctx.Excluded{{Path: "go.sum", Reason: "lockfile"}}
	r, err := Run(context.Background(), d, intentConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	if r.Coverage.Intent.Unmet != 0 || r.Coverage.Intent.Unrequested == 0 {
		t.Errorf("intent: %+v", r.Coverage.Intent)
	}
	if strings.Contains(m.prompts[0], secret) || !strings.Contains(m.prompts[0], "go.sum") {
		t.Errorf("prompt:\n%s", m.prompts[0])
	}
}
