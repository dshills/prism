# Providers, Tokens & Reliability

Back to [README](../README.md).

## Supported Providers

| Provider | Env Variable | Models |
|----------|-------------|--------|
| Anthropic | `ANTHROPIC_API_KEY` | claude-sonnet-4-6, claude-opus-4-6, claude-haiku-4-5 |
| OpenAI | `OPENAI_API_KEY` | gpt-5.3-codex, gpt-5.3-codex-spark, gpt-5.2-codex, gpt-5.2, gpt-4.1-mini, o3-mini |
| Gemini | `GEMINI_API_KEY` | gemini-3-flash-preview, gemini-3-pro-preview, gemini-2.5-flash, gemini-2.5-pro |
| Ollama | — | llama3.3, llama3.2, llama3.1, codellama, qwen2.5-coder, deepseek-coder-v2 |
| Wafer | `WAFER_API_KEY` | GLM-5.3, GLM-5.3-Flash, DeepSeek-V4.1-Flash, DeepSeek-V4-Pro, Kimi-K3, and the rest of Wafer's catalog |
| OpenRouter | `OPENROUTER_API_KEY` | openai/gpt-6.1-terra, openai/gpt-6-luna-pro, google/gemini-3.8-flash, reflection/beam-1.0-501b-a23b, nvidia/nemotron-3.5-super-vl, openai/gpt-6.1-sol, anthropic/claude-opus-5.5, and the rest of OpenRouter's catalog |

## Switching Providers

```bash
# Via CLI flag
prism review unstaged --provider openai --model gpt-5.2

# Via environment
export PRISM_PROVIDER=gemini
export PRISM_MODEL=gemini-3-flash-preview

# Via config
prism config set provider openai
prism config set model gpt-5.2
```

## Structured Output

Prism asks every provider for its findings in the provider's structured-output mode, constrained to a JSON schema: `response_format` for OpenAI, Wafer and OpenRouter (and OpenAI-compatible servers through the `ollama` provider), `output_config.format` for Anthropic, and `responseSchema` for Gemini. Responses are then valid JSON with valid severities and categories, and the repair call for malformed output is rarely needed. An endpoint that doesn't support it is detected on its first refusal and asked in plain JSON from then on. Such a model can stray from the schema, so prism reads severities outside `high`, `medium` and `low` as the nearest one (`critical` as `high`, `info` as `low`, anything unrecognized as `medium`), and a confidence given as a percentage as a fraction. The live check is `go test -tags integration -run TestStructuredOutputLive ./internal/review`.

## Token Usage and Cost

Every report includes what the review cost in tokens, by model, under `coverage.tokens`: input (including any read from a prompt cache), output (including hidden reasoning), and the cached and reasoning parts where the provider reports them. Text and markdown add a footer line such as `Tokens: 12,400 in (8,000 cached) / 1,830 out (900 reasoning) — ~$0.06`.

