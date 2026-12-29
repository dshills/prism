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
	"testing"

	"github.com/dshills/prism/internal/agenthook"
)

// hookServer is a provider that finds a high bug wherever the change adds BUG.
func hookServer(t *testing.T, fail *bool) *int {
	t.Helper()
	calls := new(int)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*calls++
		if fail != nil && *fail {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		body, _ := io.ReadAll(r.Body)
		content := "[]"
		if strings.Contains(string(body), "+// BUG") {
			content = `[{"severity":"high","category":"bug","title":"It is wrong","message":"This breaks.","suggestion":"Fix it.","confidence":0.9,"path":"new.go","startLine":3,"endLine":3,"evidence":"// BUG"}]`
		}
		if strings.Contains(string(body), "BEGIN REQUEST") {
			if !strings.Contains(string(body), "do it") {
				t.Errorf("the check was not given the prompt: %s", body)
			}
			content = `{"unmet":[],"unrequested":[]}`
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"role": "assistant", "content": content}}},
		})
	}))
	t.Cleanup(srv.Close)
	t.Setenv("OPENAI_API_KEY", "k")
	t.Setenv("PRISM_OPENAI_BASE_URL", srv.URL)
	t.Setenv("PRISM_PROVIDER", "openai")
	t.Setenv("PRISM_MODEL", "test-model")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	return calls
}

func hookEvent(t *testing.T, dir, name string, active bool) agenthook.Reply {
	t.Helper()
	hookRunFailOn, hookRunMaxRounds, hookRunTimeout = "high", defaultMaxRounds, defaultHookTimeout
	data, _ := json.Marshal(map[string]any{"hook_event_name": name, "session_id": "s", "cwd": dir, "stop_hook_active": active, "prompt": "do it"})
	return answerHook(context.Background(), strings.NewReader(string(data)))
}

func TestHookRun_Session(t *testing.T) {
	fail := false
	calls := hookServer(t, &fail)
	dir := commitRepo(t)
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "new.go"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	none := agenthook.Reply{}

	if r := hookEvent(t, dir, agenthook.EventPrompt, false); r != none {
		t.Fatalf("prompt: %+v", r)
	}
	if r := hookEvent(t, dir, agenthook.EventStop, false); r != none || *calls != 0 {
		t.Fatalf("nothing changed: %+v after %d calls", r, *calls)
	}

	hookEvent(t, dir, agenthook.EventPrompt, false)
	write("package a\n\n// BUG\n")
	fail = true
	if r := hookEvent(t, dir, agenthook.EventStop, false); r.Decision != "" || !strings.Contains(r.SystemMessage, "not reviewed") {
		t.Fatalf("a failed review must not hold the agent up: %+v", r)
	}
	fail = false
	r := hookEvent(t, dir, agenthook.EventStop, false)
	if r.Decision != "block" || !strings.Contains(r.Reason, "It is wrong") || !strings.Contains(r.Reason, "new.go:3") {
		t.Fatalf("the new file's bug: %+v", r)
	}
	if r := hookEvent(t, dir, agenthook.EventStop, true); r.Decision != "" || !strings.Contains(r.SystemMessage, "still open") {
		t.Fatalf("a finding is raised once: %+v", r)
	}

	// The agent commits its fix: the commit is part of the change.
	hookEvent(t, dir, agenthook.EventPrompt, false)
	write("package a\n\n// fixed\n")
	cmd := exec.Command("git", "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qam", "x")
	add := exec.Command("git", "add", "-A")
	add.Dir, cmd.Dir = dir, dir
	if out, err := add.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	before := *calls
	if r := hookEvent(t, dir, agenthook.EventStop, false); r != none || *calls == before {
		t.Fatalf("clean commit: %+v, reviewed %t", r, *calls > before)
	}
	before = *calls
	if r := hookEvent(t, dir, agenthook.EventStop, false); r != none || *calls != before {
		t.Fatalf("a settled change was reviewed again: %+v", r)
	}
}

func TestHookRun_NeverBlocksOnTrouble(t *testing.T) {
	hookServer(t, nil)
	if r := hookEvent(t, t.TempDir(), agenthook.EventStop, false); r != (agenthook.Reply{}) {
		t.Errorf("outside a repository: %+v", r)
	}
	if r := answerHook(context.Background(), strings.NewReader("not json")); r.Decision != "" || r.SystemMessage == "" {
		t.Errorf("bad input: %+v", r)
	}
	saved := os.Args
	t.Cleanup(func() { os.Args = saved; rootCmd.SetArgs(nil) })
	rootCmd.SetArgs([]string{"hook", "run", "--no-such-flag"})
	if code := Run(); code == ExitUsageError {
		t.Error("exit 2 would block the agent")
	}
}

// A repository without commits has no HEAD to compare with.
func TestHookRun_UnbornHead(t *testing.T) {
	hookServer(t, nil)
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	hookEvent(t, dir, agenthook.EventPrompt, false)
	if err := os.WriteFile(filepath.Join(dir, "new.go"), []byte("package a\n\n// BUG\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := hookEvent(t, dir, agenthook.EventStop, false); r.Decision != "block" {
		t.Errorf("reply: %+v", r)
	}
}

func TestInstallAgentHook(t *testing.T) {
	dir := commitRepo(t)
	t.Chdir(dir)
	t.Cleanup(func() { hookAgent, hookScope, hookFailOn = "", "project", "high" })
	for agent, file := range map[string]string{"claude": ".claude/settings.json", "codex": ".codex/hooks.json"} {
		hookAgent, hookScope, hookFailOn = agent, "project", "medium"
		var out strings.Builder
		if err := installAgentHook(context.Background(), &out); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil || !strings.Contains(string(data), "prism hook run --fail-on medium") {
			t.Errorf("%s: %v %s", agent, err, data)
		}
		if err := uninstallAgentHook(context.Background(), &out); err != nil {
			t.Fatal(err)
		}
	}
	hookAgent = "vim"
	if err := installAgentHook(context.Background(), io.Discard); err == nil {
		t.Error("an unknown agent must be refused")
	}
	hookAgent, hookFailOn = "claude", "none"
	if err := installAgentHook(context.Background(), io.Discard); err == nil {
		t.Error("--fail-on none must be refused")
	}
}
