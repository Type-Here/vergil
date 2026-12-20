// Package hook handles Claude Code hook events (PostToolUse, Stop).
package hook

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/Type-Here/vergil/internal/anchor"
	"github.com/Type-Here/vergil/internal/changes"
	"github.com/Type-Here/vergil/internal/model"
	"github.com/Type-Here/vergil/internal/patch"
	"github.com/Type-Here/vergil/internal/store"
)

type toolResponse struct {
	Type            string       `json:"type"`
	FilePath        string       `json:"filePath"`
	OriginalFile    *string      `json:"originalFile"`
	StructuredPatch []model.Hunk `json:"structuredPatch"`
}

type toolInput struct {
	FilePath string `json:"file_path"`
	Content  string `json:"content"`
}

// Payload is the subset of the hook stdin JSON that vergil uses.
type Payload struct {
	SessionID      string          `json:"session_id"`
	PromptID       string          `json:"prompt_id"`
	Cwd            string          `json:"cwd"`
	HookEventName  string          `json:"hook_event_name"`
	ToolName       string          `json:"tool_name"`
	ToolInput      json.RawMessage `json:"tool_input"`
	ToolResponse   json.RawMessage `json:"tool_response"`
	StopHookActive bool            `json:"stop_hook_active"`
	Prompt         string          `json:"prompt"`
}

// ProjectRoot picks the project directory for a hook invocation.
func ProjectRoot(p Payload) string {
	if d := os.Getenv("CLAUDE_PROJECT_DIR"); d != "" {
		return d
	}
	if p.Cwd != "" {
		return p.Cwd
	}
	d, _ := os.Getwd()
	return d
}

// EditFromPayload builds an Edit from a PostToolUse payload. It returns
// ok=false when the event carries nothing to record (failed call, other tool).
func EditFromPayload(p Payload, s *store.Store, now time.Time) (model.Edit, bool) {
	var in toolInput
	var resp toolResponse
	if json.Unmarshal(p.ToolInput, &in) != nil || in.FilePath == "" {
		return model.Edit{}, false
	}
	if json.Unmarshal(p.ToolResponse, &resp) != nil {
		return model.Edit{}, false // failed calls carry the error text as a string
	}
	rel := s.Rel(in.FilePath)
	if strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, store.DirName+"/") {
		return model.Edit{}, false // outside the project, or our own files
	}
	e := model.Edit{ID: store.NewID("edit_"), Timestamp: now.UTC(), SessionID: p.SessionID, PromptID: p.PromptID, Tool: p.ToolName, File: rel}
	after, err := os.ReadFile(s.Abs(rel))
	afterLines := anchor.Lines(string(after))
	if err == nil {
		e.AfterHash = anchor.Hash(afterLines)
	}
	if resp.OriginalFile != nil {
		e.BeforeHash = anchor.Hash(anchor.Lines(*resp.OriginalFile))
	}
	switch {
	case len(resp.StructuredPatch) > 0:
		e.Patch = resp.StructuredPatch
	case p.ToolName == "Write" && resp.OriginalFile == nil && len(afterLines) > 0:
		// A new file: describe it as one hunk of added lines, so later
		// edits and the annotate tool treat it like any other patch.
		h := model.Hunk{OldStart: 0, OldLines: 0, NewStart: 1, NewLines: len(afterLines)}
		for _, l := range afterLines {
			h.Lines = append(h.Lines, "+"+l)
		}
		e.Patch = []model.Hunk{h}
	}
	e.Ranges = patch.Touched(e.Patch, len(afterLines))
	return e, true
}

// PostToolUse records the edit described by the payload.
func PostToolUse(r io.Reader) error {
	var p Payload
	if err := json.NewDecoder(r).Decode(&p); err != nil {
		return err
	}
	s, err := store.New(ProjectRoot(p))
	if err != nil {
		return err
	}
	e, ok := EditFromPayload(p, s, time.Now())
	if !ok {
		return nil
	}
	return s.SaveEdit(e)
}

// UserPromptSubmit records the user's request, so the IDE can title the
// changes it led to. It never blocks the prompt.
func UserPromptSubmit(r io.Reader) error {
	var p Payload
	if err := json.NewDecoder(r).Decode(&p); err != nil {
		return err
	}
	text := strings.TrimSpace(p.Prompt)
	if p.PromptID == "" || text == "" {
		return nil
	}
	if rs := []rune(text); len(rs) > model.PromptTextMax {
		text = string(rs[:model.PromptTextMax-1]) + "\u2026"
	}
	s, err := store.New(ProjectRoot(p))
	if err != nil {
		return err
	}
	return s.SavePrompt(model.Prompt{ID: p.PromptID, SessionID: p.SessionID, Text: text, Timestamp: time.Now().UTC()})
}

// StopDecision is written to stdout to keep Claude working.
type StopDecision struct {
	Decision string `json:"decision"`
	Reason   string `json:"reason"`
}

// Stop asks Claude, once per stop, to explain the changes of the current
// turn that no annotation covers.
func Stop(r io.Reader, w io.Writer) error {
	var p Payload
	if err := json.NewDecoder(r).Decode(&p); err != nil {
		return err
	}
	if p.StopHookActive || os.Getenv("VERGIL_STOP_REMINDER") == "0" {
		return nil
	}
	s, err := store.New(ProjectRoot(p))
	if err != nil {
		return err
	}
	edits, err := s.Edits()
	if err != nil {
		return err
	}
	anns, err := s.Annotations()
	if err != nil {
		return err
	}
	turn := changes.Turn{SessionID: p.SessionID, PromptID: p.PromptID}
	if p.PromptID == "" { // older Claude Code: fall back to the newest edit's turn
		var ok bool
		if turn, ok = changes.SessionTurn(edits, p.SessionID); !ok {
			return nil
		}
	}
	files := changes.Load(s, edits, turn, time.Now())
	var gaps []changes.Gap
	for _, path := range changes.Paths(files) {
		gaps = append(gaps, changes.Gaps(files[path], anns)...)
	}
	if len(gaps) == 0 {
		return nil
	}
	return json.NewEncoder(w).Encode(StopDecision{Decision: "block", Reason: StopReason(gaps)})
}

// StopReason lists the unexplained changes and asks for one annotate call.
func StopReason(gaps []changes.Gap) string {
	var b strings.Builder
	b.WriteString("Vergil: these changes have no explanation yet. Call the annotate tool once, with one block (file, symbol, why) per function, method or type below, then finish:\n")
	for _, g := range gaps {
		fmt.Fprintf(&b, "- %s lines %d-%d", g.File, g.Range.StartLine, g.Range.EndLine)
		if g.Symbol != "" {
			fmt.Fprintf(&b, " (in %s)", g.Symbol)
		} else {
			b.WriteString(" (outside any declaration: leave symbol empty)")
		}
		b.WriteString("\n")
	}
	return b.String()
}
