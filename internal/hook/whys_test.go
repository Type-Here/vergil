package hook

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Type-Here/vergil/internal/anchor"
	"github.com/Type-Here/vergil/internal/config"
	"github.com/Type-Here/vergil/internal/model"
	"github.com/Type-Here/vergil/internal/store"
	"github.com/Type-Here/vergil/internal/testenv"
)

func TestWhysBeforeAnEdit(t *testing.T) {
	testenv.Home(t)
	root := t.TempDir()
	t.Setenv("CLAUDE_PROJECT_DIR", root)
	s, _ := store.New(root)
	file := filepath.Join(root, "a.ts")
	const code = "function f() {\n  return 1;\n}\n"
	os.WriteFile(file, []byte(code), 0o644)
	a := model.Annotation{ID: "ann_1", SessionID: "old", Kind: model.KindAdded, Status: model.StatusApproved, Why: "One is the legal minimum.",
		Anchor: model.Anchor{File: "a.ts", Symbol: "f", Range: model.Range{StartLine: 1, EndLine: 3}}}
	anchor.Fill(&a.Anchor, code)
	s.SaveAnnotation(a)

	run := func(session, tool string, input any) string {
		t.Helper()
		in, _ := json.Marshal(map[string]any{"session_id": session, "prompt_id": "p", "tool_name": tool, "tool_input": input})
		var out bytes.Buffer
		if err := PreToolUse(bytes.NewReader(in), &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	edit := map[string]any{"file_path": file, "old_string": "return 1", "new_string": "return 0"}
	if out := run("s1", "Edit", edit); out != "" {
		t.Fatalf("off by default, got %s", out)
	}
	if err := config.SetProject(root, "whysToAgent", "on"); err != nil {
		t.Fatal(err)
	}
	const why = "One is the legal minimum."
	out := run("s1", "Edit", edit)
	if !strings.Contains(out, why) || strings.Contains(out, "permissionDecision") || !strings.Contains(out, `"hookEventName":"PreToolUse"`) {
		t.Fatalf("edit: %s", out)
	}
	if out := run("s1", "Edit", edit); out != "" {
		t.Fatalf("told twice: %s", out)
	}
	if out := run("s2", "Write", map[string]any{"file_path": file, "content": code + "// more\n"}); out != "" {
		t.Fatalf("block untouched: %s", out)
	}
	if out := run("s2", "Write", map[string]any{"file_path": file, "content": "new\n"}); !strings.Contains(out, why) {
		t.Fatalf("write: %s", out)
	}
	patch := map[string]any{"command": "*** Begin Patch\n*** Update File: a.ts\n@@\n-  return 1;\n+  return 0;\n*** End Patch"}
	if out := run("s3", "apply_patch", patch); !strings.Contains(out, why) {
		t.Fatalf("apply_patch: %s", out)
	}
	if out := run("s4", "Edit", map[string]any{"file_path": file, "old_string": "not there", "new_string": "x"}); out != "" {
		t.Fatalf("failing edit: %s", out)
	}
}
