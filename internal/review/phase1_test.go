package review

import (
	"context"
	"strings"
	"testing"

	"github.com/dshills/prism/internal/config"
	"github.com/dshills/prism/internal/diffutil"
	"github.com/dshills/prism/internal/gitctx"
)

func TestOccursOnce_EmptyDoesNotPanic(t *testing.T) {
	if occursOnce("", "") {
		t.Error("occursOnce(\"\", \"\") should be false")
	}
	if occursOnce("abc", "") {
		t.Error("occursOnce(\"abc\", \"\") should be false")
	}
	if !occursOnce("abc", "b") {
		t.Error("occursOnce(\"abc\", \"b\") should be true")
	}
	if occursOnce("ababa", "aba") {
		t.Error("occursOnce should detect overlapping matches")
	}
}

func TestRedactDiff_EnforcesRedactPaths(t *testing.T) {
	envSec := "diff --git a/.env b/.env\n--- /dev/null\n+++ b/.env\n@@ -0,0 +1 @@\n+DB_URL=postgres://u:p@h/db\n"
	appSec := "diff --git a/main.go b/main.go\n--- a/main.go\n+++ b/main.go\n@@ -1 +1 @@\n+package main\n"
	cfg := config.Default()

	redacted, keptFiles, excluded, removedBytes := redactDiff(envSec+appSec, []string{".env", "main.go"}, cfg)
	if strings.Contains(redacted, ".env") || strings.Contains(redacted, "DB_URL") {
		t.Errorf(".env section was not redacted:\n%s", redacted)
	}
	if !strings.Contains(redacted, "package main") {
		t.Errorf("main.go section should remain:\n%s", redacted)
	}
	if len(keptFiles) != 1 || keptFiles[0] != "main.go" {
		t.Errorf("keptFiles = %v, want [main.go]", keptFiles)
	}
	if len(excluded) != 1 || excluded[0].Path != ".env" || excluded[0].Reason != gitctx.ReasonRedacted {
		t.Errorf("excluded = %+v, want [{.env %q}]", excluded, gitctx.ReasonRedacted)
	}
	if removedBytes != len(envSec) {
		t.Errorf("removedBytes = %d, want %d", removedBytes, len(envSec))
	}

	// Rename from a redacted path to a normal path must still be redacted.
	renameSec := "diff --git a/.env b/public.txt\nrename from .env\nrename to public.txt\n--- a/.env\n+++ b/public.txt\n@@ -1 +1 @@\n-SECRET=1\n+SECRET=2\n"
	redactedRename, keptRename, exclRename, _ := redactDiff(renameSec, []string{"public.txt", "secrets.yaml"}, cfg)
	if strings.Contains(redactedRename, "SECRET=") {
		t.Errorf("rename from .env was not redacted:\n%s", redactedRename)
	}
	if len(exclRename) < 2 {
		t.Errorf("expected both renamed .env and orphan secrets.yaml excluded, got %+v", exclRename)
	}
	for _, f := range keptRename {
		if f == "secrets.yaml" {
			t.Errorf("orphan redacted file secrets.yaml should be filtered from keptFiles: %v", keptRename)
		}
	}
}

func TestPlainFileSection_VerifySplitAndConfirmOffset(t *testing.T) {
	sec := diffutil.FormatFileSection("app.go", []byte("package app\n\nfunc Run() {\n\tprintln(1)\n}\n"))
	diff := gitctx.DiffResult{
		Diff:  sec,
		Files: []string{"app.go"},
		Mode:  "codebase",
	}
	findings := []Finding{
		{
			Severity:   SeverityMedium,
			Category:   CategoryBug,
			Title:      "Debug print",
			Message:    "remove println",
			Suggestion: "use logger",
			Evidence:   "println(1)",
			Fix:        &Fix{Before: "\tprintln(1)", After: "\tlog.Println(1)"},
			Locations:  []Location{{Path: "app.go", Lines: LineRange{Start: 4, End: 4}}},
		},
	}

	kept, discarded := VerifyFindings(context.Background(), findings, diff, config.Default())
	if len(discarded) != 0 || len(kept) != 1 {
		t.Fatalf("VerifyFindings kept=%d discarded=%+v, want 1 kept", len(kept), discarded)
	}
	if kept[0].Fix == nil {
		t.Error("expected unique Fix to survive verification on plain file section")
	}

	off := lineOffset(sec, 4)
	if off < 0 || !strings.HasPrefix(sec[off:], "\tprintln(1)") {
		t.Errorf("lineOffset(4) = %d, got %q", off, sec[max(0, off):])
	}

	a, b, ok := splitDiff(sec)
	if !ok {
		t.Fatal("splitDiff should split a multi-line plain file section")
	}
	if diffutil.PathFromSection(a) != "app.go" || diffutil.PathFromSection(b) != "app.go" {
		t.Errorf("split halves lost path: a=%q b=%q", diffutil.PathFromSection(a), diffutil.PathFromSection(b))
	}
	linesB := diffutil.PostImageLines(b)
	if len(linesB) == 0 || linesB[0].NewLine <= 1 {
		t.Errorf("second half should start after line 1, got %+v", linesB)
	}
}

func TestParseFindings_NormalizesCaseAndRejectsNull(t *testing.T) {
	findings, err := parseFindings("```json\n\n{\"findings\":[{\"severity\":\"HIGH\",\"category\":\"Security\",\"title\":\"T\",\"message\":\"M\",\"path\":\"a.go\",\"startLine\":1,\"endLine\":1}]}\n```")
	if err != nil {
		t.Fatalf("parseFindings error: %v", err)
	}
	if len(findings) != 1 || findings[0].Severity != SeverityHigh || findings[0].Category != CategorySecurity {
		t.Errorf("findings = %+v, want normalized high/security", findings)
	}
	if _, err := parseFindings("null"); err == nil {
		t.Error("bare JSON null should return parse error")
	}
}

func TestCodebaseCachePrompt_IncludesRedactPaths(t *testing.T) {
	cfg1 := config.Default()
	cfg2 := config.Default()
	cfg2.Privacy.RedactPaths = append(cfg2.Privacy.RedactPaths, "internal/keys/**")
	base := promptFingerprint(defaultPromptBuilder, cfg1, nil)
	k1 := codebaseCachePrompt(base, cfg1.Privacy.RedactPaths, nil)
	k2 := codebaseCachePrompt(base, cfg2.Privacy.RedactPaths, nil)
	if k1 == k2 {
		t.Error("codebaseCachePrompt must change when Privacy.RedactPaths changes")
	}
	k3 := codebaseCachePrompt(base, cfg1.Privacy.RedactPaths, []gitctx.Excluded{{Path: ".env", Reason: gitctx.ReasonRedacted}})
	if k1 == k3 {
		t.Error("codebaseCachePrompt must change when redacted excluded sibling paths change")
	}
}
