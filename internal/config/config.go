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

// Sources of a setting, as shown to the user.
const (
	SourceDefault = "default"
	SourceUser    = "user file"
	SourceProject = "project file"
	SourceEnv     = "environment" // the plugin's userConfig, the IDE settings
)

// Sources tells where each non-default setting came from, keyed by its
// JSON path ("language", "detail.provider"...).
type Sources map[string]string

// Of returns the source of a key, SourceDefault when it was not set.
func (s Sources) Of(key string) string {
	if v, ok := s[key]; ok {
		return v
	}
	return SourceDefault
}

// ProjectFile is the path of a project's configuration file.
func ProjectFile(projectRoot string) string {
	return filepath.Join(projectRoot, ".vergil", "config.json")
}

// Load resolves the configuration for a project root.
func Load(projectRoot string) (Config, error) {
	c, _, err := Explain(projectRoot)
	return c, err
}

// Explain resolves the configuration and tells where each value came from.
func Explain(projectRoot string) (Config, Sources, error) {
	c := defaults()
	src := Sources{}
	for _, f := range []struct{ path, source string }{{UserFile(), SourceUser}, {ProjectFile(projectRoot), SourceProject}} {
		if f.path == "" {
			continue
		}
		if err := merge(&c, src, f.path, f.source); err != nil {
			c.Detail = c.Detail.withDefaults()
			return c, src, err
		}
	}
	applyEnv(&c, src, os.Getenv)
	c.Detail = c.Detail.withDefaults()
	return c, src, nil
}

type field struct {
	key string
	dst func(*Config) *string
	src func(*Config) string
}

var fields = []field{
	{"language", func(c *Config) *string { return &c.Language }, func(c *Config) string { return c.Language }},
	{"detail.provider", func(c *Config) *string { return &c.Detail.Provider }, func(c *Config) string { return c.Detail.Provider }},
	{"detail.model", func(c *Config) *string { return &c.Detail.Model }, func(c *Config) string { return c.Detail.Model }},
	{"detail.baseUrl", func(c *Config) *string { return &c.Detail.BaseURL }, func(c *Config) string { return c.Detail.BaseURL }},
	{"detail.apiKeyEnv", func(c *Config) *string { return &c.Detail.APIKeyEnv }, func(c *Config) string { return c.Detail.APIKeyEnv }},
	{"detail.command", func(c *Config) *string { return &c.Detail.Command }, func(c *Config) string { return c.Detail.Command }},
}

var envNames = map[string]string{
	"language":         "VERGIL_LANGUAGE",
	"detail.provider":  "VERGIL_DETAIL_PROVIDER",
	"detail.model":     "VERGIL_DETAIL_MODEL",
	"detail.baseUrl":   "VERGIL_DETAIL_BASE_URL",
	"detail.apiKeyEnv": "VERGIL_DETAIL_API_KEY_ENV",
	"detail.command":   "VERGIL_DETAIL_COMMAND",
}

func merge(c *Config, src Sources, path, source string) error {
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
	for _, fd := range fields {
		if set(fd.dst(c), fd.src(&f)) {
			src[fd.key] = source
		}
	}
	return nil
}

func applyEnv(c *Config, src Sources, getenv func(string) string) {
	for _, fd := range fields {
		if set(fd.dst(c), getenv(envNames[fd.key])) {
			src[fd.key] = SourceEnv
		}
	}
}

// set overrides dst with a non-blank value and reports whether it did.
// Unexpanded placeholders such as "${user_config.language}" count as blank.
func set(dst *string, v string) bool {
	v = strings.TrimSpace(v)
	if v == "" || strings.Contains(v, "${") {
		return false
	}
	*dst = v
	return true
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
