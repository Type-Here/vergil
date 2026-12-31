package setup

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Type-Here/vergil/internal/config"
	"github.com/Type-Here/vergil/internal/signals"
	"github.com/Type-Here/vergil/internal/testenv"
)

func env(t *testing.T, onPath ...string) (Env, string) {
	t.Helper()
	home := testenv.Home(t)
	vars := map[string]string{}
	paths := map[string]bool{}
	for _, p := range onPath {
		paths[p] = true
	}
	return Env{
		Getenv: func(k string) string { return vars[k] },
		Home:   home,
		LookPath: func(c string) (string, error) {
			if paths[c] {
				return "/usr/bin/" + c, nil
			}
			return "", errors.New("not found")
		},
	}, home
}

func write(t *testing.T, path, text string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o755)
	os.WriteFile(path, []byte(text), 0o644)
}

func TestNothingInstalled(t *testing.T) {
	e, _ := env(t)
	st := Read(t.TempDir(), "0.1.0", e)
	if len(st.Agents) != 2 || st.Agents[0].CLI || st.Agents[0].Connected || st.Agents[1].Connected {
		t.Fatalf("%+v", st.Agents)
	}
	if st.DetailProvider != (Setting{"claude", "default"}) || st.DetailModel.Value != "haiku" || st.Language.Value != "" {
		t.Fatalf("defaults: %+v", st)
	}
}

func TestAgentsConnected(t *testing.T) {
	e, home := env(t, "claude", "codex")
	write(t, filepath.Join(home, ".claude", "plugins", "installed_plugins.json"),
		`{"version":2,"plugins":{"vergil@vergil":[{"scope":"user","version":"0.1.0"}]}}`)
	write(t, filepath.Join(home, ".codex", "config.toml"), "model = \"x\"\n\n[plugins.\"vergil@vergil\"]\nenabled = true\n")
	root := t.TempDir()
	write(t, filepath.Join(root, ".vergil", "config.json"), `{"language":"Italian"}`)
	st := Read(root, "0.1.0", e)
	c, x := st.Agents[0], st.Agents[1]
	if !c.CLI || !c.Connected || c.Version != "0.1.0" {
		t.Fatalf("claude: %+v", c)
	}
	if !x.Connected || !x.NeedsApproval {
		t.Fatalf("codex: %+v", x)
	}
	if st.Language != (Setting{"Italian", "project file"}) {
		t.Fatalf("language: %+v", st.Language)
	}
	write(t, filepath.Join(home, ".codex", "config.toml"),
		"[plugins.\"vergil@vergil\"]\nenabled = true\n\n"+codexApprovalTable+"\napproval_mode = \"approve\"\n")
	if x := Read(root, "", e).Agents[1]; !x.Connected || x.NeedsApproval {
		t.Fatalf("codex approved: %+v", x)
	}
	write(t, filepath.Join(home, ".codex", "config.toml"), "[plugins.\"vergil@vergil\"]\nenabled = false\n[other]\n")
	if x := Read(root, "", e).Agents[1]; x.Connected {
		t.Fatalf("disabled plugin counted: %+v", x)
	}
}

func TestBrokenConfigIsReported(t *testing.T) {
	e, _ := env(t)
	root := t.TempDir()
	write(t, filepath.Join(root, ".vergil", "config.json"), "{bad")
	if st := Read(root, "", e); st.ConfigError == "" {
		t.Fatal("config error not reported")
	}
}

func TestChain(t *testing.T) {
	t0 := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Minute)
	const ok, wait, fail = StateOK, StateWait, StateFail
	for name, c := range map[string]struct {
		agent   Agent
		seen    signals.Agent
		level   string
		states  []string
		problem string
	}{
		"not connected":     {agent: Agent{ID: "claude"}},
		"removed plugin":    {agent: Agent{ID: "claude"}, seen: signals.Agent{Version: "0.1.0", Hook: t0}},
		"development":       {agent: Agent{ID: "claude"}, seen: signals.Agent{Version: "0.1.0-dev", Hook: t0}, states: []string{ok, ok, wait, wait}},
		"just installed":    {agent: Agent{ID: "claude", Connected: true}, states: []string{ok, wait, wait, wait}},
		"claude, no prompt": {agent: Agent{ID: "claude", Connected: true}, seen: signals.Agent{MCP: t0}, states: []string{ok, wait, ok, wait}},
		"codex, no hooks":   {agent: Agent{ID: "codex", Connected: true}, seen: signals.Agent{MCP: t0}, states: []string{ok, fail, ok, wait}, problem: ProblemHooks},
		"no server":         {agent: Agent{ID: "codex", Connected: true}, seen: signals.Agent{Hook: t0, Unexplained: t0}, states: []string{ok, ok, fail, wait}, problem: ProblemMCP},
		"ignored":           {agent: Agent{ID: "claude", Connected: true}, seen: signals.Agent{Hook: t1, MCP: t0, Annotate: t0, Unexplained: t1}, states: []string{ok, ok, ok, fail}, problem: ProblemUnexplained},
		"explained again":   {agent: Agent{ID: "claude", Connected: true}, seen: signals.Agent{Hook: t1, MCP: t0, Annotate: t1, Unexplained: t0}, states: []string{ok, ok, ok, ok}},
		"level off":         {agent: Agent{ID: "claude", Connected: true}, seen: signals.Agent{Hook: t1, Unexplained: t0}, level: config.ExplainOff, states: []string{ok, ok, wait}},
		"old plugin":        {agent: Agent{ID: "claude", Connected: true, Version: "0.1.9"}, states: []string{ok, wait, wait, wait}, problem: ProblemPluginOld},
		"old extension":     {agent: Agent{ID: "codex", Connected: true}, seen: signals.Agent{Version: "0.3.0", Hook: t0}, states: []string{ok, ok, wait, wait}, problem: ProblemExtensionOld},
	} {
		if c.level == "" {
			c.level = config.ExplainAlways
		}
		a := c.agent
		diagnose(&a, c.seen, "0.1.10", c.level)
		var states []string
		for _, s := range a.Steps {
			states = append(states, s.State)
		}
		if !slices.Equal(states, c.states) || a.Problem != c.problem {
			t.Errorf("%s: %v %q", name, states, a.Problem)
		}
	}
}

func TestCodexVersion(t *testing.T) {
	home := t.TempDir()
	if v := codexVersion(home); v != "" {
		t.Fatal(v)
	}
	for _, v := range []string{"0.9.0", "0.10.0", "tmp"} {
		os.MkdirAll(filepath.Join(home, "plugins", "cache", "vergil", "vergil", v), 0o755)
	}
	if v := codexVersion(home); v != "0.10.0" {
		t.Fatal(v)
	}
}
