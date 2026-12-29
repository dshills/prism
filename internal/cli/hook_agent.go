package cli

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/dshills/prism/internal/agenthook"
	"github.com/dshills/prism/internal/cache"
	"github.com/dshills/prism/internal/config"
	"github.com/dshills/prism/internal/gitctx"
	"github.com/dshills/prism/internal/redact"
	"github.com/dshills/prism/internal/review"
	"github.com/spf13/cobra"
)

var (
	hookAgent string
	hookScope string

	hookRunFailOn    string
	hookRunMaxRounds int
	hookRunTimeout   time.Duration
	hookNoIntent     bool // of both install and run
)

const (
	defaultMaxRounds = 3
	// defaultHookTimeout ends a review before the agent gives up on the hook,
	// so the person is told that it did not finish.
	defaultHookTimeout = 9 * time.Minute
	// sessionMaxAge is how long an agent session's state is kept.
	sessionMaxAge = 14 * 24 * time.Hour
)

// agentHookPath is the file agent reads its hooks from at scope.
func agentHookPath(ctx context.Context, agent, scope string) (string, error) {
	dir, file := "", ""
	switch agent {
	case "claude":
		dir, file = ".claude", "settings.json"
		if scope == "local" {
			file = "settings.local.json"
		}
	case "codex":
		dir, file = ".codex", "hooks.json"
		if scope == "local" {
			return "", errors.New("codex has no local scope: use --scope project or user")
		}
	default:
		return "", fmt.Errorf("--agent must be claude or codex, got %q", agent)
	}
	switch scope {
	case "user":
		env := map[string]string{"claude": "CLAUDE_CONFIG_DIR", "codex": "CODEX_HOME"}[agent]
		if home := os.Getenv(env); home != "" {
			return filepath.Join(home, file), nil
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, dir, file), nil
	case "project", "local":
		root := repoRoot(ctx)
		if root == "" {
			return "", errors.New("not in a git repository (--scope user installs for every project)")
		}
		return filepath.Join(root, dir, file), nil
	}
	return "", fmt.Errorf("--scope must be project, local or user, got %q", scope)
}

// agentHookCommand is the command the agent runs. A project's hooks reach
// everyone who works on it, so where prism is not installed it does nothing.
// Not on Windows, where the shell that will run it is not known.
func agentHookCommand(failOn string, noIntent bool) string {
	cmd := agenthook.Command + " --fail-on " + failOn
	if noIntent {
		cmd += " --no-intent"
	}
	if runtime.GOOS == "windows" {
		return cmd
	}
	return "if command -v prism >/dev/null 2>&1; then " + cmd + "; fi"
}

func installAgentHook(ctx context.Context, w io.Writer) error {
	if err := checkHookFailOn(hookFailOn); err != nil {
		return err
	}
	path, err := agentHookPath(ctx, hookAgent, hookScope)
	if err != nil {
		return err
	}
	if err := editAgentHooks(path, func(data []byte) ([]byte, error) {
		return agenthook.Install(data, agentHookCommand(hookFailOn, hookNoIntent))
	}); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(w, "Installed prism in %s: it reviews each change when the agent finishes, and sends it back for findings at or above %s.\n", path, hookFailOn)
	if !hookNoIntent {
		_, _ = fmt.Fprintln(w, "It also checks the change against your prompts, which are sent to the review model for that; --no-intent turns this off.")
	}
	if hookAgent == "codex" {
		_, _ = fmt.Fprintln(w, "Codex runs a new hook only once you trust it: run /hooks in Codex.")
	}
	return nil
}

func uninstallAgentHook(ctx context.Context, w io.Writer) error {
	path, err := agentHookPath(ctx, hookAgent, hookScope)
	if err != nil {
		return err
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		_, _ = fmt.Fprintf(w, "No hooks found at %s\n", path)
		return nil
	}
	if err := editAgentHooks(path, agenthook.Uninstall); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(w, "Removed prism from %s\n", path)
	return nil
}

