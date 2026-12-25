package diffutil

import (
	"strings"
	"testing"
)

func TestSplitSections_TwoFiles(t *testing.T) {
	diff := "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n+line1\ndiff --git a/b.go b/b.go\n--- a/b.go\n+++ b/b.go\n@@ -1 +1 @@\n+line2\n"
	sections := SplitSections(diff)
	if len(sections) != 2 {
		t.Fatalf("got %d sections, want 2", len(sections))
	}
	if !strings.Contains(sections[0], "a.go") {
		t.Error("section 0 should contain a.go")
	}
	if !strings.Contains(sections[1], "b.go") {
		t.Error("section 1 should contain b.go")
	}
}

func TestSplitSections_WhitespaceOnly(t *testing.T) {
	sections := SplitSections("   \n\t\n  ")
	if len(sections) != 0 {
		t.Errorf("got %d sections for whitespace-only, want 0", len(sections))
	}
}

func TestSplitSections_Empty(t *testing.T) {
	if SplitSections("") != nil {
		t.Error("empty diff should return nil")
	}
}

func TestPathFromSection_Valid(t *testing.T) {
	section := "diff --git a/main.go b/main.go\n--- a/main.go\n+++ b/main.go\n@@ -1 +1 @@\n+import\n"
	path := PathFromSection(section)
	if path != "main.go" {
		t.Errorf("PathFromSection = %q, want %q", path, "main.go")
	}
}

func TestPathFromSection_NoHeader(t *testing.T) {
	section := "diff --git a/main.go b/main.go\nsome content without +++ header\n"
	if PathFromSection(section) != "" {
		t.Error("PathFromSection should return empty for section without +++ b/ header")
	}
}

