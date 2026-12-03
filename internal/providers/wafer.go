package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
)

// defaultWaferURL is Wafer's OpenAI-compatible API (docs.wafer.ai).
const defaultWaferURL = "https://pass.wafer.ai/v1"

// NewWafer creates a provider for Wafer (wafer.ai), which serves many open
// models (GLM, DeepSeek, Kimi, Qwen) through the OpenAI chat completions
// API: structured output by response_format, and reasoning_effort. It needs
// WAFER_API_KEY; WAFER_API_URL overrides the API's base URL. Model ids are
// Wafer's own ("GLM-5.3", "DeepSeek-V4.1-Flash"), sent as given; Wafer
// matches them without regard to case.
func NewWafer(model string) (*OpenAI, error) {
	key := os.Getenv("WAFER_API_KEY")
	if key == "" {
		return nil, fmt.Errorf("WAFER_API_KEY environment variable is not set")
	}
	return &OpenAI{
		name:    "wafer",
		apiKey:  key,
		model:   model,
		baseURL: chatURL(os.Getenv("WAFER_API_URL"), defaultWaferURL),
		// Reasoning models can think for minutes before answering.
		client: &http.Client{Timeout: 900 * time.Second},
	}, nil
}

// chatURL is the chat completions endpoint for a configured API URL, which
// may be the API's base ("https://pass.wafer.ai/v1") or the endpoint itself;
// def is the base when none is configured.
func chatURL(base, def string) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" {
		base = def
	}
	if strings.HasSuffix(base, "/chat/completions") {
		return base
	}
	return base + "/chat/completions"
}

// ModelPrice is a model's price in US dollars per million tokens.
type ModelPrice struct {
	Input  float64
	Output float64
}

// WaferPrices reads every model's price from Wafer's catalog (GET /models
// on WAFER_API_URL's base), keyed by lowercased model id since Wafer
// matches ids without regard to case. Wafer's responses carry no cost, so
// this is how a cost is known for its models.
func WaferPrices(ctx context.Context) (map[string]ModelPrice, error) {
	key := os.Getenv("WAFER_API_KEY")
	if key == "" {
		return nil, fmt.Errorf("WAFER_API_KEY environment variable is not set")
	}
	base := strings.TrimSuffix(chatURL(os.Getenv("WAFER_API_URL"), defaultWaferURL), "/chat/completions")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/models", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("wafer models: %s", resp.Status)
	}
	var list struct {
		Data []struct {
			ID    string `json:"id"`
			Wafer struct {
				// Pricing is nil for a model the catalog prices not at
				// all; a free model lists zeros.
				Pricing *struct {
					Input  float64 `json:"input_cents_per_million"`
					Output float64 `json:"output_cents_per_million"`
				} `json:"pricing"`
			} `json:"wafer"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		return nil, fmt.Errorf("wafer models: %w", err)
	}
	prices := make(map[string]ModelPrice, len(list.Data))
	for _, m := range list.Data {
		if p := m.Wafer.Pricing; p != nil {
			prices[strings.ToLower(m.ID)] = ModelPrice{Input: p.Input / 100, Output: p.Output / 100}
		}
	}
	return prices, nil
}
