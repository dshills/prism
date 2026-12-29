# Review Pipeline, Formats & Privacy

Back to [README](../README.md).

## Large Diff Chunking & Prompt Caching

Diffs over `chunkBytes` (default 24 KB) are split into chunks of whole files, directories kept together, and reviewed with bounded parallel LLM calls. Every chunk shares one invariant system prompt (carrying the union of language guidance across the review) so providers can cache it across chunks, while each chunk's user prompt lists the other files (counted by directory past 30 files) so the model does not report them as missing.

Per-chunk results are cached in a file-based cache (`$XDG_CACHE_HOME/prism`) keyed by SHA-256 hashes with configurable TTL, so re-reviewing after a small edit sends only the chunks that changed. Expired entries are removed about once a day, and `prism cache clear` removes them all.

## Codebase Mode

```bash
prism review codebase
prism review codebase --paths "**/*.go" --max-findings-per-file 5
prism review codebase --exclude "**/*_test.go" --fail-on high
```

Codebase mode reads all git-tracked, non-binary source files and sends them as plain file sections (`=== FILE: <path> (lines 1-N) ===`) rather than synthetic unified diffs. It always uses chunked review with bounded concurrency, and tracks any truncation against `--max-diff-bytes`. Use `--paths` and `--exclude` to scope the review, and `--max-findings-per-file` to cap findings per file (default: 10). Run in a subdirectory, it reviews the files below it. Symlinks aren't followed, and files over 1 MB are left out and listed in `coverage.excluded`.

## Multi-Model Compare

```bash
prism review unstaged --compare anthropic:claude-sonnet-4-6,openai:gpt-5.2
```

Compare mode reports consensus findings (flagged by 2+ models) and unique findings per model.

Each model runs through the same pipeline as a single-model review, concurrently: chunking, the per-chunk cache, repair, splitting after a cut-off response, its provider's rate limits, and token reporting. Coverage combines them, with chunks, calls and cache use summed and tokens listed per model. A model that fails is left out as a coverage skip (exit 5) while the others' findings stand; an auth failure, a malformed spec, or every model failing fails the run. The `fallback` setting doesn't apply, since each model is named.

## Function Context

A plain diff shows three lines around each change, not the function it's in. The model can't see the signature, the receiver or the variables in scope, and that's where many false positives ("err is not checked", "x may be nil") and missed bugs come from. Prism widens each hunk to its whole enclosing function (`git diff --function-context`). It does this file by file, keeping a file's plain hunks when widening would grow it more than 3× or 4 KB beyond the plain diff, whichever allows more, so one change inside a very long function can't bloat the review. `coverage.widenedFiles` counts the widened files.

It costs input tokens: on this repository's recent history the diffs grow about 1.4× (unlimited widening would be 1.6×). Turn it off with `functionContext: false` or `--no-function-context`. It applies to `unstaged`, `staged`, `commit` and `range`; snippets and codebase reviews already show whole files.

## Related Code

Some bugs can't be seen in the change: it passes dollars to a function that takes cents, or returns something its callers don't handle. `--related-code` (or `relatedCode: true`) looks up the names in the changed lines and adds excerpts from the rest of the repository to the prompt:

- **Users of a changed signature**, a few lines around each use.
- **Definitions of what the change uses**, with their comments. A field is shown with its struct.
- **Users of a function whose body changed**, if there is room.

Each part of the review gets at most 8 KB, for reference only: findings are still about changed lines. Names are found by text search (`git grep`) and simple per-language patterns, not a compiler, so a name defined in many places is left out unless its package or module settles it. It covers Go, Python, JavaScript/TypeScript, Rust, Java, C/C++ and the like.

The code comes from the tree the change leads to: the commit reviewed, the index for `staged`, or the working tree. `exclude`, `privacy.redactPaths` and secret redaction apply to it, and `--paths` doesn't, since the point is to look outside the change. A cached review is replayed only while its related code is the same. `coverage.relatedExcerpts` counts the excerpts.

