package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestIntentFor(t *testing.T) {
	resetFlags()
	t.Cleanup(resetFlags)
	t.Chdir(commitRepo(t))
	file := filepath.Join(t.TempDir(), "spec.md")
	if err := os.WriteFile(file, []byte("do this"), 0o644); err != nil {
		t.Fatal(err)
	}
	big := filepath.Join(t.TempDir(), "big.md")
	if err := os.WriteFile(big, make([]byte, maxIntentBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ flag, mode, rev, want, err string }{
		{"", "unstaged", "", "", ""},
		{file, "unstaged", "", "do this", ""},
		{"-", "staged", "", "from stdin", ""},
		{"commits", "range", "HEAD~3..HEAD", "clean", ""},
		{"commits", "commit", "HEAD", "fails", ""},
		{"commits", "staged", "", "", "does not apply"},
		{"pr", "range", "HEAD~1..HEAD", "", "does not apply"},
		{"missing.md", "staged", "", "", "missing.md"},
		{big, "staged", "", "", "over 64 KB"},
	} {
		flagIntent = tc.flag
		cmd := &cobra.Command{}
		cmd.SetContext(t.Context())
		cmd.SetIn(strings.NewReader("from stdin"))
		got, err := intentFor(cmd, tc.mode, tc.rev)
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%s %s: err %v, want %q", tc.flag, tc.mode, err, tc.err)
			}
			continue
		}
		if err != nil || !strings.Contains(got, tc.want) || (tc.want == "") != (got == "") {
			t.Errorf("%s %s: %q, %v", tc.flag, tc.mode, got, err)
		}
	}
}
