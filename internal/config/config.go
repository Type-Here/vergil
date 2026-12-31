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
	// Explanations: which changes the agent explains (ExplainAlways,
	// ExplainEssential, ExplainOff). Unknown values count as ExplainAlways.
	Explanations string `json:"explanations,omitempty"`
	// WhysToAgent: "on" gives the agent the approved whys of the code it
	// edits, and the why tool. Off by default.
	WhysToAgent string `json:"whysToAgent,omitempty"`
	Detail      Detail `json:"detail,omitempty"`
}

// TellsWhys reports whether saved whys go back to the agent.
func (c Config) TellsWhys() bool {
	return strings.EqualFold(strings.TrimSpace(c.WhysToAgent), "on")
}

// Explanation levels.
const (
	ExplainAlways    = "always"    // every change, imports included
	ExplainEssential = "essential" // what is not obvious: Vergil skips imports, comments, whitespace; the agent judges the rest
	ExplainOff       = "off"       // none: Vergil records the changes without a why
)

// Level returns the explanation level, ExplainAlways for unknown values.
func (c Config) Level() string {
	switch l := strings.ToLower(strings.TrimSpace(c.Explanations)); l {
	case ExplainEssential, ExplainOff:
		return l
	}
	return ExplainAlways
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
	{"explanations", func(c *Config) *string { return &c.Explanations }, func(c *Config) string { return c.Explanations }},
	{"whysToAgent", func(c *Config) *string { return &c.WhysToAgent }, func(c *Config) string { return c.WhysToAgent }},
	{"detail.provider", func(c *Config) *string { return &c.Detail.Provider }, func(c *Config) string { return c.Detail.Provider }},
	{"detail.model", func(c *Config) *string { return &c.Detail.Model }, func(c *Config) string { return c.Detail.Model }},
	{"detail.baseUrl", func(c *Config) *string { return &c.Detail.BaseURL }, func(c *Config) string { return c.Detail.BaseURL }},
	{"detail.apiKeyEnv", func(c *Config) *string { return &c.Detail.APIKeyEnv }, func(c *Config) string { return c.Detail.APIKeyEnv }},
	{"detail.command", func(c *Config) *string { return &c.Detail.Command }, func(c *Config) string { return c.Detail.Command }},
}

var envNames = map[string]string{
	"language":         "VERGIL_LANGUAGE",
	"explanations":     "VERGIL_EXPLANATIONS",
	"whysToAgent":      "VERGIL_WHYS_TO_AGENT",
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

// SetProject writes one top-level setting into the project file, keeping
// the others as they are. An empty value removes the setting.
func SetProject(projectRoot, key, value string) error {
	path := ProjectFile(projectRoot)
	m := map[string]any{}
	b, err := os.ReadFile(path)
	switch {
	case err == nil:
		if err := json.Unmarshal(b, &m); err != nil {
			return errors.New(path + ": " + err.Error())
		}
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}
	if value == "" {
		delete(m, key)
	} else {
		m[key] = value
	}
	out, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, append(out, '\n'), 0o644)
}
