// Package gitctx extracts diffs, tracked source files, and commit metadata
// from a git repository.
//
// It supports all six prism review modes — unstaged, staged, commit, range,
// snippet, and codebase — using normalized git invocations and context-scoped
// repository selection via [WithRepo] (without changing the process working
// directory). Results are filtered by include/exclude glob patterns,
// auto-exclusion rules, and budgeted function-context widening, and truncated
// to a configurable maximum byte size.
//
// [GetRepoMeta] retrieves repository metadata in a single git invocation, and
// [ListCommitsCtx] / [ListCommits] return the ordered commits in a revision
// range for per-commit review mode. [CommitOwn] is what one of them changed
// itself, which for a merge is only how it resolved conflicts.
package gitctx
