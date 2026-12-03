package providers

import (
	"fmt"
	"net/http"
	"os"
	"time"
)

// defaultOpenRouterURL is OpenRouter's OpenAI-compatible API.
const defaultOpenRouterURL = "https://openrouter.ai/api/v1"

// NewOpenRouter creates a provider for OpenRouter (openrouter.ai), which
// routes one OpenAI-style API to hundreds of models from many vendors. It
// needs OPENROUTER_API_KEY; OPENROUTER_API_URL overrides the API's base URL.
// Model ids are OpenRouter's "vendor/model" ("amazon/ergo-1.0",
// "anthropic/claude-sonnet-4.5"). Structured output is response_format and
// effort is reasoning_effort, which OpenRouter passes on to the model, and a
// model that takes neither refuses it and is asked without (sendOptional).
// Each response reports what the call cost, which becomes the review's cost.
func NewOpenRouter(model string) (*OpenAI, error) {
	key := os.Getenv("OPENROUTER_API_KEY")
	if key == "" {
		return nil, fmt.Errorf("OPENROUTER_API_KEY environment variable is not set")
	}
	return &OpenAI{
		name:    "openrouter",
		apiKey:  key,
		model:   model,
		baseURL: chatURL(os.Getenv("OPENROUTER_API_URL"), defaultOpenRouterURL),
		// Reasoning models can think for minutes before answering.
		client: &http.Client{Timeout: 900 * time.Second},
	}, nil
}
