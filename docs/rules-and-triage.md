# Rules, Triage, Deltas & GitHub Integration

Back to [README](../README.md).

## Accepting Findings

Findings that have been reviewed and accepted can be left out of every later review, so an agent never re-fixes or re-asks about them. A suppressed finding doesn't count toward `--fail-on`. It is still listed under "Suppressed" in text and markdown output, under `suppressed` in JSON, and as a suppressed result in SARIF, so nothing is hidden.

### Baseline File

`.prism-baseline.json` at the repository root is meant to be committed, like `.golangci.yml`. Every agent session and CI run on the repo then respects it:

```bash
prism review staged                     # each finding shows its ID
prism baseline add 3f9c0e1a2b4d5e6f --reason "test fixture, not a real key"
prism baseline show
prism baseline remove 3f9c0e1a2b4d5e6f
```

`add` looks each ID up in the repository's last review and records its path, category and title; `--force` adds an ID that isn't there. Findings match by ID, the fingerprint of the code they're about. An ID covers one quoted piece of code, in one declaration, in one category, so accepting a finding also accepts any other finding of that category on the same code. A baseline file that can't be parsed fails the review, before any model is called, rather than being ignored.

### Inline Comments

For a finding tied to one line, add a `prism:ignore` comment. It works in any comment syntax:

```go
secret := loadFromVault() // prism:ignore security "loaded from vault, not hardcoded"

// prism:ignore
legacyHash := md5.Sum(data)
```

The comment must start with `prism:ignore`, right after a comment opener of the file's language (`//` for Go, `#` for Python, `--` for SQL, and so on). Prism lexes the code, so the token inside a string literal, or later in a comment, is not a directive. After the token come, optionally, the categories it applies to (comma-separated; all categories when none are given) and a quoted reason. Anything else makes it no directive, so a misspelled category never widens to every category. The directive covers findings on its own line. A comment alone on its line (nothing before it, nothing after it closes) also covers the line below.

In a language with multi-line strings or block comments (most of them), a hunk below the top of a file might begin inside a string or comment. Prism then lexes the whole file instead: the working tree, the index or the reviewed revision, whichever the review mode used. Where that file can't be read or doesn't match the diff (a GitHub PR review, for example), directives in such hunks are not honored. The finding is reported, and the baseline still works.

Finding directives is best-effort. The lexer knows each language's comments and common string forms, but not every one. Rust raw and multi-line strings, YAML block scalars, and heredocs (shell, Ruby, Perl, PHP) aren't modeled, so text shaped like a directive inside them is taken as one. Anyone who can write such a string can also add a real comment, so this isn't a new way to suppress a finding, only a rare accident. When suppression has to be exact, use the baseline.

## Recording Verdicts & Calibration

A model's `confidence` is its own claim. A finding's `calibration` is its track record: how often findings like it turned out to be real. After deciding what to do with a finding, record the verdict:

```bash
prism findings confirm <id>...   # a real problem, acted on (alias: accept)
prism findings dismiss <id>...   # a false positive
prism findings stats             # confirm rate by category
```

- **Where verdicts go:** each ID is looked up in the repository's last review, and the verdict is appended to `feedback.jsonl` in the cache directory, readable only by you. The log covers every repository, since a model's record in a category holds wherever it reviews.
- **What findings get:** once there are 5 verdicts, each finding carries `calibration: {confirmRate, samples, scope}` in JSON (also rendered as `Confirmed: XX% (N)` in text output and stored in SARIF `result.properties`).
  - The scope is `model` when its provider, model and category have 5 verdicts, and `category` (every model) otherwise.
  - A finding judged twice counts once, by its latest verdict.
- **Not the baseline:** `prism baseline add` stops a finding being reported. A verdict only records whether it was right.

## Comparing with an Earlier Review

In a fix loop, the agent fixes some findings and reviews again. The new report mixes leftovers, regressions and rewordings, so it's hard to tell whether the loop is making progress. `--since` compares the review with an earlier one by finding ID:

```bash
prism review staged --since last              # this repo's previous review
prism review range origin/main..HEAD --since base.sarif --only-new
```

