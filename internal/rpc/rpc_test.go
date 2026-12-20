package rpc

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Type-Here/vergil/internal/anchor"
	"github.com/Type-Here/vergil/internal/config"
	"github.com/Type-Here/vergil/internal/detail"
	"github.com/Type-Here/vergil/internal/model"
	"github.com/Type-Here/vergil/internal/store"
)

func TestServe(t *testing.T) {
	st, _ := store.New(t.TempDir())
	a := model.Annotation{ID: "ann_1", Kind: model.KindAdded, Summary: "s", Status: model.StatusPending,
		Anchor: model.Anchor{File: "src/a.ts", Range: model.Range{StartLine: 2, EndLine: 3}}}
	anchor.Fill(&a.Anchor, "x\nfunction f() {\n}\n")
	st.SaveAnnotation(a)

	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"annotations/list"}`,
		`{"jsonrpc":"2.0","id":2,"method":"anchors/resolve","params":{"file":"src/a.ts","text":"new\nx\nfunction f() {\n}\n"}}`,
		`{"jsonrpc":"2.0","id":3,"method":"annotations/setStatus","params":{"id":"ann_1","status":"approved"}}`,
		`{"jsonrpc":"2.0","id":4,"method":"annotations/setStatus","params":{"id":"ann_1","status":"bogus"}}`,
		`{"jsonrpc":"2.0","id":5,"method":"nope"}`,
		`not json`,
		`{"jsonrpc":"2.0","method":"annotations/list"}`,
	}, "\n") + "\n"
	var out bytes.Buffer
	if err := (&Handler{Store: st}).Serve(strings.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	var resps []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var m map[string]any
		json.Unmarshal([]byte(l), &m)
		resps = append(resps, m)
	}
	if len(resps) != 6 {
		t.Fatalf("want 6 responses (notification gets none), got %d: %s", len(resps), out.String())
	}
	if got := resps[1]["result"].([]any)[0].(map[string]any); got["state"] != "aligned" || got["range"].(map[string]any)["startLine"] != 3.0 {
		t.Fatalf("resolve: %v", got)
	}
	if resps[2]["result"].(map[string]any)["status"] != "approved" {
		t.Fatalf("setStatus: %v", resps[2])
	}
	for i, code := range map[int]float64{3: codeInvalidParams, 4: codeMethodNotFound, 5: codeParse} {
		if resps[i]["error"].(map[string]any)["code"] != code {
			t.Errorf("resp %d: %v", i, resps[i])
		}
	}
}

type fakeProvider struct{}

func (fakeProvider) Name() string { return "fake:m" }
func (fakeProvider) Generate(context.Context, detail.Request) (json.RawMessage, error) {
	time.Sleep(20 * time.Millisecond) // slower than the requests that follow
	return json.RawMessage(`{"summary":"Explained.","lines":[{"start":2,"end":3,"text":"Body."}]}`), nil
}

func TestDetailRunsAsync(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	os.MkdirAll(filepath.Join(root, "src"), 0o755)
	os.WriteFile(filepath.Join(root, "src/a.ts"), []byte("x\nfunction f() {\n}\n"), 0o644)
	st, _ := store.New(root)
	a := model.Annotation{ID: "ann_1", Kind: model.KindAdded, Status: model.StatusPending,
		Anchor: model.Anchor{File: "src/a.ts", Symbol: "f", Range: model.Range{StartLine: 2, EndLine: 3}}}
	anchor.Fill(&a.Anchor, "x\nfunction f() {\n}\n")
	st.SaveAnnotation(a)
	in := `{"jsonrpc":"2.0","id":1,"method":"annotations/detail","params":{"id":"ann_1"}}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"annotations/setStatus","params":{"id":"ann_1","status":"approved"}}` + "\n"
	var out bytes.Buffer
	h := &Handler{Store: st, NewProvider: func(config.Detail) (detail.Provider, error) { return fakeProvider{}, nil }}
	if err := h.Serve(strings.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], `"id":2`) || !strings.Contains(lines[1], `"summary":"Explained."`) {
		t.Fatalf("want setStatus answered first, then detail: %s", out.String())
	}
	// The detail matches the code until the block changes.
	var res bytes.Buffer
	resolve := func(text string) string {
		res.Reset()
		req, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 9, "method": "anchors/resolve", "params": map[string]any{"file": "src/a.ts", "text": text}})
		h.Serve(bytes.NewReader(append(req, '\n')), &res)
		return res.String()
	}
	if out := resolve("x\nfunction f() {\n}\n"); strings.Contains(out, "detailStale") {
		t.Fatalf("fresh detail flagged stale: %s", out)
	}
	if out := resolve("x\nfunction f() {\n  y();\n}\n"); !strings.Contains(out, `"detailStale":true`) {
		t.Fatalf("changed block not flagged: %s", out)
	}
	got, _ := st.Annotation("ann_1")
	if got.Status != model.StatusApproved || len(got.LineByLine) != 1 || got.LineByLine[0].Lines != [2]int{1, 2} {
		t.Fatalf("approval lost or notes wrong: %+v", got)
	}
}
