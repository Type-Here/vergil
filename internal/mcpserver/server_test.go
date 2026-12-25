package mcpserver

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Type-Here/vergil/internal/anchor"
	"github.com/Type-Here/vergil/internal/changes"
	"github.com/Type-Here/vergil/internal/config"
	"github.com/Type-Here/vergil/internal/model"
	"github.com/Type-Here/vergil/internal/store"
)

const v1 = `import { x } from "x";

export function f(a: number): number {
  return a + 1;
}

export function g(): string {
  return "g";
}
`

const v2 = `import { x } from "x";

export function g(): string {
  return "G";
}

export function h(): void {
}
`

// v1 -> v2: f removed, g's body changed, h added.
var v1to2 = []model.Hunk{{OldStart: 1, OldLines: 9, NewStart: 1, NewLines: 8, Lines: []string{
	` import { x } from "x";`, ` `,
	`-export function f(a: number): number {`, `-  return a + 1;`, `-}`, `-`,
	` export function g(): string {`, `-  return "g";`, `+  return "G";`, ` }`,
	`+`, `+export function h(): void {`, `+}`,
}}}

func created(text string) []model.Hunk {
	ls := anchor.Lines(text)
	h := model.Hunk{NewStart: 1, NewLines: len(ls)}
	for _, l := range ls {
		h.Lines = append(h.Lines, "+"+l)
	}
	return []model.Hunk{h}
}

type env struct {
	root string
	st   *store.Store
	cs   *mcp.ClientSession
}

func setup(t *testing.T) *env {
	t.Helper()
	root := t.TempDir()
	st, _ := store.New(root)
	ct, srvT := mcp.NewInMemoryTransports()
	ctx := context.Background()
	if _, err := New(st, config.Config{Language: "Italian"}).Connect(ctx, srvT, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return &env{root: root, st: st, cs: cs}
}

// edit writes the file and records the edit the hook would have recorded.
func (e *env) edit(t *testing.T, id, prompt, before, after string, p []model.Hunk) {
	t.Helper()
	os.WriteFile(filepath.Join(e.root, "a.ts"), []byte(after), 0o644)
	ed := model.Edit{ID: id, Timestamp: time.Now().UTC(), SessionID: "s1", PromptID: prompt, Tool: "Edit", File: "a.ts", Patch: p,
		AfterHash: anchor.Hash(anchor.Lines(after))}
	if before == "" {
		ed.Tool = "Write"
	} else {
		ed.BeforeHash = anchor.Hash(anchor.Lines(before))
	}
	if err := e.st.SaveEdit(ed); err != nil {
		t.Fatal(err)
	}
}

func (e *env) annotate(t *testing.T, blocks ...map[string]any) (string, bool) {
	t.Helper()
	res, err := e.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "annotate", Arguments: map[string]any{"blocks": blocks}})
	if err != nil {
		t.Fatal(err)
	}
	return res.Content[0].(*mcp.TextContent).Text, res.IsError
}

func block(symbol, why string) map[string]any {
	return map[string]any{"file": "a.ts", "symbol": symbol, "why": why}
}

func bySymbol(t *testing.T, st *store.Store) map[string]model.Annotation {
	t.Helper()
	anns, _ := st.Annotations()
	out := map[string]model.Annotation{}
	for _, a := range anns {
		out[a.Anchor.Symbol] = a
	}
	return out
}

func TestAnnotateNewFile(t *testing.T) {
	e := setup(t)
	e.edit(t, "edit_1", "p1", "", v1, created(v1))
	msg, isErr := e.annotate(t, block("f", "why f"), block("g", "why g"), block("", "needs x"))
	if isErr || msg != "Saved 3 explanation(s)." {
		t.Fatalf("got %q %v", msg, isErr)
	}
	got := bySymbol(t, e.st)
	want := map[string]model.Range{"f": {StartLine: 3, EndLine: 5}, "g": {StartLine: 7, EndLine: 9}, "": {StartLine: 1, EndLine: 1}}
	for sym, r := range want {
		a := got[sym]
		if a.Anchor.Range != r || a.Kind != model.KindAdded || a.EditID != "edit_1" || a.SessionID != "s1" ||
			a.Anchor.ContentHash == "" || a.Status != model.StatusPending || a.Summary != "" {
			t.Errorf("%q: %+v", sym, a)
		}
	}
	if got["g"].Why != "why g" || got["g"].Language != "Italian" || got["g"].PromptID != "p1" {
		t.Errorf("why not stored: %+v", got["g"])
	}
}