It is off by default because it costs input tokens, and what it does for accuracy hasn't been measured with paid runs yet. `prism eval --related-code` measures it. Snippets, codebase reviews and `prism github` don't use it.

## Language Guidance

A generic review prompt misses language-specific bugs and flags idioms that aren't bugs. The system prompt adds guidance for the languages of the reviewed files: Go, Python, JavaScript/TypeScript, Rust, Java, C/C++, Shell and SQL. In multi-chunk reviews, every chunk shares one invariant system prompt carrying the union of language guidance across all files so provider prompt caches hit across chunks.

- **What it covers:** the mistakes reviews tend to miss in that language (Go `defer` in loops, Python mutable defaults, unawaited promises, `unwrap` on input). It also has a "do not report" list of the language's common false positives, such as unchecked writes to a `bytes.Buffer` and style a formatter or linter enforces.
- **Order:** sections come in a fixed order, so the same languages always give the same prompt, and any change to the guidance is a cache miss.

## New Files

`git diff` says nothing about files git does not track yet, so `prism review unstaged` (and `range` with a lone revision, such as `prism review range HEAD`) adds them itself. Files that `.gitignore` covers stay out, as do binary files, symlinks and files over 1 MB, and the same path filters, exclusions, redaction and size limit apply. When everything together is over `maxDiffBytes`, the tracked changes are kept and the new files are cut first. `coverage.untrackedFiles` counts them. Turn it off with `untracked: false` or `--no-untracked`.

## Files Left Out

Besides your own `exclude` patterns, prism leaves out content a model has nothing useful to say about:

