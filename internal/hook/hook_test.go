package hook

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Type-Here/vergil/internal/anchor"
	"github.com/Type-Here/vergil/internal/model"
	"github.com/Type-Here/vergil/internal/store"
)

func payload(t *testing.T, root, tool string, input, resp any) Payload {
	t.Helper()
	in, _ := json.Marshal(input)
	out, _ := json.Marshal(resp)
	return Payload{SessionID: "s1", Cwd: root, ToolName: tool, ToolInput: in, ToolResponse: out}
}

func TestEditFromPayload(t *testing.T) {
	root := t.TempDir()
	s, _ := store.New(root)
	os.MkdirAll(filepath.Join(root, "src"), 0o755)
	os.WriteFile(filepath.Join(root, "src/a.ts"), []byte("a\nb\nc\n"), 0o644)
	file := filepath.Join(root, "src/a.ts")

	e, ok := EditFromPayload(payload(t, root, "Write", map[string]any{"file_path": file, "content": "a\nb\nc\n"},
		map[string]any{"type": "create", "filePath": file, "structuredPatch": []any{}, "originalFile": nil}), s, time.Now())
	if !ok || e.File != "src/a.ts" || len(e.Ranges) != 1 || e.Ranges[0].EndLine != 3 || e.AfterHash == "" || e.BeforeHash != "" ||
		len(e.Patch) != 1 || e.Patch[0].Lines[2] != "+c" {
		t.Fatalf("write: %+v %v", e, ok)
	}
	// Failed tool call: tool_response is a string.
	p := payload(t, root, "Edit", map[string]any{"file_path": file}, "String to replace not found")
	if _, ok := EditFromPayload(p, s, time.Now()); ok {
		t.Fatal("failed call must be ignored")
	}
	// Files outside the project are ignored.
	p = payload(t, root, "Write", map[string]any{"file_path": "/etc/x"}, map[string]any{"type": "create"})
	if _, ok := EditFromPayload(p, s, time.Now()); ok {
		t.Fatal("outside file must be ignored")
	}
}

