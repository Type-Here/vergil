// Package hook handles Claude Code hook events (PostToolUse, Stop).
package hook

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/Type-Here/vergil/internal/anchor"
	"github.com/Type-Here/vergil/internal/model"
	"github.com/Type-Here/vergil/internal/store"
)

// Hunk mirrors one element of tool_response.structuredPatch.
type Hunk struct {
	OldStart int      `json:"oldStart"`
	OldLines int      `json:"oldLines"`
	NewStart int      `json:"newStart"`
	NewLines int      `json:"newLines"`
	Lines    []string `json:"lines"`
}

type toolResponse struct {
	Type            string  `json:"type"`
	FilePath        string  `json:"filePath"`
	OriginalFile    *string `json:"originalFile"`
	StructuredPatch []Hunk  `json:"structuredPatch"`
}

type toolInput struct {
	FilePath string `json:"file_path"`
	Content  string `json:"content"`
}

// Payload is the subset of the hook stdin JSON that vergil uses.
type Payload struct {
	SessionID      string          `json:"session_id"`
	Cwd            string          `json:"cwd"`
	HookEventName  string          `json:"hook_event_name"`
	ToolName       string          `json:"tool_name"`
	ToolInput      json.RawMessage `json:"tool_input"`
	ToolResponse   json.RawMessage `json:"tool_response"`
	StopHookActive bool            `json:"stop_hook_active"`
}

// ChangedRanges returns the lines of the new file touched by a patch.
// Pure deletions are reported as the line where the removed code used to be.
func ChangedRanges(hunks []Hunk, totalLines int) []model.Range {
	var lines []int
	for _, h := range hunks {
		n := h.NewStart
		for _, l := range h.Lines {
			switch {
			case strings.HasPrefix(l, "+"):
				lines = append(lines, n)
				n++
			case strings.HasPrefix(l, "-"):
				lines = append(lines, n) // deletion point
			case strings.HasPrefix(l, `\`): // "\ No newline at end of file"
			default:
				n++
			}
		}
	}
	return merge(lines, totalLines)
}

func merge(lines []int, total int) []model.Range {
	if len(lines) == 0 {
		return nil
	}
	sort.Ints(lines)
	var out []model.Range
	for _, l := range lines {
		if total > 0 && l > total {
			l = total
		}
		if l < 1 {
			l = 1
		}
		if k := len(out); k > 0 && l <= out[k-1].EndLine+1 {
			if l > out[k-1].EndLine {
				out[k-1].EndLine = l
			}
			continue
		}
		out = append(out, model.Range{StartLine: l, EndLine: l})
	}
	return out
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
	e := model.Edit{ID: store.NewID("edit_"), Timestamp: now.UTC(), SessionID: p.SessionID, Tool: p.ToolName, File: rel}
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
		e.Ranges = ChangedRanges(resp.StructuredPatch, len(afterLines))
	case p.ToolName == "Write" && len(afterLines) > 0:
		e.Ranges = []model.Range{{StartLine: 1, EndLine: len(afterLines)}}
	}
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

// Unannotated returns the edits of a session that no annotation covers.
// An edit is covered by an annotation that references it, or by any
// annotation of the same file written after it (later edits shift lines,
// so ranges alone are not reliable here).
func Unannotated(edits []model.Edit, anns []model.Annotation, session string) []model.Edit {
	var out []model.Edit
	for _, e := range edits {
		if e.SessionID != session || len(e.Ranges) == 0 {
			continue
		}
		covered := false
		for _, a := range anns {
			if a.EditID == e.ID || (a.Anchor.File == e.File && !a.CreatedAt.Before(e.Timestamp)) {
				covered = true
				break
			}
		}
		if !covered {
			out = append(out, e)
		}
	}
	return out
}

// StopDecision is written to stdout to keep Claude working.
type StopDecision struct {
	Decision string `json:"decision"`
	Reason   string `json:"reason"`
}

// Stop asks Claude, once per stop, to annotate the edits it left unexplained.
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
	missing := Unannotated(edits, anns, p.SessionID)
	if len(missing) == 0 {
		return nil
	}
	var b strings.Builder
	b.WriteString("Vergil: these edits have no explanation yet. Call the annotate tool once per changed function or block, then finish:\n")
	for _, e := range missing {
		for _, rg := range e.Ranges {
			fmt.Fprintf(&b, "- %s lines %d-%d\n", e.File, rg.StartLine, rg.EndLine)
		}
	}
	return json.NewEncoder(w).Encode(StopDecision{Decision: "block", Reason: b.String()})
}
