package prism

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func section(path, line string) string {
	return "diff --git a/" + path + " b/" + path + "\n--- a/" + path + "\n+++ b/" + path + "\n@@ -1 +1 @@\n-x\n+" + line + "\n"
}

// fakeModel answers with no findings, and refuses any prompt with "FAILME".
func fakeModel(t *testing.T) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "FAILME") {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"[]"},"finish_reason":"stop"}]}`)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("OPENAI_API_KEY", "k")
	t.Setenv("PRISM_OPENAI_BASE_URL", srv.URL)
}

func TestRawDiff(t *testing.T) {
	diff := section("a.go", "a") + section("docs/b.go", "b") + section("go.sum", "c")
	got := rawDiff(ReviewOptions{Diff: diff})
	if got.Diff != diff || !slices.Equal(got.Files, []string{"a.go", "docs/b.go", "go.sum"}) {
		t.Errorf("no options: files %v, diff %q", got.Files, got.Diff)
	}
	got = rawDiff(ReviewOptions{Diff: diff, Files: []string{"a.go", "docs/b.go"}, Exclude: []string{"docs/**"}, Include: []string{"**/*.go"}})
	if got.Diff != section("a.go", "a") || !slices.Equal(got.Files, []string{"a.go"}) {
		t.Errorf("filtered: files %v, diff %q", got.Files, got.Diff)
	}
	if got = rawDiff(ReviewOptions{Diff: diff, MaxDiffBytes: 40}); got.TruncatedBytes != len(diff)-40 {
		t.Errorf("truncated %d", got.TruncatedBytes)
	}
}

// One commit that cannot be reviewed is a skip; the others' reviews stand.
func TestReview_PerCommitFailureIsSkipped(t *testing.T) {
	fakeModel(t)
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	git("commit", "-q", "--allow-empty", "-m", "base")
	git("tag", "base")
	for name, body := range map[string]string{"good.go": "package a\n", "bad.go": "package a // FAILME\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		git("add", "-A")
		git("commit", "-q", "-m", name)
	}
	off := false
	opts := ReviewOptions{Mode: ModeRange, PerCommit: true, RepoPath: dir, Revision: "base..HEAD", Provider: "openai", Model: "gpt", CacheEnabled: &off}
	res, err := Review(context.Background(), opts)
	if err != nil {
		t.Fatalf("one failed commit failed the review: %v", err)
	}
	if c := res.Report.Coverage; c.Files != 1 || len(c.Skipped) != 1 || c.Complete {
		t.Errorf("coverage = %+v", c)
	}
	if err := os.WriteFile(filepath.Join(dir, "bad.go"), []byte("package a // FAILME again\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("commit", "-q", "-am", "only bad")
	opts.Revision = "HEAD~1..HEAD"
	if _, err := Review(context.Background(), opts); err == nil {
		t.Error("nothing was reviewed, and no error")
	}
}
