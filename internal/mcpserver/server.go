// Package mcpserver exposes vergil's tools to Claude Code over MCP.
package mcpserver

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Type-Here/vergil/internal/changes"
	"github.com/Type-Here/vergil/internal/config"
	"github.com/Type-Here/vergil/internal/explain"
	"github.com/Type-Here/vergil/internal/signals"
	"github.com/Type-Here/vergil/internal/store"
	"github.com/Type-Here/vergil/internal/trace"
	"github.com/Type-Here/vergil/internal/whys"
)

// Version is set by cmd/vergil.
var Version = "dev"

// BlockInput is what the main model writes for each changed declaration.
// Everything else (lines, kind, hashes, edits) is computed here.
type BlockInput struct {
	File   string   `json:"file" jsonschema:"path of the edited file, relative to the project root"`
	Symbol string   `json:"symbol,omitempty" jsonschema:"name of the function, method or type you added, modified or removed, as declared, e.g. OrderService.applyDiscount; for removed code its old name; empty for changes outside any declaration (imports, top-level statements)"`
	Why    string   `json:"why" jsonschema:"one or two sentences: why you made the change this way (the constraint you respected, the alternative you rejected)"`
	Tags   []string `json:"tags,omitempty" jsonschema:"leave out for most blocks: tag at most two blocks in the whole call, the ones where a wrong guess would cost the user most, and none if nothing stands out; at most two of: assumption (relies on something the code does not verify), edge-case (handles a boundary case, or leaves it out on purpose), security (auth, permissions, input validation, secrets), behavior-change (callers or users will notice), tradeoff (reasonable alternatives exist), incomplete (stub, temporary solution, known limit)"`
	Check  string   `json:"check,omitempty" jsonschema:"required with tags: one concrete sentence on what the user should verify, in the language of the why"`
}

type AnnotateInput struct {
	Blocks []BlockInput `json:"blocks" jsonschema:"one entry per function, method or type you added, modified or removed in this turn"`
}

// Server holds the project store.
type Server struct {
	Store    *store.Store
	Now      func() time.Time
	Language string // language the why is requested in; empty: the user's

	mu       sync.Mutex
	projects map[string]project // by root, for agents that name the project per call
}

type project struct {
	store    *store.Store
	language string
}

