package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const defaultOpenAIURL = "https://api.openai.com/v1/chat/completions"

// OpenAI implements the Reviewer interface for OpenAI's API, and for other
// services that speak it under their own name (Wafer, OpenRouter).
type OpenAI struct {
	name    string // "" is "openai"
	apiKey  string
	model   string
	baseURL string
	client  *http.Client
	schema  schemaSupport
	effort  effortSupport
	outCap  outputCap
}

// NewOpenAI creates a new OpenAI provider.
func NewOpenAI(model string) (*OpenAI, error) {
	key := os.Getenv("OPENAI_API_KEY")
	if key == "" {
		return nil, fmt.Errorf("OPENAI_API_KEY environment variable is not set")
	}
	baseURL := os.Getenv("PRISM_OPENAI_BASE_URL")
	if baseURL == "" {
		baseURL = defaultOpenAIURL
	}
	return &OpenAI{
		apiKey:  key,
		model:   model,
		baseURL: baseURL,
		client:  newHTTPClient(300 * time.Second),
	}, nil
}

func (o *OpenAI) Name() string {
	if o.name == "" {
		return "openai"
	}
	return o.name
}

func (o *OpenAI) Review(ctx context.Context, req ReviewRequest) (ReviewResponse, error) {
	// An endpoint without response_format, or a model that does not reason,
	// refuses the field and is asked again without it.
	return sendCapped(req, &o.outCap, func(req ReviewRequest) (ReviewResponse, error) {
		return sendOptional(req, &o.schema, &o.effort, func(structured, withEffort bool) (ReviewResponse, error) {
			return o.review(ctx, req, structured, withEffort)
		})
	})
}

// review sends one review request, asking for structured output when
// structured is true and setting the reasoning effort when withEffort is.
func (o *OpenAI) review(ctx context.Context, req ReviewRequest, structured, withEffort bool) (ReviewResponse, error) {
	maxTokens := req.MaxTokens
	if maxTokens == 0 {
		maxTokens = 4096
	}

	messages := []openaiReqMessage{
		{Role: "system", Content: o.systemContent(req.SystemPrompt)},
		{Role: "user", Content: req.UserPrompt},
	}

	official := isOfficialOpenAI(o.baseURL)
	body := openaiRequest{
		Model:    o.model,
		Messages: messages,
	}
	// Newer OpenAI models reject max_tokens and require max_completion_tokens;
	// local Ollama/LM Studio servers always expect max_tokens.
	if o.name != "ollama" && usesMaxCompletionTokens(o.model, official) {
		body.MaxCompletionTokens = maxTokens
	} else {
		body.MaxTokens = maxTokens
	}
	if official && req.CacheKey != "" {
		body.PromptCacheKey = req.CacheKey
	}
	if req.Temperature > 0 {
		body.Temperature = &req.Temperature
	}
	if structured {
		body.ResponseFormat = openaiFormat(req.Output)
	}
	if withEffort {
		body.ReasoningEffort = req.Effort
	}

	payload, err := json.Marshal(body)
	if err != nil {
		return ReviewResponse{}, fmt.Errorf("marshaling request: %w", err)
	}

	var headers map[string]string
	if o.apiKey != "" {
		headers = map[string]string{"Authorization": "Bearer " + o.apiKey}
	}
	return doJSONRequest(ctx, o.client, o.baseURL, headers, payload, o.Name(), o.model,
		func(respBody []byte, resp *ReviewResponse, cost *spent) error {
			var result openaiResponse
			if err := json.Unmarshal(respBody, &result); err != nil {
				cost.unread()
				return &brokenResponse{msg: "parsing response", err: err}
			}

			// Recorded before any check, so a cut-off answer reports its tokens.
			*resp = ReviewResponse{Provider: o.Name(), Model: o.model, Usage: result.Usage.usage()}
			cost.answered(resp.Usage)
			if len(result.Choices) == 0 {
				if result.Error != nil {
					return result.Error.err()
				}
				return &brokenResponse{msg: "no choices in response"}
			}
			if result.Choices[0].FinishReason == "error" {
				// The model behind a router failed partway through its answer.
				msg := "the model failed while answering"
				if e := result.Choices[0].Error; e != nil {
					msg += ": " + e.Message
				}
				return &brokenResponse{msg: msg}
			}
			if result.Choices[0].FinishReason == "length" {
				return &truncatedError{maxTokens: maxTokens}
			}
			if result.Choices[0].Message.Content == "" {
				if r := result.Choices[0].Message.Refusal; r != "" {
					return fmt.Errorf("model refused: %s", r)
				}
				if r := result.Choices[0].FinishReason; r != "" && r != "stop" {
					return fmt.Errorf("empty text content in API response (finish reason %q)", r)
				}
				return &brokenResponse{msg: "empty text content in API response"}
			}

			resp.Content = result.Choices[0].Message.Content
			resp.TokensUsed = result.Usage.TotalTokens
			return nil
		})
}

