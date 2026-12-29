package gitctx

import (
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
