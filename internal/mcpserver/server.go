// Package mcpserver exposes vergil's tools to Claude Code over MCP.
package mcpserver

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Type-Here/vergil/internal/anchor"
	"github.com/Type-Here/vergil/internal/changes"
	"github.com/Type-Here/vergil/internal/config"
	"github.com/Type-Here/vergil/internal/model"
	"github.com/Type-Here/vergil/internal/patch"
	"github.com/Type-Here/vergil/internal/store"
	"github.com/Type-Here/vergil/internal/trace"
)

// Version is set by cmd/vergil.
var Version = "dev"

// BlockInput is what the main model writes for each changed declaration.
// Everything else (lines, kind, hashes, edits) is computed here.
type BlockInput struct {
	File   string `json:"file" jsonschema:"path of the edited file, relative to the project root"`
	Symbol string `json:"symbol,omitempty" jsonschema:"name of the function, method or type you added, modified or removed, as declared, e.g. OrderService.applyDiscount; for removed code its old name; empty for changes outside any declaration (imports, top-level statements)"`
	Why    string `json:"why" jsonschema:"one or two sentences: why you made the change this way (the constraint you respected, the alternative you rejected)"`
}

type AnnotateInput struct {
	Blocks []BlockInput `json:"blocks" jsonschema:"one entry per function, method or type you added, modified or removed in this turn"`
}

// Server holds the project store.
type Server struct {
	Store    *store.Store
	Now      func() time.Time
	Language string // language the why is requested in; empty: the user's
}

// resolved is a block turned into one or more annotations.
type resolved struct {
	ann  model.Annotation
	note string // non-fatal remark for the model
}

type call struct {
	s        *Server
	now      time.Time
	turn     changes.Turn
	files    map[string]*changes.File
	taken    map[string][]model.Range // ranges claimed by named blocks, per file
	existing []model.Annotation
}

func (c *call) file(rel string) (*changes.File, error) {
	if f, ok := c.files[rel]; ok {
		return f, nil
	}
	return nil, fmt.Errorf("no recorded edit of %s in this turn; annotate only files you changed with Edit or Write", rel)
}

func (c *call) newAnnotation(rel, symbol, why string, kind model.Kind, r model.Range, f *changes.File) model.Annotation {
	a := model.Annotation{
		ID: store.NewID("ann_"), CreatedAt: c.now.UTC(), SessionID: c.turn.SessionID, PromptID: c.turn.PromptID, Kind: kind,
		Why: why, Status: model.StatusPending, Language: c.s.Language,
		Anchor: model.Anchor{File: rel, Symbol: symbol, Range: r},
	}
	if kind != model.KindRemoved {
		anchor.Fill(&a.Anchor, strings.Join(f.Lines, "\n"))
	}
	if symbol != "" && kind != model.KindRemoved {
		r = anchor.WithLead(f.Lines, r) // an edit of its doc comment counts
	}
	for _, ch := range f.Changes {
		if overlapsAny(ch.Touched, r) {
			a.EditIDs = append(a.EditIDs, ch.Edit.ID)
		}
	}
	if n := len(a.EditIDs); n > 0 {
		a.EditID = a.EditIDs[n-1]
	}
	return a
}

func overlapsAny(lines []int, r model.Range) bool {
	for _, l := range lines {
		if r.StartLine <= l && l <= r.EndLine {
			return true
		}
	}
	return false
}

// named resolves a block that names a symbol: present in the file now
// (added or modified), or found among the lines the turn removed.
func (c *call) named(rel string, f *changes.File, b BlockInput) (resolved, error) {
	var touched, added []int
	for _, ch := range f.Changes {
		touched = append(touched, ch.Touched...)
		added = append(added, ch.Added...)
	}
	prefer := patch.Merge(touched, len(f.Lines))
	if d, ok := anchor.FindDecl(rel, f.Lines, b.Symbol, prefer); ok && f.Exists {
		kind := model.KindModified
		if contains(added, d.Range.StartLine) && !c.removedDecl(f, b.Symbol) {
			kind = model.KindAdded
		}
		res := resolved{ann: c.newAnnotation(rel, b.Symbol, b.Why, kind, d.Range, f)}
		if len(res.ann.EditIDs) == 0 {
			res.note = fmt.Sprintf("%s in %s has no recorded change in this turn; saved anyway, check the symbol name", b.Symbol, rel)
		}
		c.taken[rel] = append(c.taken[rel], anchor.WithLead(f.Lines, d.Range))
		return res, nil
	}
	for i := len(f.Changes) - 1; i >= 0; i-- {
		ch := f.Changes[i]
		for _, rm := range ch.Removed {
			if d, ok := anchor.FindDecl(rel, rm.Lines, b.Symbol, nil); ok {
				r := model.Range{StartLine: rm.At, EndLine: rm.At}
				a := c.newAnnotation(rel, b.Symbol, b.Why, model.KindRemoved, r, f)
				a.Anchor.Snippet = anchor.Snippet(rm.Lines[d.Range.StartLine-1 : d.Range.EndLine])
				if !containsStr(a.EditIDs, ch.Edit.ID) {
					a.EditIDs = append(a.EditIDs, ch.Edit.ID)
					a.EditID = ch.Edit.ID
				}
				c.taken[rel] = append(c.taken[rel], r)
				return resolved{ann: a}, nil
			}
		}
	}
	return resolved{}, fmt.Errorf("symbol %q is not declared in %s and was not removed in this turn; use the name as declared (e.g. Class.method), or leave symbol empty for changes outside any declaration", b.Symbol, rel)
}

