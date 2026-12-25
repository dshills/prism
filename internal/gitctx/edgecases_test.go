package gitctx

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dshills/prism/internal/diffutil"
)

// repo makes an empty repository and a context for reading it.
func repo(t *testing.T) (string, context.Context) {
	t.Helper()
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	return dir, WithRepo(context.Background(), dir, nil)
}

func commitAll(t *testing.T, dir, msg string) {
	t.Helper()
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", msg)
}

// conflicted leaves main with a merge conflict in f.go.
func conflicted(t *testing.T) (string, context.Context) {
	t.Helper()
	dir, ctx := repo(t)
	writeIn(t, dir, "a.go", "package a\n")
	writeIn(t, dir, "f.go", "package a\n\nvar x = 0\n")
	commitAll(t, dir, "base")
	gitIn(t, dir, "checkout", "-q", "-b", "other")
	writeIn(t, dir, "f.go", "package a\n\nvar x = 1\n")
	commitAll(t, dir, "one")
	gitIn(t, dir, "checkout", "-q", "main")
	writeIn(t, dir, "f.go", "package a\n\nvar x = 2\n")
	commitAll(t, dir, "two")
	cmd := exec.Command("git", "merge", "other")
	cmd.Dir = dir
	if err := cmd.Run(); err == nil {
		t.Fatal("merge did not conflict")
	}
	return dir, ctx
}

func TestMergeConflict(t *testing.T) {
	dir, ctx := conflicted(t)
	writeIn(t, dir, "a.go", "package a\n\nvar y = 1\n")
	for _, wide := range []bool{false, true} {
		got, err := Unstaged(ctx, DiffOptions{FunctionContext: wide})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(got.Diff, "diff --cc") || strings.Contains(got.Diff, "Unmerged path") {
			t.Errorf("not a unified diff:\n%s", got.Diff)
		}
		if !slices.Equal(got.Files, []string{"a.go", "f.go"}) || !strings.Contains(got.Diff, "+<<<<<<<") {
			t.Errorf("files %v, diff:\n%s", got.Files, got.Diff)
		}
	}
	staged, err := Staged(ctx, DiffOptions{})
	if err != nil || staged.Diff != "" {
		t.Errorf("staged = %q, %v", staged.Diff, err)
	}
	all, err := Codebase(ctx, DiffOptions{})
	if err != nil || !slices.Equal(all.Files, []string{"a.go", "f.go"}) {
		t.Errorf("codebase files = %v, %v", all.Files, err)
	}
}