// project returns the store and language for a tool call. Codex starts the
// server in the plugin's folder and expands no variable, but sends its
// session folder with every call (codex/sandbox-state-meta): when present it
// names the project. Otherwise (Claude Code) the root found at start is used.
func (s *Server) project(req *mcp.CallToolRequest) (*store.Store, string) {
	dir := ""
	if req != nil && req.Params != nil {
		dir = SessionDir(req.Params.Meta)
	}
	if dir == "" {
		return s.Store, s.Language
	}
	root := store.FindRoot(dir)
	if s.Store != nil && root == s.Store.Root {
		return s.Store, s.Language
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if p, ok := s.projects[root]; ok {
		return p.store, p.language
	}
	st, err := store.New(root)
	if err != nil {
		return s.Store, s.Language
	}
	cfg, _ := config.Load(root) // a broken config file must not take the tools away
	if s.projects == nil {
		s.projects = map[string]project{}
	}
	s.projects[root] = project{st, cfg.Language}
	return st, cfg.Language
}

// SessionDir returns the agent's session folder from a tool call's _meta:
// Codex's sandbox state (sandboxCwd, a file URL), else the first workspace of
// its turn metadata. Empty when the agent sends neither.
func SessionDir(meta mcp.Meta) string {
	if state, ok := meta["codex/sandbox-state"].(map[string]any); ok {
		if cwd, ok := state["sandboxCwd"].(string); ok {
			if u, err := url.Parse(cwd); err == nil && u.Scheme == "file" && u.Path != "" {
				p := u.Path
				if len(p) > 2 && p[0] == '/' && p[2] == ':' { // file:///C:/dir on Windows
					p = p[1:]
				}
				return filepath.FromSlash(p)
			}
			if filepath.IsAbs(cwd) {
				return cwd
			}
		}
	}
	if turn, ok := meta["x-codex-turn-metadata"].(map[string]any); ok {
		if ws, ok := turn["workspaces"].(map[string]any); ok {
			for dir := range ws { // one entry per session in practice
				if filepath.IsAbs(dir) {
					return dir
				}
			}
		}
	}
	return ""
}

// agentOf maps the name a client gives when it connects to an agent id, ""
// for clients Vergil does not know.
func agentOf(ss *mcp.ServerSession) string {
	if ss == nil {
		return ""
	}
	p := ss.InitializeParams()
	if p == nil || p.ClientInfo == nil {
		return ""
	}
	name := strings.ToLower(p.ClientInfo.Name)
	for _, id := range []string{signals.Claude, signals.Codex} {
		if strings.Contains(name, id) {
			return id
		}
	}
	return ""
}

// mark records a sign of life for the setup section; failures are ignored.
func mark(st *store.Store, req *mcp.CallToolRequest, now time.Time, kinds ...signals.Kind) {
	if req == nil || st == nil || !signals.Exists(st) {
		return
	}
	if agent := agentOf(req.Session); agent != "" {
		_ = signals.Mark(st, agent, now, kinds...)
	}
}

// waitProject is how often started looks for the .vergil folder.
var waitProject = 5 * time.Second

// started records that the server runs in the project. Only for Claude Code:
// Codex starts it in the plugin's folder and names the project with the first
// call. Starting an agent must not create .vergil/ in every folder, so it
// waits for the first hook to do it.
func (s *Server) started(ss *mcp.ServerSession) {
	if s.Store == nil || agentOf(ss) != signals.Claude {
		return
	}
	at, every := s.Now(), waitProject
	done := make(chan struct{})
	go func() {
		_ = ss.Wait()
		close(done)
	}()
	go func() {
		for {
			if signals.Exists(s.Store) {
				if !signals.Load(s.Store)[signals.Claude].MCP.Before(at.UTC()) {
					return
				}
				// The first hook may be writing the file right now, over this
				// signal: the next round checks that it is still there.
				_ = signals.Mark(s.Store, signals.Claude, at, signals.MCP)
			}
			select {
			case <-done:
				return
			case <-time.After(every):
			}
		}
	}()
}

// Annotate resolves and stores the explanations of one turn.
func (s *Server) Annotate(ctx context.Context, req *mcp.CallToolRequest, in AnnotateInput) (*mcp.CallToolResult, any, error) {
	if len(in.Blocks) == 0 {
		return nil, nil, fmt.Errorf("blocks is empty: add one block (file, symbol, why) per changed function, method or type")
	}
	st, language := s.project(req)
	now := s.Now()
	mark(st, req, now, signals.MCP)
	edits, err := st.Edits()
	if err != nil {
		return nil, nil, fmt.Errorf("could not read recorded edits: %w", err)
	}
	turn, ok := changes.CurrentTurn(edits, now)
	if !ok {
		return nil, nil, fmt.Errorf("no recorded edit in the last %s; annotate right after editing code with Edit or Write", changes.Window)
	}
	blocks := make([]explain.Block, len(in.Blocks))
	for i, b := range in.Blocks {
		blocks[i] = explain.Block{File: b.File, Symbol: b.Symbol, Why: b.Why, Tags: b.Tags, Check: b.Check}
	}
	res, err := explain.Record(st, explain.Options{Now: now, Turn: turn, Language: language, RequireWhy: true}, blocks)
	if err != nil {
		return nil, nil, err
	}
	saved, notes, problems := res.Saved, res.Notes, res.Problems
	if len(saved) > 0 {
		mark(st, req, now, signals.MCP, signals.Annotate)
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
	st, _ := s.project(req)
	mark(st, req, s.Now(), signals.MCP)
	t, warnings, err := trace.Build(st, in, s.Now())
	if err != nil {
		return nil, nil, err
	}
	if old, _ := st.Traces(); old != nil {
		for _, o := range old {
			if strings.EqualFold(o.Title, t.Title) { // calling again with the same title replaces
				t.ID = o.ID
			}
		}
	}
	if err := st.SaveTrace(t); err != nil {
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

// WhyInput asks for saved explanations.
type WhyInput struct {
	File    string   `json:"file" jsonschema:"path of the file, relative to the project root"`
	Symbols []string `json:"symbols,omitempty" jsonschema:"functions, methods or types to look up, e.g. OrderService.checkout; empty for the whole file"`
}

// Why returns the saved explanations of a file.
func (s *Server) Why(ctx context.Context, req *mcp.CallToolRequest, in WhyInput) (*mcp.CallToolResult, any, error) {
	st, _ := s.project(req)
	mark(st, req, s.Now(), signals.MCP)
	rel := st.Rel(in.File)
	if strings.TrimSpace(in.File) == "" || !store.Inside(rel) {
		return nil, nil, fmt.Errorf("file must be a path inside the project")
	}
	b, err := os.ReadFile(st.Abs(rel))
	if err != nil {
		return nil, nil, fmt.Errorf("could not read %s", rel)
	}
	all, err := st.Annotations()
	if err != nil {
		return nil, nil, fmt.Errorf("could not read the explanations: %w", err)
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: whys.Answer(rel, string(b), in.Symbols, all)}}}, nil, nil
}

const whyDescription = "Read why existing code is the way it is: the explanations saved when it was written, with whether the user approved them " +
	"and whether the code changed since. Use it before changing code whose design is not obvious, or when the user asks why something is there."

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
		"Tag (tags, check) at most two blocks per call, those the user most needs to verify; if several qualify, choose, and mention the rest in their why. " +
		"If a message from Vergil sets an explanation level (essential or off), follow it: it can change from one turn to the next. " +
		"When the user asks for a guided flow (/vergil:trace), explore the code, then call trace once with the whole flow, in the same language."
}

// New builds the MCP server.
func New(st *store.Store, cfg config.Config) *mcp.Server {
	srv := &Server{Store: st, Now: time.Now, Language: cfg.Language}
	m := mcp.NewServer(&mcp.Implementation{Name: "vergil", Version: Version}, &mcp.ServerOptions{
		Instructions: Instructions(cfg.Language),
		// Asks Codex to send its session folder with every tool call (see project).
		Capabilities: &mcp.ServerCapabilities{Experimental: map[string]any{"codex/sandbox-state-meta": map[string]any{}}},
	})
	// Not InitializedHandler: since protocol 2026-07-28 clients may call
	// server/discover and never send "initialized".
	var once sync.Once
	m.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			res, err := next(ctx, method, req)
			if ss, ok := req.GetSession().(*mcp.ServerSession); ok && agentOf(ss) != "" {
				once.Do(func() { srv.started(ss) })
			}
			return res, err
		}
	})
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
	if cfg.TellsWhys() {
		mcp.AddTool(m, &mcp.Tool{
			Name:        "why",
			Description: whyDescription,
			Annotations: &mcp.ToolAnnotations{Title: "Read why the code is this way", ReadOnlyHint: true, OpenWorldHint: &no},
		}, srv.Why)
	}
	return m
}
