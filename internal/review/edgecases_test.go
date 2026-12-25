package review

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dshills/prism/internal/gitctx"
	"github.com/dshills/prism/internal/providers"
)

// A model without structured output can answer outside prism's severities and
// scale. Such a finding still counts, blocks and shows.
func TestParseFindings_NormalizesSeverityAndConfidence(t *testing.T) {
	for in, want := range map[string]Severity{
		"critical": SeverityHigh, " High ": SeverityHigh, "blocker": SeverityHigh, "warning": SeverityMedium, "": SeverityMedium,
		"moderate": SeverityMedium, "info": SeverityLow, "nit": SeverityLow,
	} {
		if got := normalizeSeverity(in); got != want {
			t.Errorf("severity %q = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[float64]float64{0.8: 0.8, 1: 1, 85: 0.85, -1: 0, 1000: 1} {
		if got := normalizeConfidence(in); got != want {
			t.Errorf("confidence %v = %v, want %v", in, got, want)
		}
	}
	fs, err := parseFindings(`[{"severity":"Critical","title":"t","path":"a.go","confidence":90}]`)
	if err != nil || fs[0].Severity != SeverityHigh || fs[0].Confidence != 0.9 {
		t.Errorf("findings = %+v, %v", fs, err)
	}
}

// The file a finding names is matched to the one reviewed, however the model
// wrote it, so the finding is not discarded as outside the diff.
func TestIdentifyFindings_CorrectsPath(t *testing.T) {
	diff := fileDiff("internal/a.go", "x") + fileDiff("b/c.go", "y")
	for in, want := range map[string]string{
		"internal/a.go": "internal/a.go", "./internal/a.go": "internal/a.go", "b/internal/a.go": "internal/a.go", "a/internal/a.go": "internal/a.go",
		"/internal/a.go": "internal/a.go", "b/c.go": "b/c.go", "b/b/c.go": "b/c.go", "c.go": "c.go", "other.go": "other.go",
	} {
		fs, err := parseReviewedFindings(`[{"severity":"high","title":"t","path":"`+in+`"}]`, diff)
		if err != nil || findingPath(fs[0]) != want {
			t.Errorf("path %q = %q, want %q (%v)", in, findingPath(fs[0]), want, err)
		}
	}
}

// authFailure is a provider's error for a refused API key.
func authFailure(t *testing.T) error {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	t.Setenv("OPENAI_API_KEY", "k")
	t.Setenv("PRISM_OPENAI_BASE_URL", srv.URL)
	p, err := providers.New("openai", "gpt")
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.Review(context.Background(), providers.ReviewRequest{UserPrompt: "x"})
	if !providers.IsAuthError(err) {
		t.Fatalf("err = %v, want an auth error", err)
	}
	return err
}

// One chunk that fails on a working fallback is a skip. Its error quotes the
// auth error that made the review leave the primary, which is not a reason to
// throw the fallback's reviews away.
func TestRun_FallbackChunkFailureIsNotAnAuthFailure(t *testing.T) {
	auth := authFailure(t)
	fallback := &switchableReviewer{}
	fallback.failOn = "+beta"
	useProviders(t, map[string]providers.Reviewer{
		"openai": namedReviewer{&switchableReviewer{down: auth}, "openai"},
		"ollama": namedReviewer{fallback, "ollama"},
	})
	cfg := chunkTestConfig(t)
	cfg.Provider, cfg.Model, cfg.Fallback = "openai", "gpt", "ollama:llama3.3"
	report, err := Run(context.Background(), threeChunkDiff("beta"), cfg)
	if err != nil {
		t.Fatalf("one failed chunk failed the review: %v", err)
	}
	if len(report.Findings) != 2 || len(report.Coverage.Skipped) != 1 {
		t.Errorf("%d findings, skipped %v; want 2 and the failed chunk", len(report.Findings), report.Coverage.Skipped)
	}
}

// The more severe of two models' matching findings is the one reported.
func TestMergeResults_KeepsMostSevere(t *testing.T) {
	at := func(sev Severity) []Finding {
		return []Finding{{Title: "SQL injection in query", Severity: sev, Category: CategorySecurity,
			Locations: []Location{{Path: "a.go", Lines: LineRange{Start: 3, End: 4}}}}}
	}
	cr := mergeResults([]compareModelResult{{label: "a:x", findings: at(SeverityLow)}, {label: "b:y", findings: at(SeverityHigh)}}, 0)
	if len(cr.All) != 1 || cr.All[0].Severity != SeverityHigh || cr.Consensus[0].Severity != SeverityHigh {
		t.Errorf("all = %+v", cr.All)
	}
}

func TestFuzzyMatch_Edges(t *testing.T) {
	f := func(title string, start, end int) Finding {
		return Finding{Title: title, Category: CategoryBug, Locations: []Location{{Path: "a.go", Lines: LineRange{Start: start, End: end}}}}
	}
	if !fuzzyMatch(f("nil dereference", 5, 0), f("nil dereference", 5, 0)) {
		t.Error("findings with no end line do not match")
	}
	if fuzzyMatch(f("Error is ignored in the loader", 5, 6), f("Mutex is held by a goroutine", 5, 6)) {
		t.Error("titles sharing only \"is\" match")
	}
}

func TestCompareCoverage_RedactedPaths(t *testing.T) {
	diff := gitctx.DiffResult{Diff: "0123456789", Files: []string{"a.go", "secrets/b.go"}}
	cov := NewCoverage(ConfigReviewer("a", "x"), 1, 4, 0)
	cov.Excluded = []gitctx.Excluded{{Path: "secrets/b.go", Reason: gitctx.ReasonRedacted}}
	c := compareCoverage(diff, nil, []compareModelResult{{label: "a:x", cov: cov}}, nil)
	if c.Files != 1 || c.Bytes != 4 || len(c.Excluded) != 1 {
		t.Errorf("coverage = %+v, want what was sent", c)
	}
}

func TestCoverageAdd_Confirm(t *testing.T) {
	var c Coverage
	c.Add(Coverage{Confirm: &ConfirmUse{Checked: 2, Refuted: 1}}, true)
	c.Add(Coverage{}, false)
	c.Add(Coverage{Confirm: &ConfirmUse{Checked: 1, Failed: 1}}, false)
	if c.Confirm == nil || c.Confirm.Checked != 3 || c.Confirm.Refuted != 1 || c.Confirm.Failed != 1 {
		t.Errorf("confirm = %+v", c.Confirm)
	}
}

func TestLoadRules_SeverityOverrides(t *testing.T) {
	load := func(body string) (*Rules, error) {
		path := filepath.Join(t.TempDir(), "rules.json")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return LoadRules(path)
	}
	r, err := load(`{"severityOverrides":{"Security":"HIGH"},"sets":[{"severityOverrides":{"Style":"Low"}}]}`)
	if err != nil {
		t.Fatal(err)
	}
	fs := ApplySeverityOverrides([]Finding{{Category: CategorySecurity, Severity: SeverityLow}, {Category: CategoryStyle, Severity: SeverityHigh}}, r)
	if fs[0].Severity != SeverityHigh || fs[1].Severity != SeverityLow {
		t.Errorf("findings = %+v", fs)
	}
	for _, bad := range []string{`{"severityOverrides":{"bug":"critical"}}`, `{"sets":[{"severityOverrides":{"bug":""}}]}`} {
		if _, err := load(bad); err == nil || !strings.Contains(err.Error(), "severity") {
			t.Errorf("%s: err = %v", bad, err)
		}
	}
}

// An unreadable baseline is found out before the model is paid.
func TestRun_BadBaselineFailsFirst(t *testing.T) {
	r := &fileReviewer{}
	useProvider(t, r)
	cfg := chunkTestConfig(t)
	cfg.BaselineFile = filepath.Join(t.TempDir(), "baseline.json")
	if err := os.WriteFile(cfg.BaselineFile, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Run(context.Background(), threeChunkDiff("beta"), cfg)
	_, cerr := RunCodebase(context.Background(), threeChunkDiff("beta"), CodebaseConfig{Config: cfg})
	if n := len(r.calls()); err == nil || cerr == nil || n != 0 {
		t.Errorf("errors %v, %v after %d calls", err, cerr, n)
	}
}

// A finding on a file its chunk does not hold cannot be cached with any file,
// so none of the chunk's files are cached as if it had not been reported.
func TestStoreFindingsPerFile_SkipsOnForeignPath(t *testing.T) {
	rc := makeTestCache(t)
	section := makeSection("a.go", "x")
	storeFindingsPerFile(rc, []string{section}, []Finding{{Title: "t", Locations: []Location{{Path: "other.go"}}}}, "p", "m", "prompt")
	if _, ok := rc.Get(fileCacheKey("p", "m", "prompt", section)); ok {
		t.Error("a.go was cached as clean")
	}
}

// "range main" is git's diff with the working tree, so that is what its
// findings are checked against, and each file is read once.
func TestReviewedFiles_LoneRevision(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.go")
	if err := os.WriteFile(path, []byte("working tree\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	files := reviewedFiles(context.Background(), gitctx.DiffResult{Mode: "range", Range: "main", Repo: gitctx.RepoMeta{Root: root}})
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, ok := files("a.go"); ok {
		t.Error("read a missing file")
	}
	if err := os.WriteFile(path, []byte("later\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := files("a.go"); ok {
		t.Error("read the file twice")
	}
	fresh := reviewedFiles(context.Background(), gitctx.DiffResult{Mode: "range", Range: "main", Repo: gitctx.RepoMeta{Root: root}})
	if got, ok := fresh("a.go"); !ok || got != "later\n" {
		t.Errorf("got %q, %v", got, ok)
	}
}

// Which of two spellings won depended on map order.
func TestNormalizeOverrides_ConflictingCategories(t *testing.T) {
	r := Rules{SeverityOverrides: map[string]string{"Security": "high", "security": "low"}}
	if err := r.normalizeOverrides(); err == nil {
		t.Error("two severities for one category accepted")
	}
	r = Rules{SeverityOverrides: map[string]string{"Security": "high", "security": "HIGH"}}
	if err := r.normalizeOverrides(); err != nil || len(r.SeverityOverrides) != 1 {
		t.Errorf("same severity twice: %v, %v", r.SeverityOverrides, err)
	}
}