type openaiRequest struct {
	Model               string                `json:"model"`
	Messages            []openaiReqMessage    `json:"messages"`
	MaxTokens           int                   `json:"max_tokens,omitempty"`
	MaxCompletionTokens int                   `json:"max_completion_tokens,omitempty"`
	Temperature         *float64              `json:"temperature,omitempty"`
	ReasoningEffort     string                `json:"reasoning_effort,omitempty"`
	ResponseFormat      *openaiResponseFormat `json:"response_format,omitempty"`
	PromptCacheKey      string                `json:"prompt_cache_key,omitempty"`
}

type openaiReqMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type openaiContentPart struct {
	Type         string                 `json:"type"`
	Text         string                 `json:"text"`
	CacheControl *anthropicCacheControl `json:"cache_control,omitempty"`
}

// systemContent formats the system prompt message content. When routing to an
// Anthropic model through OpenRouter, wrap long prompts in a content-part
// array carrying cache_control so OpenRouter enables Anthropic prompt caching.
func (o *OpenAI) systemContent(prompt string) any {
	if o.name == "openrouter" && strings.HasPrefix(strings.ToLower(o.model), "anthropic/") && len(prompt) >= anthropicCacheMinChars {
		return []openaiContentPart{{
			Type:         "text",
			Text:         prompt,
			CacheControl: &anthropicCacheControl{Type: "ephemeral"},
		}}
	}
	return prompt
}

// openaiResponseFormat asks for structured output: a response that matches
// a JSON schema. OpenAI-compatible servers (Ollama, LM Studio) accept the
// same field.
type openaiResponseFormat struct {
	Type       string            `json:"type"`
	JSONSchema *openaiJSONSchema `json:"json_schema,omitempty"`
}

type openaiJSONSchema struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Strict      bool           `json:"strict"`
	Schema      map[string]any `json:"schema"`
}

// openaiFormat is the response_format for out.
func openaiFormat(out *Output) *openaiResponseFormat {
	return &openaiResponseFormat{
		Type: "json_schema",
		JSONSchema: &openaiJSONSchema{
			Name:        out.Name,
			Description: out.Description,
			Strict:      true,
			Schema:      out.Schema.jsonSchema(true),
		},
	}
}

// legacyMaxTokensFamilies are the OpenAI model families that still take
// max_tokens. Every family released after them (gpt-5, gpt-6, the o-series, ...)
// requires max_completion_tokens, so naming the old families rather than the
// new ones means a new model works without an edit here.
var legacyMaxTokensFamilies = []string{"gpt-4", "gpt-3.5", "chatgpt-"}

// modernOpenAIFamilies are the families known to require
// max_completion_tokens. They are only consulted for a custom
// PRISM_OPENAI_BASE_URL, where the model may be anything an OpenAI-compatible
// server hosts.
var modernOpenAIFamilies = []string{"gpt-5", "gpt-6", "o1", "o3", "o4"}

