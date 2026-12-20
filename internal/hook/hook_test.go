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
	"github.com/Type-Here/vergil/internal/store"
)

func TestChangedRanges(t *testing.T) {
	// Real hunk shape captured from Claude Code 2.1.353 (see spike-findings).
	h := []Hunk{{OldStart: 2, NewStart: 2, Lines: []string{
		" ", " export class Order {", "   items: LineItem[] = [];", "+  private discountPercent = 0;", " ",
		"   addLine(item: LineItem): void {", "     this.items.push(item);", "   }", " ",
		"+  applyDiscount(percent: number): void {", "+    x;", "+  }", "+",
		"   subtotal(): number {", "-    return old;", "+    const gross = 1;", "+    return gross;", "   }", " }",
	}}}
	got := ChangedRanges(h, 30)
	want := []model.Range{{StartLine: 5, EndLine: 5}, {StartLine: 11, EndLine: 14}, {StartLine: 16, EndLine: 17}}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v want %v", got, want)
		}
	}
	// Pure deletion at the end of a 3-line file.
	got = ChangedRanges([]Hunk{{NewStart: 3, Lines: []string{" c", "-d", "-e"}}}, 3)
	if len(got) != 1 || got[0] != (model.Range{StartLine: 3, EndLine: 3}) {
		t.Fatalf("deletion: %v", got)
	}
}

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
	if !ok || e.File != "src/a.ts" || len(e.Ranges) != 1 || e.Ranges[0].EndLine != 3 || e.AfterHash == "" || e.BeforeHash != "" {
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
	t0 := time.Now().UTC()
	s.SaveEdit(model.Edit{ID: "edit_1", Timestamp: t0, SessionID: "s1", File: "a.ts", Ranges: []model.Range{{StartLine: 1, EndLine: 4}}})
	s.SaveEdit(model.Edit{ID: "edit_2", Timestamp: t0, SessionID: "other", File: "b.ts", Ranges: []model.Range{{StartLine: 1, EndLine: 1}}})

	run := func(active bool) string {
		var out bytes.Buffer
		in, _ := json.Marshal(map[string]any{"session_id": "s1", "stop_hook_active": active})
		if err := Stop(bytes.NewReader(in), &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if got := run(false); !strings.Contains(got, `"decision":"block"`) || !strings.Contains(got, "a.ts lines 1-4") || strings.Contains(got, "b.ts") {
		t.Fatalf("expected reminder for a.ts only, got %q", got)
	}
	if got := run(true); got != "" {
		t.Fatalf("must not block twice, got %q", got)
	}
	s.SaveAnnotation(model.Annotation{ID: "ann_1", CreatedAt: t0.Add(time.Second), EditID: "edit_1", Anchor: model.Anchor{File: "a.ts"}})
	if got := run(false); got != "" {
		t.Fatalf("annotated edit must not block, got %q", got)
	}
}
