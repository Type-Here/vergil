// Package signals records signs of life of the agents working on a project:
// the last hook, the MCP server, the last explanation. The setup section
// reads them to tell where the chain from the agent to the IDE stops. They
// are written as a side effect of normal work: no test request, no tokens.
package signals

import (
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/Type-Here/vergil/internal/store"
)

// Version of this binary, set by cmd/vergil. The plugin's launcher picks the
// binary of its own version, so it is also the plugin's version.
var Version = "dev"

// Agent ids, as in package setup.
const (
	Claude = "claude"
	Codex  = "codex"
)

const file = "state/agents.json"

// hookEvery limits how often hooks rewrite the file: they run on every tool call.
const hookEvery = time.Minute

// Agent is what was last seen of one agent in the project.
type Agent struct {
	Version  string    `json:"version"`
	OS       string    `json:"os"`
	Hook     time.Time `json:"hook,omitzero"`     // a hook ran
	MCP      time.Time `json:"mcp,omitzero"`      // the MCP server started, or answered a call
	Annotate time.Time `json:"annotate,omitzero"` // annotate saved an explanation
	// Unexplained: the agent finished a turn without calling annotate, even
	// though it was asked to.
	Unexplained time.Time `json:"unexplained,omitzero"`
}

// Kind is one of the signals.
type Kind int

const (
	Hook Kind = iota
	MCP
	Annotate
	Unexplained
)

// Load returns the signals by agent id. A missing or broken file means none.
func Load(s *store.Store) map[string]Agent {
	m := map[string]Agent{}
	if s.ReadState(file, &m) != nil || m == nil {
		return map[string]Agent{}
	}
	return m
}

// Mark records signals of an agent. Two processes writing at the same moment
// can lose one of the signals; the next one repairs it.
func Mark(s *store.Store, agent string, now time.Time, kinds ...Kind) error {
	all := Load(s)
	a := all[agent]
	now = now.UTC()
	if len(kinds) == 1 && kinds[0] == Hook && a.Version == Version && a.OS == runtime.GOOS {
		if d := now.Sub(a.Hook); d >= 0 && d < hookEvery {
			return nil
		}
	}
	a.Version, a.OS = Version, runtime.GOOS
	for _, k := range kinds {
		switch k {
		case Hook:
			a.Hook = now
		case MCP:
			a.MCP = now
		case Annotate:
			a.Annotate = now
		case Unexplained:
			a.Unexplained = now
		}
	}
	all[agent] = a
	return s.WriteState(file, all)
}

// Exists reports whether the project already has a .vergil folder.
func Exists(s *store.Store) bool {
	fi, err := os.Stat(filepath.Join(s.Root, store.DirName))
	return err == nil && fi.IsDir()
}
