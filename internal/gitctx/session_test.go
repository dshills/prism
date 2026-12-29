package gitctx

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestSessionBase(t *testing.T) {
	dir := t.TempDir()
	ctx := WithRepo(context.Background(), dir, nil)
	at := func(when time.Time, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		cmd.Dir = dir
		cmd.Env = append(cmd.Environ(), "GIT_COMMITTER_DATE="+when.Format(time.RFC3339))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	start := time.Now()
	commit := func(when time.Time, msg string) string {
		at(when, "commit", "-q", "--allow-empty", "-m", msg)
		return at(when, "rev-parse", "HEAD")
	}
	is := func(what, base, want string) {
		t.Helper()
		if got, err := SessionBase(ctx, base, start); err != nil || got != want {
			t.Errorf("%s: %s, %v; want %s", what, got, err, want)
		}
	}
	at(start, "init", "-q", "-b", "main")
	const emptyTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
	is("no commits", "", emptyTree)

	first := commit(start.Add(-3*time.Hour), "first")
	is("new session", "", first)
	at(start, "checkout", "-q", "-b", "other")
	pulled := commit(start.Add(-2*time.Hour), "someone else's")
	own := commit(start.Add(time.Minute), "own")
	is("commits pulled in are not the session's", first, pulled)
	is("its own commit is", pulled, pulled)
	at(start, "checkout", "-q", "main")
	is("moved to another branch", own, first)
	is("made just as it began", first, first)
}

func TestCommitMessages(t *testing.T) {
	dir, ctx := repo(t)
	gitIn(t, dir, "commit", "-q", "--allow-empty", "-m", "zero")
	head, err := gitOutputCtx(ctx, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	base := strings.TrimSpace(head)
	gitIn(t, dir, "commit", "-q", "--allow-empty", "-m", "one\n\nwhy")
	gitIn(t, dir, "commit", "-q", "--allow-empty", "-m", "two")
	for _, tc := range []struct{ mode, rev, want string }{
		{"commit", "HEAD~1", "one why"},
		{"range", base + "..HEAD", "one why two"},
		{"range", base + "...HEAD", "one why two"},
		{"range", base, "one why two"},
	} {
		got, err := CommitMessages(ctx, tc.mode, tc.rev)
		if words := strings.Join(strings.Fields(got), " "); err != nil || words != tc.want {
			t.Errorf("%s %s: %q, %v", tc.mode, tc.rev, words, err)
		}
	}
}
