// Package review contains the core types and engine for LLM-based code review.
//
// It defines the Finding, Report, and Severity types, assembles prompts for
// unified diffs and plain-file codebase sections, trims zero-value git plumbing
// right before LLM calls, parses and validates JSON responses (with local
// salvage and one model repair pass), and generates stable finding IDs as
// SHA-256 fingerprints of path, category, normalized evidence, and enclosing
// declaration.
//
// Diffs larger than chunkBytes (default 24 KB) and all codebase reviews are
// split into per-file chunks reviewed in parallel with bounded concurrency
// (8 for cloud providers, 16 for Ollama), sharing an invariant system prompt
// across chunks for provider prompt caching. Results are verified, filtered by
// inline prism:ignore directives and baselines, deduplicated, calibrated, and
// merged before being returned.
//
// Compare mode (compare.go) runs the same input against multiple provider/model
// pairs concurrently and classifies findings as consensus or model-unique using
// fuzzy title matching.
//
// Rules packs (rules.go) allow callers to override finding severities, specify
// focus areas, and declare required checks globally or per path glob.
package review
