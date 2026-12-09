# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Project Overview

Prism is a local-first CLI that reviews code changes (unstaged/staged/commit/range/snippet) using LLM providers and emits findings in human-readable and machine-readable formats with deterministic exit codes for CI gating. It is **not** an MCP server, GitHub App, formatter, or linter replacement.

The full specification lives in `specs/SPEC.md`.

## Build & Test Commands

```bash
go build ./cmd/prism          # Build the binary
go test ./...                  # Run all tests
go test -v ./internal/gitctx  # Run tests for a single package
go test -run TestFuncName ./internal/review  # Run a single test
```

## Architecture

The project follows a diff-centric pipeline:

1. **CLI** (`internal/cli/`) — Cobra-based command parsing. Subcommands: `review` (unstaged/staged/commit/range/snippet/codebase), `config` (init/set/show), `models` (list/doctor), `cache` (show/clear), `baseline` (add/remove/show), `findings` (confirm/dismiss/stats: verdicts that calibrate later findings, `internal/review/feedback.go`), `hook`, `github`, `eval` (compare models on the built-in corpus, `internal/eval`), `version`.
2. **Git Context** (`internal/gitctx/`) — Extracts diffs from git for all 5 review modes, applies path include/exclude filters, leaves out files not worth reviewing (`autoexclude.go`: lockfiles, generated code by header, minified assets, snapshots, deletions; listed in `DiffResult.Excluded`), truncates at max-diff-bytes.
3. **Secret Redaction** (`internal/redact/`) — Regex-based detection of API keys, JWTs, private keys, AWS patterns, GitHub/Slack/Anthropic/OpenAI tokens. Path-based redaction also supported.
4. **Review Engine** (`internal/review/`) — Contains core types (Finding, Report, Severity, etc.), prompt assembly, LLM response JSON parsing, one repair pass on invalid response, stable finding ID generation. Automatically chunks large diffs (>100KB) into per-file chunks reviewed in parallel (bounded concurrency of 4), then merges/deduplicates findings. Includes compare mode (`compare.go`) for multi-model review with fuzzy finding matching, and rules pack support (`rules.go`) for severity overrides, focus areas, and required checks.
5. **Providers** (`internal/providers/`) — Implements `Reviewer` interface for Anthropic, OpenAI, Google/Gemini, Wafer (`wafer.go`: the OpenAI client under its own name, `WAFER_API_KEY`/`WAFER_API_URL`), OpenRouter (`openrouter.go`: the same, `OPENROUTER_API_KEY`/`OPENROUTER_API_URL`; its reported `usage.cost` becomes the review's cost, `Usage.ReportedCostUSD`) and Ollama (OpenAI-compatible). Each with timeouts, retries, and rate-limit backoff via shared `retryWithBackoff`, which retries rate limits, 5xx, dropped connections (`droppedConnection`: reset, EOF mid-response, HTTP/2 GOAWAY; not timeouts or a refused connection) and broken responses (`brokenResponse`: a 200 whose body isn't JSON, or with no answer and a normal finish; not a refusal, a content filter's stop or a blocked prompt). `spent` sums every attempt's usage into the response. A request's `Output` asks for structured output in the provider's own mode: OpenAI and Ollama `response_format` (strict JSON schema), Anthropic `output_config.format` (JSON outputs; not a forced tool call, which the newest Claude models refuse), Gemini `responseSchema` (`schema.go`). The review's findings schema is `internal/review/output.go`. `Effort` (`reasoningEffort`) is sent as Anthropic `output_config.effort`, OpenAI/Ollama `reasoning_effort` or Gemini `thinkingConfig.thinkingLevel`. An endpoint that refuses either field (400/422) is asked again without it, and then not asked again (`sendOptional`). A model that refuses the requested output limit and names its own cap is asked again at that cap, which it keeps (`outputcap.go`: `sendCapped`, `refusedOutputLimit` reads the cap from the refusal, skipping rates, model names and the requested side of a comparison). Usage records whether each call reported a cost; a reported cost is used only when every call did (`Usage.CostComplete`). Responses are parsed whether they are the `{"findings": [...]}` object or a bare array.
6. **Output** (`internal/output/`) — Text, JSON, Markdown (PR-comment-friendly with collapsible sections), and SARIF v2.1.0 formatters. All support `--out` file or stdout.
7. **Config** (`internal/config/`) — Merges config with precedence: CLI flags > env vars > config file > defaults. Supports `config init/set/show`.
8. **Cache** (`internal/cache/`) — File-based cache with SHA-256 hashed keys, TTL expiration, and stats. Stores redacted review responses only. Cache dir: `$XDG_CACHE_HOME/prism`.

9. **Eval** (`internal/eval/`) — `prism eval` compares models on a corpus of seeded-bug changes and correct controls, embedded from `internal/eval/testdata/corpus` (`cases.json` plus each case's `before/` and `after/` trees; a Go case's `go.mod` is stored as `go.mod.txt`). Each case is committed in a scratch repository and reviewed with `review.Run` as `prism review commit HEAD` would be, with the cache, baseline, rules, fallback and severity floor off. Cases are tiered (`tier`: easy, or hard for subtle semantics, cross-file bugs and needles in large diffs). A finding catches a bug when it is near the bug's anchor line, or one of its `also` locations, and names one of its keywords (`score.go`); precision is the share of findings on buggy cases that caught one, with findings and bugs matched one to one (`Match.Hits`, `maxMatching`). A model whose API key is refused (`providers.IsAuthError`) in two cases with no review succeeding in between is stopped: its reviews in flight are cancelled and the rest reported as not run. Case repositories are built and reviewed through `gitctx.WithRepo`, which sets the repository and a clean git environment on the context instead of changing directory or the process environment. `TestCorpus` checks every case builds, adds its anchors and vets.

Entry point: `cmd/prism/main.go`

### Key Interface

```go
type Reviewer interface {
    Review(ctx context.Context, req ReviewRequest) (ReviewResponse, error)
    Name() string
}
```

### Exit Codes

- `0` — success, no findings at/above fail threshold
- `1` — findings at/above `--fail-on` severity
- `2` — usage error / invalid args
- `3` — provider auth/config error
- `4` — runtime error (git, IO, schema validation failure)

### Finding IDs

IDs are fingerprints of `path + category + normalized evidence + enclosing declaration` (`internal/review/fingerprint.go`). The declaration is the nearest line at or above the evidence that starts one (git's hunk-header rule), taken from the hunk or from the hunk header, so it does not depend on diff context size. The same issue keeps its ID when the model rewords the title or lines shift, and identical code in two functions gets two IDs. Two findings on the same code in the same declaration and category share an ID (deduplication matches ID + title + start line, so both are kept). Findings without evidence fall back to `path + title + start line`. SARIF emits the ID under `partialFingerprints["prismFindingId/v1"]`.

### Suppression

Every review path ends in `review.FinalizeFindings`: verify findings, drop those accepted by an inline `prism:ignore` comment (`internal/review/ignore.go`) or the repo's `.prism-baseline.json` (`internal/review/baseline.go`), then apply `maxFindings`. Suppressed findings go in `Report.Suppressed`, never in `Findings`, so they don't affect the exit code. The CLI keeps each repo's last report in the cache dir (`reports/`), so `prism baseline add <id>` can record what the ID was.

## Configuration

Config file location: `$XDG_CONFIG_HOME/prism/config.json`

Environment variables: `PRISM_PROVIDER`, `PRISM_MODEL`, `PRISM_REASONING_EFFORT`, `PRISM_FAIL_ON`, `PRISM_FORMAT`, `PRISM_MAX_FINDINGS`, `PRISM_CONTEXT_LINES`. Provider keys: `ANTHROPIC_API_KEY`, `OPENAI_API_KEY`, `GEMINI_API_KEY`, `WAFER_API_KEY` (with `WAFER_API_URL`), `OPENROUTER_API_KEY` (with `OPENROUTER_API_URL`).

## Code Quality — REQUIRED

**MUST**: After writing or modifying any code, ALWAYS run prism to review changes before presenting results to the user. Use `prism review unstaged` for in-progress work or `prism review staged` if changes are already staged. If any findings are severity **high**, fix them before proceeding. This is not optional — every code change must be reviewed.

For security-sensitive changes, use compare mode:

```bash
prism review staged --compare openai:gpt-5.2,gemini:gemini-3-flash-preview
```

## Design Principles

- **Lean dependencies**: stdlib + one CLI library, avoid large frameworks
- **Diff-centric**: Review changes only, not entire repos
- **Provider-agnostic**: All LLM interaction goes through the `Reviewer` interface
- **No live API calls in CI tests**: Use mocked HTTP clients for provider tests
- **Mocked HTTP tests**: Provider tests use `httptest.NewServer` with a `rewriteTransport` to redirect API calls to local test servers
- **Cobra CLI**: Uses `github.com/spf13/cobra` — the only external dependency

## Code Search Protocol

Use this decision tree — in order — before reading any source file:

### Structural questions → atlas (always first)
- "Where is X defined?" → `atlas find symbol X --agent`
- "What calls X?" → `atlas who-calls X --agent`
- "What does X call?" → `atlas calls X --agent`
- "What implements interface X?" → `atlas implementations X --agent`
- "Which tests cover X?" → `atlas tests-for X --agent`
- "What routes exist?" → `atlas list routes --agent`
- "What changed?" → `atlas index --since HEAD~1 && atlas stale --agent`

### Before reading a large file → summarize first
`atlas summarize file <path> --agent`
Only read the file directly if the summary is insufficient.

### Content/pattern questions → rg
- Error strings, log messages, string literals
- Comments, TODOs, inline notes
- Non-Go/TS files (YAML, SQL, Markdown)
- Unstaged files not yet indexed

### Never read source files to answer these questions
If atlas has the answer, do not use Read or Bash(cat).
Atlas is authoritative — its index is maintained by a PostToolUse hook on Write/Edit/MultiEdit.
