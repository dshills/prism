package providers

import "strings"

// DefaultRPM returns the conservative default requests-per-minute rate limit
// for a named provider. Returns 0 (unlimited) for local providers.
func DefaultRPM(name string) int {
	switch strings.ToLower(name) {
	case "anthropic":
		return 50
	case "openai":
		return 60
	case "gemini":
		return 60
	case "ollama", "lmstudio":
		return 0
	default:
		return 60
	}
}

// DefaultMaxConcurrency returns the default number of concurrent LLM calls
// for a named provider. Local providers can handle more concurrency since
// they are not subject to network rate limits.
func DefaultMaxConcurrency(name string) int {
	switch strings.ToLower(name) {
	case "ollama", "lmstudio":
		return 16
	default:
		return 8
	}
}

// ModelInfo describes a provider and its known models.
type ModelInfo struct {
	Provider string   `json:"provider"`
	Models   []string `json:"models"`
}

// KnownModels returns the catalog of known providers and representative models.
func KnownModels() []ModelInfo {
	return []ModelInfo{
		{Provider: "anthropic", Models: []string{"claude-sonnet-4-6", "claude-opus-4-6", "claude-haiku-4-5"}},
		{Provider: "openai", Models: []string{"gpt-5.3-codex", "gpt-5.3-codex-spark", "gpt-5.2-codex", "gpt-5.2", "gpt-4.1-mini", "o3-mini"}},
		{Provider: "gemini", Models: []string{"gemini-3-flash-preview", "gemini-3-pro-preview", "gemini-2.5-flash", "gemini-2.5-pro"}},
		{Provider: "ollama", Models: []string{"llama3.3", "llama3.2", "llama3.1", "codellama", "qwen2.5-coder", "deepseek-coder-v2"}},
		{Provider: "wafer", Models: []string{"GLM-5.3", "GLM-5.3-Flash", "DeepSeek-V4.1-Flash", "DeepSeek-V4-Pro", "Kimi-K3"}},
		{Provider: "openrouter", Models: []string{"openai/gpt-6.1-terra", "openai/gpt-6-luna-pro", "google/gemini-3.8-flash", "reflection/beam-1.0-501b-a23b", "nvidia/nemotron-3.5-super-vl", "openai/gpt-6.1-sol", "anthropic/claude-opus-5.5"}},
	}
}