// removedDecl reports whether the turn removed a declaration with the same
// name: the symbol was rewritten or moved rather than added.
func (c *call) removedDecl(f *changes.File, symbol string) bool {
	for _, ch := range f.Changes {
		for _, rm := range ch.Removed {
			if _, ok := anchor.FindDecl(f.Path, rm.Lines, symbol, nil); ok {
				return true
			}
		}
	}
	return false
}

// unnamed resolves a block without symbol: every changed run of lines of the
// file that neither an earlier annotation nor a named block of this call
// explains.
func (c *call) unnamed(rel string, f *changes.File, b BlockInput) ([]resolved, error) {
	var added []int
	for _, ch := range f.Changes {
		added = append(added, ch.Added...)
	}
	var free []int
	for _, g := range changes.Gaps(f, c.existing) {
	lines:
		for l := g.Range.StartLine; l <= g.Range.EndLine; l++ {
			if strings.TrimSpace(f.Lines[l-1]) == "" {
				continue
			}
			for _, r := range c.taken[rel] {
				if r.StartLine <= l && l <= r.EndLine {
					continue lines
				}
			}
			free = append(free, l)
		}
	}
	var out []resolved
	for _, r := range patch.Merge(free, len(f.Lines)) {
		kind := model.KindAdded
		for l := r.StartLine; l <= r.EndLine; l++ {
			if strings.TrimSpace(f.Lines[l-1]) != "" && !contains(added, l) {
				kind = model.KindModified
				break
			}
		}
		out = append(out, resolved{ann: c.newAnnotation(rel, "", b.Why, kind, r, f)})
		c.taken[rel] = append(c.taken[rel], r)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("every change in %s is already explained; drop this block or name its symbol", rel)
	}
	return out, nil
}

func contains(ls []int, x int) bool {
	for _, l := range ls {
		if l == x {
			return true
		}
	}
	return false
}

func containsStr(ls []string, x string) bool {
	for _, l := range ls {
		if l == x {
			return true
		}
	}
	return false
}

// reuse keeps the id of an earlier annotation of the same symbol and edits,
// so annotating again (e.g. after a Stop reminder) replaces instead of
// duplicating.
func reuse(a *model.Annotation, existing []model.Annotation) {
	for i := len(existing) - 1; i >= 0; i-- {
		e := existing[i]
		if e.Anchor.File != a.Anchor.File || e.Anchor.Symbol != a.Anchor.Symbol || e.SessionID != a.SessionID {
			continue
		}
		if a.Anchor.Symbol == "" && !e.Anchor.Range.Overlaps(a.Anchor.Range) {
			continue
		}
		if e.Status == model.StatusChanges { // the correction the user asked for
			a.ID = e.ID
			return
		}
		for _, id := range e.EditIDs {
			if containsStr(a.EditIDs, id) {
				a.ID = e.ID
				return
			}
		}
	}
}

// Annotate resolves and stores the explanations of one turn.
func (s *Server) Annotate(ctx context.Context, req *mcp.CallToolRequest, in AnnotateInput) (*mcp.CallToolResult, any, error) {
	if len(in.Blocks) == 0 {
		return nil, nil, fmt.Errorf("blocks is empty: add one block (file, symbol, why) per changed function, method or type")
	}
	now := s.Now()
	edits, err := s.Store.Edits()
	if err != nil {
		return nil, nil, fmt.Errorf("could not read recorded edits: %w", err)
	}
	turn, ok := changes.CurrentTurn(edits, now)
	if !ok {
		return nil, nil, fmt.Errorf("no recorded edit in the last %s; annotate right after editing code with Edit or Write", changes.Window)
	}
	existing, _ := s.Store.Annotations()
	c := &call{s: s, now: now, turn: turn, files: changes.Load(s.Store, edits, turn, now), taken: map[string][]model.Range{}, existing: existing}

	var saved []resolved
	var problems []string
	fail := func(i int, b BlockInput, err error) {
		problems = append(problems, fmt.Sprintf("- block %d (%s %s): %v", i+1, b.File, b.Symbol, err))
	}
	// Named blocks first, so unnamed ones get only the lines left over.
	for pass := 0; pass < 2; pass++ {
		for i, b := range in.Blocks {
			b.Symbol, b.Why = strings.TrimSpace(b.Symbol), strings.TrimSpace(b.Why)
			if (b.Symbol == "") != (pass == 1) {
				continue
			}
			rel := s.Store.Rel(b.File)
			switch {
			case strings.TrimSpace(b.File) == "":
				fail(i, b, fmt.Errorf("file is required"))
				continue
			case !store.Inside(rel):
				fail(i, b, fmt.Errorf("file is outside the project"))
				continue
			case b.Why == "":
				fail(i, b, fmt.Errorf("why is required"))
				continue
			}
			f, err := c.file(rel)
			if err != nil {
				fail(i, b, err)
				continue
			}
			if pass == 0 {
				r, err := c.named(rel, f, b)
				if err != nil {
					fail(i, b, err)
					continue
				}
				saved = append(saved, r)
			} else {
				rs, err := c.unnamed(rel, f, b)
				if err != nil {
					fail(i, b, err)
					continue
				}
				saved = append(saved, rs...)
			}
		}
	}

	var notes []string
	for _, r := range saved {
		reuse(&r.ann, existing)
		if err := s.Store.SaveAnnotation(r.ann); err != nil {
			return nil, nil, fmt.Errorf("could not save annotation: %w", err)
		}
		if r.note != "" {
			notes = append(notes, "- "+r.note)
		}
	}
	var msg strings.Builder
	fmt.Fprintf(&msg, "Saved %d explanation(s).", len(saved))
	if len(notes) > 0 {
		msg.WriteString("\nNotes:\n" + strings.Join(notes, "\n"))
	}
	if len(problems) > 0 {
		msg.WriteString("\nNot saved:\n" + strings.Join(problems, "\n") + "\nFix only these blocks and call annotate again with them.")
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: msg.String()}},
		IsError: len(problems) > 0,
	}, nil, nil
}