func TestStop(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CLAUDE_PROJECT_DIR", root)
	s, _ := store.New(root)
	os.WriteFile(filepath.Join(root, "a.ts"), []byte("import x;\n\nfunction f() {\n  return 1;\n}\n"), 0o644)
	os.WriteFile(filepath.Join(root, "b.ts"), []byte("b\n"), 0o644)
	t0 := time.Now().UTC()
	created := []model.Hunk{{NewStart: 1, NewLines: 5, Lines: []string{"+import x;", "+", "+function f() {", "+  return 1;", "+}"}}}
	s.SaveEdit(model.Edit{ID: "edit_1", Timestamp: t0, SessionID: "s1", PromptID: "p1", Tool: "Write", File: "a.ts", Patch: created})
	s.SaveEdit(model.Edit{ID: "edit_0", Timestamp: t0, SessionID: "other", File: "b.ts", Patch: []model.Hunk{{NewStart: 1, Lines: []string{"+b"}}}})

	run := func(active bool) string {
		var out bytes.Buffer
		in, _ := json.Marshal(map[string]any{"session_id": "s1", "stop_hook_active": active})
		if err := Stop(bytes.NewReader(in), &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	got := run(false)
	for _, want := range []string{`"decision":"block"`, "a.ts lines 1-1 (outside any declaration", "a.ts lines 3-5 (in f)"} {
		if !strings.Contains(got, want) {
			t.Fatalf("reminder %q lacks %q", got, want)
		}
	}
	if strings.Contains(got, "b.ts") {
		t.Fatalf("other session reported: %q", got)
	}
	if got := run(true); got != "" {
		t.Fatalf("must not block twice, got %q", got)
	}
	var out bytes.Buffer
	in, _ := json.Marshal(map[string]any{"session_id": "s1", "prompt_id": "p2"})
	if Stop(bytes.NewReader(in), &out); out.Len() != 0 {
		t.Fatalf("a turn without edits must not repeat older reminders, got %q", out.String())
	}
	text := "import x;\n\nfunction f() {\n  return 1;\n}\n"
	for i, r := range []model.Range{{StartLine: 3, EndLine: 5}, {StartLine: 1, EndLine: 1}} {
		a := model.Annotation{ID: fmt.Sprintf("ann_%d", i), EditIDs: []string{"edit_1"}, Anchor: model.Anchor{File: "a.ts", Range: r}}
		anchor.Fill(&a.Anchor, text)
		s.SaveAnnotation(a)
		if got := run(false); i == 0 && !strings.Contains(got, "lines 1-1") || i == 1 && got != "" {
			t.Fatalf("after annotation %d got %q", i, got)
		}
	}
}

func TestUserPromptSubmit(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CLAUDE_PROJECT_DIR", root)
	long := strings.Repeat("x", 600)
	for _, text := range []string{"  Add coupons  ", "", long} {
		in, _ := json.Marshal(map[string]any{"session_id": "s1", "prompt_id": "p" + fmt.Sprint(len(text)), "prompt": text})
		if err := UserPromptSubmit(bytes.NewReader(in), io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	s, _ := store.New(root)
	ps, _ := s.Prompts()
	if len(ps) != 2 || ps[0].Text != "Add coupons" || ps[0].SessionID != "s1" || len([]rune(ps[1].Text)) != model.PromptTextMax {
		t.Fatalf("got %+v", ps)
	}
}

// Payload shape captured from Codex CLI 0.179 (PostToolUse, apply_patch).
func TestApplyPatchFromCodex(t *testing.T) {
	root := t.TempDir()
	os.Mkdir(filepath.Join(root, ".git"), 0o755)
	os.MkdirAll(filepath.Join(root, "sub"), 0o755)
	os.WriteFile(filepath.Join(root, "a.js"), []byte("function add(a, b) {\n  if (a < 0 || b < 0) {\n    throw new Error('neg');\n  }\n  return a + b;\n}\n"), 0o644)
	os.WriteFile(filepath.Join(root, "b.js"), []byte("export function twice(x) {\n  return x * 2;\n}\n"), 0o644)
	t.Setenv("CLAUDE_PROJECT_DIR", "${CLAUDE_PROJECT_DIR}") // unexpanded: ignored
	patchText := "*** Begin Patch\n*** Update File: a.js\n@@\n function add(a, b) {\n+  if (a < 0 || b < 0) {\n+    throw new Error('neg');\n+  }\n   return a + b;\n }\n*** Add File: b.js\n+export function twice(x) {\n+  return x * 2;\n+}\n*** Delete File: gone.js\n*** End Patch"
	in, _ := json.Marshal(map[string]any{
		"session_id": "s1", "turn_id": "t1", "cwd": root, "hook_event_name": "PostToolUse", "tool_name": "apply_patch",
		"tool_input":    map[string]any{"command": patchText},
		"tool_response": "Exit code: 0\nWall time: 0.1 seconds\nOutput:\nSuccess. Updated the following files:\nA b.js\nM a.js\n",
	})
	if err := PostToolUse(bytes.NewReader(in), io.Discard); err != nil {
		t.Fatal(err)
	}
	s, _ := store.New(root)
	edits, _ := s.Edits()
	if len(edits) != 2 {
		t.Fatalf("want 2 edits (delete skipped), got %+v", edits)
	}
	byFile := map[string]model.Edit{edits[0].File: edits[0], edits[1].File: edits[1]}
	a, b := byFile["a.js"], byFile["b.js"]
	if a.PromptID != "t1" || a.Tool != "apply_patch" || len(a.Ranges) != 1 || a.Ranges[0] != (model.Range{StartLine: 2, EndLine: 4}) ||
		a.BeforeHash != anchor.Hash([]string{"function add(a, b) {", "  return a + b;", "}"}) {
		t.Fatalf("a.js: %+v", a)
	}
	if b.BeforeHash != "" || len(b.Ranges) != 1 || b.Ranges[0].EndLine != 3 {
		t.Fatalf("b.js: %+v", b)
	}

	// A failed patch records nothing.
	in, _ = json.Marshal(map[string]any{"session_id": "s1", "cwd": root, "tool_name": "apply_patch",
		"tool_input": map[string]any{"command": patchText}, "tool_response": "Exit code: 1\nOutput:\nerror"})
	PostToolUse(bytes.NewReader(in), io.Discard)
	if edits, _ := s.Edits(); len(edits) != 2 {
		t.Fatal("failed patch recorded")
	}

	// The Stop hook of the same turn (Codex: turn_id) finds nothing to explain only after annotations.
	var out bytes.Buffer
	stop, _ := json.Marshal(map[string]any{"session_id": "s1", "turn_id": "t1", "cwd": filepath.Join(root, "sub"), "stop_hook_active": false})
	if err := Stop(bytes.NewReader(stop), &out); err != nil || !strings.Contains(out.String(), "a.js lines 2-4 (in add)") {
		t.Fatalf("stop: %v %q", err, out.String())
	}
}
