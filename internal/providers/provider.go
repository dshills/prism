package providers

import (
	"context"
	"errors"
	"fmt"
)

// ReviewRequest contains the data sent to an LLM for review.
type ReviewRequest struct {
	SystemPrompt string
	UserPrompt   string
	MaxTokens    int
	Temperature  float64
	// Effort is how hard a reasoning model thinks before it answers:
	// Anthropic output_config.effort, OpenAI and Ollama reasoning_effort,
	// Gemini thinkingConfig.thinkingLevel. Empty leaves the model's default.
	// An endpoint that refuses it is asked again without it (see
	// sendOptional).
	Effort string
	// Output, when set, asks for a response matching its schema in the
	// provider's structured-output mode (see Output).
	Output *Output
	// CacheKey, when set, is an optional routing key (e.g., OpenAI's
	// prompt_cache_key) shared by requests with an identical prompt prefix.
	CacheKey string
}

// ReviewResponse contains the raw response from an LLM.
type ReviewResponse struct {
	Content    string
	TokensUsed int
	// Provider identifies the LLM vendor that produced this response
	// (e.g. "anthropic", "openai", "gemini", "ollama").
	Provider string
	// Model identifies the concrete model used (e.g. "claude-opus-4-5").
	Model string
	// Fallback is true when a Fallback reviewer's fallback provider, not the
	// configured one, produced this response.
	Fallback bool
	// Usage is the tokens the call used, also on a cut-off response.
	Usage Usage
	// Calls is how many model calls the response took, when more than one: a
	// Fallback reviewer's failed call to its primary, then the fallback. Zero
	// means one. Retries of one call inside a provider are not counted.
	Calls int
}

// Usage is the tokens one model call used, as the provider reported them.
type Usage struct {
	// InputTokens is all input, including any read from a prompt cache.
	InputTokens int `json:"input"`
	// OutputTokens is all output, including hidden reasoning.
	OutputTokens int `json:"output"`
	// ReasoningTokens is the part of OutputTokens spent on hidden reasoning,
	// where the provider reports it.
	ReasoningTokens int `json:"reasoning,omitempty"`
	// CachedInputTokens is the part of InputTokens read from a prompt
	// cache, where the provider reports it.
	CachedInputTokens int `json:"cachedInput,omitempty"`
	// CacheCreationInputTokens is the part of InputTokens written into a
	// prompt cache, where the provider reports it (e.g., Anthropic's
	// cache_creation_input_tokens).
	CacheCreationInputTokens int `json:"cacheCreationInput,omitempty"`
	// ReportedCostUSD is what the call cost in US dollars, where the
	// provider reports it (OpenRouter's usage.cost). It is the charge
	// itself, so it wins over a price table's estimate. CostReported tells a
	// free call (0, reported) from a provider that reports none, and
	// CostMissing marks a sum that includes a call whose cost was not
	// reported, so the sum falls short of the charge: only a sum with every
	// call's cost (CostComplete) stands for the charge. Every provider sets
	// one or the other on each call's usage.
	ReportedCostUSD float64 `json:"-"`
	CostReported    bool    `json:"-"`
	CostMissing     bool    `json:"-"`
}

// CostComplete reports whether ReportedCostUSD is the charge for every call
// summed in u.
func (u Usage) CostComplete() bool { return u.CostReported && !u.CostMissing }

// Add adds o to u.
func (u *Usage) Add(o Usage) {
	u.InputTokens += o.InputTokens
	u.OutputTokens += o.OutputTokens
	u.ReasoningTokens += o.ReasoningTokens
	u.CachedInputTokens += o.CachedInputTokens
	u.CacheCreationInputTokens += o.CacheCreationInputTokens
	u.ReportedCostUSD += o.ReportedCostUSD
	u.CostReported = u.CostReported || o.CostReported
	u.CostMissing = u.CostMissing || o.CostMissing
}

// CallsOf is how many model calls a Review made, from its response.
func CallsOf(resp ReviewResponse) int {
	return max(resp.Calls, 1)
}

// Reviewer is the provider abstraction interface.
type Reviewer interface {
	Review(ctx context.Context, req ReviewRequest) (ReviewResponse, error)
	Name() string
}

// configError is a provider that cannot be created as configured: its API key
// is not set, or there is no such provider.
type configError struct{ err error }

func (e *configError) Error() string { return e.err.Error() }
func (e *configError) Unwrap() error { return e.err }

// IsConfigError reports whether err is, or wraps, a provider that cannot be
// used as configured: one that cannot be created, or that refuses its API key
// (IsAuthError).
func IsConfigError(err error) bool {
	var ce *configError
	return errors.As(err, &ce) || IsAuthError(err)
}

// New creates a provider by name. Its error is a configuration error
// (IsConfigError).
func New(provider, model string) (Reviewer, error) {
	r, err := create(provider, model)
	if err != nil {
		return nil, &configError{err}
	}
	return r, nil
}

func create(provider, model string) (Reviewer, error) {
	switch provider {
	case "anthropic":
		return NewAnthropic(model)
	case "openai":
		return NewOpenAI(model)
	case "gemini", "google":
		return NewGemini(model)
	case "ollama", "lmstudio":
		return NewOllama(model)
	case "wafer":
		return NewWafer(model)
	case "openrouter":
		return NewOpenRouter(model)
	default:
		return nil, fmt.Errorf("unknown provider: %s", provider)
	}
}
