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

const geminiAPIURL = "https://generativelanguage.googleapis.com/v1beta/models"

// Gemini implements the Reviewer interface for Google's Gemini API.
type Gemini struct {
	apiKey string
	model  string
	client *http.Client
	schema schemaSupport
	effort effortSupport
	outCap outputCap
}

// NewGemini creates a new Gemini provider.
func NewGemini(model string) (*Gemini, error) {
	key := os.Getenv("GEMINI_API_KEY")
	if key == "" {
		key = os.Getenv("GOOGLE_API_KEY")
	}
	if key == "" {
		return nil, fmt.Errorf("GEMINI_API_KEY (or GOOGLE_API_KEY) environment variable is not set")
	}
	return &Gemini{
		apiKey: key,
		model:  model,
		client: newHTTPClient(300 * time.Second),
	}, nil
}

func (g *Gemini) Name() string { return "gemini" }

func (g *Gemini) Review(ctx context.Context, req ReviewRequest) (ReviewResponse, error) {
	// A model without a response schema or a thinking level refuses the
	// field and is asked again without it.
	return sendCapped(req, &g.outCap, func(req ReviewRequest) (ReviewResponse, error) {
		return sendOptional(req, &g.schema, &g.effort, func(structured, withEffort bool) (ReviewResponse, error) {
			return g.review(ctx, req, structured, withEffort)
		})
	})
}

// review sends one review request, asking for structured output when
// structured is true and setting the thinking level when withEffort is.
func (g *Gemini) review(ctx context.Context, req ReviewRequest, structured, withEffort bool) (ReviewResponse, error) {
	url := fmt.Sprintf("%s/%s:generateContent", geminiAPIURL, g.model)

	body := geminiRequest{
		SystemInstruction: &geminiContent{
			Parts: []geminiPart{{Text: req.SystemPrompt}},
		},
		Contents: []geminiContent{
			{
				Role:  "user",
				Parts: []geminiPart{{Text: req.UserPrompt}},
			},
		},
		GenerationConfig: &geminiGenConfig{
			MaxOutputTokens: req.MaxTokens,
		},
	}
	if body.GenerationConfig.MaxOutputTokens == 0 {
		body.GenerationConfig.MaxOutputTokens = 4096
	}
	if req.Temperature > 0 {
		body.GenerationConfig.Temperature = &req.Temperature
	}
	if structured {
		body.GenerationConfig.ResponseMimeType = "application/json"
		body.GenerationConfig.ResponseSchema = req.Output.Schema.geminiSchema()
	}
	if withEffort {
		body.GenerationConfig.ThinkingConfig = geminiThinkingFor(g.model, req.Effort, body.GenerationConfig.MaxOutputTokens)
	}

	payload, err := json.Marshal(body)
	if err != nil {
		return ReviewResponse{}, fmt.Errorf("marshaling request: %w", err)
	}

	headers := map[string]string{"x-goog-api-key": g.apiKey}
	return doJSONRequest(ctx, g.client, url, headers, payload, g.Name(), g.model,
		func(respBody []byte, resp *ReviewResponse, cost *spent) error {
			var result geminiResponse
			if err := json.Unmarshal(respBody, &result); err != nil {
				cost.unread()
				return &brokenResponse{msg: "parsing response", err: err}
			}

			// Recorded before any check, so a cut-off answer reports its tokens.
			*resp = ReviewResponse{Provider: g.Name(), Model: g.model, Usage: result.UsageMetadata.usage()}
			cost.answered(resp.Usage)
			if len(result.Candidates) > 0 && result.Candidates[0].FinishReason == "MAX_TOKENS" {
				return &truncatedError{maxTokens: body.GenerationConfig.MaxOutputTokens}
			}
			// A blocked prompt, and a stop other than STOP (SAFETY, RECITATION,
			// ...), are answers Gemini withheld: asking again gets the same.
			if len(result.Candidates) == 0 {
				if r := result.PromptFeedback.BlockReason; r != "" {
					return fmt.Errorf("no content in response (prompt blocked: %s)", r)
				}
				return &brokenResponse{msg: "no content in response"}
			}
			normal := result.Candidates[0].FinishReason == "" || result.Candidates[0].FinishReason == "STOP"
			if len(result.Candidates[0].Content.Parts) == 0 {
				if !normal {
					return fmt.Errorf("no content in response (finish reason %q)", result.Candidates[0].FinishReason)
				}
				return &brokenResponse{msg: "no content in response"}
			}

			var content strings.Builder
			for _, part := range result.Candidates[0].Content.Parts {
				if part.Thought {
					continue
				}
				content.WriteString(part.Text)
			}
			text := content.String()
			if text == "" {
				if !normal {
					return fmt.Errorf("empty text content in API response (finish reason %q)", result.Candidates[0].FinishReason)
				}
				return &brokenResponse{msg: "empty text content in API response"}
			}

			resp.Content = text
			resp.TokensUsed = result.UsageMetadata.TotalTokenCount
			return nil
		})
}

