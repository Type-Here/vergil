// Package mcpserver exposes vergil's tools to Claude Code over MCP.
package mcpserver

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Type-Here/vergil/internal/changes"
	"github.com/Type-Here/vergil/internal/config"
	"github.com/Type-Here/vergil/internal/explain"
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
	blocks := make([]explain.Block, len(in.Blocks))
	for i, b := range in.Blocks {
		blocks[i] = explain.Block{File: b.File, Symbol: b.Symbol, Why: b.Why}
	}
	res, err := explain.Record(s.Store, explain.Options{Now: now, Turn: turn, Language: s.Language, RequireWhy: true}, blocks)
	if err != nil {
		return nil, nil, err
	}
	saved, notes, problems := res.Saved, res.Notes, res.Problems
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
		"If a message from Vergil sets an explanation level (essential or off), follow it: it can change from one turn to the next. " +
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
