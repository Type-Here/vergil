package hook

import (
	"bytes"
	"encoding/json"
	"fmt"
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
		if err := UserPromptSubmit(bytes.NewReader(in)); err != nil {
			t.Fatal(err)
		}
	}
	s, _ := store.New(root)
	ps, _ := s.Prompts()
	if len(ps) != 2 || ps[0].Text != "Add coupons" || ps[0].SessionID != "s1" || len([]rune(ps[1].Text)) != model.PromptTextMax {
		t.Fatalf("got %+v", ps)
	}
}