func TestAnnotateNextTurnKinds(t *testing.T) {
	e := setup(t)
	e.edit(t, "edit_1", "p1", "", v1, created(v1))
	e.annotate(t, block("f", "w"), block("g", "w"), block("", "w"))
	e.edit(t, "edit_2", "p2", v1, v2, v1to2)

	msg, isErr := e.annotate(t, block("g", "upper"), block("f", "unused"), block("h", "new"))
	if isErr {
		t.Fatalf("unexpected error: %s", msg)
	}
	anns, _ := e.st.Annotations()
	var turn2 []model.Annotation
	for _, a := range anns {
		if len(a.EditIDs) == 1 && a.EditIDs[0] == "edit_2" {
			turn2 = append(turn2, a)
		}
	}
	if len(turn2) != 3 {
		t.Fatalf("want 3 annotations for edit_2, got %+v", anns)
	}
	want := map[string]struct {
		kind model.Kind
		r    model.Range
	}{
		"g": {model.KindModified, model.Range{StartLine: 3, EndLine: 5}},
		"h": {model.KindAdded, model.Range{StartLine: 7, EndLine: 8}},
		"f": {model.KindRemoved, model.Range{StartLine: 3, EndLine: 3}},
	}
	for _, a := range turn2 {
		w := want[a.Anchor.Symbol]
		if a.Kind != w.kind || a.Anchor.Range != w.r {
			t.Errorf("%s: got %s %+v, want %s %+v", a.Anchor.Symbol, a.Kind, a.Anchor.Range, w.kind, w.r)
		}
		if a.Anchor.Symbol == "f" && (a.Anchor.ContentHash != "" || !strings.HasPrefix(a.Anchor.Snippet, "export function f(")) {
			t.Errorf("removed f: %+v", a.Anchor)
		}
	}

	// Every change of the turn is now explained.
	edits, _ := e.st.Edits()
	turn, _ := changes.CurrentTurn(edits, time.Now())
	files := changes.Load(e.st, edits, turn, time.Now())
	if gaps := changes.Gaps(files["a.ts"], anns); len(gaps) != 0 {
		t.Fatalf("unexpected gaps: %+v", gaps)
	}
}

func TestAnnotatePartialFailureAndRetry(t *testing.T) {
	e := setup(t)
	e.edit(t, "edit_1", "p1", "", v1, created(v1))
	msg, isErr := e.annotate(t, block("g", "ok"), block("nope", "w"), block("f", ""),
		map[string]any{"file": "other.ts", "symbol": "x", "why": "w"})
	if !isErr {
		t.Fatalf("expected error, got %q", msg)
	}
	for _, want := range []string{"Saved 1 explanation(s).", "block 2", `"nope" is not declared`, "block 3", "why is required",
		"block 4", "no recorded edit of other.ts", "Fix only these blocks"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message %q lacks %q", msg, want)
		}
	}
	// A later unnamed block gets only what is still unexplained: the import.
	if msg, isErr := e.annotate(t, block("f", "fixed")); isErr {
		t.Fatal(msg)
	}
	if msg, isErr := e.annotate(t, block("", "needs x")); isErr || msg != "Saved 1 explanation(s)." {
		t.Fatalf("unnamed retry: %q", msg)
	}
	if a := bySymbol(t, e.st)[""]; a.Anchor.Range != (model.Range{StartLine: 1, EndLine: 1}) {
		t.Fatalf("unnamed range: %+v", a.Anchor.Range)
	}
	if msg, isErr := e.annotate(t, block("", "again")); !isErr || !strings.Contains(msg, "already explained") {
		t.Fatalf("nothing left: %q", msg)
	}
	// Annotating g again replaces the first explanation.
	if msg, isErr := e.annotate(t, block("g", "better")); isErr {
		t.Fatal(msg)
	}
	anns, _ := e.st.Annotations()
	if len(anns) != 3 || bySymbol(t, e.st)["g"].Why != "better" {
		t.Fatalf("want g replaced, got %+v", anns)
	}
}

func TestAnnotateWithoutEdits(t *testing.T) {
	e := setup(t)
	if msg, isErr := e.annotate(t, block("g", "w")); !isErr || !strings.Contains(msg, "no recorded edit") {
		t.Fatalf("got %q %v", msg, isErr)
	}
}

