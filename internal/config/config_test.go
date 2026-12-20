package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadPrecedence(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", home) // os.UserConfigDir on Linux
	t.Setenv("HOME", home)
	root := t.TempDir()

	c, err := Load(root)
	if err != nil || c.Language != "" || c.Detail.Provider != "claude" || c.Detail.Model != "haiku" || c.Detail.Command != "claude" {
		t.Fatalf("defaults: %+v %v", c, err)
	}

	os.MkdirAll(filepath.Dir(UserFile()), 0o755)
	os.WriteFile(UserFile(), []byte(`{"language":"Italian","detail":{"provider":"ollama","model":"qwen"}}`), 0o644)
	os.MkdirAll(filepath.Join(root, ".vergil"), 0o755)
	os.WriteFile(filepath.Join(root, ".vergil", "config.json"), []byte(`{"detail":{"model":"llama"}}`), 0o644)
	c, _ = Load(root)
	if c.Language != "Italian" || c.Detail.Provider != "ollama" || c.Detail.Model != "llama" || c.Detail.BaseURL != "http://localhost:11434/v1" {
		t.Fatalf("files: %+v", c)
	}

	t.Setenv("VERGIL_LANGUAGE", "English")
	t.Setenv("VERGIL_DETAIL_PROVIDER", "${user_config.provider}") // unexpanded: ignored
	c, _ = Load(root)
	if c.Language != "English" || c.Detail.Provider != "ollama" {
		t.Fatalf("env: %+v", c)
	}

	os.WriteFile(filepath.Join(root, ".vergil", "config.json"), []byte(`{bad`), 0o644)
	if _, err := Load(root); err == nil {
		t.Fatal("broken project file must be reported")
	}
}
