package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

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

// Load reads the settings file at path over the defaults. A missing file
// yields the defaults.
func Load(path string) (Settings, error) {
	s := Defaults()
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return Settings{}, fmt.Errorf("settings: %w", err)
	}
	json.Unmarshal(data, &s)
	if err := s.validate(); err != nil {
		return Settings{}, err
	}
	return s, nil
}

// Save writes s to path, replacing the file atomically: it is written to a
// temporary file in the same directory and renamed over path.
func Save(path string, s Settings) error {
	if err := s.validate(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("settings: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".settings-*.json")
	if err != nil {
		return fmt.Errorf("settings: %w", err)
	}
	defer os.Remove(tmp.Name())
	_, werr := tmp.Write(data)
	tmp.Close()
	if werr != nil {
		return fmt.Errorf("settings: write %s: %w", tmp.Name(), werr)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("settings: %w", err)
	}
	return nil
}
