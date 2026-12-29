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

1. **CLI** (`internal/cli/`) — Cobra-based command parsing. Subcommands: `review` (unstaged/staged/commit/range/snippet/codebase), `config` (init/set/show), `models` (list/doctor), `cache` (show/clear), `baseline` (add/remove/show), `findings` (confirm/dismiss/stats: verdicts that calibrate later findings, `internal/review/feedback.go`), `hook` (git pre-commit; `--agent` installs in Claude Code or Codex, which then run `hook run` on their events: `hook_agent.go`, with the session's decisions and the hook file editing in `internal/agenthook`; it must never exit 2, which blocks the agent), `github`, `eval` (compare models on the built-in corpus, `internal/eval`), `version`.
2. **Git Context** (`internal/gitctx/`) — Extracts diffs and tracked source files for all 6 review modes (`unstaged`, `staged`, `commit`, `range`, `snippet`, `codebase`), applies path include/exclude filters, leaves out files not worth reviewing (`autoexclude.go`: lockfiles, generated code by header, minified assets, snapshots, deletions, and in codebase mode files over 1 MB; listed in `DiffResult.Excluded`), adds the new files `git diff` leaves out when the working tree is reviewed (`untracked.go`), widens hunks with budgeted `FunctionContext`, and truncates at max-diff-bytes (tracking `TruncatedBytes` in codebase mode too). Uses single-call `GetRepoMeta`, single-open bounded `readSourceFile`, normalized git diff flags, `ls-files -z`, `ListCommitsCtx`, and context-scoped `WithRepo` (never `os.Chdir`).
3. **Secret Redaction** (`internal/redact/`) — Regex-based detection (anchored `secretPattern`, run only where `anchorAt` says a secret can start, so a new alternative needs a case there; `TestRedactInline_MatchesRegexpSearch` checks they agree) of API keys, JWTs, private keys, AWS patterns, GitHub/Slack/Anthropic/OpenAI (`sk-proj-`/`sk-svcacct-`) tokens, and Go `:=` assignments, plus a line-preserving PEM/PGP armor block scanner (handling commented, wrapped, escaped, and truncated blocks). `Privacy.RedactPaths` is actively enforced across diff, codebase, verification, and `confirmBlocking` by removing matching sections before LLM calls (recorded in `Coverage.Excluded` with reason `"redacted"`). `--no-redact` disables inline secret redaction only while keeping `redactPaths` active.
4. **Review Engine** (`internal/review/`, `internal/diffutil/`) — Contains core types (`Finding`, `Report`, `Severity`, etc.), prompt assembly (`engine.go`, `parse.go`, `codebase.go`), LLM response JSON parsing, local salvage + one repair pass on invalid responses, stable finding ID generation, verification (`verify.go`, `verify_compile.go`), and model-/provider-aware cache-read/write cost estimation (`usage.go`). Codebase mode formats tracked files as plain `=== FILE: <path> (lines 1-N) ===` sections rather than fake unified diffs. Automatically chunks diffs over `chunkBytes` (default 24 KB) into per-file chunks reviewed in parallel (bounded concurrency: 8 cloud / 16 Ollama), sharing one invariant `SystemPrompt` carrying the union of language guidance across all files (with XML-escaped `<file_list>` in `UserPrompt`) and trimming zero-value git plumbing right before LLM calls via `diffutil.CompactDiffForLLM`. Includes compare mode (`compare.go`) for multi-model review with fuzzy finding matching, and rules pack support (`rules.go`) for severity overrides, focus areas, and required checks.
5. **Providers & Rate Limiting** (`internal/providers/`, `internal/ratelimit/`) — Implements `Reviewer` interface for Anthropic, OpenAI, Google/Gemini, Wafer (`wafer.go`: the OpenAI client under its own name, `WAFER_API_KEY`/`WAFER_API_URL`), OpenRouter (`openrouter.go`: the same, `OPENROUTER_API_KEY`/`OPENROUTER_API_URL`; its reported `usage.cost` becomes the review's cost, `Usage.ReportedCostUSD`), and Ollama (`ollama.go`: wraps `*OpenAI` with local defaults). `KnownModels()` is the single catalog shared by CLI and `pkg/prism`. All providers share `doJSONRequest` (`http.go`, 32 MiB bounded body reads, shared `http.Transport`, 300s timeout for cloud/Ollama and 900s for OpenRouter/Wafer), retries via `retryWithBackoff` (retrying rate limits, 5xx, `droppedConnection`, and `brokenResponse`), and `WithRateLimitHook` to trigger coordinated 429 `Pause`/`PauseUntil` backoff on `internal/ratelimit`'s FIFO baton-passing waiter queue. `spent` sums every attempt's usage into the response. Prompt caching is enabled across providers: Anthropic (`>=1024` chars, tracking `Usage.CacheCreationInputTokens`), OpenRouter (`cache_control` content-part arrays for `anthropic/*` models), and OpenAI (`prompt_cache_key` on official endpoints). A request's `Output` asks for structured output in the provider's own mode: OpenAI/Wafer/OpenRouter/Ollama `response_format` (strict JSON schema), Anthropic `output_config.format` (JSON outputs), Gemini `responseSchema` (`schema.go`, skipping `thought: true` parts). `Effort` (`reasoningEffort`) is sent as Anthropic `output_config.effort`, OpenAI/Wafer/OpenRouter/Ollama `reasoning_effort`, Gemini 3+ `thinkingConfig.thinkingLevel`, or Gemini 2.5 `thinkingConfig.thinkingBudget` (capped to half of `maxOutputTokens`). An endpoint that refuses either field (400/422) is asked again without it and remembers the refusal (`sendOptional`); refused output caps are remembered via `outputcap.go` (`sendCapped`). Usage records whether each call reported a cost; a reported cost is used only when every call did (`Usage.CostComplete`).
6. **Output** (`internal/output/`) — Text (streamlined without Unicode dividers or destructive line-wrapping, renders `Finding.Calibration`, omits zero `git: 0ms`), JSON (compact single-line by default on non-TTY stdout via `--compact`, optional `--slim` for compact `discarded`/`suppressed`/`delta.resolved` summaries, `--verbose` to preserve indented full payloads), Markdown (PR-comment-friendly with collapsible sections), and strict SARIF v2.1.0 (non-nil `results`/`rules`, omits invalid `Region`, puts `suggestion`/`fix`/`calibration` in `result.properties`, honors `--compact` unless `--verbose`). All support `--out` file or stdout.
7. **Config** (`internal/config/`) — Merges config with precedence: CLI flags > env vars > config file > defaults. Uses `*bool` pointers for `CacheConfig.Enabled` and `PrivacyConfig.RedactSecrets` so explicit `false` overrides defaults cleanly. Supports `config init/set/show`; `config set` refuses to overwrite corrupt JSON config files.
8. **Cache** (`internal/cache/`) — File-based cache with SHA-256 hashed keys, TTL expiration (expired entries are pruned at most once a day), and stats. Writes entries atomically via temp file (`0600`) + rename inside a `0700` directory. Stores redacted review responses only. Cache dir: `$XDG_CACHE_HOME/prism`.

9. **Eval** (`internal/eval/`) — `prism eval` compares models on a corpus of seeded-bug changes and correct controls, embedded from `internal/eval/testdata/corpus` (`cases.json` plus each case's `before/` and `after/` trees; a Go case's `go.mod` is stored as `go.mod.txt`). Each case is committed in a scratch repository and reviewed with `review.Run` as `prism review commit HEAD` would be, with the cache, baseline, rules, fallback and severity floor off. A spec's checker (`Spec.Confirm`, `a:b+c:d`) is scored against the same reviews without it (`Result.Unchecked`). Cases are tiered (`tier`: easy; hard for subtle semantics, cross-file bugs and needles in large diffs; context for bugs only code outside the diff gives away, which `TestContextTier_RelatedCodeShowsWhatTheDiffDoesNot` checks related code shows). A finding catches a bug when it is near the bug's anchor line, or one of its `also` locations, and names one of its keywords (`score.go`); precision is the share of findings on buggy cases that caught one, with findings and bugs matched one to one (`Match.Hits`, `maxMatching`). A model whose API key is refused (`providers.IsAuthError`) in two cases with no review succeeding in between is stopped: its reviews in flight are cancelled and the rest reported as not run. Case repositories are built and reviewed through `gitctx.WithRepo`, which sets the repository and a clean git environment on the context instead of changing directory or the process environment. `TestCorpus` checks every case builds, adds its anchors and vets.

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
- `5` — incomplete review (part of the input was not reviewed; overridden to `0` with `--allow-incomplete`)

### Finding IDs

IDs are fingerprints of `path + category + normalized evidence + enclosing declaration` (`internal/review/fingerprint.go`). The declaration is the nearest line at or above the evidence that starts one (git's hunk-header rule), taken from the hunk or from the hunk header, so it does not depend on diff context size. The same issue keeps its ID when the model rewords the title or lines shift, and identical code in two functions gets two IDs. Two findings on the same code in the same declaration and category share an ID (deduplication matches ID + title + start line, so both are kept). Findings without evidence fall back to `path + title + start line`. SARIF emits the ID under `partialFingerprints["prismFindingId/v1"]`.

### Repository guidelines

`internal/guideline` picks `REVIEW.md` whole and the convention sections of `AGENTS.md`/`CLAUDE.md`, at the root and above the changed files. They are read from the revision the change starts from (`gitctx.baseRevision`; the PR's base through the API for `prism github`), never from the change itself. `Rules.with` carries them into the system prompt and the cache key (`internal/review/guidelines.go`), and second opinions see them too.

### Related code

With `relatedCode` (off by default), `internal/related` finds the declarations changed lines use and the users of changed declarations, by text search and per-language patterns (`declare.go`). `gitctx.ReviewedTree` searches and reads the tree the change leads to, `internal/review/relatedcode.go` puts up to 8 KB in each part's user prompt, and the text is part of the cache keys. Failing to find any never fails a review.

### Intent

`gitctx.DiffResult.Intent` is what was asked for (`--intent`, or the prompts of an agent hook's session). `checkIntent` (`internal/review/intent.go`), called by `FinalizeFindings`, puts the whole change and the request to the review model in one question (`asker`, `ask.go`, shared with the second opinions of `confirm`/`confirmBlocking`, `confirm.go`) and reports category `intent` findings: unmet requirements (no location; ID from the quoted requirement) and unrequested changes (verified like others). `CategoryIntent` is deliberately not in `knownCategories`, which is what ordinary reviews may report.

### Suppression

Every review path ends in `review.FinalizeFindings`: verify findings, drop those accepted by an inline `prism:ignore` comment (`internal/review/ignore.go`) or the repo's `.prism-baseline.json` (`internal/review/baseline.go`), then apply `maxFindings`. Suppressed findings go in `Report.Suppressed`, never in `Findings`, so they don't affect the exit code. The CLI keeps each repo's last report in the cache dir (`reports/`), so `prism baseline add <id>` can record what the ID was.

## Configuration

Config file location: `$XDG_CONFIG_HOME/prism/config.json`

Environment variables (all are in `docs/cli-and-config.md`): `PRISM_PROVIDER`, `PRISM_MODEL`, `PRISM_REASONING_EFFORT`, `PRISM_FAIL_ON`, `PRISM_FORMAT`, `PRISM_MAX_FINDINGS`, `PRISM_CONTEXT_LINES`. Provider keys: `ANTHROPIC_API_KEY`, `OPENAI_API_KEY`, `GEMINI_API_KEY`, `WAFER_API_KEY` (with `WAFER_API_URL`), `OPENROUTER_API_KEY` (with `OPENROUTER_API_URL`).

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
