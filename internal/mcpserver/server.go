// Package mcpserver exposes vergil's tools to Claude Code over MCP.
package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Type-Here/vergil/internal/anchor"
	"github.com/Type-Here/vergil/internal/model"
	"github.com/Type-Here/vergil/internal/store"
)

// Version is set by cmd/vergil.
var Version = "dev"

type RelatedInput struct {
	Symbol   string `json:"symbol" jsonschema:"qualified name of the related symbol"`
	File     string `json:"file,omitempty" jsonschema:"file of the related symbol, relative to the project root"`
	Line     int    `json:"line,omitempty" jsonschema:"line where the related symbol is declared"`
	Relation string `json:"relation" jsonschema:"how it relates: calls, uses, called-by, overrides, implements"`
}

type AnnotateInput struct {
	File      string         `json:"file" jsonschema:"path of the edited file, relative to the project root"`
	Symbol    string         `json:"symbol" jsonschema:"qualified name of the enclosing function, method or type, e.g. OrderService.applyDiscount"`
	StartLine int            `json:"startLine" jsonschema:"first line of the block as it is now in the file (1-based); for removed code, where it used to be"`
	EndLine   int            `json:"endLine" jsonschema:"last line of the block (1-based, inclusive)"`
	Kind      string         `json:"kind" jsonschema:"added, modified or removed"`
	Summary   string         `json:"summary" jsonschema:"one sentence: what this code does now"`
	Why       string         `json:"why" jsonschema:"one or two sentences: why the change was made this way"`
	Related   []RelatedInput `json:"related,omitempty" jsonschema:"symbols this code calls, uses or is called by, that a reviewer may want to jump to"`
}

type AnnotateOutput struct {
	ID     string `json:"id"`
	EditID string `json:"editId,omitempty"`
}

// Server holds the project store.
type Server struct {
	Store *store.Store
	Now   func() time.Time
}

const matchWindow = time.Hour

func (s *Server) validate(in AnnotateInput) (string, []string, error) {
	var problems []string
	rel := ""
	if strings.TrimSpace(in.File) == "" {
		problems = append(problems, "file is required")
	} else {
		rel = s.Store.Rel(in.File)
		if strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, "../") {
			problems = append(problems, fmt.Sprintf("file %q is outside the project", in.File))
		}
	}
	if !model.Kind(in.Kind).Valid() {
		problems = append(problems, `kind must be "added", "modified" or "removed"`)
	}
	if in.StartLine < 1 || in.EndLine < in.StartLine {
		problems = append(problems, "startLine must be >= 1 and endLine >= startLine")
	}
	if strings.TrimSpace(in.Summary) == "" {
		problems = append(problems, "summary is required")
	}
	if strings.TrimSpace(in.Symbol) == "" {
		problems = append(problems, "symbol is required (use the enclosing function, method or type)")
	}
	for i, r := range in.Related {
		if strings.TrimSpace(r.Symbol) == "" || strings.TrimSpace(r.Relation) == "" {
			problems = append(problems, fmt.Sprintf("related[%d] needs symbol and relation", i))
		}
	}
	var lines []string
	if len(problems) == 0 {
		b, err := os.ReadFile(s.Store.Abs(rel))
		switch {
		case err != nil && in.Kind != string(model.KindRemoved):
			problems = append(problems, fmt.Sprintf("cannot read %s: %v", rel, err))
		case err == nil:
			lines = anchor.Lines(string(b))
			if in.Kind != string(model.KindRemoved) && in.EndLine > len(lines) {
				problems = append(problems, fmt.Sprintf("endLine %d is past the end of %s (%d lines); use the line numbers as they are now", in.EndLine, rel, len(lines)))
			}
		}
	}
	if len(problems) > 0 {
		return "", nil, errors.New("invalid annotation: " + strings.Join(problems, "; ") + ". Fix these fields and call annotate again.")
	}
	return rel, lines, nil
}

// matchEdit finds the recorded edit this annotation explains: the newest
// edit of the same file whose ranges overlap, else the newest edit of the file.
func matchEdit(edits []model.Edit, file string, r model.Range, now time.Time) *model.Edit {
	var fallback *model.Edit
	for i := len(edits) - 1; i >= 0; i-- {
		e := &edits[i]
		if e.File != file || now.Sub(e.Timestamp) > matchWindow {
			continue
		}
		for _, er := range e.Ranges {
			if er.Overlaps(r) {
				return e
			}
		}
		if fallback == nil {
			fallback = e
		}
	}
	return fallback
}

// Annotate validates and stores one annotation.
func (s *Server) Annotate(ctx context.Context, req *mcp.CallToolRequest, in AnnotateInput) (*mcp.CallToolResult, AnnotateOutput, error) {
	rel, lines, err := s.validate(in)
	if err != nil {
		return nil, AnnotateOutput{}, err
	}
	now := s.Now()
	a := model.Annotation{
		ID: store.NewID("ann_"), CreatedAt: now.UTC(), Kind: model.Kind(in.Kind),
		Summary: strings.TrimSpace(in.Summary), Why: strings.TrimSpace(in.Why), Status: model.StatusPending,
		LineByLine: nil, Quiz: nil,
		Anchor: model.Anchor{File: rel, Symbol: in.Symbol, Range: model.Range{StartLine: in.StartLine, EndLine: in.EndLine}},
	}
	if a.Kind != model.KindRemoved && lines != nil {
		anchor.Fill(&a.Anchor, strings.Join(lines, "\n"))
	}
	for _, r := range in.Related {
		a.Related = append(a.Related, model.Related{Symbol: r.Symbol, File: r.File, Line: r.Line, Relation: r.Relation})
	}
	edits, _ := s.Store.Edits()
	if e := matchEdit(edits, rel, a.Anchor.Range, now); e != nil {
		a.EditID, a.SessionID = e.ID, e.SessionID
	}
	if err := s.Store.SaveAnnotation(a); err != nil {
		return nil, AnnotateOutput{}, fmt.Errorf("could not save annotation: %w", err)
	}
	return nil, AnnotateOutput{ID: a.ID, EditID: a.EditID}, nil
}

const annotateDescription = "Record the explanation of a block of code you just added, modified or removed, " +
	"so the user can read and approve it in their IDE. Call it right after each successful edit, " +
	"once per changed function, method or block, before doing anything else."

// New builds the MCP server.
func New(st *store.Store) *mcp.Server {
	srv := &Server{Store: st, Now: time.Now}
	m := mcp.NewServer(&mcp.Implementation{Name: "vergil", Version: Version}, nil)
	mcp.AddTool(m, &mcp.Tool{Name: "annotate", Description: annotateDescription}, srv.Annotate)
	return m
}
