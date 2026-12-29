package eval

import (
	"strings"
	"testing"

	"github.com/dshills/prism/internal/config"
	"github.com/dshills/prism/internal/gitctx"
	"github.com/dshills/prism/internal/related"
)

// A context case's bug can only be told from code its diff leaves out, and
// related code shows it.
func TestContextTier_RelatedCodeShowsWhatTheDiffDoesNot(t *testing.T) {
	needle := map[string]string{
		"context-refund-units":    "// whole dollars",
		"context-evict-lock":      "func (c *Cache) Remove(key string) {\n\tc.mu.Lock()",
		"context-lookup-contract": "errors.Is(err, users.ErrNotFound)",
		"context-py-discount":     `line["price"] -=`,
		"context-ts-pages":        "Pages are numbered from 1",
		"context-control":         "The caller holds w.mu",
	}
	cases, err := SelectCases(nil, "context")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		t.Run(c.ID, func(t *testing.T) {
			dir := t.TempDir()
			if err := Materialize(t.Context(), c, dir); err != nil {
				t.Fatal(err)
			}
			diff, err := CaseDiff(t.Context(), dir, DiffOptions(config.Default()))
			if err != nil {
				t.Fatal(err)
			}
			want := needle[c.ID]
			if want == "" || strings.Contains(strings.ReplaceAll(diff.Diff, "\n+", "\n"), want) {
				t.Fatalf("%q must be set, and not in the diff", want)
			}
			tree, ok := gitctx.ReviewedTree(gitctx.WithRepo(t.Context(), dir, gitEnv()), diff)
			if !ok {
				t.Fatal("no tree")
			}
			found, err := related.Find(tree, []string{diff.Diff}, func(string) bool { return true }, 8<<10)
			if err != nil {
				t.Fatal(err)
			}
			var all strings.Builder
			for _, e := range found[0] {
				all.WriteString(e.Path + " (" + e.Why + "):\n" + e.Code + "\n\n")
			}
			if !strings.Contains(all.String(), want) {
				t.Errorf("related code lacks %q:\n%s", want, all.String())
			}
			t.Log(all.String())
		})
	}
}
