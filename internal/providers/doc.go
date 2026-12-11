// Package providers implements the Reviewer interface for each supported LLM
// provider.
//
// Supported providers: Anthropic (Claude), OpenAI (GPT), Google (Gemini),
// Wafer, OpenRouter, and Ollama / LMStudio for local models. Wafer, OpenRouter,
// and Ollama wrap the OpenAI-compatible client with provider-specific defaults,
// endpoints, and caching headers.
//
// All providers share bounded HTTP JSON execution (doJSONRequest), a pooled
// http.Transport, exponential back-off retries, and rate-limit hooks
// ([WithRateLimitHook]) that coordinate 429 pauses with internal/ratelimit.
// HTTP clients can be redirected in tests via a custom transport without
// making live API requests.
//
// Use [New] to obtain a Reviewer by provider name and model string, and
// [KnownModels] for the catalog of known provider models.
package providers
