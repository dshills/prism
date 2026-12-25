package redact

import (
	"math/rand/v2"
	"regexp"
	"strings"
	"testing"
	"time"
)

// unanchored is secretPattern as a plain search, which redactInline must
// agree with.
var unanchored = regexp.MustCompile(strings.TrimPrefix(secretPattern.String(), "^"))

func TestRedactInline_MatchesRegexpSearch(t *testing.T) {
	// Pieces of secrets and of what surrounds them, joined at random.
	pieces := []string{
		"api", "API_", "key", "Key", "secret", "SECRET", "token", "password", "passwd", "credential", "aws_", "access-", "-",
		"_", ":", "=", ":=", " ", "\t", `"`, "'", "AKIA", "ABCDEFGH12345678", "0123456789abcdef0123456789abcdef",
		"Bearer", "bearer ", "eyJ", "eyJhbGciOiJIUzI1", ".", "sk-", "sk-ant-", "ghp_", "gho_", "xoxb-", "xox",
		"abcdefghijklmnopqrstuvwxyz0123456789", "postgres", "postgresql", "mongodb", "mysql", "redis", "amqp", "://", "user", "@", "host/db",
		"é", "func f() {", "/", "+",
	}
	rng := rand.New(rand.NewPCG(1, 2))
	hits := 0
	for range 30_000 {
		var sb strings.Builder
		for range 2 + rng.IntN(12) {
			sb.WriteString(pieces[rng.IntN(len(pieces))])
		}
		in := sb.String()
		want := unanchored.ReplaceAllString(in, placeholder)
		if got := redactInline(in); got != want {
			t.Fatalf("redactInline(%q)\n got %q\nwant %q", in, got, want)
		}
		if want != in {
			hits++
		}
	}
	if hits < 2_000 {
		t.Errorf("only %d inputs held a secret", hits)
	}
}

func TestSecrets_KeepsLines(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"yaml value below its key", "token:\n    description: x\nnext: 1\n", "[REDACTED]\n    [REDACTED] x\nnext: 1\n"},
		{"quoted value over added lines", "+password = \"abcdefgh\n+  ijkl\n+\n+mnop\"\n+x := 1\n", "+[REDACTED]\n+  [REDACTED]\n+\n+[REDACTED]\n+x := 1\n"},
		{"unclosed quote stops at the next hunk", "+password = \"abcdefghijk\n@@ -9,1 +9,1 @@\n+s := \"v\"\n", "+[REDACTED]\n@@ -9,1 +9,1 @@\n+s := \"v\"\n"},
		{"unclosed quote stops at the next file", "+password = \"abcdefghijk\ndiff --git a/x b/x\n+s := \"v\"\n", "+[REDACTED]\ndiff --git a/x b/x\n+s := \"v\"\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Secrets(tt.in); got != tt.want {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

// A long run of starts that never complete is read once, not once for each.
func TestRedactInline_LongRuns(t *testing.T) {
	for _, unit := range []string{"eyJ", "redis://", "sk-", `token="`, "token:", "password = '"} {
		text := strings.Repeat(unit, 200_000/len(unit))
		start := time.Now()
		redactInline(text)
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("%q repeated to 200 KB took %v", unit, d)
		}
	}
}
