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

// TestMain lets the test binary stand in for the claude command, so that
// TestClaudeCLI starts a real process on every platform.
func TestMain(m *testing.M) {
	switch os.Getenv("VERGIL_TEST_CLAUDE") {
	case "":
		os.Exit(m.Run())
	case "echo": // the arguments and the prompt come back in the answer
		prompt, _ := io.ReadAll(os.Stdin)
		json.NewEncoder(os.Stdout).Encode(map[string]any{"is_error": false, "result": "",
			"structured_output": map[string]any{"args": os.Args[1:], "prompt": string(prompt)}})
	case "error":
		os.Stdout.WriteString(`{"is_error":true,"result":"Not logged in"}`)
	}
	os.Exit(0)
}

func TestClaudeCLI(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cli := &ClaudeCLI{Command: self, Model: "haiku"}
	t.Setenv("VERGIL_TEST_CLAUDE", "echo")
	raw, err := cli.Generate(context.Background(), Request{System: "sys", Prompt: "p", Schema: json.RawMessage(`{"a":"b c"}`)})
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Args   []string
		Prompt string
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	args := strings.Join(got.Args, "|")
	for _, want := range []string{"-p|--model|haiku", "--tools||--strict-mcp-config|--setting-sources||--disable-slash-commands", `--json-schema|{"a":"b c"}|--system-prompt|sys`} {
		if !strings.Contains(args, want) {
			t.Errorf("args %s lack %q", args, want)
		}
	}
	if got.Prompt != "p" {
		t.Errorf("prompt %q", got.Prompt)
	}
	t.Setenv("VERGIL_TEST_CLAUDE", "error")
	if _, err := cli.Generate(context.Background(), Request{}); err == nil || !strings.Contains(err.Error(), "Not logged in") {
		t.Fatalf("error not reported: %v", err)
	}
	missing := &ClaudeCLI{Command: filepath.Join(t.TempDir(), "missing"), Model: "haiku"}
	if _, err := missing.Generate(context.Background(), Request{}); err == nil || !strings.Contains(err.Error(), "not found") {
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

type counting struct {
	fake
	n int
}

func (c *counting) Generate(ctx context.Context, r Request) (json.RawMessage, error) {
	c.n++
	return c.fake.Generate(ctx, r)
}

func TestExplainCodeCachesByContent(t *testing.T) {
	st, _ := setup(t) // its annotation has no language: falls back to English
	f := &counting{fake: fake{answer: `{"summary":"Adds.","lines":[{"start":4,"end":5,"text":"Guard."}]}`}}
	e := &Explainer{Store: st, Provider: f, Now: time.Now}
	lines := strings.Split("// moved\n"+strings.TrimSuffix(src, "\n"), "\n")
	r := model.Range{StartLine: 4, EndLine: 7}
	d, err := e.ExplainCode(context.Background(), "a.js", lines, r, "add", false)
	if err != nil || d.Cached || d.Summary != "Adds." || len(d.LineByLine) != 1 || d.LineByLine[0].Lines != [2]int{1, 2} {
		t.Fatalf("%+v %v", d, err)
	}
	if !strings.Contains(f.got.System, "Write in English.") || !strings.Contains(f.got.Prompt, "> 4 | function add(a, b) {") || strings.Contains(f.got.Prompt, "Why") {
		t.Fatalf("request: %s\n%s", f.got.System, f.got.Prompt)
	}
	// Same code moved elsewhere: served from the cache, at the new position.
	moved := append([]string{"", ""}, lines...)
	d, err = e.ExplainCode(context.Background(), "a.js", moved, model.Range{StartLine: 6, EndLine: 9}, "add", false)
	if err != nil || !d.Cached || d.Range.StartLine != 6 || f.n != 1 {
		t.Fatalf("cache: %+v %v n=%d", d, err, f.n)
	}
	if _, err := e.ExplainCode(context.Background(), "a.js", lines, r, "add", true); err != nil || f.n != 2 {
		t.Fatalf("regenerate: %v n=%d", err, f.n)
	}
	if _, err := e.ExplainCode(context.Background(), "a.js", lines, model.Range{StartLine: 9, EndLine: 99}, "add", false); err == nil {
		t.Fatal("range outside the file accepted")
	}
}

func TestAsk(t *testing.T) {
	st, _ := setup(t)
	f := &fake{answer: `{"answer":"It stops at the first negative."}`}
	e := &Explainer{Store: st, Provider: f, Language: "Italian", Now: time.Now}
	lines := strings.Split(strings.TrimSuffix(src, "\n"), "\n")
	got, err := e.Ask(context.Background(), Question{File: "a.js", Lines: lines, Block: model.Range{StartLine: 3, EndLine: 6},
		Step: model.Range{StartLine: 4, EndLine: 4}, Symbol: "add", Context: "Reject negatives early", Question: "perch\u00e9 throw?"})
	if err != nil || got != "It stops at the first negative." {
		t.Fatalf("%q %v", got, err)
	}
	for _, want := range []string{"> 4 |   if (a < 0)", "  5 |   return a + b;", "Reject negatives early", "perch\u00e9 throw?"} {
		if !strings.Contains(f.got.Prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, f.got.Prompt)
		}
	}
	if _, err := e.Ask(context.Background(), Question{Lines: lines, Block: model.Range{StartLine: 3, EndLine: 6}, Question: " "}); err == nil {
		t.Fatal("empty question accepted")
	}
}

func TestQuiz(t *testing.T) {
	st, _ := setup(t)
	st.SavePrompt(model.Prompt{ID: "p1", SessionID: "s", Text: "Sum only positive numbers"})
	a, _ := st.Annotation("ann_1")
	a.PromptID = "p1"
	st.SaveAnnotation(a)
	f := &fake{answer: `{"question":"What does add(-1, 2) do?","choices":["Throws","Returns 1"," Returns -1"],"correct":0,"explanation":"The guard rejects negatives.","start":5,"end":5}`}
	e := &Explainer{Store: st, Provider: f, Language: "Italian", Now: time.Now}
	rights := map[int]bool{}
	for range 12 { // the right choice moves around
		a, err := e.Quiz(context.Background(), "ann_1")
		if err != nil {
			t.Fatal(err)
		}
		q := a.Quizzes[len(a.Quizzes)-1]
		if q.Choices[q.Answer] != "Throws" || len(q.Choices) != 3 || q.Lines != [2]int{2, 2} || q.ContentHash != a.Anchor.ContentHash || q.Chosen != nil {
			t.Fatalf("%+v", q)
		}
		rights[q.Answer] = true
	}
	if len(rights) < 2 {
		t.Error("choices are not shuffled")
	}
	for _, want := range []string{"What the developer asked for: Sum only positive numbers", "Why the author wrote it this way: Reject negatives early",
		"4 | function add(a, b) {", "Already asked (ask about something else):\n- What does add(-1, 2) do?", "(4 to 7)"} {
		if !strings.Contains(f.got.Prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, f.got.Prompt)
		}
	}
	for _, bad := range []string{`{"question":"Q","choices":["a","a","b"],"correct":0,"explanation":"","start":1,"end":1}`,
		`{"question":"Q","choices":["a","b","c"],"correct":3,"explanation":"","start":1,"end":1}`, `not json`} {
		f.answer = bad
		if _, err := e.Quiz(context.Background(), "ann_1"); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

// A block the agent did not explain has no language: the request it
// answered tells which language the developer writes in.
func TestLanguageFromTheRequest(t *testing.T) {
	st, a := setup(t)
	a.PromptID = "p1"
	st.SaveAnnotation(a)
	st.SavePrompt(model.Prompt{ID: "p0", Text: "older request", Timestamp: time.Now().Add(-time.Hour)})
	st.SavePrompt(model.Prompt{ID: "p1", Text: "aggiungi un catalogo\n  prodotti per categoria", Timestamp: time.Now().Add(-time.Minute)})
	f := &fake{answer: `{"summary":"Somma.","lines":[]}`}
	e := &Explainer{Store: st, Provider: f, Now: time.Now}
	if _, err := e.Explain(context.Background(), "ann_1"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.got.System, `the language of this request from the developer: "aggiungi un catalogo prodotti per categoria"`) {
		t.Fatalf("system: %s", f.got.System)
	}
	// Any code: the latest request, when no explanation carries a language.
	lines := strings.Split("// moved\n"+strings.TrimSuffix(src, "\n"), "\n")
	if _, err := e.ExplainCode(context.Background(), "a.js", lines, model.Range{StartLine: 4, EndLine: 7}, "add", false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.got.System, "aggiungi un catalogo") {
		t.Fatalf("code system: %s", f.got.System)
	}
	// A configured language still wins.
	e.Language = "French"
	e.Explain(context.Background(), "ann_1")
	if !strings.Contains(f.got.System, "Write in French.") {
		t.Fatalf("configured: %s", f.got.System)
	}
}
