package hook

import (
	"io"
	"strings"
	"testing"

	"github.com/Type-Here/vergil/internal/config"
	"github.com/Type-Here/vergil/internal/signals"
	"github.com/Type-Here/vergil/internal/store"
)

func TestHooksLeaveSignals(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CLAUDE_PROJECT_DIR", root)
	s, _ := store.New(root)
	for _, id := range []string{`"prompt_id":"p1"`, `"turn_id":"t1"`} {
		if err := UserPromptSubmit(strings.NewReader(`{"session_id":"s1","prompt":"hi",`+id+`}`), io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	got := signals.Load(s)
	if got[signals.Claude].Hook.IsZero() || got[signals.Codex].Hook.IsZero() {
		t.Fatalf("%+v", got)
	}
}

func TestUnexplainedOnlyAfterAsking(t *testing.T) {
	for level, want := range map[string]bool{config.ExplainAlways: true, config.ExplainEssential: false} {
		s, stop := stopTurn(t, level)
		stop(false)
		if !signals.Load(s)[signals.Claude].Unexplained.IsZero() {
			t.Fatalf("%s: marked before asking", level)
		}
		stop(true)
		if got := !signals.Load(s)[signals.Claude].Unexplained.IsZero(); got != want {
			t.Fatalf("%s: unexplained %v, want %v", level, got, want)
		}
	}
}
