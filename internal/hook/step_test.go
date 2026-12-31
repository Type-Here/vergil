package hook

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Type-Here/vergil/internal/model"
	"github.com/Type-Here/vergil/internal/step"
	"github.com/Type-Here/vergil/internal/store"
)

func TestStepMode(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CLAUDE_PROJECT_DIR", root)
	s, _ := store.New(root)
	os.WriteFile(filepath.Join(root, "a.ts"), []byte("function f() {\n  return 1;\n}\n"), 0o644)
	run := func(event, tool, file string) string {
		t.Helper()
		p := payload(t, root, tool, map[string]any{"file_path": file}, "")
		p.PromptID, p.Prompt = "p1", "do it"
		in, _ := json.Marshal(p)
		var out bytes.Buffer
		var err error
		switch event {
		case "pre":
			err = PreToolUse(bytes.NewReader(in), &out)
		case "post":
			err = PostToolUse(bytes.NewReader(in), &out)
		case "stop":
			err = Stop(bytes.NewReader(in), &out)
		case "prompt":
			err = UserPromptSubmit(bytes.NewReader(in), &out)
		}
		if err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	edit := filepath.Join(root, "a.ts")
	const annotate = "mcp__plugin_vergil_vergil__annotate"
	s.SaveEdit(model.Edit{ID: "edit_1", Timestamp: time.Now(), SessionID: "s1", PromptID: "p1", Tool: "Edit", File: "a.ts",
		Patch: []model.Hunk{{OldStart: 2, OldLines: 1, NewStart: 2, NewLines: 1, Lines: []string{"-  return 0;", "+  return 1;"}}}})

	// Off: nothing changes.
	for _, ev := range []string{"pre", "prompt"} {
		if out := run(ev, "Edit", edit); out != "" {
			t.Fatalf("off, %s: %s", ev, out)
		}
	}
	step.Set(s, true)
	if out := run("prompt", "", ""); !strings.Contains(out, "one small edit at a time") {
		t.Fatalf("prompt: %s", out)
	}
	// The change before is not explained: the edit is refused, other files are free.
	if out := run("pre", "Edit", edit); !strings.Contains(out, `"permissionDecision":"deny"`) || !strings.Contains(out, "a.ts lines 2-2 (in f)") {
		t.Fatalf("unexplained: %s", out)
	}
	if out := run("pre", "Write", filepath.Join(t.TempDir(), "notes.md")); out != "" {
		t.Fatalf("file outside the project: %s", out)
	}
	// Explained: annotate's hook waits, then reports the answer.
	a := model.Annotation{ID: "ann_1", SessionID: "s1", PromptID: "p1", EditIDs: []string{"edit_1"}, Status: model.StatusPending,
		Anchor: model.Anchor{File: "a.ts", Symbol: "f", Range: model.Range{StartLine: 1, EndLine: 3}}}
	answer := func(st model.Status, text string) {
		a.Status = model.StatusPending
		s.SaveAnnotation(a)
		go func() {
			time.Sleep(200 * time.Millisecond)
			s.SetStatus("ann_1", st, text, "")
		}()
	}
	answer(model.StatusApproved, "")
	if out := run("post", annotate, ""); !strings.Contains(out, "read and approved") {
		t.Fatalf("approved: %s", out)
	}
	if out := run("pre", "Edit", edit); out != "" {
		t.Fatalf("after approval: %s", out)
	}
	answer(model.StatusChanges, "return 2")
	if out := run("post", annotate, ""); !strings.Contains(out, "a.ts (f): return 2") {
		t.Fatalf("correction: %s", out)
	}
	if out := run("pre", "Edit", edit); out != "" {
		t.Fatalf("the correction itself must pass: %s", out)
	}
	// An agent whose annotate hook did not run is held by the edit, and by Stop.
	answer(model.StatusChanges, "return 3")
	if out := run("pre", "Edit", edit); !strings.Contains(out, "deny") || !strings.Contains(out, "return 3") {
		t.Fatalf("held by the edit: %s", out)
	}
	answer(model.StatusChanges, "return 4")
	if out := run("stop", "", ""); !strings.Contains(out, `"decision":"block"`) || !strings.Contains(out, "return 4") {
		t.Fatalf("held by stop: %s", out)
	}
	// Asked after the turn ended: delivered once, with the next request.
	s.SetStatus("ann_1", model.StatusChanges, "return 5", "")
	if out := run("prompt", "", ""); !strings.Contains(out, "return 5") {
		t.Fatalf("leftover: %s", out)
	}
	if out := run("prompt", "", ""); strings.Contains(out, "return 5") {
		t.Fatalf("leftover told twice: %s", out)
	}
	for name, want := range map[string]bool{annotate: true, "mcp__vergil__annotate": true, "mcp__plugin_vergil_vergil__trace": false, "annotate": false} {
		if isAnnotate(name) != want {
			t.Errorf("isAnnotate(%s)", name)
		}
	}
}