type geminiRequest struct {
	SystemInstruction *geminiContent   `json:"systemInstruction,omitempty"`
	Contents          []geminiContent  `json:"contents"`
	GenerationConfig  *geminiGenConfig `json:"generationConfig,omitempty"`
}

type geminiContent struct {
	Role  string       `json:"role,omitempty"`
	Parts []geminiPart `json:"parts"`
}

type geminiPart struct {
	Text    string `json:"text"`
	Thought bool   `json:"thought,omitempty"`
}

type geminiGenConfig struct {
	MaxOutputTokens  int      `json:"maxOutputTokens,omitempty"`
	Temperature      *float64 `json:"temperature,omitempty"`
	ResponseMimeType string   `json:"responseMimeType,omitempty"`
	// ResponseSchema constrains the JSON response (structured output).
	ResponseSchema map[string]any        `json:"responseSchema,omitempty"`
	ThinkingConfig *geminiThinkingConfig `json:"thinkingConfig,omitempty"`
}

// geminiThinkingConfig sets how much a thinking model thinks. Gemini 2.5
// models take a token budget (thinkingBudget) and refuse thinkingLevel, while
// Gemini 3+ models take thinkingLevel.
type geminiThinkingConfig struct {
	ThinkingLevel  string `json:"thinkingLevel,omitempty"`
	ThinkingBudget *int   `json:"thinkingBudget,omitempty"`
}

// geminiThinkingFor builds the thinkingConfig appropriate for model and effort.
// On Gemini 2.5, thinking tokens count against maxOutputTokens, so any positive
// budget is capped to at most half of maxOutputTokens to reserve room for the
// visible response.
func geminiThinkingFor(model, effort string, maxOutputTokens int) *geminiThinkingConfig {
	if strings.Contains(strings.ToLower(model), "gemini-2.5") {
		if budget, ok := gemini25ThinkingBudget(effort); ok {
			if budget > 0 && maxOutputTokens > 0 {
				budget = min(budget, maxOutputTokens/2)
			}
			return &geminiThinkingConfig{ThinkingBudget: &budget}
		}
	}
	return &geminiThinkingConfig{ThinkingLevel: effort}
}

func gemini25ThinkingBudget(effort string) (int, bool) {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "none":
		return 0, true
	case "minimal":
		return 512, true
	case "low":
		return 1024, true
	case "medium":
		return 4096, true
	case "high":
		return 8192, true
	case "xhigh", "max":
		return 16384, true
	default:
		return 0, false
	}
}

type geminiResponse struct {
	Candidates    []geminiCandidate `json:"candidates"`
	UsageMetadata geminiUsage       `json:"usageMetadata"`
	// PromptFeedback.BlockReason is set when Gemini blocked the prompt
	// itself, and there are no candidates.
	PromptFeedback struct {
		BlockReason string `json:"blockReason"`
	} `json:"promptFeedback"`
}

type geminiCandidate struct {
	Content geminiContent `json:"content"`
	// FinishReason is "MAX_TOKENS" when the output limit cut the response
	// off.
	FinishReason string `json:"finishReason"`
}

type geminiUsage struct {
	PromptTokenCount        int `json:"promptTokenCount"`
	CandidatesTokenCount    int `json:"candidatesTokenCount"` // visible output only
	ThoughtsTokenCount      int `json:"thoughtsTokenCount"`
	CachedContentTokenCount int `json:"cachedContentTokenCount"`
	TotalTokenCount         int `json:"totalTokenCount"`
}

// usage counts thinking as output, as it is billed.
func (u geminiUsage) usage() Usage {
	return Usage{
		InputTokens:       u.PromptTokenCount,
		OutputTokens:      u.CandidatesTokenCount + u.ThoughtsTokenCount,
		ReasoningTokens:   u.ThoughtsTokenCount,
		CachedInputTokens: u.CachedContentTokenCount,
		CostMissing:       true, // Gemini reports no cost
	}
}
