package signals

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Type-Here/vergil/internal/store"
)

func TestMark(t *testing.T) {
	s, _ := store.New(t.TempDir())
	if len(Load(s)) != 0 || Exists(s) {
		t.Fatal("signals in an empty project")
	}
	t0 := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	mark := func(agent string, at time.Time, k ...Kind) {
		t.Helper()
		if err := Mark(s, agent, at, k...); err != nil {
			t.Fatal(err)
		}
	}
	mark(Claude, t0, Hook)
	mark(Codex, t0, MCP, Annotate)
	mark(Claude, t0.Add(10*time.Second), Hook) // too soon: not written
	if got := Load(s); !got[Claude].Hook.Equal(t0) || !got[Codex].Annotate.Equal(t0) || !got[Codex].Hook.IsZero() || got[Claude].OS == "" {
		t.Fatalf("%+v", got)
	}
	mark(Claude, t0.Add(2*time.Minute), Hook)
	mark(Claude, t0.Add(2*time.Minute), Unexplained)
	if got := Load(s)[Claude]; !got.Hook.Equal(t0.Add(2*time.Minute)) || got.Unexplained.IsZero() {
		t.Fatalf("%+v", got)
	}
	// A new version is written at once.
	defer func(v string) { Version = v }(Version)
	Version = "9.9.9"
	mark(Claude, t0.Add(2*time.Minute+time.Second), Hook)
	if got := Load(s)[Claude]; got.Version != "9.9.9" || got.Unexplained.IsZero() {
		t.Fatalf("%+v", got)
	}
	// A broken file is replaced.
	os.WriteFile(filepath.Join(s.Root, store.DirName, "state", "agents.json"), []byte("{bad"), 0o644)
	mark(Claude, t0, Hook)
	if got := Load(s); len(got) != 1 {
		t.Fatalf("%+v", got)
	}
}