func TestPostImageLines_MultiHunk(t *testing.T) {
	section := "diff --git a/x.go b/x.go\n" +
		"index 111..222 100644\n" +
		"--- a/x.go\n" +
		"+++ b/x.go\n" +
		"@@ -1,3 +1,3 @@\n" +
		" package x\n" +
		"-old()\n" +
		"+new()\n" +
		" end()\n" +
		"@@ -40,2 +40,3 @@ func later() {\n" +
		" a := 1\n" +
		"+b := 2\n" +
		"\\ No newline at end of file\n"
	got := PostImageLines(section)
	want := []Line{
		{Text: "package x", NewLine: 1, Hunk: 1},
		{Text: "old()", Removed: true, Hunk: 1},
		{Text: "new()", NewLine: 2, Added: true, Hunk: 1},
		{Text: "end()", NewLine: 3, Hunk: 1},
		{Text: "a := 1", NewLine: 40, Hunk: 2, Heading: "func later() {"},
		{Text: "b := 2", NewLine: 41, Added: true, Hunk: 2, Heading: "func later() {"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d lines %+v, want %d", len(got), got, len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestPostImageLines_CodebaseStyleAndHeaderlessInput(t *testing.T) {
	got := PostImageLines("diff --git a/n.go b/n.go\n+++ b/n.go\n@@ -0,0 +1,2 @@\n+one\n+two\n")
	if len(got) != 2 || got[0].NewLine != 1 || got[1].NewLine != 2 {
		t.Errorf("codebase section = %+v", got)
	}
	if lines := PostImageLines("+++ b/x\n+not in a hunk\n"); len(lines) != 0 {
		t.Errorf("lines outside a hunk were returned: %+v", lines)
	}
}

// Git appends a tab to a "+++" path with spaces; it is not part of the path.
func TestPathFromSection_TrailingTab(t *testing.T) {
	sec := "diff --git a/hello world.go b/hello world.go\n--- a/hello world.go\t\n+++ b/hello world.go\t\n@@ -1 +1 @@\n-a\n+b\n"
	if got := PathFromSection(sec); got != "hello world.go" {
		t.Errorf("PathFromSection = %q, want %q", got, "hello world.go")
	}
}

func TestPathFromSection_IgnoresHunkBody(t *testing.T) {
	sec := "diff --git a/real.go b/real.go\n@@ -1 +1 @@\n+++ b/fake.go\n"
	if got := PathFromSection(sec); got != "" {
		t.Errorf("PathFromSection matched hunk body line: got %q, want empty", got)
	}
}

func TestPlainFileSections(t *testing.T) {
	a := FormatFileSection("pkg/a.go", []byte("package pkg\n\nfunc A() {}\n"))
	b := FormatFileSection("pkg/b.go", []byte("package pkg\nfunc B() {}")) // no trailing newline
	bundle := a + b

	sections := SplitSections(bundle)
	if len(sections) != 2 {
		t.Fatalf("SplitSections got %d, want 2", len(sections))
	}
	if p := PathFromSection(sections[0]); p != "pkg/a.go" {
		t.Errorf("PathFromSection[0] = %q, want pkg/a.go", p)
	}
	if p := PathFromSection(sections[1]); p != "pkg/b.go" {
		t.Errorf("PathFromSection[1] = %q, want pkg/b.go", p)
	}
	if !IsNewFile(sections[0]) || !IsNewFile(sections[1]) {
		t.Error("plain file sections starting at line 1 should report IsNewFile == true")
	}

	lines := PostImageLines(sections[0])
	if len(lines) != 3 || lines[0].Text != "package pkg" || lines[0].NewLine != 1 || lines[2].Text != "func A() {}" || lines[2].NewLine != 3 {
		t.Errorf("PostImageLines(a) = %+v", lines)
	}
	linesB := PostImageLines(sections[1])
	if len(linesB) != 2 || linesB[1].Text != "func B() {}" || linesB[1].NewLine != 2 {
		t.Errorf("PostImageLines(b) = %+v", linesB)
	}

	// Partial slices are NOT IsNewFile (even when starting at line 1) and offset NewLine properly.
	part := FormatFileLines("pkg/a.go", 10, []string{"x := 1", "y := 2"})
	if IsNewFile(part) {
		t.Error("partial slice starting at line 10 must not report IsNewFile == true")
	}
	partLines := PostImageLines(part)
	if len(partLines) != 2 || partLines[0].NewLine != 10 || partLines[1].NewLine != 11 {
		t.Errorf("PostImageLines(part) = %+v", partLines)
	}
	partOne := FormatFileLines("pkg/a.go", 1, []string{"package pkg"})
	if IsNewFile(partOne) {
		t.Error("partial slice starting at line 1 must not report IsNewFile == true")
	}

	// Plain file containing a literal "diff --git" line must not be split.
	withDiffText := FormatFileSection("fixtures/sample.txt", []byte("header\ndiff --git a/x b/x\nfooter\n"))
	secs := SplitSections(withDiffText + b)
	if len(secs) != 2 {
		t.Fatalf("SplitSections split plain file on literal diff --git: got %d sections", len(secs))
	}

	// Single blank source line must be preserved.
	blank := FormatFileSection("empty_line.txt", []byte("\n"))
	if bl := PostImageLines(blank); len(bl) != 1 || bl[0].Text != "" || bl[0].NewLine != 1 {
		t.Errorf("PostImageLines(single blank line) = %+v, want 1 empty line at line 1", bl)
	}
}

func TestCompactDiffForLLM(t *testing.T) {
	// Standard modified file strips diff --git, index, and duplicate --- a/path.
	modified := "diff --git a/pkg/a.go b/pkg/a.go\n" +
		"index 1234567..89abcdef 100644\n" +
		"--- a/pkg/a.go\n" +
		"+++ b/pkg/a.go\n" +
		"@@ -10,2 +10,3 @@ func f() {\n" +
		" index := 1\n" +
		"+diff --git stays inside hunk\n" +
		"}\n"
	wantMod := "+++ b/pkg/a.go\n" +
		"@@ -10,2 +10,3 @@ func f() {\n" +
		" index := 1\n" +
		"+diff --git stays inside hunk\n" +
		"}\n"
	if got := CompactDiffForLLM(modified); got != wantMod {
		t.Errorf("modified:\ngot:\n%s\nwant:\n%s", got, wantMod)
	}

	// New file preserves new file mode and --- /dev/null.
	added := "diff --git a/new.go b/new.go\n" +
		"new file mode 100644\n" +
		"index 0000000..1111111\n" +
		"--- /dev/null\n" +
		"+++ b/new.go\n" +
		"@@ -0,0 +1 @@\n+package p\n"
	wantAdded := "new file mode 100644\n--- /dev/null\n+++ b/new.go\n@@ -0,0 +1 @@\n+package p\n"
	if got := CompactDiffForLLM(added); got != wantAdded {
		t.Errorf("added:\ngot:\n%s\nwant:\n%s", got, wantAdded)
	}

	// Renamed file keeps rename headers and differing --- a/old.
	renamed := "diff --git a/old.go b/new.go\n" +
		"similarity index 90%\n" +
		"rename from old.go\n" +
		"rename to new.go\n" +
		"index 1111111..2222222 100644\n" +
		"--- a/old.go\n" +
		"+++ b/new.go\n" +
		"@@ -1 +1 @@\n-a\n+b\n"
	wantRenamed := "similarity index 90%\nrename from old.go\nrename to new.go\n--- a/old.go\n+++ b/new.go\n@@ -1 +1 @@\n-a\n+b\n"
	if got := CompactDiffForLLM(renamed); got != wantRenamed {
		t.Errorf("renamed:\ngot:\n%s\nwant:\n%s", got, wantRenamed)
	}

	// Binary/mode-only section without ---/+++ keeps diff --git but strips index.
	bin := "diff --git a/img.png b/img.png\nindex 111..222 100644\nBinary files a/img.png and b/img.png differ\n"
	wantBin := "diff --git a/img.png b/img.png\nBinary files a/img.png and b/img.png differ\n"
	if got := CompactDiffForLLM(bin); got != wantBin {
		t.Errorf("binary:\ngot:\n%s\nwant:\n%s", got, wantBin)
	}

	// Plain file sections pass through untouched even if containing "diff --git ".
	plain := FormatFileSection("doc.txt", []byte("diff --git a/x b/x\nindex 1..2\n"))
	if got := CompactDiffForLLM(plain); got != plain {
		t.Errorf("plain section modified:\ngot:\n%s\nwant:\n%s", got, plain)
	}
}

func TestGitQuotedPathsAndAmbiguousHeaders(t *testing.T) {
	// Git C-quoted UTF-8 and tab paths in +++/--- headers.
	quoted := "diff --git \"a/caf\\303\\251\\tfile.go\" \"b/caf\\303\\251\\tfile.go\"\n" +
		"--- \"a/caf\\303\\251\\tfile.go\"\n" +
		"+++ \"b/caf\\303\\251\\tfile.go\"\n" +
		"@@ -1 +1 @@\n-a\n+b\n"
	want := "café\tfile.go"
	if got := PathFromSection(quoted); got != want {
		t.Errorf("PathFromSection(quoted) = %q, want %q", got, want)
	}
	if paths := PathsFromSection(quoted); len(paths) != 1 || paths[0] != want {
		t.Errorf("PathsFromSection(quoted) = %q, want [%q]", paths, want)
	}

	// Mode-only section with path containing " b/".
	ambig := "diff --git a/dir b/file.go b/dir b/file.go\nold mode 100644\nnew mode 100755\n"
	if paths := PathsFromSection(ambig); len(paths) != 1 || paths[0] != "dir b/file.go" {
		t.Errorf("PathsFromSection(ambig) = %q, want [\"dir b/file.go\"]", paths)
	}

	// Plain file section with newline in filename round-trips cleanly.
	nlPath := "weird\nname.go"
	sec := FormatFileSection(nlPath, []byte("package p\n"))
	if secs := SplitSections(sec); len(secs) != 1 {
		t.Fatalf("SplitSections(newline path) = %d sections, want 1", len(secs))
	}
	if got := PathFromSection(sec); got != nlPath {
		t.Errorf("PathFromSection(newline path) = %q, want %q", got, nlPath)
	}
}

// A merge's combined diff is a section of its own: glued to the one before
// it, it would escape the path filters and redactPaths.
func TestSplitSections_CombinedDiff(t *testing.T) {
	diff := "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-a\n+b\n" +
		"diff --cc secrets/f.go\nindex 1,2..0\n--- a/secrets/f.go\n+++ b/secrets/f.go\n@@@ -1,1 -1,1 +1,1 @@@\n++x\n" +
		"diff --cc gone.go\nindex 1,2..0\n"
	got := SplitSections(diff)
	if len(got) != 3 {
		t.Fatalf("%d sections, want 3", len(got))
	}
	if p := PathsFromSection(got[1]); len(p) != 1 || p[0] != "secrets/f.go" {
		t.Errorf("paths = %v", p)
	}
	if p := PathsFromSection(got[2]); len(p) != 1 || p[0] != "gone.go" {
		t.Errorf("paths without file headers = %v", p)
	}
}

// diff.suppressBlankEmpty drops the space from a blank context line.
func TestPostImageLines_BareBlankContext(t *testing.T) {
	got := PostImageLines("diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,3 +1,4 @@\n a\n\n+b\n c\n\n")
	if len(got) != 4 || got[1].Text != "" || got[1].NewLine != 2 || got[2].NewLine != 3 || got[3].NewLine != 4 {
		t.Errorf("lines = %+v", got)
	}
}
