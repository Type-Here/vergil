// Package setup reports how vergil is set up for a project: which agents
// have the plugin, the effective settings and where they come from. It only
// reads the agents' files, never writes them.
package setup

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/Type-Here/vergil/internal/config"
)

// PluginID is the plugin's id in the marketplace, for every agent.
const PluginID = "vergil@vergil"

// codexApprovalTable is the Codex setting that lets annotate run unprompted.
const codexApprovalTable = `[plugins."vergil@vergil".mcp_servers.vergil.tools.annotate]`

// Agent is the state of one coding agent.
type Agent struct {
	ID        string `json:"id"` // "claude", "codex"
	Name      string `json:"name"`
	CLI       bool   `json:"cli"`       // its command is on the PATH
	Connected bool   `json:"connected"` // the Vergil plugin is installed (and enabled)
	Version   string `json:"version,omitempty"`
	// NeedsApproval: Codex will ask before every annotate call.
	NeedsApproval bool `json:"needsApproval,omitempty"`
}

// Setting is an effective value and where it came from.
type Setting struct {
	Value  string `json:"value"`
	Source string `json:"source"` // config.Source*
}

type Status struct {
	Version        string  `json:"version"`
	Root           string  `json:"root"`
	Language       Setting `json:"language"`
	Explanations   Setting `json:"explanations"`
	DetailProvider Setting `json:"detailProvider"`
	DetailModel    Setting `json:"detailModel"`
	UserFile       string  `json:"userFile"`
	ProjectFile    string  `json:"projectFile"`
	ConfigError    string  `json:"configError,omitempty"`
	Agents         []Agent `json:"agents"`
}

// Env locates the agents' files; tests replace it.
type Env struct {
	Getenv   func(string) string
	Home     string
	LookPath func(string) (string, error)
}

// DefaultEnv uses the real environment.
func DefaultEnv() Env {
	home, _ := os.UserHomeDir()
	return Env{Getenv: os.Getenv, Home: home, LookPath: exec.LookPath}
}

// Read builds the status of a project.
func Read(root, version string, env Env) Status {
	c, src, err := config.Explain(root)
	st := Status{
		Version:        version,
		Root:           root,
		Language:       Setting{c.Language, src.Of("language")},
		Explanations:   Setting{c.Level(), src.Of("explanations")},
		DetailProvider: Setting{c.Detail.Provider, src.Of("detail.provider")},
		DetailModel:    Setting{c.Detail.Model, src.Of("detail.model")},
		UserFile:       config.UserFile(),
		ProjectFile:    config.ProjectFile(root),
		Agents:         []Agent{claude(env), codex(env)},
	}
	if err != nil {
		st.ConfigError = err.Error()
	}
	return st
}

func onPath(env Env, cmd string) bool {
	_, err := env.LookPath(cmd)
	return err == nil
}

func dirFrom(env Env, variable, fallback string) string {
	if d := env.Getenv(variable); d != "" {
		return d
	}
	return filepath.Join(env.Home, fallback)
}

// claude reads ~/.claude/plugins/installed_plugins.json.
func claude(env Env) Agent {
	a := Agent{ID: "claude", Name: "Claude Code", CLI: onPath(env, "claude")}
	b, err := os.ReadFile(filepath.Join(dirFrom(env, "CLAUDE_CONFIG_DIR", ".claude"), "plugins", "installed_plugins.json"))
	if err != nil {
		return a
	}
	var f struct {
		Plugins map[string][]struct {
			Version string `json:"version"`
		} `json:"plugins"`
	}
	if json.Unmarshal(b, &f) == nil {
		if inst := f.Plugins[PluginID]; len(inst) > 0 {
			a.Connected, a.Version = true, inst[0].Version
		}
	}
	return a
}

// codex reads ~/.codex/config.toml. A full TOML parser is not needed: the
// plugin table and the approval table have fixed headers.
func codex(env Env) Agent {
	a := Agent{ID: "codex", Name: "Codex CLI", CLI: onPath(env, "codex")}
	b, err := os.ReadFile(filepath.Join(dirFrom(env, "CODEX_HOME", ".codex"), "config.toml"))
	if err != nil {
		return a
	}
	text := string(b)
	if body, ok := table(text, `[plugins."vergil@vergil"]`); ok && !strings.Contains(strings.ReplaceAll(body, " ", ""), "enabled=false") {
		a.Connected = true
	}
	body, ok := table(text, codexApprovalTable)
	a.NeedsApproval = a.Connected && !(ok && strings.Contains(strings.ReplaceAll(body, " ", ""), `approval_mode="approve"`))
	return a
}

// table returns the lines of a TOML table, up to the next table header.
func table(text, header string) (string, bool) {
	i := strings.Index(text, header)
	if i < 0 {
		return "", false
	}
	rest := text[i+len(header):]
	if j := strings.Index(rest, "\n["); j >= 0 {
		rest = rest[:j]
	}
	return rest, true
}
