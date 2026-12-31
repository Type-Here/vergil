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
	"github.com/Type-Here/vergil/internal/testenv"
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

// gatedProvider answers only once the reply to request 2 is out, so the
// order does not depend on how fast the machine is.
type gatedProvider struct{ replied <-chan struct{} }

func (gatedProvider) Name() string { return "fake:m" }
func (p gatedProvider) Generate(ctx context.Context, r detail.Request) (json.RawMessage, error) {
	select {
	case <-p.replied:
	case <-time.After(10 * time.Second): // the detail blocks the other requests
	}
	return fakeProvider{}.Generate(ctx, r)
}

// replyWatch closes replied when the reply to request 2 is written.
type replyWatch struct {
	bytes.Buffer
	replied chan struct{}
}

func (w *replyWatch) Write(b []byte) (int, error) {
	n, err := w.Buffer.Write(b)
	if bytes.Contains(b, []byte(`"id":2,`)) {
		close(w.replied)
	}
	return n, err
}

func TestDetailRunsAsync(t *testing.T) {
	root := t.TempDir()
	testenv.Home(t)
	os.MkdirAll(filepath.Join(root, "src"), 0o755)
	os.WriteFile(filepath.Join(root, "src/a.ts"), []byte("x\nfunction f() {\n}\n"), 0o644)
	st, _ := store.New(root)
	a := model.Annotation{ID: "ann_1", Kind: model.KindAdded, Status: model.StatusPending,
		Anchor: model.Anchor{File: "src/a.ts", Symbol: "f", Range: model.Range{StartLine: 2, EndLine: 3}}}
	anchor.Fill(&a.Anchor, "x\nfunction f() {\n}\n")
	st.SaveAnnotation(a)
	in := `{"jsonrpc":"2.0","id":1,"method":"annotations/detail","params":{"id":"ann_1"}}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"annotations/setStatus","params":{"id":"ann_1","status":"approved"}}` + "\n"
	out := replyWatch{replied: make(chan struct{})}
	h := &Handler{Store: st, NewProvider: func(config.Detail) (detail.Provider, error) { return gatedProvider{out.replied}, nil }}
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

func TestSetupMethods(t *testing.T) {
	root := t.TempDir()
	testenv.Home(t)
	st, _ := store.New(root)
	in := `{"jsonrpc":"2.0","id":1,"method":"setup/status"}` + "\n" + `{"jsonrpc":"2.0","id":2,"method":"setup/testDetail"}` + "\n"
	var out bytes.Buffer
	h := &Handler{Store: st, Version: "9.9.9", NewProvider: func(config.Detail) (detail.Provider, error) { return okProvider{}, nil }}
	if err := h.Serve(strings.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{`"version":"9.9.9"`, `"detailProvider":{"value":"claude","source":"default"}`, `"name":"Claude Code"`, `"ok":true`, `"model":"fake:ok"`} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %s:\n%s", want, got)
		}
	}
}

type okProvider struct{}

func (okProvider) Name() string { return "fake:ok" }
func (okProvider) Generate(context.Context, detail.Request) (json.RawMessage, error) {
	return json.RawMessage(`{"ok":true}`), nil
}

type answerProvider struct{}

func (answerProvider) Name() string { return "fake:a" }
func (answerProvider) Generate(context.Context, detail.Request) (json.RawMessage, error) {
	return json.RawMessage(`{"answer":"Because."}`), nil
}

func TestAskStoresInAnnotation(t *testing.T) {
	root := t.TempDir()
	testenv.Home(t)
	st, _ := store.New(root)
	st.SaveAnnotation(model.Annotation{ID: "ann_1", Kind: model.KindAdded, Status: model.StatusApproved, Why: "w",
		Anchor: model.Anchor{File: "a.ts", Range: model.Range{StartLine: 2, EndLine: 4}}})
	req, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "lines/ask", "params": map[string]any{
		"id": "ann_1", "file": "a.ts", "text": "x\nfunction f() {\n  g();\n}\n", "block": map[string]int{"startLine": 2, "endLine": 4},
		"step": map[string]int{"startLine": 3, "endLine": 3}, "symbol": "f", "question": "why g?"}})
	var out bytes.Buffer
	h := &Handler{Store: st, NewProvider: func(config.Detail) (detail.Provider, error) { return answerProvider{}, nil }}
	if err := h.Serve(bytes.NewReader(append(req, '\n')), &out); err != nil || !strings.Contains(out.String(), `"answer":"Because."`) {
		t.Fatalf("%v %s", err, out.String())
	}
	a, _ := st.Annotation("ann_1")
	if len(a.QA) != 1 || a.QA[0].Lines != [2]int{2, 2} || a.QA[0].Question != "why g?" || a.Status != model.StatusApproved {
		t.Fatalf("stored: %+v", a)
	}
}

