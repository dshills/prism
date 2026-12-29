# CLI Reference & Configuration

Back to [README](../README.md).

## Commands

| Command | Description |
|---------|-------------|
| `prism review unstaged` | Review working tree changes, including new files git does not track yet |
| `prism review staged` | Review staged changes |
| `prism review commit <sha>` | Review a specific commit |
| `prism review range <A..B>` | Review a revision range. A lone revision is compared with the working tree, so `prism review range HEAD` reviews everything not yet committed |
| `prism review snippet` | Review code from stdin |
| `prism review codebase` | Review all tracked files in the repository |
| `prism config init` | Create default config file |
| `prism config set <key> <value>` | Set a config value |
| `prism config show` | Show effective configuration |
| `prism models list` | List known providers and models |
| `prism models doctor` | Validate provider credentials (`--provider` checks another provider, with its default model) |
| `prism cache show` | Show cache statistics |
| `prism cache clear` | Clear cached results |
| `prism baseline add <id>...` | Accept findings so reviews stop reporting them (`--reason`, `--force`) |
| `prism baseline remove <id>...` | Stop accepting findings |
| `prism baseline show` | List accepted findings (`--json`) |
| `prism findings confirm <id>...` | Record findings as real problems (alias `accept`; `--reason`) |
| `prism findings dismiss <id>...` | Record findings as false positives (`--reason`) |
| `prism findings stats` | Show confirm rates by category |
| `prism github <pr>` | Review a pull request and post the findings as a PR review (`--dry-run`) |
| `prism github post-comments` | Post an existing report as a PR review (`--pr`, `--report`, `--ids`, `--skip-ids`) |
| `prism eval` | Compare models on the built-in corpus of seeded bugs (`--models`, `--efforts`, `--runs`, `--dry-run`, `--list-cases`); see [Choosing a Model](eval.md) |
| `prism hook install` | Install git pre-commit hook, where git looks for it (`core.hooksPath` included; `--fail-on`, `--format`, `--max-findings`) |
| `prism hook uninstall` | Remove git pre-commit hook |
| `prism hook install --agent claude\|codex` | Review each change when the coding agent finishes (`--scope`, `--fail-on`); `hook uninstall --agent` removes it. See [Coding Agent Hooks](#coding-agent-hooks) |
| `prism version` | Print version |

## Review Flags

All review subcommands (and `prism github`) accept these flags:

| Flag | Description | Default |
|------|-------------|---------|
| `--provider` | LLM provider (`anthropic`, `openai`, `gemini`, `wafer`, `openrouter`, `ollama`) | `anthropic` |
| `--model` | Model name | `claude-sonnet-4-6` |
| `--compare` | Compare mode: comma-separated `provider:model` pairs, at least two | |
| `--format` | Output format (`text`, `json`, `markdown`, `sarif`) | `text` |
| `--compact` | Emit compact single-line JSON/SARIF (auto-enabled for JSON on non-TTY stdout) | `false` |
| `--slim` | Slim `discarded`, `suppressed`, and `delta.resolved` JSON entries to compact summaries | `false` |
| `--verbose` | Emit indented JSON/SARIF with full finding payloads (overrides `--compact` and `--slim`) | `false` |
| `--out` | Output file path. Checked before the review starts, so a path that can't be written to costs nothing | stdout |
| `--fail-on` | Fail threshold (`none`, `low`, `medium`, `high`) | `none` |
| `--min-severity` | Lowest severity to report (`none`, `low`, `medium`, `high`). The model is told not to write anything below it, which saves output tokens, and anything below it is dropped. Agents usually set it to their `--fail-on` | `none` |
| `--confirm` | `provider:model` asked for a second opinion on every finding, up to 50 a review, most severe first. It drops the findings that are wrong, and also those that are true but not worth fixing, such as a nil argument nobody passes. Otherwise like `--confirm-blocking`, whose place it takes. `prism eval --confirm` measures what a checker removes and what it costs | |
| `--confirm-blocking` | `provider:model` asked for a second opinion on each finding at or above `--fail-on`. Refuted findings move to `discarded` with the checker's reason, and a failed check keeps its finding. Up to 20 checks a review, verdicts cached; `coverage.confirm` reports them | |
| `--intent` | Also check the change against what was asked for: a file, `-` for stdin, `commits` (commit and range reviews) or `pr` (`prism github`). See [Checking Against What Was Asked](review-pipeline.md#checking-against-what-was-asked) |
| `--reasoning-effort` | How hard a reasoning model thinks before it answers (`none`, `minimal`, `low`, `medium`, `high`, `xhigh`, `max`), sent as Anthropic `output_config.effort`, OpenAI/Wafer/OpenRouter/Ollama `reasoning_effort`, Gemini 3+ `thinkingLevel`, or Gemini 2.5 `thinkingBudget`. A level the model refuses is dropped for that review. Lower effort is faster and uses fewer tokens | model's default |
| `--max-findings` | Maximum number of findings. A chunked review asks each chunk for twice its even share (at least 10), not the whole limit | `50` |
| `--context-lines` | Context lines in diff | `3` |
| `--max-diff-bytes` | Maximum diff size in bytes | `500000` |
| `--chunk-bytes` | Target size of each review chunk a larger diff is split into | `24000` |
| `--paths` | Include file path globs (comma-separated). In `--paths`, `--exclude` and `privacy.redactPaths` alike: `**` matches any number of directories, a pattern without a slash (`*.md`) matches the file name in any directory, a directory (`internal/review`, `vendor/`) matches everything in it, and a pattern with a slash is anchored at the repository root (`**/vendor/` for any depth) | `**/*` |
| `--exclude` | Exclude file path globs (comma-separated) | `vendor/**`, `**/*.gen.go`, `**/dist/**` |
| `--rules` | Rules file path | |
| `--no-function-context` | Keep plain hunks instead of widening them to their enclosing functions | `false` |
| `--no-related-code` | Do not show the model [code from elsewhere in the repository](review-pipeline.md#related-code) that the change uses, or that uses it | `false` |
| `--no-untracked` | Leave out new files git does not track yet when reviewing the working tree | `false` |
| `--no-repo-rules` | Do not give the reviewer [the repository's own guidelines](rules-and-triage.md#the-repositorys-own-guidelines) | `false` |
| `--no-auto-exclude` | Review lockfiles, generated code, minified assets, snapshots and deletions too | `false` |
| `--no-verify-findings` | Report findings without [checking them against the code](review-pipeline.md#finding-verification) | `false` |
| `--since` | Compare with an earlier review: a prism JSON report, a SARIF log, or `last` (this repo's last review) | |
| `--only-new` | With `--since`, report only new findings; they alone decide the exit code | `false` |
| `--fallback` | `provider:model` to review with when the primary provider fails (auth, retries exhausted, unreachable) | |
| `--baseline` | Baseline of accepted findings; `none` reports them all | `.prism-baseline.json` at the repo root |
| `--allow-incomplete` | Exit 0 even when part of the input wasn't reviewed (otherwise exit 5) | `false` |
| `--no-redact` | Disable inline secret redaction (prints warning; `privacy.redactPaths` still applies) | `false` |

### Invalid Settings

A setting prism can't use fails the run with exit 2 before any model is called, wherever it was set: an unknown `format`, `failOn`, `minSeverity` or `reasoningEffort`, a `--compare` with fewer than two models, or an `--out` that can't be written to. A rules file or baseline that can't be used also fails before any model is called, with exit 4.

### Pre-Commit Hook

`prism hook install` adds a section to the repository's pre-commit hook, keeping what the hook already does, and `prism hook uninstall` removes only that section. The hook runs `prism review staged --fail-on high --format text --max-findings 10`; the flags of `hook install` change those three. A commit is blocked only by findings (exit 1). When the review itself fails, the hook prints a warning and lets the commit through.

### Coding Agent Hooks

`prism hook install --agent claude` (or `codex`) makes prism review each change when the coding agent says it is finished, before you look at it. Findings at or above `--fail-on` (default `high`) send the agent back to work with the finding's text.

| Flag | Meaning |
|------|---------|
| `--agent claude\|codex` | The agent to install in |
| `--scope project` (default) | `.claude/settings.json` or `.codex/hooks.json`, shared through the repository. Does nothing for people without prism |
| `--scope local` | `.claude/settings.local.json` (Claude Code only) |
| `--scope user` | `~/.claude/settings.json` or `~/.codex/hooks.json`, for every project |
| `--fail-on` | `low`, `medium` or `high` |

The rest of the file is kept, and `prism hook uninstall --agent …` removes only prism's entries. Codex runs a new hook only after you trust it with `/hooks`.

What is reviewed is everything since the session began, or since all of it was last committed and reviewed clean: commits, uncommitted changes and new files, including edits you make meanwhile. A turn that changes nothing costs nothing. Each finding is raised once per session: the agent fixes it or says why it is wrong, and you are told what stayed open. The agent is sent back at most three times in a row (`--max-rounds` of `prism hook run`, the command the agent runs). The change is also checked against your prompts of the session ([`--intent`](review-pipeline.md#checking-against-what-was-asked)). For that the prompts, with secrets redacted, are kept in prism's cache directory and sent to the review model. `prism hook install --agent … --no-intent` turns this off.

When a review fails or takes over nine minutes (`--timeout`), the agent finishes as usual and you see why the change was not reviewed.

### Mode-Specific Flags

**Commit (`prism review commit <sha>`):**

| Flag | Description | Default |
|------|-------------|---------|
| `--parent` | Override parent SHA (for merge commits) | |

**Range (`prism review range <A..B>`):**

| Flag | Description | Default |
|------|-------------|---------|
| `--merge-base` | Use merge base for branch comparisons | `true` |
| `--per-commit` | Review each commit on its own and combine the findings. Up to 4 commits are reviewed at once, sharing one rate limit, so the provider sees no more traffic than one review. A merge commit is reviewed for how it resolved conflicts, not for the branch it merged | `false` |

**Snippet (`prism review snippet`):**

| Flag | Description | Default |
|------|-------------|---------|
| `--path` | File path for language detection | |
| `--lang` | Language hint | |
| `--base` | Base file to diff against | |

**Codebase (`prism review codebase`):**

| Flag | Description | Default |
|------|-------------|---------|
| `--max-findings-per-file` | Maximum findings per file | `10` |

## Configuration

### Precedence

1. CLI flags (highest)
2. Environment variables
3. Config file
4. Defaults (lowest)

### Config File

Location: `$XDG_CONFIG_HOME/prism/config.json` when that variable is set. Otherwise `~/.config/prism/config.json` on Linux, `~/Library/Application Support/prism/config.json` on macOS, and `%APPDATA%\prism\config.json` on Windows.

Create a default config:
```bash
prism config init
```

`prism config set` takes `provider`, `model`, `format`, `failOn`, `minSeverity`, `confirm`, `confirmBlocking`, `reasoningEffort`, `maxFindings`, `contextLines`, `maxDiffBytes`, `chunkBytes`, `functionContext`, `relatedCode`, `autoExclude`, `untracked`, `repoRules`, `verifyFindings`, `rulesFile`, `baselineFile` and `fallback`. Edit the file for the others, including lists and everything under `prices`, `cache` and `privacy`.

Example `config.json`:
```json
{
  "provider": "anthropic",
  "model": "claude-sonnet-4-6",
  "compare": [],
  "format": "text",
  "failOn": "none",
  "minSeverity": "none",
  "reasoningEffort": "",
  "confirm": "",
  "confirmBlocking": "",
  "maxFindings": 50,
  "contextLines": 3,
  "include": ["**/*"],
  "exclude": ["vendor/**", "**/*.gen.go", "**/dist/**"],
  "maxDiffBytes": 500000,
  "chunkBytes": 24000,
  "maxConcurrency": 0,
  "rateLimitRpm": 0,
  "rulesFile": "",
  "baselineFile": "",
  "fallback": "",
  "autoExclude": true,
  "untracked": true,
  "repoRules": true,
  "functionContext": true,
  "relatedCode": true,
  "verifyFindings": true,
  "prices": {},
  "cache": {
    "enabled": true,
    "dir": "",
    "ttlSeconds": 86400
  },
  "privacy": {
    "redactSecrets": true,
    "redactPaths": ["**/.env", "**/*secrets*"]
  }
}
```

### Environment Variables

| Variable | Maps to |
|----------|---------|
| `PRISM_PROVIDER` | `provider` |
| `PRISM_MODEL` | `model` |
| `PRISM_FAIL_ON` | `failOn` |
| `PRISM_MIN_SEVERITY` | `minSeverity` |
| `PRISM_REASONING_EFFORT` | `reasoningEffort` |
| `PRISM_CONFIRM` | `confirm` |
| `PRISM_CONFIRM_BLOCKING` | `confirmBlocking` |
| `PRISM_FORMAT` | `format` |
| `PRISM_MAX_FINDINGS` | `maxFindings` |
| `PRISM_CONTEXT_LINES` | `contextLines` |
| `PRISM_CHUNK_BYTES` | `chunkBytes` — target size of each review chunk (default 24000). One prompt carrying a large diff gets a shallow review, so keep this small |
| `PRISM_MAX_CONCURRENCY` | `maxConcurrency` — parallel LLM calls per review (0 = provider default) |
| `PRISM_RATE_LIMIT_RPM` | `rateLimitRpm` — requests per minute cap (0 = provider default) |
| `PRISM_FUNCTION_CONTEXT` | `functionContext` — widen hunks to their enclosing functions (default true) |
| `PRISM_RELATED_CODE` | `relatedCode` — show the model code the change uses or that uses it (default true) |
| `PRISM_VERIFY_FINDINGS` | `verifyFindings` — check findings against the code before reporting them (default true) |
| `PRISM_UNTRACKED` | `untracked` — review new files git does not track yet with the working tree (default true) |
| `PRISM_REPO_RULES` | `repoRules` |
| `PRISM_AUTO_EXCLUDE` | `autoExclude` — leave out files not worth reviewing (default true) |
| `PRISM_FALLBACK` | `fallback` — `provider:model` used when the primary provider fails |
| `PRISM_BASELINE_FILE` | `baselineFile` — baseline path, relative to the repo root (`none` turns it off) |
| `ANTHROPIC_API_KEY` | Anthropic provider |
| `OPENAI_API_KEY` | OpenAI provider |
| `GEMINI_API_KEY` | Gemini provider |
| `WAFER_API_KEY` | Wafer provider |
| `WAFER_API_URL` | Wafer API base URL (default `https://pass.wafer.ai/v1`) |
| `OPENROUTER_API_KEY` | OpenRouter provider |
| `OPENROUTER_API_URL` | OpenRouter API base URL (default `https://openrouter.ai/api/v1`) |
| `OLLAMA_HOST` | Custom Ollama endpoint: a URL, or an address as Ollama itself takes it, such as `127.0.0.1:11434` (default `http://localhost:11434`) |
| `PRISM_OLLAMA_API_KEY` | API key for an `ollama` endpoint that requires one |
| `GITHUB_TOKEN` | GitHub API token for `prism github` |