func TestInstructionsCarryLanguage(t *testing.T) {
	e := setup(t)
	if got := e.cs.InitializeResult().Instructions; !strings.Contains(got, "Write every why in Italian.") {
		t.Fatalf("instructions: %q", got)
	}
	if got := Instructions(""); !strings.Contains(got, "the language the user writes to you in") {
		t.Fatalf("default: %q", got)
	}
}

func TestTraceTool(t *testing.T) {
	e := setup(t)
	os.WriteFile(filepath.Join(e.root, "a.ts"), []byte(v2), 0o644)
	args := map[string]any{"title": "Flow", "steps": []map[string]any{
		{"id": "s1", "file": "a.ts", "symbol": "g", "text": "Start.", "next": []map[string]any{{"to": "s2"}}},
		{"id": "s2", "file": "a.ts", "symbol": "missing", "text": "End."},
	}}
	res, err := e.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "trace", Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	if res.IsError || !strings.Contains(text, `Saved trace "Flow": 2 steps, 0 branch point(s)`) || !strings.Contains(text, "step s2: missing not found") {
		t.Fatalf("%v %s", res.IsError, text)
	}
	// Same title again: replaced, not duplicated.
	e.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "trace", Arguments: args})
	ts, _ := e.st.Traces()
	if len(ts) != 1 || !ts[0].Steps[0].Verified || ts[0].Steps[1].Verified {
		t.Fatalf("traces: %+v", ts)
	}
	res, _ = e.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "trace", Arguments: map[string]any{"title": "", "steps": []map[string]any{}}})
	if !res.IsError {
		t.Fatal("invalid trace accepted")
	}
}

// Codex starts the server in the plugin's folder and names the project in
// each call's _meta: explanations go to that project, in its language.
func TestAnnotateInCodexSessionFolder(t *testing.T) {
	pluginDir, project := t.TempDir(), t.TempDir()
	os.MkdirAll(filepath.Join(project, ".git"), 0o755)
	os.MkdirAll(filepath.Join(project, "src"), 0o755)
	os.MkdirAll(filepath.Join(project, store.DirName), 0o755)
	os.WriteFile(filepath.Join(project, store.DirName, "config.json"), []byte(`{"language":"German"}`), 0o644)
	e := &env{root: project}
	e.st, _ = store.New(project)
	e.edit(t, "edit_1", "p1", "", v1, created(v1))

	started, _ := store.New(pluginDir)
	ct, srvT := mcp.NewInMemoryTransports()
	ctx := context.Background()
	if _, err := New(started, config.Config{}).Connect(ctx, srvT, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "codex"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	if _, ok := cs.InitializeResult().Capabilities.Experimental["codex/sandbox-state-meta"]; !ok {
		t.Fatalf("capability not advertised: %+v", cs.InitializeResult().Capabilities)
	}
	meta := mcp.Meta{"codex/sandbox-state": map[string]any{"sandboxCwd": fileURL(filepath.Join(project, "src"))}}
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Meta: meta, Name: "annotate", Arguments: map[string]any{"blocks": []any{block("f", "why f")}}})
	if err != nil || res.IsError {
		t.Fatalf("%v %+v", err, res)
	}
	got := bySymbol(t, e.st)
	if got["f"].Why != "why f" || got["f"].Language != "German" {
		t.Fatalf("not saved in the session's project: %+v", got)
	}
	if _, err := os.Stat(filepath.Join(pluginDir, store.DirName)); err == nil {
		t.Fatal("wrote into the plugin folder")
	}
}

func TestSessionDir(t *testing.T) {
	abs := filepath.Join(t.TempDir(), "proj")
	cases := []struct {
		meta mcp.Meta
		want string
	}{
		{nil, ""},
		{mcp.Meta{"progressToken": 1}, ""},
		{mcp.Meta{"codex/sandbox-state": map[string]any{"sandboxCwd": fileURL(abs)}}, abs},
		{mcp.Meta{"x-codex-turn-metadata": map[string]any{"workspaces": map[string]any{abs: map[string]any{"has_changes": false}}}}, abs},
		{mcp.Meta{"x-codex-turn-metadata": map[string]any{"workspaces": map[string]any{"relative": map[string]any{}}}}, ""},
	}
	for _, c := range cases {
		if got := SessionDir(c.meta); got != c.want {
			t.Errorf("SessionDir(%v) = %q, want %q", c.meta, got, c.want)
		}
	}
}

// fileURL is how Codex writes a folder: file:///home/u/p, file:///C:/p.
func fileURL(p string) string {
	p = filepath.ToSlash(p)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return "file://" + p
}