func TestCodebase_SymlinkAndLargeFile(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("outside the repository\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir, ctx := repo(t)
	writeIn(t, dir, "a.go", "package a\n")
	writeIn(t, dir, "big.go", "package a\n"+strings.Repeat("// x\n", maxFileBytes/5+1))
	if err := os.Symlink(outside, filepath.Join(dir, "link.txt")); err != nil {
		t.Skip(err)
	}
	commitAll(t, dir, "x")
	got, err := Codebase(ctx, DiffOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got.Diff, "outside") || !slices.Equal(got.Files, []string{"a.go"}) {
		t.Errorf("files = %v, diff:\n%s", got.Files, got.Diff)
	}
	if excludedReasons(got.Excluded)["big.go"] != ReasonTooLarge {
		t.Errorf("excluded = %v", got.Excluded)
	}
}

// From a subdirectory, a codebase review covers what is below it, by paths
// from the root as in every other mode.
func TestCodebase_Subdirectory(t *testing.T) {
	dir, _ := repo(t)
	writeIn(t, dir, "a.go", "package a\n")
	writeIn(t, dir, "sub/b.go", "package b\n")
	commitAll(t, dir, "x")
	got, err := Codebase(WithRepo(context.Background(), filepath.Join(dir, "sub"), nil), DiffOptions{})
	if err != nil || !slices.Equal(got.Files, []string{"sub/b.go"}) || !strings.Contains(got.Diff, "package b") {
		t.Errorf("files = %v, err = %v, diff = %q", got.Files, err, got.Diff)
	}
}

// Settings in the user's git config that change what a diff looks like.
func TestUserGitConfig(t *testing.T) {
	dir, _ := repo(t)
	writeIn(t, dir, "a.go", "package a\n\nvar x = 1\n")
	writeIn(t, dir, "sub/b.go", "package b\n")
	writeIn(t, dir, ".gitattributes", "*.go diff=upper\n")
	commitAll(t, dir, "x")
	gitIn(t, dir, "config", "diff.suppressBlankEmpty", "true")
	gitIn(t, dir, "config", "diff.relative", "true")
	gitIn(t, dir, "config", "diff.upper.textconv", "tr a-z A-Z <")
	writeIn(t, dir, "a.go", "package a\n\nvar x = 2\n")
	got, err := Unstaged(WithRepo(context.Background(), filepath.Join(dir, "sub"), nil), DiffOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Diff, "\n \n") || !strings.Contains(got.Diff, "+var x = 2") {
		t.Errorf("diff = %q", got.Diff)
	}
}

func TestRevisionIsNotAnOption(t *testing.T) {
	dir, ctx := repo(t)
	writeIn(t, dir, "a.go", "package a\n")
	commitAll(t, dir, "x")
	out := filepath.Join(dir, "written")
	bad := "--output=" + out
	_, e1 := Commit(ctx, bad, "", DiffOptions{})
	_, e2 := Commit(ctx, "HEAD", bad, DiffOptions{})
	_, e3 := Range(ctx, bad, true, DiffOptions{})
	_, e4 := ListCommitsCtx(ctx, bad, true)
	if e1 == nil || e2 == nil || e3 == nil || e4 == nil {
		t.Errorf("errors = %v, %v, %v, %v", e1, e2, e3, e4)
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("git wrote a file")
	}
}

// A merge in a range is reviewed for its conflict resolution, not for the
// branch it merged.
func TestCommitOwn_Merge(t *testing.T) {
	dir, ctx := conflicted(t)
	writeIn(t, dir, "f.go", "package a\n\nvar x = 3\n")
	commitAll(t, dir, "resolve")
	gitIn(t, dir, "checkout", "-q", "-b", "clean", "HEAD~1")
	writeIn(t, dir, "g.go", "package a\n")
	commitAll(t, dir, "g")
	gitIn(t, dir, "checkout", "-q", "main")
	gitIn(t, dir, "merge", "-q", "--no-edit", "clean")

	commits, err := ListCommitsCtx(ctx, "HEAD", false)
	if err != nil {
		t.Fatal(err)
	}
	merges := map[string]string{}
	for _, c := range commits {
		d, err := CommitOwn(ctx, c, DiffOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if c.Merge {
			merges[c.Subject] = d.Diff
		} else if d.Diff == "" {
			t.Errorf("%s: no diff", c.Subject)
		}
	}
	if len(merges) != 2 {
		t.Fatalf("merges = %v", merges)
	}
	if d := merges["resolve"]; !strings.Contains(d, "+var x = 3") || !strings.Contains(d, "-<<<<<<<") {
		t.Errorf("resolved merge = %q", d)
	}
	if d := merges["Merge branch 'clean'"]; d != "" {
		t.Errorf("clean merge = %q", d)
	}
}

func TestSnippet_Paths(t *testing.T) {
	for in, want := range map[string]string{"internal/x/main.go": "internal/x/main.go", "/abs/main.go": "abs/main.go", "../up.go": "up.go"} {
		first, err := Snippet("b\n", in, "", "a\n")
		if err != nil {
			t.Fatal(err)
		}
		second, _ := Snippet("b\n", in, "", "a\n")
		if first.Diff != second.Diff {
			t.Errorf("%s: the diff changes from run to run", in)
		}
		if !slices.Equal(first.Files, []string{want}) || diffutil.PathFromSection(first.Diff) != want {
			t.Errorf("%s: files %v, diff\n%s", in, first.Files, first.Diff)
		}
	}
}

func TestSnippet_Lines(t *testing.T) {
	for in, want := range map[string]string{
		"a\nb\n": "@@ -0,0 +1,2 @@\n+a\n+b\n",
		"a\nb":   "@@ -0,0 +1,2 @@\n+a\n+b\n\\ No newline at end of file\n",
	} {
		got, err := Snippet(in, "x.go", "", "")
		if err != nil || !strings.HasSuffix(got.Diff, want) {
			t.Errorf("Snippet(%q) = %q, %v", in, got.Diff, err)
		}
	}
	if got, _ := Snippet(" \n", "x.go", "", ""); got.Diff != "" {
		t.Errorf("blank snippet = %q", got.Diff)
	}
}

func TestFromDiff(t *testing.T) {
	diff := diffOf("a.go", "go.sum", "docs/x.go")
	got := FromDiff(diff, "github-pr", "#1", DiffOptions{Exclude: []string{"docs/**"}})
	if !slices.Equal(got.Files, []string{"a.go"}) || excludedReasons(got.Excluded)["go.sum"] != ReasonLockfile {
		t.Errorf("files %v, excluded %v", got.Files, got.Excluded)
	}
	if got.Mode != "github-pr" || got.Range != "#1" {
		t.Errorf("mode %q, range %q", got.Mode, got.Range)
	}
}

func TestCommitOwn_RefusesOption(t *testing.T) {
	if _, err := CommitOwn(context.Background(), CommitInfo{SHA: "--output=x", Merge: true}, DiffOptions{}); err == nil {
		t.Error("an option was accepted as a merge's revision")
	}
}
