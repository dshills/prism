package gitctx

import (
	"fmt"
	"testing"
)

// The tree searched is the one the change leads to, whatever is checked out.
func TestReviewedTree(t *testing.T) {
	dir, ctx := repo(t)
	writeIn(t, dir, "sub/a.go", "package a\n\nfunc Name() {} // committed\n")
	commitAll(t, dir, "one")
	writeIn(t, dir, "sub/a.go", "package a\n\nfunc Name() {} // second\n")
	commitAll(t, dir, "two")
	writeIn(t, dir, "sub/a.go", "package a\n\nfunc Name() {} // staged\n")
	gitIn(t, dir, "add", "-A")
	writeIn(t, dir, "sub/a.go", "package a\n\nfunc Name() {} // working\n")
	writeIn(t, dir, "sub/é new.go", "package a\n\nvar _ = Name\n")

	for _, tc := range []struct{ mode, rev, want string }{
		{"commit", "HEAD~1", "committed"},
		{"range", "HEAD~1..HEAD", "second"},
		{"staged", "", "staged"},
		{"unstaged", "", "working"},
		{"range", "HEAD", "working"},
	} {
		tree, ok := ReviewedTree(ctx, DiffResult{Mode: tc.mode, Range: tc.rev, Repo: RepoMeta{Root: dir}})
		if !ok {
			t.Fatal("no tree")
		}
		hits, err := tree.Grep([]string{"Name", "other"}, []string{"*.go"})
		if err != nil || len(hits) == 0 {
			t.Errorf("%s: %v %v", tc.mode, hits, err)
			continue
		}
		want := "func Name() {} // " + tc.want
		if h := hits[0]; h.Path != "sub/a.go" || h.Line != 3 || h.Text != want {
			t.Errorf("%s %s: %+v", tc.mode, tc.rev, h)
		}
		if tc.want == "working" && (len(hits) != 2 || hits[1].Path != "sub/é new.go") {
			t.Errorf("new files are searched too: %+v", hits)
		}
		if got := tree.Read([]string{"sub/a.go", "none.go"}); len(got) != 1 || got["sub/a.go"] != fmt.Sprintf("package a\n\n%s\n", want) {
			t.Errorf("%s: read %q", tc.mode, got)
		}
		if hits, err := tree.Grep([]string{"absent"}, []string{"*.go"}); err != nil || hits != nil {
			t.Errorf("no match: %v %v", hits, err)
		}
	}
	if _, ok := ReviewedTree(ctx, DiffResult{Mode: "snippet", Repo: RepoMeta{Root: dir}}); ok {
		t.Error("a snippet has no tree")
	}
}
