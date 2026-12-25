package gitctx

import (
	"context"
	"slices"
	"strings"

	"github.com/dshills/prism/internal/diffutil"
)

// widenSlack is how much a file's diff may grow, at least, when its hunks
// are widened to their enclosing functions; beyond it, growth is allowed up
// to widenFactor times the plain diff. A file whose widened diff would grow
// more (one change inside a very long function) keeps its plain hunks, so
// one file cannot make the whole review much larger.
const (
	widenSlack  = 4096
	widenFactor = 3
)

// gitDiffConfigArgs normalize git diff output regardless of the user's git
// configuration (non-ASCII quoting, noprefix, mnemonic prefixes, paths
// relative to the working directory, submodules shown as logs, and blank
// context lines written without their leading space).
var gitDiffConfigArgs = []string{
	"-c", "core.quotepath=false",
	"-c", "diff.noprefix=false",
	"-c", "diff.mnemonicPrefix=false",
	"-c", "diff.relative=false",
	"-c", "diff.submodule=short",
	"-c", "diff.suppressBlankEmpty=false",
}

// gitDiffFlags do the same for what has a flag. --no-textconv keeps the
// lines those of the file itself, not a converter's rendering of it.
var gitDiffFlags = []string{"--no-ext-diff", "--no-textconv", "--no-color", "--src-prefix=a/", "--dst-prefix=b/"}

// gitDiff runs git with command (a diff or show, and its revisions) and,
// with opts.FunctionContext, the same with --function-context beside it, then
// takes each file's widened section when it grew within limits. It returns the
// diff and how many files were widened. The widened run is a bonus: if it
// fails, the plain diff stands.
func gitDiff(ctx context.Context, command []string, opts DiffOptions) (string, int, error) {
	run := func(ctx context.Context, extra ...string) (string, error) {
		args := slices.Concat(gitDiffConfigArgs, command, gitDiffFlags, extra, buildDiffArgs(opts))
		out, err := gitOutputCtx(ctx, args...)
		return dropUnmerged(out), err
	}

	var wide chan string // the widened diff, "" when it failed
	if opts.FunctionContext {
		wide = make(chan string, 1)
		wctx, cancel := context.WithCancel(ctx)
		defer cancel() // a widened diff not needed after all is not waited for
		go func() {
			out, err := run(wctx, "--function-context")
			if err != nil {
				out = ""
			}
			wide <- out
		}()
	}

	plain, err := run(ctx)
	// Filtered here too (buildResult filters every diff), so the files left
	// out are not widened or counted.
	plain = selectPaths(plain, opts)
	if err != nil || !opts.FunctionContext || plain == "" {
		return plain, 0, err
	}
	if opts.MaxDiffBytes > 0 && len(plain) >= opts.MaxDiffBytes {
		return plain, 0, nil
	}
	w := <-wide
	if w == "" {
		return plain, 0, nil
	}
	merged, widened := widenSections(plain, w, opts.MaxDiffBytes)
	return merged, widened, nil
}

// unmergedPrefix starts the line git diff writes, between the files' diffs,
// for a file with merge conflicts. No line inside a diff starts with it.
const unmergedPrefix = "* Unmerged path "

func dropUnmerged(diff string) string {
	if !strings.HasPrefix(diff, unmergedPrefix) && !strings.Contains(diff, "\n"+unmergedPrefix) {
		return diff
	}
	var b strings.Builder
	for line := range strings.Lines(diff) {
		if !strings.HasPrefix(line, unmergedPrefix) {
			b.WriteString(line)
		}
	}
	return b.String()
}

// widenSections replaces each section of plain with the same file's section
// of wide when its growth is within per-file limits (widenSlack, widenFactor)
// and, when maxBytes > 0, does not push the total diff size past maxBytes.
// Sections are matched by their "diff --git" line, which the two diffs share.
func widenSections(plain, wide string, maxBytes int) (string, int) {
	byHeader := map[string]string{}
	for _, sec := range diffutil.SplitSections(wide) {
		first, _, _ := strings.Cut(sec, "\n")
		byHeader[first] = sec
	}
	budget := 0
	if maxBytes > 0 {
		budget = maxBytes - len(plain)
		if budget <= 0 {
			return plain, 0
		}
	}
	var b strings.Builder
	widened := 0
	for _, sec := range diffutil.SplitSections(plain) {
		first, _, _ := strings.Cut(sec, "\n")
		w, ok := byHeader[first]
		growth := len(w) - len(sec)
		withinPerFile := growth <= max(widenSlack, (widenFactor-1)*len(sec))
		withinBudget := maxBytes <= 0 || growth <= budget
		if ok && w != sec && withinPerFile && withinBudget {
			b.WriteString(w)
			widened++
			if maxBytes > 0 {
				budget -= growth
			}
			continue
		}
		b.WriteString(sec)
	}
	return b.String(), widened
}
