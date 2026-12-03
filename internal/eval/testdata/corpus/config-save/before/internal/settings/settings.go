package settings

import "errors"

// Settings is the agent's on-disk configuration.
type Settings struct {
	ServerURL   string   `json:"serverUrl"`
	PollSeconds int      `json:"pollSeconds"`
	MaxUploadMB int      `json:"maxUploadMb"`
	Tags        []string `json:"tags,omitempty"`
}

// Defaults returns the settings an agent starts with.
func Defaults() Settings {
	return Settings{
		ServerURL:   "https://collector.internal:8443",
		PollSeconds: 30,
		MaxUploadMB: 64,
	}
}

func (s Settings) validate() error {
	if s.ServerURL == "" {
		return errors.New("settings: serverUrl is empty")
	}
	if s.PollSeconds < 1 {
		return errors.New("settings: pollSeconds must be at least 1")
	}
	if s.MaxUploadMB <= 0 {
		return errors.New("settings: maxUploadMb must be positive")
	}
	return nil
}
