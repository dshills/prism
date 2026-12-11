// Package github provides a minimal GitHub REST API client for fetching
// pull-request diffs and posting prism findings as pull-request review
// comments.
//
// It detects the target repository from the local git remote (unless overridden
// with --owner and --repo) and authenticates with the GITHUB_TOKEN environment
// variable. Findings on lines present in the PR diff are posted inline; other
// findings are included in the review summary body.
package github