// Trace stores a guided flow written by the agent (/vergil:trace).
func (s *Server) Trace(ctx context.Context, req *mcp.CallToolRequest, in trace.Input) (*mcp.CallToolResult, any, error) {
	t, warnings, err := trace.Build(s.Store, in, s.Now())
	if err != nil {
		return nil, nil, err
	}
	if old, _ := s.Store.Traces(); old != nil {
		for _, o := range old {
			if strings.EqualFold(o.Title, t.Title) { // calling again with the same title replaces
				t.ID = o.ID
			}
		}
	}
	if err := s.Store.SaveTrace(t); err != nil {
		return nil, nil, fmt.Errorf("could not save the trace: %w", err)
	}
	branches := 0
	for _, st := range t.Steps {
		if len(st.Next) > 1 {
			branches++
		}
	}
	var msg strings.Builder
	fmt.Fprintf(&msg, "Saved trace %q: %d steps, %d branch point(s). The user can follow it in the Vergil sidebar.", t.Title, len(t.Steps), branches)
	if len(warnings) > 0 {
		msg.WriteString("\nWarnings:\n- " + strings.Join(warnings, "\n- ") + "\nIf a symbol name is wrong, call trace again with the same title to replace the trace.")
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: msg.String()}}}, nil, nil
}

const traceDescription = "Record a guided flow through the code (for /vergil:trace): a graph of steps, each a function, method or type " +
	"with one or two sentences, and branches where the flow splits (each next step with its condition). " +
	"Give symbols and the text of branch lines, never line numbers: lines are computed and every symbol is verified."

const annotateDescription = "Record why you made the code changes of this turn, so the user can read and approve them in their IDE. " +
	"Call it once per turn, after your last edit and before your final reply, with one block per function, method or type " +
	"you added, modified or removed. Lines, kind and links to the edits are computed for you."

// Instructions are sent to the agent when it connects. They carry the
// settings that change what the agent writes, such as the language.
func Instructions(language string) string {
	lang := "the language the user writes to you in"
	if language != "" {
		lang = language
	}
	return "Vergil shows the user why each code change was made, next to the code in their IDE. " +
		"In every turn where you edit code, call annotate once, after your last edit and before your final reply. " +
		"Write every why in " + lang + ". " +
		"When the user asks for a guided flow (/vergil:trace), explore the code, then call trace once with the whole flow, in the same language."
}

// New builds the MCP server.
func New(st *store.Store, cfg config.Config) *mcp.Server {
	srv := &Server{Store: st, Now: time.Now, Language: cfg.Language}
	m := mcp.NewServer(&mcp.Implementation{Name: "vergil", Version: Version}, &mcp.ServerOptions{Instructions: Instructions(cfg.Language)})
	no := false
	mcp.AddTool(m, &mcp.Tool{
		Name:        "annotate",
		Description: annotateDescription,
		// It only writes explanations under .vergil/: never the user's code,
		// nothing outside the project. Agents that gate destructive tools
		// (Codex) can then run it without asking.
		Annotations: &mcp.ToolAnnotations{Title: "Record why the code changed", DestructiveHint: &no, IdempotentHint: true, OpenWorldHint: &no},
	}, srv.Annotate)
	mcp.AddTool(m, &mcp.Tool{
		Name:        "trace",
		Description: traceDescription,
		Annotations: &mcp.ToolAnnotations{Title: "Record a guided flow", DestructiveHint: &no, IdempotentHint: true, OpenWorldHint: &no},
	}, srv.Trace)
	return m
}
