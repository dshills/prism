package gitctx

import (
	"context"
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
// configuration (non-ASCII quoting, noprefix, mnemonic prefixes).
var gitDiffConfigArgs = []string{
	"-c", "core.quotepath=false",
	"-c", "diff.noprefix=false",
	"-c", "diff.mnemonicPrefix=false",
}

// gitDiff runs `git <prefix> <args>` and, with opts.FunctionContext, the same
// with --function-context, then takes each file's widened section when it
// grew within limits. It returns the diff and how many files were widened.
// The widened run is a bonus: if it fails, the plain diff stands.
func gitDiff(ctx context.Context, prefix []string, opts DiffOptions) (string, int, error) {
	args := buildDiffArgs(opts)
	diffFlags := []string{"--no-ext-diff", "--no-color", "--src-prefix=a/", "--dst-prefix=b/"}
	plainArgs := make([]string, 0, len(gitDiffConfigArgs)+len(prefix)+len(diffFlags)+len(args))
	plainArgs = append(plainArgs, gitDiffConfigArgs...)
	plainArgs = append(plainArgs, prefix...)
	plainArgs = append(plainArgs, diffFlags...)
	plainArgs = append(plainArgs, args...)
	plain, err := gitOutputCtx(ctx, plainArgs...)
	// Filtered here too (buildResult filters every diff), so the files left
	// out are not widened or counted.
	plain = selectPaths(plain, opts)
	if err != nil || !opts.FunctionContext || plain == "" {
		return plain, 0, err
	}
	if opts.MaxDiffBytes > 0 && len(plain) >= opts.MaxDiffBytes {
		return plain, 0, nil
	}
	wideArgs := make([]string, 0, len(gitDiffConfigArgs)+len(prefix)+len(diffFlags)+1+len(args))
	wideArgs = append(wideArgs, gitDiffConfigArgs...)
	wideArgs = append(wideArgs, prefix...)
	wideArgs = append(wideArgs, diffFlags...)
	wideArgs = append(wideArgs, "--function-context")
	wideArgs = append(wideArgs, args...)
	wide, werr := gitOutputCtx(ctx, wideArgs...)
	if werr != nil {
		return plain, 0, nil
	}
	merged, widened := widenSections(plain, wide, opts.MaxDiffBytes)
	return merged, widened, nil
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
