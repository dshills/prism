package review

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dshills/prism/internal/config"
	"github.com/dshills/prism/internal/gitctx"
)

func TestRelatedCode_InPromptAndCacheKey(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	secret := "AKIA" + "ABCDEFGHIJKLMNOP"
	write("a.go", "package a\n")
	write("helper.go", "package a\n\n// helper takes cents; key "+secret+"\nfunc helper(n int) {}\n")
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "x"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	write("a.go", "package a\n\nfunc run() { helper(1) }\n")
	ctx := gitctx.WithRepo(context.Background(), dir, nil)
	m := &checker{} // its answer to a review is no list of findings, so keep only what it was asked
	useProvider(t, m)
	cfg := intentConfig(t)
	cfg.ChunkBytes = 0
	review := func() string {
		t.Helper()
		diff, err := gitctx.Unstaged(ctx, DiffOptionsFromConfig(cfg))
		if err != nil {
			t.Fatal(err)
		}
		m.prompts = nil
		_, _ = Run(ctx, diff, cfg)
		return strings.Join(m.prompts, "\n")
	}
	cfg.RelatedCode = config.Bool(false)
	if p := review(); p == "" || strings.Contains(p, "RELATED CODE") {
		t.Errorf("turned off: %s", p)
	}
	cfg.RelatedCode = nil
	p := review()
	if !strings.Contains(p, "helper.go, lines 3-4 (defines helper)") || !strings.Contains(p, "takes cents") || strings.Contains(p, secret) {
		t.Errorf("prompt: %s", p)
	}
	cfg.Privacy.RedactPaths = []string{"helper.go"}
	if p := review(); strings.Contains(p, "takes cents") {
		t.Error("redactPaths was not honoured")
	}
	cfg.Privacy.RedactPaths = nil

	// A cached review is of the related code too.
	keeper := &systemKeeper{}
	useProvider(t, keeper)
	calls := func() int {
		diff, err := gitctx.Unstaged(ctx, DiffOptionsFromConfig(cfg))
		if err != nil {
			t.Fatal(err)
		}
		r, err := Run(ctx, diff, cfg)
		if err != nil || r.Coverage.RelatedExcerpts != 1 {
			t.Fatalf("%v %+v", err, r)
		}
		return keeper.calls()
	}
	if a, b := calls(), calls(); a != 1 || b != 0 {
		t.Errorf("%d and %d calls, want 1 and 0", a, b)
	}
	write("helper.go", "package a\n\n// helper takes dollars\nfunc helper(n int) {}\n")
	for _, args := range [][]string{{"add", "helper.go"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	if n := calls(); n != 1 {
		t.Errorf("changed related code: %d calls, want 1", n)
	}
}
