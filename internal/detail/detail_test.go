package detail

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Type-Here/vergil/internal/anchor"
	"github.com/Type-Here/vergil/internal/config"
	"github.com/Type-Here/vergil/internal/model"
	"github.com/Type-Here/vergil/internal/store"
)

type fake struct {
	got    Request
	answer string
}

func (f *fake) Name() string { return "fake:model" }
func (f *fake) Generate(_ context.Context, r Request) (json.RawMessage, error) {
	f.got = r
	return json.RawMessage(f.answer), nil
}

const src = "import x;\n\nfunction add(a, b) {\n  if (a < 0) throw new Error(\"neg\");\n  return a + b;\n}\n"

func setup(t *testing.T) (*store.Store, model.Annotation) {
	t.Helper()
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "a.js"), []byte("// moved\n"+src), 0o644) // block now at 4-7
	st, _ := store.New(root)
	st.SaveEdit(model.Edit{ID: "edit_1", File: "a.js", Patch: []model.Hunk{{NewStart: 3, Lines: []string{"+function add(a, b) {", "-function sum(a, b) {"}}}})
	a := model.Annotation{ID: "ann_1", Kind: model.KindModified, Why: "Reject negatives early", EditIDs: []string{"edit_1"},
		Anchor: model.Anchor{File: "a.js", Symbol: "add", Range: model.Range{StartLine: 3, EndLine: 6}}}
	anchor.Fill(&a.Anchor, src)
	st.SaveAnnotation(a)
	return st, a
}

func TestExplainBuildsPromptAndStoresRelativeLines(t *testing.T) {
	st, _ := setup(t)
	f := &fake{answer: `{"summary":"Adds two numbers.","lines":[{"start":4,"end":4,"text":"Declares add."},` +
		`{"start":5,"end":6,"text":"Guards and sums."},{"start":40,"end":41,"text":"outside"},{"start":7,"end":7,"text":"Closes."}]}`}
	e := &Explainer{Store: st, Provider: f, Language: "Italian", Now: time.Now}
	a, err := e.Explain(context.Background(), "ann_1")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Symbol: add", "Why the author made this change: Reject negatives early", "> 4 | function add(a, b) {",
		"  1 | // moved", "-function sum(a, b) {", "from line 4 to line 7"} {
		if !strings.Contains(f.got.Prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, f.got.Prompt)
		}
	}
	if !strings.Contains(f.got.System, "Write in Italian.") {
		t.Errorf("system: %s", f.got.System)
	}
	want := []model.LineNote{{Lines: [2]int{1, 1}, Text: "Declares add."}, {Lines: [2]int{2, 3}, Text: "Guards and sums."}, {Lines: [2]int{4, 4}, Text: "Closes."}}
	if a.Summary != "Adds two numbers." || len(a.LineByLine) != 3 || a.LineByLine[1] != want[1] || a.LineByLine[2] != want[2] {
		t.Fatalf("got %+v", a.LineByLine)
	}
	if a.Detail == nil || a.Detail.Model != "fake:model" || a.Detail.ContentHash != a.Anchor.ContentHash {
		t.Fatalf("detail info: %+v", a.Detail)
	}
	if saved, _ := st.Annotation("ann_1"); saved.Summary != a.Summary {
		t.Fatal("not saved")
	}
}

func TestExplainRemovedAndLanguageFallback(t *testing.T) {
	st, _ := setup(t)
	st.SaveAnnotation(model.Annotation{ID: "ann_2", Kind: model.KindRemoved, EditIDs: []string{"edit_1"}, Language: "German",
		Anchor: model.Anchor{File: "a.js", Symbol: "sum", Range: model.Range{StartLine: 3, EndLine: 3}}})
	f := &fake{answer: "{\"summary\":\"Summed.\",\"lines\":[]}"}
	a, err := (&Explainer{Store: st, Provider: f, Language: "Italian", Now: time.Now}).Explain(context.Background(), "ann_2")
	if err != nil || a.Summary != "Summed." || !strings.Contains(f.got.Prompt, "1 | function sum(a, b) {") || !strings.Contains(f.got.System, "German") {
		t.Fatalf("removed: %+v %v\n%s", a, err, f.got.Prompt)
	}
	f.answer = `{"summary":"","lines":[]}`
	if _, err := (&Explainer{Store: st, Provider: f, Now: time.Now}).Explain(context.Background(), "ann_1"); err == nil {
		t.Fatal("empty summary must fail")
	}
	if !strings.Contains(f.got.System, "same language as the author's note") {
		t.Fatalf("default language: %s", f.got.System)
	}
}

func TestOpenAIFallsBackWithoutStructuredOutputs(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		b, _ := io.ReadAll(r.Body)
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer k" {
			t.Errorf("bad request %s %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		if strings.Contains(string(b), "response_format") {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Write([]byte(`{"choices":[{"message":{"content":"Sure:\n` + "```json" + `\n{\"summary\":\"ok\",\"lines\":[]}\n` + "```" + `"}}]}`))
	}))
	defer srv.Close()
	o := &OpenAI{BaseURL: srv.URL + "/v1/", Model: "m", APIKey: "k", Label: "openai"}
	raw, err := o.Generate(context.Background(), Request{System: "s", Prompt: "p", Schema: Schema})
	if err != nil || string(raw) != `{"summary":"ok","lines":[]}` || calls != 2 {
		t.Fatalf("got %s %v calls=%d", raw, err, calls)
	}
}

func TestClaudeCLI(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "claude")
	// Echo the arguments into the answer so the test can check them.
	os.WriteFile(script, []byte("#!/bin/sh\ncat > /dev/null\nprintf '{\"is_error\":false,\"result\":\"\",\"structured_output\":{\"summary\":\"%s\",\"lines\":[]}}' \"$*\" | tr -d '\\n'\n"), 0o755)
	raw, err := (&ClaudeCLI{Command: script, Model: "haiku"}).Generate(context.Background(), Request{System: "sys", Prompt: "p", Schema: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"-p --model haiku", "--tools  --strict-mcp-config --setting-sources  --disable-slash-commands", "--system-prompt sys"} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("args %s lack %q", raw, want)
		}
	}
	os.WriteFile(script, []byte("#!/bin/sh\necho '{\"is_error\":true,\"result\":\"Not logged in\"}'\n"), 0o755)
	if _, err := (&ClaudeCLI{Command: script, Model: "haiku"}).Generate(context.Background(), Request{}); err == nil || !strings.Contains(err.Error(), "Not logged in") {
		t.Fatalf("error not reported: %v", err)
	}
	if _, err := (&ClaudeCLI{Command: filepath.Join(dir, "missing"), Model: "haiku"}).Generate(context.Background(), Request{}); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("missing CLI: %v", err)
	}
}

func TestNewProvider(t *testing.T) {
	if _, err := NewProvider(config.Detail{Provider: "off"}); err != ErrDisabled {
		t.Fatal(err)
	}
	if _, err := NewProvider(config.Detail{Provider: "openai", Model: "m", APIKeyEnv: "VERGIL_TEST_UNSET"}); err == nil {
		t.Fatal("missing key must fail")
	}
	if p, err := NewProvider(config.Detail{Provider: "ollama", Model: "qwen", BaseURL: "http://x"}); err != nil || p.Name() != "ollama:qwen" {
		t.Fatal(p, err)
	}
}