- **Lockfiles:** `go.sum`, `package-lock.json`, `yarn.lock`, `pnpm-lock.yaml`, `Cargo.lock`, `poetry.lock` and the like.
- **Generated code:** recognized by its header comment (Go's `// Code generated … DO NOT EDIT.`, or `@generated`). For an edit deep inside a file, prism reads the header from the working tree, the index or the reviewed commit, with one `git cat-file` for all files.
- **Minified assets and source maps** (`*.min.js`, `*.min.css`, `*.js.map`), and **test snapshots** (`*.snap`, `__snapshots__/`).
- **Sections with nothing to review:** deleted files, whose findings couldn't be verified against any new code anyway, plus renames and mode changes without edits, and binary files.

Each file left out is listed in `coverage.excluded` with its reason, and in the text footer (`Excluded 3 files not worth reviewing: go.sum (lockfile), …`). Leaving them out is policy, not a gap, so it doesn't make the review incomplete. To review them anyway, set `autoExclude: false` or pass `--no-auto-exclude`. Files matching `privacy.redactPaths` are also omitted before any LLM call and listed in `coverage.excluded` with reason `redacted` (unaffected by `--no-auto-exclude` or `--no-redact`).

## Checking Against What Was Asked

`--intent` also checks the change against what was asked for: a spec, a plan, an issue, or the commits' or pull request's own description.

```bash
prism review staged --intent plan.md
gh issue view 42 | prism review range origin/main..HEAD --intent -
prism review range origin/main..HEAD --intent commits
prism github 42 --intent pr
```

One extra model call sees the request and the whole change, and reports two kinds of findings under the category `intent`:

- **Requirements not met**, `high` when something clearly asked for is missing or done differently. Each quotes the request; one whose quote is not in it is dropped. These findings are in no file: `locations` is empty, and text output says `(whole change)`. GitHub code scanning does not take SARIF results without a location.
- **Changes nobody asked for**, at most `medium`, located by quoted code and verified like any other finding.

They have stable IDs, count toward `--fail-on`, and can be accepted with the baseline (or `prism:ignore intent` for code). `--confirm` and `--confirm-blocking` do not apply to them. `coverage.intent` records the check. If the check fails, the review stands but is reported as incomplete. When the diff was cut at `maxDiffBytes` or `redactPaths` left part of it out, requirements are not judged, since the missing part may meet them.

The request is at most 64 KB, is redacted like the diff, and is sent to the same model. The check does not apply to `codebase` reviews or `--per-commit`.

## Finding Verification

Models sometimes quote code that isn't there, or claim that working code doesn't compile. Before reporting findings, prism checks each one:

- **Evidence:** the file a finding names, and the code it quotes, must be in the reviewed input. A finding that fails this is discarded, and one whose line numbers are off is moved to the right lines and tagged `location-corrected`.
- **Go compile claims:** a finding that says Go code doesn't compile is checked with `go vet`, when the reviewed code is what's in the working tree. It is discarded when vet passes. When vet fails, it is kept and tagged `vet-failed`.
- **Fixes:** a `fix` that can't be applied as an exact edit is removed, and the finding is kept.

A finding that can't be checked is kept and tagged `unverified`. Every discarded finding is listed with its reason under `discarded` in JSON, and discarded findings don't count toward `--fail-on`. Turn verification off with `verifyFindings: false` or `--no-verify-findings`.

## Output Formats

```bash
prism review staged --format text       # Streamlined terminal output (default)
prism review staged --format json       # Structured JSON report
prism review staged --format markdown   # PR-comment-friendly with collapsible sections
prism review staged --format sarif      # SARIF v2.1.0 for CI tooling
```

Compact and agent-friendly JSON/SARIF controls:
```bash
prism review staged --format json --compact   # Single-line JSON (auto-enabled on non-TTY stdout)
prism review staged --format json --slim      # Slim discarded/suppressed/resolved metadata entries
prism review staged --format json --verbose   # Force indented JSON/SARIF with full payloads
```

- All four formats carry AI provenance (provider/model per finding plus a top-level `_provenance` list) so downstream dashboards can distinguish AI findings from deterministic-analyzer output.
- When `--format json` writes to a non-TTY stdout (pipes, scripts, AI agents), Prism emits compact single-line JSON automatically unless `--verbose` is passed.
- SARIF v2.1.0 output always includes valid `results` and `rules` arrays, omits invalid line regions, and stores `suggestion`, `fix`, and `calibration` in `result.properties`.
- Pass `--out <path>` to write any format to a file instead of stdout.

## Finding Categories & Schema

Reviews categorize findings as: `bug`, `security`, `performance`, `correctness`, `style`, `maintainability`, `testing`, `docs`.

Each finding includes:
- **Severity**: `high`, `medium`, or `low`
- **Confidence**: 0.0 to 1.0 estimate
- **Locations**: file path, line range, and optional code snippet
- **Suggestion**: actionable fix, often with code
- **Fix** (optional): `{"before", "after"}`, a replacement an agent can apply as an exact string edit. `before` is checked to occur exactly once in the whole file (whitespace included, against the real code). A fix that doesn't, or that can't be checked because the file isn't available (a GitHub PR review), is removed and the finding is tagged `fix-dropped`.
- **Stable ID**: SHA-256 fingerprint of path + category + quoted evidence + the declaration (for Go, the `func` or `type` line) it sits in. The same issue keeps its ID when the model rewords the title or the code moves, and the same code in two functions gets two IDs. Also emitted in SARIF as `partialFingerprints`. Findings without evidence fall back to path + title + start line.

## Privacy & Security

- **Secret redaction is on by default.** API keys, JWTs, PEM/PGP private-key blocks (including commented, wrapped, escaped, and truncated blocks), bearer tokens, database connection strings, Go `:=` secret assignments, and provider tokens (including OpenAI `sk-proj-`/`sk-svcacct-`) are replaced with `[REDACTED]` before being sent to any LLM provider.
- **Path-based redaction**: files matching `privacy.redactPaths` globs (e.g., `.env`, `*secrets*`) are omitted before anything is sent to a provider (across diff, codebase, verification, and `--confirm-blocking` paths) and recorded in `coverage.excluded` with reason `redacted`.
- **Cache stores only redacted payloads** with SHA-256 hashed keys, written atomically with `0600` permissions inside a `0700` directory.
- Use `--no-redact` to disable inline secret redaction (prints a warning to stderr); `privacy.redactPaths` enforcement stays active.