func TestTraceMethods(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "a.ts"), []byte("function f() {\n  g();\n}\nfunction g() {}\n"), 0o644)
	st, _ := store.New(root)
	tr := model.Trace{ID: "trc_1", Title: "Flow", Source: "agent", Entry: "s1", Steps: []model.TraceStep{
		{ID: "s1", Text: "F.", Verified: true, Next: []model.TraceNext{{To: "s2"}}, Anchor: model.Anchor{File: "a.ts", Symbol: "f", Range: model.Range{StartLine: 1, EndLine: 3}}},
		{ID: "s2", Text: "G.", Verified: true, Anchor: model.Anchor{File: "a.ts", Symbol: "g", Range: model.Range{StartLine: 4, EndLine: 4}}},
	}}
	st.SaveTrace(tr)
	call := func(method string, params any) string {
		req, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
		var out bytes.Buffer
		(&Handler{Store: st}).Serve(bytes.NewReader(append(req, '\n')), &out)
		return out.String()
	}
	if got := call("traces/list", nil); !strings.Contains(got, `"title":"Flow","createdAt"`) || !strings.Contains(got, `"steps":2,"branches":0,"unverified":0`) {
		t.Fatalf("list: %s", got)
	}
	if got := call("traces/get", map[string]string{"id": "trc_1"}); !strings.Contains(got, `"state":"changed"`) && !strings.Contains(got, `"range":{"startLine":1,"endLine":3}`) {
		t.Fatalf("get: %s", got)
	}
	if got := call("traces/export", map[string]string{"id": "trc_1"}); !strings.Contains(got, `"path":".tours/flow.tour"`) {
		t.Fatalf("export: %s", got)
	}
	if got := call("traces/import", map[string]string{"file": ".tours/flow.tour"}); !strings.Contains(got, `"id":"trc_1"`) || !strings.Contains(got, `"existing":true`) {
		t.Fatalf("import of an exported flow: %s", got)
	}
	call("traces/delete", map[string]string{"id": "trc_1"})
	for range 2 { // the second import replaces the first
		if got := call("traces/import", map[string]string{"file": ".tours/flow.tour"}); !strings.Contains(got, `"source":"codetour"`) || strings.Contains(got, "existing") {
			t.Fatalf("import: %s", got)
		}
	}
	if ts, _ := st.Traces(); len(ts) != 1 || ts[0].Source != "codetour" {
		t.Fatalf("after delete: %+v", ts)
	}
}

func TestStepMethods(t *testing.T) {
	st, _ := store.New(t.TempDir())
	st.SaveAnnotation(model.Annotation{ID: "ann_1", Status: model.StatusPending})
	call := func(method, params string) string {
		var out bytes.Buffer
		(&Handler{Store: st}).Serve(strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"`+method+`","params":`+params+"}\n"), &out)
		return out.String()
	}
	if got := call("step/get", "{}"); !strings.Contains(got, `"enabled":false`) {
		t.Fatal(got)
	}
	call("step/set", `{"enabled":true}`)
	if got := call("step/get", "{}"); !strings.Contains(got, `"enabled":true`) {
		t.Fatal(got)
	}
	if got := call("annotations/setStatus", `{"id":"ann_1","status":"changes","feedback":" "}`); !strings.Contains(got, "invalid params") {
		t.Fatalf("a correction needs a text: %s", got)
	}
	call("annotations/setStatus", `{"id":"ann_1","status":"changes","feedback":"rename it"}`)
	if a, _ := st.Annotation("ann_1"); a.Status != model.StatusChanges || a.Feedback != "rename it" {
		t.Fatalf("%+v", a)
	}
	call("annotations/setStatus", `{"id":"ann_1","status":"approved"}`)
	if a, _ := st.Annotation("ann_1"); a.Feedback != "" {
		t.Fatalf("approval must clear the feedback: %+v", a)
	}
}

func TestAnswerQuiz(t *testing.T) {
	st, _ := store.New(t.TempDir())
	st.SaveAnnotation(model.Annotation{ID: "ann_1", Quizzes: []model.Quiz{{Question: "Q", Choices: []string{"a", "b", "c"}, Answer: 1}}})
	call := func(params string) string {
		var out bytes.Buffer
		(&Handler{Store: st}).Serve(strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"annotations/answerQuiz","params":`+params+"}\n"), &out)
		return out.String()
	}
	if got := call(`{"id":"ann_1","index":0,"choice":3}`); !strings.Contains(got, "invalid params") {
		t.Fatal(got)
	}
	call(`{"id":"ann_1","index":0,"choice":2}`)
	call(`{"id":"ann_1","index":0,"choice":1}`) // a second try does not change the answer
	if a, _ := st.Annotation("ann_1"); a.Quizzes[0].Chosen == nil || *a.Quizzes[0].Chosen != 2 {
		t.Fatalf("%+v", a.Quizzes[0])
	}
}