Each finding is marked `new` or `persisting` (`delta` in JSON, `[new]` in text, SARIF `baselineState`). The report's `delta` summary counts them and lists what was **resolved**. An earlier finding in a file this review didn't cover is counted as out of scope, not resolved, and a finding accepted in the meantime is neither. An incomplete review (a failed chunk, a truncated diff) counts nothing as resolved, because a missing finding may only have gone unreviewed. With `--only-new`, only new findings are reported and decide the exit code. `last` with no previous review counts every finding as new, so a loop can use it from the first run, and the remembered last review is always the full one.

## Rules Packs

Create a rules file to customize review behavior:

```json
{
  "focus": ["security", "correctness"],
  "severityOverrides": {
    "style": "low",
    "security": "high"
  },
  "required": [
    { "id": "go-errors", "text": "Ensure errors are wrapped with context" }
  ]
}
```

```bash
prism review staged --rules rules.json
```

- **focus**: categories the reviewer should prioritize
- **severityOverrides**: override default severity (`low`, `medium` or `high`) for specific categories. Any other severity is an error, and so is giving one category two severities (`Security` and `security` are the same category)
- **required**: checks that must be mentioned in the review

### Rule Sets for Parts of the Repository

`sets` applies rules to some paths only, on top of the top-level rules. Later sets win where their overrides overlap.

```json
{
  "focus": ["correctness"],
  "sets": [
    { "paths": "internal/auth/**", "focus": ["security"], "severityOverrides": { "security": "high" } },
    { "paths": ["**/*_test.go", "testdata/**"], "severityOverrides": { "style": "low" } }
  ]
}
```

- **paths**: one glob or a list. `**` matches any number of directories, and a pattern without a slash (`*_test.go`) matches the file name in any directory. A set without `paths` applies everywhere.
- **Prompt:** each review chunk is given the top-level rules plus the sets that match its files. A set that matches only some of the chunk's files names them.
- **Overrides:** severity overrides are applied by each finding's own file.
- **List form:** the file can also be a list of sets, with no top-level rules.

## The Repository's Own Guidelines

Prism gives the reviewer the rules a repository already keeps for its contributors and coding agents, with nothing to set up:

- `REVIEW.md`: all of it. This is the place for rules meant for reviews, including what not to report.
- `AGENTS.md` and `CLAUDE.md`: only the sections whose headings are about how code should be (review, conventions, style, standards, guidelines, principles, rules, quality, security, invariants), with their subsections.

Files at the root apply to every file, and one in a directory applies to the files under it. At most 12 KB of a file and 16 KB in all are used, `REVIEW.md` first.

The files are read as they were **before the change**: `HEAD` for uncommitted changes, the parent of a commit, the base side of a range, the pull request's base branch. A change that edits them is still reviewed by the old rules, so it can't loosen its own.

`coverage.guidelines` and the report's footer name the files used. They are redacted like the diff, and files under `redactPaths` are not sent. Editing one means the next review isn't replayed from the cache. Turn this off with `repoRules: false` or `--no-repo-rules`. Unlike a rules pack, guidelines don't override severities.

## GitHub Pull Requests

`prism github <pr>` fetches a pull request's diff, reviews it, and posts the findings as a PR review. It needs `GITHUB_TOKEN`, and the owner and repository come from the git remote unless `--owner` and `--repo` are given.

To check findings before they reach the PR, review without posting, then post only the ones you confirmed:

```bash
prism github 42 --dry-run --format json --out prism.json
prism github post-comments --pr 42 --report prism.json --ids <id>,<id>
```

- **Report:** `--report` takes a prism JSON report or a SARIF log prism wrote. `--ids` posts only the given findings, and `--skip-ids` leaves some out. An ID the report doesn't have is an error.
- **Placement:** a finding is posted inline when its line is in the PR's current diff, and goes in the review's summary otherwise, since GitHub refuses a whole review over one misplaced comment. `prism github` places findings the same way. Suppressed findings are never posted.
- **What is reviewed:** the pull request's diff goes through the same `include` and `exclude` filters, automatic exclusions and size limit as a local one. Generated files are recognized only when the diff shows their header.
- **Flags:** `--owner`, `--repo`, and `--dry-run` apply to both `prism github` and `prism github post-comments`. `prism github` also accepts the standard review and output flags (`--format`, `--compact`, `--slim`, `--verbose`, `--out`, `--fail-on`, `--no-redact`, etc.).
- **Dry run:** `--dry-run` prints the review instead of posting it.