func editAgentHooks(path string, edit func([]byte) ([]byte, error)) error {
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	out, err := edit(data)
	if err != nil {
		return fmt.Errorf("%s was left as it is: %w", path, err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, out, 0o644) // an existing file keeps its mode
}

func checkHookFailOn(v string) error {
	if v == "" || v == "none" {
		return errors.New("--fail-on must be low, medium or high: with none, nothing would send the agent back")
	}
	return config.CheckFailOn(v)
}

// errNotBlocking marks a failure of `prism hook run` that must not exit 2,
// prism's usage error: to an agent, a hook that exits 2 is one that blocks.
var errNotBlocking = errors.New("hook not run")

var hookRunCmd = &cobra.Command{
	Use:   "run",
	Short: "Answer a coding agent's hook event (run by the agent)",
	Long: `Answer one hook event from Claude Code or Codex, read as JSON on stdin.
"prism hook install --agent" sets the agent up to run it.

When the agent finishes, its change since the session began is reviewed:
commits, uncommitted changes and new files. Findings at or above --fail-on
that it has not been told about send it back to work, at most --max-rounds
times in a row. A review that fails never holds the agent up.`,
	RunE: func(cmd *cobra.Command, _ []string) error {
		ctx := cmd.Context()
		if ctx == nil {
			ctx = context.Background()
		}
		reply := answerHook(ctx, cmd.InOrStdin())
		if reply == (agenthook.Reply{}) {
			return nil // no output is "carry on" at every event
		}
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetEscapeHTML(false)
		if err := enc.Encode(reply); err != nil {
			return fmt.Errorf("%w: %w", errNotBlocking, err)
		}
		return nil
	},
}

// answerHook answers the event on r. Whatever goes wrong is said to the
// person rather than returned: only findings may hold the agent up.
func answerHook(ctx context.Context, r io.Reader) agenthook.Reply {
	reply, err := handleHook(ctx, r)
	if err != nil {
		return agenthook.Reply{SystemMessage: "prism: this change was not reviewed: " + err.Error()}
	}
	return reply
}

func handleHook(ctx context.Context, r io.Reader) (agenthook.Reply, error) {
	var none agenthook.Reply
	event, err := agenthook.ReadEvent(r)
	if err != nil {
		return none, err
	}
	if event.Name != agenthook.EventPrompt && event.Name != agenthook.EventStop {
		return none, nil
	}
	if err := checkHookFailOn(hookRunFailOn); err != nil {
		return none, err
	}
	if event.Cwd != "" {
		ctx = gitctx.WithRepo(ctx, event.Cwd, nil)
	}
	ctx, cancel := context.WithTimeout(ctx, hookRunTimeout)
	defer cancel()
	root := repoRoot(ctx)
	if root == "" {
		return none, nil // nothing to review outside a repository
	}
	cfg, err := config.Load(map[string]string{"failOn": hookRunFailOn, "minSeverity": hookRunFailOn})
	if err != nil {
		return none, err
	}

	path, err := sessionPath(cfg, root, event.SessionID)
	if err != nil {
		return none, err
	}
	session := loadSession(path)
	base, err := gitctx.SessionBase(ctx, session.Base, session.Started)
	if err != nil {
		return none, err
	}
	if session.Base == "" {
		session.Begin(base, time.Now())
	}
	session.Base = base
	diff, err := gitctx.Range(ctx, session.Base, false, buildDiffOpts(cfg))
	if err != nil {
		return none, err
	}
	change := changeID(diff)

	if event.Name == agenthook.EventPrompt {
		pruneSessions(filepath.Dir(path))
		session.Prompted(change)
		if !hookNoIntent {
			session.Asked(redact.Secrets(event.Prompt))
		}
		return none, saveSession(path, session)
	}
	if strings.TrimSpace(diff.Diff) == "" {
		change = session.Settled // an empty change needs no review
	}
	if !session.Stopping(event, change) {
		return none, saveSession(path, session)
	}
	if !hookNoIntent {
		diff.Intent = session.Intent()
	}
	report, err := reviewDiff(ctx, diff, cfg)
	if err != nil {
		if ctx.Err() != nil {
			err = fmt.Errorf("the review took longer than %s", hookRunTimeout)
		}
		return none, errors.Join(err, saveSession(path, session))
	}
	rememberReport(report, cfg)

	var blocking []review.Finding
	for _, f := range report.Findings {
		if review.MeetsThreshold(f.Severity, cfg.FailOn) {
			blocking = append(blocking, f)
		}
	}
	reply := session.Reviewed(blocking, change, hookRunMaxRounds)
	if reply.Decision == "" {
		if line := report.Coverage.IncompleteLine(); line != "" {
			reply.SystemMessage = strings.TrimSpace(reply.SystemMessage + "\nprism: " + line)
		}
		if len(blocking) == 0 && !report.Coverage.Incomplete() {
			if err := beginNext(ctx, &session, cfg); err != nil {
				return none, err
			}
		}
	}
	return reply, saveSession(path, session)
}

// beginNext follows a clean review: when all of the change is committed, the
// next one starts at HEAD. While something is uncommitted the change goes on,
// so that the diff and the prompts always cover the same work.
func beginNext(ctx context.Context, s *agenthook.Session, cfg config.Config) error {
	head, err := gitctx.SessionBase(ctx, "", time.Time{})
	if err != nil || head == s.Base {
		return err
	}
	rest, err := gitctx.Range(ctx, head, false, buildDiffOpts(cfg))
	if err != nil {
		return err
	}
	if strings.TrimSpace(rest.Diff) == "" {
		s.Begin(head, time.Now())
		s.Settled = changeID(rest)
	}
	return nil
}

// changeID identifies a change by its text.
func changeID(diff gitctx.DiffResult) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(diff.Diff)))
}