// isOfficialOpenAI reports whether baseURL is OpenAI's own API, judged by host
// so that an explicit PRISM_OPENAI_BASE_URL with a different path or a trailing
// slash still counts. An empty baseURL is the default endpoint.
func isOfficialOpenAI(baseURL string) bool {
	if baseURL == "" {
		return true
	}
	u, err := url.Parse(baseURL)
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Hostname(), "api.openai.com")
}

// usesMaxCompletionTokens reports whether model takes max_completion_tokens
// rather than max_tokens.
//
// On OpenAI's own endpoint (official), only the legacy families take
// max_tokens, and everything else, including models released after this was
// written, gets max_completion_tokens. On a custom OpenAI-compatible endpoint
// the model may be a Llama or Mistral served by a server that only knows
// max_tokens, so there only the known modern OpenAI families switch over.
// Fine-tuned ids ("ft:gpt-4o-mini:org::id") are judged by their base model.
func usesMaxCompletionTokens(model string, official bool) bool {
	m := strings.TrimPrefix(strings.ToLower(model), "ft:")
	if official {
		for _, legacy := range legacyMaxTokensFamilies {
			if strings.HasPrefix(m, legacy) {
				return false
			}
		}
		return true
	}
	for _, modern := range modernOpenAIFamilies {
		if strings.HasPrefix(m, modern) {
			return true
		}
	}
	return false
}

type openaiMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
	// Refusal is the model declining to answer, in place of Content.
	Refusal string `json:"refusal,omitempty"`
}

type openaiResponse struct {
	Choices []openaiChoice `json:"choices"`
	Usage   openaiUsage    `json:"usage"`
	// Error is set when a router (OpenRouter) answered 200 before the model
	// behind it failed.
	Error *openaiError `json:"error"`
}

type openaiError struct {
	Message string `json:"message"`
	// Code is an HTTP status from OpenRouter; other servers send a string.
	Code json.RawMessage `json:"code"`
}

// err is the error the same failure has as an HTTP status.
func (e *openaiError) err() error {
	status, _ := strconv.Atoi(strings.Trim(string(e.Code), `"`))
	switch {
	case status == http.StatusTooManyRequests:
		return newRateLimitError(nil, e.Message)
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return &authError{message: e.Message}
	case status >= 500 || status == http.StatusRequestTimeout:
		return newServerError(status, nil, e.Message)
	case status >= 400:
		return &requestError{status: status, body: e.Message}
	default:
		return &brokenResponse{msg: "error in response: " + e.Message}
	}
}

type openaiChoice struct {
	Message openaiMessage `json:"message"`
	// FinishReason is "length" when the output limit cut the response off.
	FinishReason string       `json:"finish_reason"`
	Error        *openaiError `json:"error"`
}

type openaiUsage struct {
	PromptTokens        int `json:"prompt_tokens"`
	CompletionTokens    int `json:"completion_tokens"` // reasoning included
	TotalTokens         int `json:"total_tokens"`
	PromptTokensDetails struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
	CompletionTokensDetails struct {
		ReasoningTokens int `json:"reasoning_tokens"`
	} `json:"completion_tokens_details"`
	// Cost is the call's charge in US dollars, which OpenRouter reports;
	// nil when the response has none.
	Cost *float64 `json:"cost"`
}

func (u openaiUsage) usage() Usage {
	usage := Usage{
		InputTokens:       u.PromptTokens,
		OutputTokens:      u.CompletionTokens,
		ReasoningTokens:   u.CompletionTokensDetails.ReasoningTokens,
		CachedInputTokens: u.PromptTokensDetails.CachedTokens,
	}
	if u.Cost != nil {
		usage.ReportedCostUSD, usage.CostReported = *u.Cost, true
	} else {
		usage.CostMissing = true
	}
	return usage
}
