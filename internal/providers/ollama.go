package providers

import (
	"net"
	"net/url"
	"os"
	"strings"
	"time"
)

const defaultOllamaURL = "http://localhost:11434"

// NewOllama creates a provider for Ollama and LM Studio via their
// OpenAI-compatible chat completions API. No API key is required by default.
func NewOllama(model string) (*OpenAI, error) {
	baseURL := ollamaURL(os.Getenv("OLLAMA_HOST"))

	// Normalize URL: strip trailing /, /v1, /v1/chat/completions
	baseURL = strings.TrimRight(baseURL, "/")
	baseURL = strings.TrimSuffix(baseURL, "/v1/chat/completions")
	baseURL = strings.TrimSuffix(baseURL, "/v1")

	// Optional API key for servers that require it (e.g., LM Studio)
	apiKey := os.Getenv("PRISM_OLLAMA_API_KEY")

	return &OpenAI{
		name:    "ollama",
		apiKey:  apiKey,
		model:   model,
		baseURL: baseURL + "/v1/chat/completions",
		client:  newHTTPClient(300 * time.Second),
	}, nil
}

// ollamaURL is the server's URL for OLLAMA_HOST, which Ollama itself reads as
// the address to listen on: a host, a port or both, without a scheme, and
// often 0.0.0.0, which is every address to a server and none to a client.
func ollamaURL(host string) string {
	host = strings.TrimSpace(host)
	if host == "" {
		return defaultOllamaURL
	}
	bare := !strings.Contains(host, "://")
	if bare {
		host = "http://" + host
	}
	u, err := url.Parse(host)
	if err != nil {
		return host // the request reports it
	}
	name, port := u.Hostname(), u.Port()
	if bare && port == "" {
		port = "11434"
	}
	switch name {
	case "", "0.0.0.0", "::":
		name = "127.0.0.1"
	}
	switch {
	case port != "":
		u.Host = net.JoinHostPort(name, port)
	case name != u.Hostname():
		u.Host = name
	}
	return u.String()
}