// sessionPath is where the state of an agent's session in the repository at
// root is kept.
func sessionPath(cfg config.Config, root, id string) (string, error) {
	dir, err := cache.ResolveDir(cfg.Cache.Dir)
	if err != nil {
		return "", err
	}
	h := sha256.Sum256([]byte(root + "\x00" + id))
	return filepath.Join(dir, "sessions", fmt.Sprintf("%x.json", h[:8])), nil
}

// loadSession is the state at path; a session with none starts afresh.
func loadSession(path string) agenthook.Session {
	var s agenthook.Session
	if data, err := os.ReadFile(path); err != nil || json.Unmarshal(data, &s) != nil {
		return agenthook.Session{}
	}
	return s
}

func saveSession(path string, s agenthook.Session) error {
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err := writePrivate(path, data); err != nil {
		return fmt.Errorf("keeping the session's state: %w", err)
	}
	return nil
}

// pruneSessions removes the state of sessions not used for sessionMaxAge.
func pruneSessions(dir string) {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > sessionMaxAge {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

func init() {
	hookCmd.AddCommand(hookRunCmd)
	f := hookRunCmd.Flags()
	f.StringVar(&hookRunFailOn, "fail-on", "high", "Send the agent back for findings at or above this severity (low, medium, high)")
	f.IntVar(&hookRunMaxRounds, "max-rounds", defaultMaxRounds, "Most times in a row the agent is sent back")
	f.DurationVar(&hookRunTimeout, "timeout", defaultHookTimeout, "Longest the review may take before the agent carries on without it")
	for _, c := range []*cobra.Command{hookInstallCmd, hookRunCmd} {
		c.Flags().BoolVar(&hookNoIntent, "no-intent", false, "Do not check the change against the person's prompts (with --agent)")
	}
	hookRunCmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return fmt.Errorf("%w: %w", errNotBlocking, err)
	})
}
