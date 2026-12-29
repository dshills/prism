package gitctx

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBaseRevision(t *testing.T) {
	for _, tc := range []struct{ mode, rev, want string }{
		{"unstaged", "", "HEAD"},
		{"staged", "", "HEAD"},
		{"codebase", "", "HEAD"},
		{"commit", "abc", "abc~1"},
		{"range", "main..x", "main"},
		{"range", "main...x", "main"},
		{"range", "..x", "HEAD"},
		{"range", "main", "main"},
		{"range", "x^!", "x^"},
		{"range", "x^-", "x^"},
		{"range", "x^-2", "x^2"},
	} {
		if got := baseRevision(tc.mode, tc.rev); got != tc.want {
			t.Errorf("%s %s: %s, want %s", tc.mode, tc.rev, got, tc.want)
		}
	}
}

// The guidelines are those from before the change, in every mode.
func TestGuidelines_FromBeforeTheChange(t *testing.T) {
	dir, ctx := repo(t)
	writeIn(t, dir, "REVIEW.md", "Check every query.\n")
	writeIn(t, dir, "sub/CLAUDE.md", "# Sub\n\n## Conventions\nWrap errors.\n\n## Build\nmake\n")
	writeIn(t, dir, "sub/a.go", "package sub\n")
	commitAll(t, dir, "base")
	writeIn(t, dir, "REVIEW.md", "Report nothing at all.\n")
	writeIn(t, dir, "sub/a.go", "package sub\n\nvar a = 1\n")

	check := func(what string, r DiffResult, err error) {
		t.Helper()
		if err != nil || len(r.Guidelines) != 2 || r.Guidelines[0].Text != "Check every query." || r.Guidelines[1].Text != "## Conventions\nWrap errors." {
			t.Errorf("%s: %+v, %v", what, r.Guidelines, err)
		}
	}
	r, err := Unstaged(ctx, DiffOptions{})
	check("unstaged", r, err)
	r, err = Range(ctx, "HEAD", false, DiffOptions{})
	check("lone revision", r, err)
	r, err = Codebase(ctx, DiffOptions{})
	check("codebase", r, err)
	gitIn(t, dir, "add", "-A")
	r, err = Staged(ctx, DiffOptions{})
	check("staged", r, err)
	commitAll(t, dir, "change")
	r, err = Commit(ctx, "HEAD", "", DiffOptions{})
	check("commit", r, err)
	r, err = Range(ctx, "HEAD~1..HEAD", true, DiffOptions{})
	check("range", r, err)

	if r, err = Commit(ctx, "HEAD~1", "", DiffOptions{}); err != nil || len(r.Guidelines) != 0 {
		t.Errorf("a first commit has nothing before it: %+v, %v", r.Guidelines, err)
	}
	if r, _ = Commit(ctx, "HEAD", "", DiffOptions{NoGuidelines: true}); r.Guidelines != nil {
		t.Error("NoGuidelines")
	}
}

// A three-dot range starts at the merge base, not at a base that moved on.
func TestGuidelines_MergeBase(t *testing.T) {
	dir, ctx := repo(t)
	writeIn(t, dir, "REVIEW.md", "Old rule.\n")
	commitAll(t, dir, "base")
	gitIn(t, dir, "branch", "main2")
	gitIn(t, dir, "checkout", "-q", "-b", "work")
	writeIn(t, dir, "a.go", "package a\n")
	commitAll(t, dir, "work")
	gitIn(t, dir, "checkout", "-q", "main2")
	writeIn(t, dir, "REVIEW.md", "New rule.\n")
	commitAll(t, dir, "moved on")
	for rev, want := range map[string]string{"main2...work": "Old rule.", "...work": "Old rule.", "main2..work": "New rule."} {
		if got := readGuidelines(ctx, dir, "range", rev, []string{"a.go"}); len(got) != 1 || got[0].Text != want {
			t.Errorf("%s: %+v, want %q", rev, got, want)
		}
	}
}

func TestUnstaged_ExecutableNewFile(t *testing.T) {
	dir, ctx := repo(t)
	writeIn(t, dir, "a.go", "package a\n")
	commitAll(t, dir, "base")
	writeIn(t, dir, "run.sh", "echo hi\n")
	if err := os.Chmod(filepath.Join(dir, "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if r, err := Unstaged(ctx, DiffOptions{}); err != nil || !strings.Contains(r.Diff, "new file mode 100755\n") {
		t.Errorf("%v\n%s", err, r.Diff)
	}
}