func TestExplanationsSet(t *testing.T) {
	testenv.Home(t)
	st, _ := store.New(t.TempDir())
	call := func(params string) string {
		var out bytes.Buffer
		(&Handler{Store: st}).Serve(strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"explanations/set","params":`+params+"}\n"), &out)
		return out.String()
	}
	if got := call(`{"level":"sometimes"}`); !strings.Contains(got, "invalid params") {
		t.Fatal(got)
	}
	call(`{"level":"essential"}`)
	if c, src, _ := config.Explain(st.Root); c.Level() != config.ExplainEssential || src.Of("explanations") != config.SourceProject {
		t.Fatalf("%+v", c)
	}
}

type overviewProvider struct{}

func (overviewProvider) Name() string { return "fake:o" }
func (overviewProvider) Generate(context.Context, detail.Request) (json.RawMessage, error) {
	return json.RawMessage(`{"summary":"Big picture.","order":[{"part":1,"role":"Starts it."}]}`), nil
}

func TestOverviewMethods(t *testing.T) {
	root := t.TempDir()
	testenv.Home(t)
	text := "function f() {\n  g();\n}\nfunction g() {}\n"
	os.WriteFile(filepath.Join(root, "a.ts"), []byte(text), 0o644)
	st, _ := store.New(root)
	a := model.Annotation{ID: "ann_1", Kind: model.KindAdded, Anchor: model.Anchor{File: "a.ts", Symbol: "f", Range: model.Range{StartLine: 1, EndLine: 3}}}
	anchor.Fill(&a.Anchor, text)
	st.SaveAnnotation(a)
	h := &Handler{Store: st, NewProvider: func(config.Detail) (detail.Provider, error) { return overviewProvider{}, nil }}
	call := func(method string, params any) string {
		req, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
		var out bytes.Buffer
		h.Serve(bytes.NewReader(append(req, '\n')), &out)
		return out.String()
	}
	if got := call("overview/request", map[string]any{"ids": []string{"ann_1"}}); !strings.Contains(got, `"summary":"Big picture."`) || !strings.Contains(got, `"annotationId":"ann_1"`) {
		t.Fatal(got)
	}
	if got := call("overview/file", map[string]any{"file": "a.ts", "text": text}); !strings.Contains(got, `"kind":"file"`) || !strings.Contains(got, `"role":"Starts it."`) {
		t.Fatal(got)
	}
	if got := call("overview/request", map[string]any{"ids": []string{}}); !strings.Contains(got, "invalid params") {
		t.Fatal(got)
	}
}

func TestDeleteAnnotations(t *testing.T) {
	st, _ := store.New(t.TempDir())
	for _, id := range []string{"ann_1", "ann_2", "ann_3"} {
		st.SaveAnnotation(model.Annotation{ID: id, Status: model.StatusPending})
	}
	call := func(params string) string {
		var out bytes.Buffer
		(&Handler{Store: st}).Serve(strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"annotations/delete","params":`+params+"}\n"), &out)
		return out.String()
	}
	if got := call(`{"ids":[]}`); !strings.Contains(got, "invalid params") {
		t.Fatalf("no ids: %s", got)
	}
	if got := call(`{"ids":["../x"]}`); !strings.Contains(got, "invalid annotation id") {
		t.Fatalf("path: %s", got)
	}
	// A missing id is skipped: another window may have removed it.
	if got := call(`{"ids":["ann_1","ann_3","ann_9"]}`); !strings.Contains(got, `"deleted":2`) {
		t.Fatalf("delete: %s", got)
	}
	if as, _ := st.Annotations(); len(as) != 1 || as[0].ID != "ann_2" {
		t.Fatalf("left: %+v", as)
	}
}
