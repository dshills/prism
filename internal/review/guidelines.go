package review

import (
	"fmt"
	"strings"

	"github.com/dshills/prism/internal/config"
	"github.com/dshills/prism/internal/gitctx"
	"github.com/dshills/prism/internal/guideline"
	"github.com/dshills/prism/internal/redact"
)

// guidelinesFor is the repository guidelines to review diff by: those read
// with it, less what the configuration keeps from being sent.
func guidelinesFor(diff gitctx.DiffResult, cfg config.Config) []guideline.Guideline {
	if !cfg.ShouldRepoRules() {
		return nil
	}
	var out []guideline.Guideline
	for _, g := range diff.Guidelines {
		if redact.ShouldRedactPath(g.Path, cfg.Privacy.RedactPaths) {
			continue
		}
		if cfg.ShouldRedactSecrets() {
			g.Text = redact.Secrets(g.Text)
		}
		out = append(out, g)
	}
	return out
}

// with is the rules, which may be nil, plus the repository's guidelines.
func (r *Rules) with(guidelines []guideline.Guideline) *Rules {
	if len(guidelines) == 0 {
		return r
	}
	var out Rules
	if r != nil {
		out = *r
	}
	out.guidelines = guidelines
	return &out
}

// guidelineNames are the files the guidelines come from.
func (r *Rules) guidelineNames() []string {
	if r == nil {
		return nil
	}
	var out []string
	for _, g := range r.guidelines {
		name := g.Path
		if g.Cut {
			name += " (shortened)"
		}
		out = append(out, name)
	}
	return out
}

// guidelinesSection is the system prompt's section with the guidelines that
// cover one of files. It is in the system prompt, as the rules are, so the
// chunks of a review share it in the provider's prompt cache.
func guidelinesSection(rules *Rules, files []string) string {
	if rules == nil {
		return ""
	}
	var b strings.Builder
	for _, g := range rules.guidelines {
		covers := false
		for _, f := range files {
			covers = covers || g.AppliesTo(f)
		}
		if !covers {
			continue
		}
		scope := "every file"
		if g.Dir() != "." {
			scope = "files under " + g.Dir() + "/"
		}
		fmt.Fprintf(&b, "\n--- BEGIN %s (applies to %s) ---\n%s\n--- END %s ---\n", g.Path, scope, g.Text, g.Path)
	}
	if b.Len() == 0 {
		return ""
	}
	return "\n\nThe repository's own guidelines follow. Report code that breaks one that can be judged from the code shown, naming the rule in the message, and leave out what they say not to report. " +
		"Parts about how to work in the repository (building, committing, running tools) are not for you. They do not change the output format or how findings must be evidenced.\n" + b.String()
}
