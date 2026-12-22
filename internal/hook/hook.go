// Package hook handles Claude Code hook events (PostToolUse, Stop).
package hook

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/Type-Here/vergil/internal/anchor"
	"github.com/Type-Here/vergil/internal/changes"
	"github.com/Type-Here/vergil/internal/codexpatch"
	"github.com/Type-Here/vergil/internal/model"
	"github.com/Type-Here/vergil/internal/patch"
	"github.com/Type-Here/vergil/internal/shelledit"
	"github.com/Type-Here/vergil/internal/step"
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
	PromptID       string          `json:"prompt_id"` // Claude Code
	TurnID         string          `json:"turn_id"`   // Codex
	ToolUseID      string          `json:"tool_use_id"`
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
	if d := os.Getenv("CLAUDE_PROJECT_DIR"); store.Expanded(d) {
		return d
	}
	if p.Cwd != "" {
		return store.FindRoot(p.Cwd)
	}
	d, _ := os.Getwd()
	return store.FindRoot(d)
}

// Turn is the id of the user turn: Claude Code's prompt_id, Codex's turn_id.
func (p Payload) Turn() string {
	if p.PromptID != "" {
		return p.PromptID
	}
	return p.TurnID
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
	if !store.Inside(rel) || strings.HasPrefix(rel, store.DirName+"/") {
		return model.Edit{}, false // outside the project, or our own files
	}
	e := model.Edit{ID: store.NewID("edit_"), Timestamp: now.UTC(), SessionID: p.SessionID, PromptID: p.Turn(), Tool: p.ToolName, File: rel}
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

// PostToolUse records the edit described by the payload. After annotate, in
// step mode, it waits for the user and hands their answer to the agent.
func PostToolUse(r io.Reader, w io.Writer) error {
	var p Payload
	if err := json.NewDecoder(r).Decode(&p); err != nil {
		return err
	}
	s, err := store.New(ProjectRoot(p))
	if err != nil {
		return err
	}
	if isAnnotate(p.ToolName) {
		return stepAnswer(p, s, w)
	}
	if p.ToolName == "Bash" {
		base := model.Edit{Timestamp: time.Now().UTC(), SessionID: p.SessionID, PromptID: p.Turn(), Tool: p.ToolName}
		edits, err := shelledit.After(s, p.ToolUseID, base)
		if err != nil {
			return err
		}
		for _, e := range edits {
			if err := s.SaveEdit(e); err != nil {
				return err
			}
		}
		return nil
	}
	if p.ToolName == "apply_patch" {
		for _, e := range EditsFromApplyPatch(p, s, time.Now()) {
			if err := s.SaveEdit(e); err != nil {
				return err
			}
		}
		return nil
	}
	e, ok := EditFromPayload(p, s, time.Now())
	if !ok {
		return nil
	}
	return s.SaveEdit(e)
}

// unknownHash marks an edit whose previous content could not be rebuilt:
// it breaks the hash chain, so older edits of the file are not mapped
// through it.
const unknownHash = "sha256:unknown"

// patchText returns the patch of an apply_patch call.
func patchText(input json.RawMessage) string {
	var in struct {
		Command string `json:"command"`
	}
	if json.Unmarshal(input, &in) == nil && in.Command != "" {
		return in.Command
	}
	var text string // some versions may send the patch as a bare string
	_ = json.Unmarshal(input, &text)
	return text
}

// EditsFromApplyPatch builds one Edit per file changed by Codex's
// apply_patch tool. The patch has no line numbers: they are found by
// locating each hunk in the file as it is now (package codexpatch).
func EditsFromApplyPatch(p Payload, s *store.Store, now time.Time) []model.Edit {
	text := patchText(p.ToolInput)
	if text == "" {
		return nil
	}
	var resp string
	if json.Unmarshal(p.ToolResponse, &resp) == nil && strings.HasPrefix(resp, "Exit code: ") && !strings.HasPrefix(resp, "Exit code: 0") {
		return nil // the patch failed: nothing changed
	}
	files, err := codexpatch.Parse(text)
	if err != nil {
		return nil
	}
	var out []model.Edit
	for _, f := range files {
		if f.Op == codexpatch.OpDelete {
			continue // nothing left to explain in the file
		}
		rel := s.Rel(f.Target())
		if !store.Inside(rel) || strings.HasPrefix(rel, store.DirName+"/") {
			continue
		}
		b, err := os.ReadFile(s.Abs(rel))
		if err != nil {
			continue
		}
		after := anchor.Lines(string(b))
		e := model.Edit{ID: store.NewID("edit_"), Timestamp: now.UTC(), SessionID: p.SessionID, PromptID: p.Turn(),
			Tool: p.ToolName, File: rel, AfterHash: anchor.Hash(after)}
		switch f.Op {
		case codexpatch.OpAdd:
			e.Patch = codexpatch.AddHunks(after)
		case codexpatch.OpUpdate:
			hunks, before, err := codexpatch.Hunks(f, after)
			if err != nil {
				e.BeforeHash = unknownHash
				break
			}
			e.Patch, e.BeforeHash = hunks, anchor.Hash(before)
			if f.MoveTo != "" {
				e.BeforeHash = unknownHash // the old path's history does not carry over
			}
		}
		e.Ranges = patch.Touched(e.Patch, len(after))
		out = append(out, e)
	}
	return out
}

// PreToolUse saves, before a shell command, the files git reports as
// changed, so PostToolUse can tell what the command itself changed. Before
// an edit, in step mode, it holds the agent until the user has answered.
func PreToolUse(r io.Reader, w io.Writer) error {
	var p Payload
	if err := json.NewDecoder(r).Decode(&p); err != nil {
		return err
	}
	s, err := store.New(ProjectRoot(p))
	if err != nil {
		return err
	}
	if p.ToolName == "Edit" || p.ToolName == "Write" || p.ToolName == "apply_patch" {
		return stepGate(p, s, w)
	}
	if p.ToolName != "Bash" || p.ToolUseID == "" {
		return nil
	}
	return shelledit.Before(s, p.ToolUseID, time.Now())
}

// UserPromptSubmit records the user's request, so the IDE can title the
// changes it led to, and in step mode tells the agent how to work. It never
// blocks the prompt.
func UserPromptSubmit(r io.Reader, w io.Writer) error {
	var p Payload
	if err := json.NewDecoder(r).Decode(&p); err != nil {
		return err
	}
	text := strings.TrimSpace(p.Prompt)
	if p.Turn() == "" || text == "" {
		return nil
	}
	if rs := []rune(text); len(rs) > model.PromptTextMax {
		text = string(rs[:model.PromptTextMax-1]) + "\u2026"
	}
	s, err := store.New(ProjectRoot(p))
	if err != nil {
		return err
	}
	if err := s.SavePrompt(model.Prompt{ID: p.Turn(), SessionID: p.SessionID, Text: text, Timestamp: time.Now().UTC()}); err != nil {
		return err
	}
	if step.Active(s, time.Now()) {
		context := step.Instructions
		if left, err := step.Leftover(s, p.SessionID); err == nil && left.Outcome == step.Corrections {
			context += "\n\n" + left.Message()
		}
		return addContext(w, "UserPromptSubmit", context)
	}
	return nil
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
	s, err := store.New(ProjectRoot(p))
	if err != nil {
		return err
	}
	if !p.StopHookActive && os.Getenv("VERGIL_STOP_REMINDER") != "0" {
		gaps, err := turnGaps(p, s)
		if err != nil {
			return err
		}
		if len(gaps) > 0 {
			return json.NewEncoder(w).Encode(StopDecision{Decision: "block", Reason: StopReason(gaps)})
		}
	}
	// Step mode, for an agent that skipped the wait after annotate: its last
	// change needs an answer too.
	if !step.Active(s, time.Now()) {
		return nil
	}
	reply, err := step.NewWaiter(s).Wait(context.Background(), p.turn())
	if err != nil || reply.Outcome != step.Corrections {
		return err
	}
	return json.NewEncoder(w).Encode(StopDecision{Decision: "block", Reason: reply.Message()})
}

func (p Payload) turn() changes.Turn {
	return changes.Turn{SessionID: p.SessionID, PromptID: p.Turn()}
}

// turnGaps returns the changes of the payload's turn without explanation.
func turnGaps(p Payload, s *store.Store) ([]changes.Gap, error) {
	edits, err := s.Edits()
	if err != nil {
		return nil, err
	}
	anns, err := s.Annotations()
	if err != nil {
		return nil, err
	}
	turn := p.turn()
	if turn.PromptID == "" { // older Claude Code: fall back to the newest edit's turn
		var ok bool
		if turn, ok = changes.SessionTurn(edits, p.SessionID); !ok {
			return nil, nil
		}
	}
	files := changes.Load(s, edits, turn, time.Now())
	var gaps []changes.Gap
	for _, path := range changes.Paths(files) {
		gaps = append(gaps, changes.Gaps(files[path], anns)...)
	}
	return gaps, nil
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
