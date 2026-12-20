package mcpserver

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Type-Here/vergil/internal/model"
	"github.com/Type-Here/vergil/internal/store"
)

func setup(t *testing.T) (*store.Store, *mcp.ClientSession) {
	t.Helper()
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "a.ts"), []byte("one\ntwo\nthree\nfour\n"), 0o644)
	st, _ := store.New(root)
	st.SaveEdit(model.Edit{ID: "edit_old", Timestamp: time.Now().UTC(), SessionID: "s1", File: "a.ts", Ranges: []model.Range{{StartLine: 1, EndLine: 1}}})
	st.SaveEdit(model.Edit{ID: "edit_new", Timestamp: time.Now().UTC(), SessionID: "s1", File: "a.ts", Ranges: []model.Range{{StartLine: 3, EndLine: 4}}})

	ct, srvT := mcp.NewInMemoryTransports()
	ctx := context.Background()
	if _, err := New(st).Connect(ctx, srvT, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return st, cs
}

func call(t *testing.T, cs *mcp.ClientSession, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "annotate", Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestAnnotateStoresAndMatchesEdit(t *testing.T) {
	st, cs := setup(t)
	res := call(t, cs, map[string]any{"file": "a.ts", "symbol": "f", "startLine": 3, "endLine": 4, "kind": "added",
		"summary": "does x", "why": "y", "related": []map[string]any{{"symbol": "g", "relation": "calls"}}})
	if res.IsError {
		t.Fatalf("unexpected error: %v", res.Content)
	}
	anns, _ := st.Annotations()
	if len(anns) != 1 {
		t.Fatalf("got %d annotations", len(anns))
	}
	a := anns[0]
	if a.EditID != "edit_new" || a.SessionID != "s1" || a.Status != model.StatusPending || a.Anchor.ContentHash == "" || a.Anchor.Snippet != "three\nfour" || len(a.Related) != 1 {
		t.Fatalf("bad annotation: %+v", a)
	}
}

func TestAnnotateRejectsWithActionableMessage(t *testing.T) {
	st, cs := setup(t)
	res := call(t, cs, map[string]any{"file": "a.ts", "symbol": "f", "startLine": 3, "endLine": 9, "kind": "changed", "summary": "", "why": "w"})
	if !res.IsError {
		t.Fatal("expected tool error")
	}
	text := res.Content[0].(*mcp.TextContent).Text
	for _, want := range []string{"kind must be", "summary is required", "call annotate again"} {
		if !strings.Contains(text, want) {
			t.Errorf("message %q lacks %q", text, want)
		}
	}
	res = call(t, cs, map[string]any{"file": "a.ts", "symbol": "f", "startLine": 3, "endLine": 9, "kind": "added", "summary": "s", "why": "w"})
	if !res.IsError || !strings.Contains(res.Content[0].(*mcp.TextContent).Text, "past the end") {
		t.Fatalf("expected range error, got %v", res.Content)
	}
	if anns, _ := st.Annotations(); len(anns) != 0 {
		t.Fatal("invalid calls must not be stored")
	}
}

func TestRemovedNeedsNoFile(t *testing.T) {
	st, cs := setup(t)
	res := call(t, cs, map[string]any{"file": "gone.ts", "symbol": "old", "startLine": 1, "endLine": 1, "kind": "removed", "summary": "dropped", "why": "unused"})
	if res.IsError {
		t.Fatalf("unexpected error: %v", res.Content[0].(*mcp.TextContent).Text)
	}
	anns, _ := st.Annotations()
	if anns[0].Anchor.ContentHash != "" {
		t.Fatal("removed code has no content hash")
	}
}
