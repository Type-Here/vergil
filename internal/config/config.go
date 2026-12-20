// Package config resolves vergil's settings. Later sources override
// earlier ones: defaults, the user file (<user config dir>/vergil/config.json),
// the project file (.vergil/config.json), then environment variables (set
// by the Claude Code plugin's userConfig or by the IDE extension).
//
// API keys are never stored in these files: the configuration names the
// environment variable that holds the key.
package config

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Detail configures the model that writes summaries and line-by-line
// explanations on demand.
type Detail struct {
	// Provider: "claude" (Claude Code CLI with the user's subscription),
	// "openai" (any OpenAI-compatible endpoint), "ollama" (local), "off".
	Provider  string `json:"provider,omitempty"`
	Model     string `json:"model,omitempty"`
	BaseURL   string `json:"baseUrl,omitempty"`   // openai, ollama
	APIKeyEnv string `json:"apiKeyEnv,omitempty"` // openai: variable holding the key
	Command   string `json:"command,omitempty"`   // claude: path of the CLI
}

type Config struct {
	// Language of the explanations, e.g. "Italian". Empty: the language the
	// user writes to the agent in.
	Language string `json:"language,omitempty"`
	Detail   Detail `json:"detail,omitempty"`
}

// Providers and their defaults.
const (
	ProviderClaude = "claude"
	ProviderOpenAI = "openai"
	ProviderOllama = "ollama"
	ProviderOff    = "off"
)

func defaults() Config {
	return Config{Detail: Detail{Provider: ProviderClaude}}
}

// UserFile is the path of the user-level configuration file.
func UserFile() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "vergil", "config.json")
}

// Load resolves the configuration for a project root.
func Load(projectRoot string) (Config, error) {
	c := defaults()
	for _, path := range []string{UserFile(), filepath.Join(projectRoot, ".vergil", "config.json")} {
		if path == "" {
			continue
		}
		if err := merge(&c, path); err != nil {
			return c, err
		}
	}
	applyEnv(&c, os.Getenv)
	c.Detail = c.Detail.withDefaults()
	return c, nil
}

func merge(c *Config, path string) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var f Config
	if err := json.Unmarshal(b, &f); err != nil {
		return errors.New(path + ": " + err.Error())
	}
	set(&c.Language, f.Language)
	set(&c.Detail.Provider, f.Detail.Provider)
	set(&c.Detail.Model, f.Detail.Model)
	set(&c.Detail.BaseURL, f.Detail.BaseURL)
	set(&c.Detail.APIKeyEnv, f.Detail.APIKeyEnv)
	set(&c.Detail.Command, f.Detail.Command)
	return nil
}

func applyEnv(c *Config, getenv func(string) string) {
	set(&c.Language, getenv("VERGIL_LANGUAGE"))
	set(&c.Detail.Provider, getenv("VERGIL_DETAIL_PROVIDER"))
	set(&c.Detail.Model, getenv("VERGIL_DETAIL_MODEL"))
	set(&c.Detail.BaseURL, getenv("VERGIL_DETAIL_BASE_URL"))
	set(&c.Detail.APIKeyEnv, getenv("VERGIL_DETAIL_API_KEY_ENV"))
	set(&c.Detail.Command, getenv("VERGIL_DETAIL_COMMAND"))
}

// set overrides dst with a non-blank value. Unexpanded placeholders such as
// "${user_config.language}" count as blank.
func set(dst *string, v string) {
	v = strings.TrimSpace(v)
	if v == "" || strings.HasPrefix(v, "${") {
		return
	}
	*dst = v
}

func (d Detail) withDefaults() Detail {
	d.Provider = strings.ToLower(d.Provider)
	switch d.Provider {
	case ProviderClaude:
		if d.Model == "" {
			d.Model = "haiku"
		}
		if d.Command == "" {
			d.Command = "claude"
		}
	case ProviderOllama:
		if d.BaseURL == "" {
			d.BaseURL = "http://localhost:11434/v1"
		}
	case ProviderOpenAI:
		if d.BaseURL == "" {
			d.BaseURL = "https://api.openai.com/v1"
		}
		if d.APIKeyEnv == "" {
			d.APIKeyEnv = "OPENAI_API_KEY"
		}
	}
	return d
}
