# Choosing a Model (`prism eval`)

Back to [README](../README.md).

`prism eval` reviews a built-in corpus with each model and ranks them. The corpus has 36 changes holding 45 seeded bugs, in Go, Python and TypeScript, plus 4 correct changes. 25 of the bugs are easy, 15 are hard and 5 need code the change doesn't show:

```bash
prism eval --models openrouter:openai/gpt-6-luna-pro,openrouter:openai/gpt-6.1-terra,wafer:GLM-5.3@low
prism eval --models wafer:GLM-5.3,wafer:DeepSeek-V4.1-Flash --efforts none,low,high --runs 2
prism eval --dry-run --models openrouter:openai/gpt-6-luna-pro   # how many reviews, without any calls
```

- **Models:** `provider:model`, optionally `@effort`. `--efforts` tries each model given without an `@effort` at each listed level (`default` is the model's own). With no `--models`, your configured provider, model and effort are evaluated.
- **Checkers:** `provider:model+provider:model` has the first model's findings checked by the second, as [`--confirm`](cli-and-config.md#review-flags) does in a review. `--confirm provider:model` does it for every model given without one. The report compares the scores without and with the checker over the same reviews, so nothing is reviewed twice: how many findings it refuted, and what that did to bugs caught, precision and false positives on correct changes. A review in which a check failed counts as failed.
- **The corpus:** the bugs are of these kinds:
  - concurrency (races, deadlocks, leaked goroutines);
  - security (SQL injection, path traversal, a missing ownership check);
  - resource leaks and ignored errors;
  - off-by-ones, unit and overflow mistakes, and async bugs.

  `--list-cases` lists the cases and `--cases` picks some. Each case is committed to a scratch repository and reviewed as `prism review commit HEAD` would review it. The cache, baseline, rules, fallback, severity floor, and personal `include`/`exclude`/`redactPaths` filters are off, so the model alone is measured. The scratch repositories ignore your git config and inherited `GIT_*` variables.
- **Tiers:** easy cases are small changes with well-known bugs. Hard cases need more:
  - subtle language semantics;
  - connecting two files;
  - checking code against its own documented rule;
  - finding one bug in a large, mostly correct diff.

  Context cases look right in their diff. What makes them wrong is in a file the change doesn't touch: the unit a called function expects, a lock it takes itself, or what a caller relies on.

  `--tier easy|hard|context` runs one tier, and the report scores each tier.
- **Related code:** cases are reviewed with [related code](review-pipeline.md#related-code) in the prompt, as reviews are by default. `--no-related-code` leaves it out. Run it both ways to see what that does for a model.
- **Scoring:** a bug is caught when a finding near its line names it. Precision is the share of a model's findings on buggy cases that caught a seeded bug, so a model that flags everything ranks below one that flags what matters. Each finding counts toward at most one bug and each bug toward at most one finding, so precision never exceeds 100%. An incomplete review counts toward bugs caught and precision alike. The correct changes are controls, and a medium or high finding on one is a false positive.
- **Report:** text by default, or `--format json|markdown` and `--out`. It has a table ranked by F1, which combines bugs caught (recall) with precision, so a model can't top it by flagging everything. Bugs caught, precision, false positives, time and cost each have their own column. Under the table are picks (the best overall, the one that caught the most bugs if that's another model, and the fastest and cheapest within 0.10 F1 of the best), the bugs each model missed, and any failed reviews. Progress goes to stderr.
- **Cost:** what OpenRouter reports, `prices` or built-in prices, and for Wafer its catalog's prices. A model whose cost isn't known shows "—".
- **Runs:** models vary from run to run, so `--runs 2` or more gives steadier numbers. With few runs, a difference of one bug is noise.
- **Limits:** `--parallel` reviews run at once (default 4), interleaved round-robin across models within each provider's rate limits. `--timeout` (default 15m) fails a review that takes longer, so one stalled model can't hold up the rest. A model whose API key is refused (an invalid key, or one out of credit or past its spending limit) is stopped once its key is refused in two cases with no review succeeding in between, since a refusal can be for one case's input: its reviews in flight are cancelled (though they may already have been sent, and refused too), the rest are reported as not run, and other models carry on. A key-wide limit costs each model on that provider a couple of refused requests rather than a whole run. Every review is a billed call.
- **Exit codes:** 0 when every review completed, 5 when some failed, 4 when all did.

## Benchmark Results

The first two tables predate the context cases, so they cover 34 of the corpus's 40 cases.

`prism eval` runs from 2026-12-03 to 2026-12-11. Every model was reached through OpenRouter at its default reasoning effort and reviewed the full corpus twice: 68 reviews and 80 seeded bugs each (50 easy, 30 hard). The top 6 practical models (`google/gemini-3.8-flash`, `openai/gpt-6-luna-pro`, `reflection/beam-1.0-501b-a23b`, `anthropic/claude-opus-5.5`, `anthropic/claude-haiku-5.5`, and `openai/gpt-6.1-terra`) were re-run on `v0.10.0` (`--parallel 12`, 15-minute timeout). Rows are sorted by F1.

| Model | F1 | Bugs caught | Precision | Easy | Hard | False positives | Failed reviews | Median time | Cost per review |
|---|---|---|---|---|---|---|---|---|---|
| `google/gemini-3.8-flash` | 0.85 | 99% | 75% | 50/50 | 29/30 | 5 | 0/68 | 57s | $0.0425 |
| `openai/gpt-6-luna-pro` | 0.83 | 96% | 73% | 50/50 | 27/30 | 4 | 0/68 | 38s | $0.0034 |
| `reflection/beam-1.0-501b-a23b` | 0.83 | 95% | 73% | 49/50 | 27/30 | 5 | 0/68 | 31s | $0.0103 |
| `anthropic/claude-opus-5.5` | 0.75 | 100% | 60% | 50/50 | 30/30 | 1 | 0/68 | 26s | $0.0369 |
| `anthropic/claude-fable-5.2` | 0.66 | 100% | 50% | 50/50 | 30/30 | 4 | 0/68 | 31s | $0.1975 |
| `nvidia/nemotron-3.5-super-vl` | 0.66 | 82% | 55% | 44/50 | 22/30 | 4 | 0/68 | 39s | $0.0067 |
| `google/gemini-4-neon` | 0.63 | 99% | 46% | 50/50 | 29/30 | 0 | 0/68 | 83s | $0.2121 |
| `anthropic/claude-haiku-5.5` | 0.61 | 90% | 46% | 46/50 | 26/30 | 3 | 0/68 | 23s | $0.0016 |
| `openai/gpt-6.1-terra` | 0.60 | 100% | 43% | 50/50 | 30/30 | 13 | 0/68 | 31s | $0.0085 |
| `deepseek/deepseek-v4-pro` | 0.58 | 76% | 47% | 44/50 | 17/30 | 6 | 0/68 | 114s | $0.0120 |
| `nvidia/nemotron-3.5-lightning` | 0.54 | 56% | 51% | 32/50 | 13/30 | 7 | 0/68 | 32s | $0.0041 |
| `openai/gpt-6.2-sol` | 0.49 | 99% | 32% | 50/50 | 29/30 | 15 | 0/68 | 22s | $0.0180 |
| `z-ai/glm-5.4` | 0.48 | 98% | 32% | 50/50 | 28/30 | 3 | 0/68 | 47s | $0.0607 |
| `nvidia/nemotron-3-super-120b-a12b` | 0.48 | 45% | 51% | 29/50 | 7/30 | 1 | 23/68 | 113s | ≥$0.0057 |
| `qwen/qwen4-max` | 0.47 | 100% | 31% | 50/50 | 30/30 | 8 | 0/68 | 76s | $0.0301 |
| `nvidia/nemotron-3-nano-30b-a3b` | 0.44 | 42% | 45% | 28/50 | 6/30 | 3 | 0/68 | 44s | $0.0025 |
| `deepseek/deepseek-v4.1-flash-1017` | 0.43 | 95% | 28% | 50/50 | 26/30 | 9 | 3/68 | 33s | ≥$0.0047 |
| `amazon/ergo-1.0` | 0.40 | 85% | 26% | 47/50 | 21/30 | 5 | 7/68 | 34s | ≥$0.0545 |
| `xiaomi/mimo-v2.6-pro` | 0.40 | 94% | 25% | 49/50 | 26/30 | 7 | 3/68 | 77s | ≥$0.0087 |
| `nvidia/nemotron-3-ultra-550b-a55b` | 0.36 | 88% | 22% | 48/50 | 22/30 | 13 | 0/68 | 19s | $0.0150 |
| `minimax/minimax-m3.1-flash` | 0.33 | 84% | 21% | 47/50 | 20/30 | 17 | 0/68 | 9s | $0.0039 |

- **Bugs caught, Easy, Hard:** seeded bugs found. A failed review counts its bugs as missed.
- **Precision:** the share of findings on buggy changes that caught a seeded bug.
- **False positives:** medium and high findings across the 6 reviews of correct changes.
- **Failed reviews:** reviews that errored (including rate limits) or timed out (10-minute limit on pre-`v0.10.0` runs, 15-minute limit on `v0.10.0`).
- **Median time:** per completed review.
- **Cost per review:** what OpenRouter reported, divided by all 68 reviews. "≥" marks a model with failed reviews whose cost wasn't reported.

### Single-run evaluations (2026-12-18)

Additional models evaluated on `v0.10.0` through OpenRouter (`--runs 1`, `--parallel 10`, 15-minute timeout): 34 reviews and 40 seeded bugs each (25 easy, 15 hard), with false positives counted across the 3 control reviews. Rows are sorted by F1.

| Model | F1 | Bugs caught | Precision | Easy | Hard | False positives | Failed reviews | Median time | Cost per review |
|---|---|---|---|---|---|---|---|---|---|
| `google/gemini-4-hydrogen` | 0.79 | 100% | 66% | 25/25 | 15/15 | 0 | 0/34 | 46s | $0.0594 |
| `google/gemini-4-carbon` | 0.67 | 83% | 57% | 20/25 | 13/15 | 5 | 0/34 | 151s | $0.2331 |
| `minimax/minimax-m4` | 0.46 | 98% | 31% | 25/25 | 14/15 | 3 | 1/34 | 168s | ≥$0.0716 |
| `deepseek/deepseek-v4.1-flash-1214` | 0.45 | 100% | 29% | 25/25 | 15/15 | 4 | 0/34 | 42s | $0.0036 |
| `stepfun/step-5` | 0.29 | 53% | 20% | 14/25 | 7/15 | 5 | 0/34 | 20s | $0.0065 |

### Checkers and Related Code

Run on 2026-12-29 through OpenRouter at default reasoning effort, on the full corpus with the context cases (`--runs 2`, `--parallel 12`): 80 reviews and 90 seeded bugs per row, with false positives counted across 8 control reviews. In the `--confirm` rows, each model's findings were checked by the other. The checks, which then asked only whether a finding was correct, refuted 1 of 327 and changed no score. They ran on the same reviews as the plain rows, whose cost was not measured separately. Related code is on by default since; "plain" is `--no-related-code`.

| Model | Setting | F1 | Bugs caught | Precision | Easy | Hard | Context | False positives | Cost per review |
|---|---|---|---|---|---|---|---|---|---|
| `openai/gpt-6-luna-pro` | plain | 0.73 | 83% | 65% | 48/50 | 26/30 | 1/10 | 5 | — |
| `openai/gpt-6-luna-pro` | `--confirm` (`gpt-6.1-terra`) | 0.73 | 83% | 65% | 48/50 | 26/30 | 1/10 | 5 | $0.0053 |
| `openai/gpt-6-luna-pro` | related code | 0.85 | 98% | 75% | 50/50 | 28/30 | 10/10 | 7 | $0.0029 |
| `openai/gpt-6.1-terra` | plain | 0.59 | 92% | 44% | 50/50 | 30/30 | 3/10 | 13 | — |
| `openai/gpt-6.1-terra` | `--confirm` (`gpt-6-luna-pro`) | 0.59 | 92% | 44% | 50/50 | 30/30 | 3/10 | 13 | $0.0087 |
| `openai/gpt-6.1-terra` | related code | 0.59 | 100% | 42% | 50/50 | 30/30 | 10/10 | 13 | $0.0072 |

The context cases again (`--tier context --runs 4`): 24 reviews and 20 seeded bugs per row, with 4 control reviews.

| Model | Setting | Bugs caught | False positives | Cost per review |
|---|---|---|---|---|
| `openai/gpt-6-luna-pro` | plain | 4/20 | 5 | $0.0013 |
| `openai/gpt-6-luna-pro` | related code | 20/20 | 2 | $0.0016 |
| `openai/gpt-6.1-terra` | plain | 6/20 | 4 | $0.0023 |
| `openai/gpt-6.1-terra` | related code | 20/20 | 0 | $0.0024 |

The context tier has only 5 bugs, in small repositories, and was written along with related code. One of them, `context-evict-lock`, was caught in every round of the second table without related code too.

`--confirm` has since also turned down findings that are true but not worth fixing. The new check was run on the findings saved from the related code rows above: 80 reviews and 90 seeded bugs per row, with 8 control reviews. It dropped 38 of 356 findings. The 3 catches lost were findings about nil values that had been credited with a nearby seeded bug.

| Model | Checker | F1 | Bugs caught | Precision | False positives | Dropped | Checks' cost per review |
|---|---|---|---|---|---|---|---|
| `openai/gpt-6-luna-pro` | none | 0.85 | 88/90 | 75% | 7 | — | — |
| `openai/gpt-6-luna-pro` | `gpt-6.1-terra` | 0.87 | 85/90 | 80% | 2 | 17/125 | $0.0029 |
| `openai/gpt-6.1-terra` | none | 0.59 | 90/90 | 42% | 13 | — | — |
| `openai/gpt-6.1-terra` | `gpt-6-luna-pro` | 0.63 | 90/90 | 46% | 13 | 21/231 | $0.0023 |

The check was written after reading the findings of the first of the two runs. It dropped 21 of the 177 findings in that run, and 17 of the 179 in the other.
