// Package redact removes secrets from diff and source content before it is
// sent to any LLM provider.
//
// Detection combines a line-preserving PEM/PGP armor block scanner (covering
// full, commented, wrapped, escaped, and truncated key blocks) with regex
// heuristics for common secret shapes: API keys, JWTs, AWS access key IDs and
// secret access keys, bearer tokens, database connection strings, Go short
// variable assignments (:=), and provider-specific tokens (Anthropic, OpenAI
// including sk-proj-/sk-svcacct-, GitHub, Slack). The regex runs only where a
// secret can start, which keeps redaction fast on large diffs.
//
// Path-based redaction is supported via [ShouldRedactPath] and enforced by the
// review engine so files matching configured privacy.redactPaths globs are
// omitted before LLM calls.
package redact
