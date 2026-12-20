package setup

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func env(t *testing.T, onPath ...string) (Env, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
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
