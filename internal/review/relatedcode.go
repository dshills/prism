package review

import (
	"context"
	"fmt"
	"strings"

	"github.com/dshills/prism/internal/config"
	"github.com/dshills/prism/internal/gitctx"
	"github.com/dshills/prism/internal/redact"
	"github.com/dshills/prism/internal/related"
)

// relatedCodeBytes is the most related code sent with one part of a review.
const relatedCodeBytes = 8 << 10

// relatedCode is the related-code section of each part's prompt ("" for
// none), and how many excerpts they hold. It is a help to the reviewer: when
// it cannot be had, the review goes on without it.
func relatedCode(ctx context.Context, diff gitctx.DiffResult, parts []string, cfg config.Config) (sections []string, excerpts int) {
	sections = make([]string, len(parts))
	if !cfg.ShouldRelatedCode() {
		return sections, 0
	}
	tree, ok := gitctx.ReviewedTree(ctx, diff)
	if !ok {
		return sections, 0
	}
	allow := func(path string) bool {
		return !redact.ShouldRedactPath(path, cfg.Privacy.RedactPaths) && !gitctx.MatchesAny(path, cfg.Exclude)
	}
	found, err := related.Find(tree, parts, allow, relatedCodeBytes)
	if err != nil {
		return sections, 0
	}
	for i, list := range found {
		excerpts += len(list)
		sections[i] = relatedSection(list, cfg)
	}
	return sections, excerpts
}

func relatedSection(list []related.Excerpt, cfg config.Config) string {
	if len(list) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n--- BEGIN RELATED CODE ---\n" +
		"Code from elsewhere in the repository, as it is with this change made: what the changed lines use, and what uses the changed code. It is for reference only. " +
		"Do not review it, and do not quote it as evidence. When it shows that a changed line is wrong, or that the change breaks its users, report that on the changed line.\n")
	for _, e := range list {
		fmt.Fprintf(&b, "\n%s, lines %d-%d (%s):\n%s\n", sanitizeInventoryPath(e.Path), e.Start, e.End, e.Why, e.Code)
	}
	b.WriteString("--- END RELATED CODE ---\n")
	if cfg.ShouldRedactSecrets() {
		return redact.Secrets(b.String())
	}
	return b.String()
}