The cost is shown only when every model's cost is known. OpenRouter reports what each call cost, so its cost is the actual charge. If any of a model's calls didn't report one, prism doesn't show the reported part as the whole; it estimates from `prices` instead, or shows the cost as unknown. For other providers it's an estimate from the model's price using provider- and model-aware prompt-cache multipliers (Anthropic: 0.1× cached reads and 1.25× cache writes; OpenAI: 0.1× on GPT-5/6, 0.25× on GPT-4.1/o3/o4, 0.5× on older models; Gemini: 0.1× on Gemini 2.5/3, 0.25× on older models). Claude models have built-in prices (Anthropic's API rates as of 2026-09-25), and Ollama is free. Set others, or override a built-in price, in US dollars per million tokens:

```json
{ "prices": { "openai:gpt-6.1-sol": { "input": 3.0, "output": 12.0 } } }
```

Cut-off responses and repair calls count too. A run replayed entirely from cache used no tokens.

## Cut-off Responses & Local Repair

Every request initially allows up to 32768 output tokens, and on reasoning models hidden reasoning counts toward it too. Prism checks why each response stopped: Anthropic `stop_reason: max_tokens` or `model_context_window_exceeded`, OpenAI and Ollama `finish_reason: length`, Gemini `finishReason: MAX_TOKENS`. A cut-off answer is never parsed. Instead the part is split in half, by file or (for one file) by hunk, and each half is reviewed, up to four levels deep. A part that can't be split is asked once more with twice the limit (65536 tokens). If it's still cut off, it's listed under `coverage.skipped` and the review is incomplete (exit 5), rather than reporting a partial list. `coverage.splits` counts the halvings. Wafer and OpenRouter requests allow up to 15 minutes for larger reasoning responses (other providers allow 5 minutes).

Some models take fewer output tokens than prism asks for, and refuse the request (400 or 422) rather than answer within their own cap. When the refusal names the output field (`max_tokens`, `max_completion_tokens`, `max_output_tokens` or `maxOutputTokens`) and the model's cap, prism asks again at that cap and keeps using it for the rest of the run. Examples: Anthropic's "max_tokens: 65536 > 64000", OpenAI's "supports at most 32768 completion tokens". Prism reads the cap carefully:
- It prefers a number right after a cue ("at most", "up to", "limited to", "cap", ">", "<"). A strict bound ("< 8192", or the end of a range like "[1, 8193)") gives one less.
- Rate limits ("10000 tokens per minute", "1000 requests") are never taken as the cap.
- Model names are not numbers: the "4" of `gpt-4` or the "3" of `llama:3`. A field's value is, even without a space: `max_tokens:4096`.
- In a comparison, "4096 < 65536", the right side is the cap only when the left side is the amount prism asked for.

A refusal with no cap in it fails as before.

A response that isn't valid JSON is repaired locally before prism asks the model to fix it.
- **What it repairs:** prose before or after the array, a `{"findings": [...]}` wrapper with text around it, trailing commas, and an answer that ends inside its last element.
- **Lost findings:** an element that's cut off, an object that isn't a finding, or an array that never closes counts as lost findings. A local repair that loses findings still asks the model to fix the response.
  - If the model's answer does no better, prism keeps the local repair, and the loss is listed under `coverage.skipped` (the review is incomplete).
  - A repaired answer that lost findings isn't cached.
- **Second call:** besides losses, prism asks the model again when the result would be ambiguous: no usable finding, or two arrays of findings.
- **Coverage:** `coverage.salvaged` counts the responses kept from a local repair.

## Fallback Provider & Retries

An agent can't fix a provider outage, so with only one provider an expired key or a rate-limit storm loses the review gate. Set a fallback:

```json
{ "fallback": "ollama:llama3.3" }
```

Prism switches to it when the primary returns an auth error, runs out of retries, can't be reached, or doesn't have the model. It also switches when the primary can't even be created, for example because its API key isn't set. It doesn't switch for a request the endpoint refused for its content (400, 413, 422), since the fallback would refuse it too, or for a cancelled run.

Each provider retries these itself, with backoff, before any switch:
- rate limits, request timeouts (408) and server errors (5xx);
- dropped connections: a connection the server resets or closes mid-response;
- broken responses: a success whose body isn't valid JSON, or holds no answer from a model that finished normally. A refusal, or an answer a content filter withheld, isn't retried, since asking again gets the same.

A retried answer was billed too, so its tokens count toward the review's usage.

Once switched, the rest of the review uses the fallback. Coverage records it (`coverage.fallback` in JSON, `fell back to …` in the text line), and findings carry the fallback's provider and model. The fallback's results aren't cached, so a later run never replays them as the primary's review. If the fallback fails too, the error names both failures; an auth failure still exits 3. Compare mode is unaffected, since each model there is named explicitly.

## Provider Setup Guides

### Local Models with Ollama

Prism supports local models via [Ollama](https://ollama.com/):

```bash
ollama pull llama3
prism review unstaged --provider ollama --model llama3
```

Set `OLLAMA_HOST` to use a custom Ollama endpoint (default: `http://localhost:11434`). It can be a URL or an address without a scheme, as Ollama's own setting is (`127.0.0.1:11434`).

LM Studio and other local servers with an OpenAI-compatible API work the same way. Point `OLLAMA_HOST` at the server, and set `PRISM_OLLAMA_API_KEY` if it requires a key:

```bash
OLLAMA_HOST=http://localhost:1234 prism review unstaged --provider ollama --model <model-id>
```

### Wafer

[Wafer](https://wafer.ai) serves open models such as GLM, DeepSeek, Kimi and Qwen through the OpenAI API:

```bash
export WAFER_API_KEY="your-key-here"
prism review staged --provider wafer --model GLM-5.3
prism review staged --provider wafer --model DeepSeek-V4.1-Flash --reasoning-effort high
```

- **Models:** use any model id from Wafer's catalog (`curl https://pass.wafer.ai/v1/models` lists it). Ids are matched without regard to case.
- **Endpoint:** `WAFER_API_URL` overrides the endpoint. It takes the API's base (`https://pass.wafer.ai/v1`) or the full `/chat/completions` URL.
- **Request settings:** findings come back as structured output (`response_format` with a JSON schema).
  - `--reasoning-effort` is sent as `reasoning_effort`, which takes `none`, `low`, `medium`, `high`, `xhigh` or `max`.
  - Each model takes a subset of those levels. Wafer refuses other values (`minimal`, for example), and prism then reviews without an effort.
- **Cost:** Wafer's prices are per account and its catalog changes, so prism has none built in. To get a cost estimate, set them in `prices` (US dollars per million tokens), for example `"wafer:GLM-5.3": { "input": 0.30, "output": 3.00 }`.
- **Limits:** Wafer doesn't publish rate limits. Prism's defaults are 60 requests a minute and 8 at once; change them with `rateLimitRpm` and `maxConcurrency`.

### OpenRouter

[OpenRouter](https://openrouter.ai) routes one OpenAI-style API to hundreds of models from many vendors, with one key and one bill:

```bash
export OPENROUTER_API_KEY="your-key-here"
prism review staged --provider openrouter --model openai/gpt-6.1-terra
prism review staged --provider openrouter --model google/gemini-3.8-flash --reasoning-effort high
```

- **Models:** use any id from OpenRouter's catalog, in its `vendor/model` form (`curl https://openrouter.ai/api/v1/models` lists them).
- **Endpoint:** `OPENROUTER_API_URL` overrides the endpoint. It takes the API's base (`https://openrouter.ai/api/v1`) or the full `/chat/completions` URL.
- **Request settings:** findings are asked for as structured output (`response_format` with a JSON schema).
  - `--reasoning-effort` is sent as `reasoning_effort`, which OpenRouter passes on to the model.
  - A model that takes neither refuses it, and prism asks again without it.
  - For `anthropic/*` models, prism attaches `cache_control: {"type": "ephemeral"}` to enable prompt caching across chunks.
  - Requests allow up to 15 minutes for large reasoning responses.
- **Cost:** each response reports what the call cost, so the cost in the report is the actual charge, with no `prices` to set. A free model's calls report $0.
- **Limits:** OpenRouter limits requests per account and per model. Prism's defaults are 60 requests a minute and 8 at once; change them with `rateLimitRpm` and `maxConcurrency`.
