package gitctx

import (
	"context"
	"strings"

	"github.com/dshills/prism/internal/guideline"
)

// readGuidelines reads the repository's guidelines for files as they were
// before the change under review, so a change cannot loosen the rules it is
// reviewed by.
func readGuidelines(ctx context.Context, root, mode, rangeStr string, files []string) []guideline.Guideline {
	if root == "" || len(files) == 0 {
		return nil
	}
	paths := guideline.Candidates(files)
	return guideline.Select(paths, readBlobs(ctx, root, baseRevision(mode, rangeStr), paths, guideline.ReadLimit))
}

// baseRevision is the revision the change in a review starts from.
func baseRevision(mode, rangeStr string) string {
	switch mode {
	case "commit":
		return rangeStr + "~1"
	case "range":
		if tip, ok := parentRangeTip(rangeStr); ok && !strings.Contains(rangeStr, "..") {
			parent := ""
			if i := strings.LastIndex(rangeStr, "^-"); i > 0 {
				parent = rangeStr[i+2:]
			}
			return tip + "^" + parent
		}
		if base, _, ok := strings.Cut(rangeStr, ".."); ok && base == "" {
			return "HEAD"
		} else if base != "" {
			return base
		}
	}
	return "HEAD"
}
