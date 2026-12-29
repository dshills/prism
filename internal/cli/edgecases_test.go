package cli

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/dshills/prism/internal/config"
)

func gitCmd(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// fakeOpenAI answers every review with no findings and records the prompts.
func fakeOpenAI(t *testing.T) func() string {
	t.Helper()
	var mu sync.Mutex
	var prompts strings.Builder
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		prompts.Write(body)
		mu.Unlock()
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"[]"},"finish_reason":"stop"}]}`)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("OPENAI_API_KEY", "k")
	t.Setenv("PRISM_OPENAI_BASE_URL", srv.URL)
	t.Setenv("PRISM_PROVIDER", "openai")
	t.Setenv("PRISM_MODEL", "gpt")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	return func() string {
		mu.Lock()
		defer mu.Unlock()
		return prompts.String()
	}
}

// A pull request's diff goes through the same filters as a local one.
func TestGitHub_AppliesFilters(t *testing.T) {
	section := func(path string) string {
		return "diff --git a/" + path + " b/" + path + "\n--- a/" + path + "\n+++ b/" + path + "\n@@ -1 +1 @@\n-x\n+y\n"
	}
	var posted map[string]any
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			_ = json.NewDecoder(r.Body).Decode(&posted)
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/git/trees/base1"):
			_, _ = io.WriteString(w, `{"tree":[{"path":"REVIEW.md","type":"blob","sha":"1"}]}`)
			return
		case strings.HasSuffix(r.URL.Path, "/git/blobs/1"):
			_, _ = io.WriteString(w, "Rule from the base branch.")
			return
		case strings.HasSuffix(r.URL.Path, "/pulls/7") && strings.HasSuffix(r.Header.Get("Accept"), "+json"):
			_, _ = io.WriteString(w, `{"title":"t","body":"b","base":{"sha":"base1"}}`)
			return
		case !strings.HasSuffix(r.URL.Path, "/pulls/7"):
			t.Errorf("unexpected request %s", r.URL.Path)
		}
		_, _ = io.WriteString(w, section("a.go")+section("docs/b.go")+section("go.sum")+section("vendor/v.go"))
	}))
	defer gh.Close()
	prompts := fakeOpenAI(t)
	t.Setenv("GITHUB_TOKEN", "t")
	t.Setenv("GITHUB_API_URL", gh.URL)
	resetFlags()
	defer resetFlags()
	exitCode = 0
	flagGHOwner, flagGHRepo, flagExclude = "o", "r", "docs/**"
	flagOut = filepath.Join(t.TempDir(), "out.txt")
	githubCmd.SetContext(context.Background())
	if err := githubCmd.RunE(githubCmd, []string{"7"}); err != nil || exitCode != 0 {
		t.Fatalf("err %v, exit %d", err, exitCode)
	}
	sent := prompts()
	if !strings.Contains(sent, "a.go") || strings.Contains(sent, "docs/b.go") || strings.Contains(sent, "go.sum") || strings.Contains(sent, "vendor/v.go") {
		t.Errorf("sent the wrong files: %s", sent)
	}
	if !strings.Contains(sent, "Rule from the base branch") {
		t.Errorf("the base branch's guidelines were not sent: %s", sent)
	}
	if c, ok := posted["comments"].([]any); !ok || len(c) != 0 {
		t.Errorf("comments = %v, want an empty list", posted["comments"])
	}
}

// What would fail once the review is paid for is refused before it.
func TestLoadReviewConfig_RefusesEarly(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	defer resetFlags()
	for name, set := range map[string]func(){
		"one model to compare": func() { flagCompare = "openai:gpt" },
		"out is a directory":   func() { flagOut = dir },
		"out in no directory":  func() { flagOut = filepath.Join(dir, "none", "out.json") },
		"bad format":           func() { flagFormat = "yaml" },
	} {
		resetFlags()
		set()
		if _, err := loadReviewConfig(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	resetFlags()
	flagCompare, flagOut = "openai:a,openai:b", filepath.Join(dir, "out.json")
	if _, err := loadReviewConfig(); err != nil {
		t.Error(err)
	}
}

// Commits reviewed side by side build their options from one configuration;
// run with -race.
func TestBuildDiffOpts_DoesNotShareExclude(t *testing.T) {
	resetFlags()
	defer resetFlags()
	flagExclude = "x/**"
	cfg := config.Default()
	cfg.Exclude = append(make([]string, 0, 10), "vendor/**")
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if got := buildDiffOpts(cfg).Exclude; len(got) != 2 || got[1] != "x/**" {
				t.Errorf("exclude = %v", got)
			}
		})
	}
	wg.Wait()
}

func TestDoctorModel(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("PRISM_PROVIDER", "")
	t.Setenv("PRISM_MODEL", "")
	resetFlags()
	defer resetFlags()
	cfg := config.Default() // anthropic
	if got := doctorModel(cfg); got != cfg.Model {
		t.Errorf("no flag: %s", got)
	}
	flagProvider = "anthropic"
	if got := doctorModel(cfg); got != cfg.Model {
		t.Errorf("the configured provider: %s", got)
	}
	flagProvider = "gemini"
	if got := doctorModel(cfg); !strings.HasPrefix(got, "gemini") {
		t.Errorf("another provider is asked for %s", got)
	}
}

// The hook goes where git looks for it, and git can run it.
func TestHookInstall_Paths(t *testing.T) {
	install := func(t *testing.T, dir string) {
		t.Helper()
		t.Chdir(dir)
		exitCode = 0
		if err := hookInstallCmd.RunE(hookInstallCmd, nil); err != nil || exitCode != 0 {
			t.Fatalf("install: %v, exit %d", err, exitCode)
		}
	}
	check := func(t *testing.T, path string) {
		t.Helper()
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode()&0o100 == 0 {
			t.Errorf("%s is not executable (%v)", path, info.Mode())
		}
	}
	newRepo := func(t *testing.T) string {
		dir := t.TempDir()
		gitCmd(t, dir, "init", "-q")
		gitCmd(t, dir, "commit", "-q", "--allow-empty", "-m", "x")
		return dir
	}
	t.Run("hooksPath", func(t *testing.T) {
		dir := newRepo(t)
		gitCmd(t, dir, "config", "core.hooksPath", ".githooks")
		install(t, dir)
		check(t, filepath.Join(dir, ".githooks", "pre-commit"))
	})
	t.Run("worktree", func(t *testing.T) {
		dir := newRepo(t)
		wt := filepath.Join(t.TempDir(), "wt")
		gitCmd(t, dir, "worktree", "add", "-q", wt)
		install(t, wt)
		check(t, filepath.Join(dir, ".git", "hooks", "pre-commit"))
	})
	t.Run("not executable", func(t *testing.T) {
		dir := newRepo(t)
		path := filepath.Join(dir, ".git", "hooks", "pre-commit")
		_ = os.MkdirAll(filepath.Dir(path), 0o755)
		if err := os.WriteFile(path, []byte("#!/bin/sh\necho mine\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		install(t, dir)
		check(t, path)
	})
}

// The hook decides by prism's exit code, also in a script that runs under
// "set -e" and would otherwise stop at the first failure.
func TestHookScript_SetE(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip(err)
	}
	for prismExit, want := range map[string]int{"0": 0, "1": 1, "4": 0} {
		bin := t.TempDir()
		if err := os.WriteFile(filepath.Join(bin, "prism"), []byte("#!/bin/sh\nexit "+prismExit+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(sh, "-c", "set -e\n"+generateHookScript("high", "text", 10))
		cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		_ = cmd.Run()
		if got := cmd.ProcessState.ExitCode(); got != want {
			t.Errorf("prism exits %s: hook exits %d, want %d", prismExit, got, want)
		}
	}
}

// A provider with no API key is a configuration error (exit 3), in every mode.
func TestMissingAPIKey_ExitsAuthError(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("PRISM_PROVIDER", "openai")
	resetFlags()
	defer resetFlags()
	defer func() { exitCode = ExitSuccess }()
	t.Chdir(commitRepo(t))
	cfg, err := loadReviewConfig()
	if err != nil {
		t.Fatal(err)
	}
	for name, run := range map[string]func(){
		"range": func() {
			if err := reviewRangeCmd.RunE(reviewRangeCmd, []string{"HEAD~1..HEAD"}); err != nil {
				t.Error(err)
			}
		},
		"per commit": func() { runPerCommitReview(context.Background(), "HEAD~3..HEAD", cfg) },
	} {
		exitCode = ExitSuccess
		reviewRangeCmd.SetContext(context.Background())
		run()
		if exitCode != ExitAuthError {
			t.Errorf("%s: exit %d, want %d", name, exitCode, ExitAuthError)
		}
	}
}

func TestCheckOutPath_Writable(t *testing.T) {
	dir := t.TempDir()
	existing := filepath.Join(dir, "report.json")
	if err := os.WriteFile(existing, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{existing, filepath.Join(dir, "new.json"), os.DevNull} {
		if err := checkOutPath(p); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	if data, _ := os.ReadFile(existing); string(data) != "old" {
		t.Errorf("the check changed the existing report to %q", data)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("the check left files behind: %v", entries)
	}

	if os.Geteuid() == 0 {
		t.Skip("root can write anywhere")
	}
	if err := os.Chmod(existing, 0o400); err != nil {
		t.Fatal(err)
	}
	if err := checkOutPath(existing); err == nil {
		t.Error("read-only file accepted")
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(dir, 0o700) }()
	if err := checkOutPath(filepath.Join(dir, "new.json")); err == nil {
		t.Error("read-only directory accepted")
	}
}
