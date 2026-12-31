// Package setup reports how vergil is set up for a project: which agents
// have the plugin, the effective settings and where they come from. It only
// reads the agents' files, never writes them.
package setup

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/Type-Here/vergil/internal/config"
	"github.com/Type-Here/vergil/internal/signals"
	"github.com/Type-Here/vergil/internal/store"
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
	// OS the agent last ran on, when it is not the backend's (e.g. WSL).
	OS string `json:"os,omitempty"`
	// Steps is the chain from the plugin to the first explanation, in order;
	// empty when the plugin is not there.
	Steps   []Step `json:"steps,omitempty"`
	Problem string `json:"problem,omitempty"` // Problem*: why the chain stops
}

// Step ids and states of the chain.
const (
	StepPlugin    = "plugin"    // the plugin is installed
	StepHook      = "hook"      // the agent worked in this project
	StepMCP       = "mcp"       // its MCP server runs
	StepExplained = "explained" // it wrote an explanation

	StateOK   = "ok"
	StateWait = "wait" // not seen yet: nothing says it is broken
	StateFail = "fail"
)

// Problems the signals prove. The IDE words them.
const (
	ProblemHooks        = "hooksSilent"  // the MCP server answers, but no hook ever ran
	ProblemMCP          = "mcpSilent"    // changes left unexplained, and the MCP server never seen
	ProblemUnexplained  = "notExplained" // the last request asked for was not explained, with the server running
	ProblemPluginOld    = "pluginOld"    // the plugin is older than this backend
	ProblemExtensionOld = "extensionOld" // the plugin is newer than this backend
)

// Step is one link of the chain.
type Step struct {
	ID    string    `json:"id"`
	State string    `json:"state"`
	At    time.Time `json:"at,omitzero"` // when it was last seen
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
	WhysToAgent    Setting `json:"whysToAgent"` // "on" or "off"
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
		WhysToAgent:    Setting{onOff(c.TellsWhys()), src.Of("whysToAgent")},
		DetailProvider: Setting{c.Detail.Provider, src.Of("detail.provider")},
		DetailModel:    Setting{c.Detail.Model, src.Of("detail.model")},
		UserFile:       config.UserFile(),
		ProjectFile:    config.ProjectFile(root),
		Agents:         []Agent{claude(env), codex(env)},
	}
	if err != nil {
		st.ConfigError = err.Error()
	}
	if s, err := store.New(root); err == nil {
		seen := signals.Load(s)
		for i := range st.Agents {
			diagnose(&st.Agents[i], seen[st.Agents[i].ID], version, c.Level())
		}
	}
	return st
}

// diagnose fills the chain of an agent from what was seen of it.
func diagnose(a *Agent, seen signals.Agent, version, level string) {
	alive := !seen.Hook.IsZero() || !seen.MCP.IsZero()
	// A development plugin (--plugin-dir) is not in the agents' files.
	if !a.Connected && !(alive && development(seen.Version)) {
		return
	}
	if seen.OS != "" && seen.OS != runtime.GOOS {
		a.OS = seen.OS
	}
	step := func(id string, at time.Time) *Step {
		st := Step{ID: id, State: StateWait, At: at}
		if !at.IsZero() {
			st.State = StateOK
		}
		a.Steps = append(a.Steps, st)
		return &a.Steps[len(a.Steps)-1]
	}
	fail := func(st *Step, problem string) {
		st.State = StateFail
		if a.Problem == "" {
			a.Problem = problem
		}
	}
	step(StepPlugin, time.Time{}).State = StateOK
	// Claude Code starts the server before any request, so there a missing
	// hook proves nothing; Codex's server is seen when it answers a call.
	if st := step(StepHook, seen.Hook); st.State != StateOK && a.ID == signals.Codex && !seen.MCP.IsZero() {
		fail(st, ProblemHooks)
	}
	unexplained := level != config.ExplainOff && seen.Unexplained.After(seen.Annotate)
	if st := step(StepMCP, seen.MCP); st.State != StateOK && unexplained {
		fail(st, ProblemMCP)
	}
	if level != config.ExplainOff {
		if st := step(StepExplained, seen.Annotate); unexplained && !seen.MCP.IsZero() {
			fail(st, ProblemUnexplained)
		}
	}
	if a.Problem == "" && a.Connected {
		plugin := a.Version
		if plugin == "" {
			plugin = seen.Version
		}
		switch compare(plugin, version) {
		case -1:
			a.Problem = ProblemPluginOld
		case 1:
			a.Problem = ProblemExtensionOld
		}
	}
}

func development(version string) bool { return strings.Contains(version, "dev") }

// numbers parses "1.2.3"; ok is false for anything else, such as a
// development build.
func numbers(version string) (n [3]int, ok bool) {
	parts := strings.Split(version, ".")
	if len(parts) != 3 {
		return n, false
	}
	for i, p := range parts {
		v, err := strconv.Atoi(p)
		if err != nil {
			return n, false
		}
		n[i] = v
	}
	return n, true
}

// compare orders two release versions: -1, 0 or 1; 0 when either is not one.
func compare(a, b string) int {
	x, okX := numbers(a)
	y, okY := numbers(b)
	if !okX || !okY {
		return 0
	}
	for i := range x {
		if x[i] < y[i] {
			return -1
		}
		if x[i] > y[i] {
			return 1
		}
	}
	return 0
}

// codexVersion returns the newest version of the plugin in Codex's cache
// (plugins/cache/<marketplace>/<plugin>/<version>), "" when there is none.
func codexVersion(home string) string {
	entries, _ := os.ReadDir(filepath.Join(home, "plugins", "cache", "vergil", "vergil"))
	best := ""
	for _, e := range entries {
		if _, ok := numbers(e.Name()); ok && e.IsDir() && (best == "" || compare(e.Name(), best) > 0) {
			best = e.Name()
		}
	}
	return best
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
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
	home := dirFrom(env, "CODEX_HOME", ".codex")
	b, err := os.ReadFile(filepath.Join(home, "config.toml"))
	if err != nil {
		return a
	}
	text := string(b)
	if body, ok := table(text, `[plugins."vergil@vergil"]`); ok && !strings.Contains(strings.ReplaceAll(body, " ", ""), "enabled=false") {
		a.Connected, a.Version = true, codexVersion(home)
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
