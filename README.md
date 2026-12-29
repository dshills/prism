# <img src="docs/assets/prism-icon.svg" alt="Prism" width="32" height="32" align="absmiddle" /> Prism

[![Go Reference](https://pkg.go.dev/badge/github.com/dshills/prism.svg)](https://pkg.go.dev/github.com/dshills/prism)

Local-first CLI that reviews code changes using LLM providers and emits structured findings with deterministic exit codes for CI gating, git hooks, and AI coding workflows.

Prism is **diff-centric** — it sends redacted diff hunks (or tracked source files in codebase mode) to one or more LLMs and returns structured findings with file paths, line numbers, actionable fixes, and stable IDs.

![Prism CLI terminal demo](docs/assets/demo.svg)

## Highlights

- **6 review modes**: `unstaged`, `staged`, `commit`, `range`, `snippet`, and full `codebase`
- **6 LLM providers**: Anthropic, OpenAI, Google Gemini, Wafer, OpenRouter, and Ollama/LMStudio (local)
- **4 output formats**: `text`, `json` (auto-compact on non-TTY stdout, plus `--slim`), `markdown`, and `sarif` v2.1.0 — all carrying AI provenance
- **Multi-model compare & eval**: run models side-by-side (`--compare`) or benchmark them on a seeded-bug corpus (`prism eval`)
- **Accuracy & noise control**: enclosing function context, optional related code from the rest of the repository (`--related-code`), language-specific guidance, auto-exclusion of lockfiles/generated code, evidence & Go compile verification, and optional second opinions from another model on every finding (`--confirm`) or the blocking ones (`--confirm-blocking`)
- **Follows your repo's rules**: reads `REVIEW.md` and the convention sections of `AGENTS.md` and `CLAUDE.md`, as they were before the change
- **Checks what was asked**: `--intent` compares the change with a spec, plan, issue or PR description, and reports missing requirements and changes nobody asked for
- **Triage & fix loops**: committed `.prism-baseline.json`, inline `prism:ignore` directives, verdict calibration (`prism findings`), and delta tracking (`--since`, `--only-new`)
- **Privacy by default**: inline secret & PEM/PGP block redaction plus `privacy.redactPaths` omission before any LLM call, symlinks never followed in codebase mode, and `0600` per-chunk caching
- **Fast & resilient**: 24 KB parallel chunking with shared system-prompt caching, automatic cut-off splitting, retries, and fallback provider support

## Installation

```bash
# Install from source
go install github.com/dshills/prism/cmd/prism@latest
```

Or build locally:

```bash
git clone https://github.com/dshills/prism.git
cd prism
go build -o prism ./cmd/prism   # or: make install
```

Building needs Go 1.25 or later.

## Quick Start

```bash
export ANTHROPIC_API_KEY="your-key-here"
prism models doctor          # verify provider credentials
prism review unstaged        # review working tree changes
```

## Common Usage

### Review Modes

```bash
prism review unstaged                              # working tree vs index, new files included
prism review staged                                # index vs HEAD
prism review commit HEAD~1                         # a specific commit
prism review range origin/main..HEAD               # branch diff vs merge-base
cat foo.go | prism review snippet --path foo.go    # code from stdin
prism review codebase --paths "**/*.go"            # all tracked source files
```

### Multi-Model Compare

```bash
prism review staged --compare anthropic:claude-sonnet-4-6,openai:gpt-5.2
```

### Output Formats & Agent Mode

```bash
prism review staged --format text                  # default terminal output
prism review staged --format json --slim           # compact JSON + slim metadata (auto-compact when piped)
prism review staged --format markdown              # PR-comment-ready markdown
prism review staged --format sarif --out prism.sarif
```

Pass `--verbose` to force indented JSON/SARIF with full `discarded`/`suppressed`/`delta.resolved` payloads.

### CI Gating & Pre-Commit Hook

```bash
# Fail CI if any high-severity findings exist
prism review range origin/main..HEAD --format sarif --out prism.sarif --fail-on high

# Install/uninstall the git pre-commit hook (respects core.hooksPath)
prism hook install
prism hook uninstall

# Review each change when Claude Code or Codex finishes, and send it back for high findings
prism hook install --agent claude
```

### GitHub PR Reviews

```bash
prism github 42 --dry-run --format json --out prism.json
prism github post-comments --pr 42 --report prism.json --ids <id>,<id>
```

## Exit Codes

| Code | Meaning |
|------|---------|
| `0` | Success — no findings at or above the `--fail-on` threshold |
| `1` | Findings exist at or above the `--fail-on` severity |
| `2` | Usage error, invalid arguments or invalid settings |
| `3` | Provider authentication or configuration error, such as a missing API key |
| `4` | Runtime error (git failure, IO error, schema validation failure) |
| `5` | Incomplete review: part of the input wasn't reviewed (`--allow-incomplete` exits `0` instead) |

## Documentation

| Guide | What's inside |
|-------|---------------|
| [CLI Reference & Configuration](docs/cli-and-config.md) | All commands, review & mode-specific flags, `config.json` schema, and environment variables |
| [Providers, Tokens & Reliability](docs/providers.md) | Supported providers (Anthropic, OpenAI, Gemini, Ollama, Wafer, OpenRouter), structured output, token/cost estimation, cut-off handling, and fallback/retries |
| [Review Pipeline, Formats & Privacy](docs/review-pipeline.md) | Chunking & prompt caching, codebase mode, compare mode, function context, language guidance, auto-exclusions, finding verification, output formats, finding schema, and secret/path redaction |
| [Rules, Triage, Deltas & GitHub](docs/rules-and-triage.md) | Baselines, inline `prism:ignore` directives, verdict calibration, `--since`/`--only-new` deltas, path-scoped rules packs, and GitHub PR review posting |
| [Choosing a Model (`prism eval`)](docs/eval.md) | Benchmarking models on the built-in seeded-bug corpus and published evaluation results |
| [AI Coding Workflows](WORKFLOWS.md) | Using Prism with Claude Code and other coding agents, fix loops, and CI recipes |

## Dependencies

Prism has a single external dependency: [cobra](https://github.com/spf13/cobra) for CLI parsing. Everything else uses the Go standard library.

## License

MIT — see [LICENSE](LICENSE) for details.
