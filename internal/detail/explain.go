package detail

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/Type-Here/vergil/internal/anchor"
	"github.com/Type-Here/vergil/internal/model"
	"github.com/Type-Here/vergil/internal/patch"
	"github.com/Type-Here/vergil/internal/store"
)

// Schema is the answer the detail model must give. Line numbers refer to
// the numbered lines of the prompt.
var Schema = json.RawMessage(`{"type":"object","properties":{` +
	`"summary":{"type":"string","description":"one or two sentences: what the code does now, in terms of behaviour"},` +
	`"lines":{"type":"array","description":"consecutive groups of lines covering the whole block, in order","items":{"type":"object","properties":{` +
	`"start":{"type":"integer"},"end":{"type":"integer"},"text":{"type":"string"}},"required":["start","end","text"]}}},` +
	`"required":["summary","lines"]}`)

type answer struct {
	Summary string `json:"summary"`
	Lines   []struct {
		Start int    `json:"start"`
		End   int    `json:"end"`
		Text  string `json:"text"`
	} `json:"lines"`
}

const (
	contextLines = 3
	maxDiffLines = 200
)

// Explainer generates details and stores them in the annotations.
type Explainer struct {
	Store    *store.Store
	Provider Provider
	Language string // configured default; the annotation's own language wins
	Now      func() time.Time
}

// Explain generates the summary and line-by-line notes of one annotation,
// saves them and returns the updated annotation.
func (e *Explainer) Explain(ctx context.Context, id string) (model.Annotation, error) {
	a, err := e.Store.Annotation(id)
	if err != nil {
		return a, fmt.Errorf("annotation %s: %w", id, err)
	}
	var code []string // block lines shown to the model
	first := 1        // file line of code[0]
	var lines []string
	if a.Kind == model.KindRemoved {
		code = e.removedText(a)
		if code == nil {
			return a, fmt.Errorf("the removed code of %s is no longer in the recorded edits", a.Anchor.Symbol)
		}
	} else {
		b, err := os.ReadFile(e.Store.Abs(a.Anchor.File))
		if err != nil {
			return a, err
		}
		text := string(b)
		lines = anchor.Lines(text)
		loc := anchor.Locate(text, a.Anchor)
		if loc.State == anchor.Lost {
			return a, fmt.Errorf("the code of this explanation can no longer be found in %s", a.Anchor.File)
		}
		first = loc.Range.StartLine
		code = lines[loc.Range.StartLine-1 : loc.Range.EndLine]
	}

	req := Request{System: e.system(a), Prompt: e.prompt(a, lines, code, first), Schema: Schema}
	raw, err := e.Provider.Generate(ctx, req)
	if err != nil {
		return a, err
	}
	var ans answer
	if err := json.Unmarshal(raw, &ans); err != nil || strings.TrimSpace(ans.Summary) == "" {
		return a, fmt.Errorf("the detail model gave an unusable answer: %.200s", raw)
	}

	// Re-read before saving: the user may have approved it meanwhile.
	if cur, err := e.Store.Annotation(id); err == nil {
		a = cur
	}
	a.Summary = strings.TrimSpace(ans.Summary)
	a.LineByLine = nil
	if a.Kind != model.KindRemoved {
		a.LineByLine = relativeNotes(ans, first, len(code))
	}
	a.Detail = &model.DetailInfo{GeneratedAt: e.Now().UTC(), Model: e.Provider.Name(), ContentHash: anchor.Hash(code)}
	return a, e.Store.SaveAnnotation(a)
}

func (e *Explainer) language(a model.Annotation) string {
	if a.Language != "" {
		return a.Language
	}
	if e.Language != "" {
		return e.Language
	}
	// Recorded without the agent (no annotate call): the request it answered
	// still says which language the developer writes in.
	if l := e.requestLanguage(a.PromptID); l != "" {
		return l
	}
	return "the same language as the author's note"
}

// requestLanguage names the language of a recorded request: the one with
// this id, or the latest when id is empty. Empty when none is recorded.
func (e *Explainer) requestLanguage(id string) string {
	ps, _ := e.Store.Prompts()
	for i := len(ps) - 1; i >= 0; i-- {
		if (id == "" || ps[i].ID == id) && strings.TrimSpace(ps[i].Text) != "" {
			text := []rune(strings.Join(strings.Fields(ps[i].Text), " "))
			if len(text) > 200 {
				text = text[:200]
			}
			return fmt.Sprintf("the language of this request from the developer: %q", string(text))
		}
	}
	return ""
}

func (e *Explainer) system(a model.Annotation) string {
	return "You explain code to a developer who must understand and approve it before it ships. " +
		"Be precise and concrete; explain intent, effects and pitfalls, not syntax a developer already knows. " +
		"Do not invent behaviour that the code does not show. Write in " + e.language(a) + "."
}

func (e *Explainer) prompt(a model.Annotation, lines, code []string, first int) string {
	var b strings.Builder
	sym := a.Anchor.Symbol
	if sym == "" {
		sym = "(code outside any declaration)"
	}
	fmt.Fprintf(&b, "File: %s\nSymbol: %s\nChange: %s\n", a.Anchor.File, sym, a.Kind)
	if a.Why != "" {
		fmt.Fprintf(&b, "Why the author made this change: %s\n", a.Why)
	}
	if a.Kind == model.KindRemoved {
		b.WriteString("\nThis code was removed:\n")
		writeNumbered(&b, code, 1, "")
		b.WriteString("\nIn `summary`, say what the removed code did and what no longer happens now. Leave `lines` empty.\n")
		return b.String()
	}
	b.WriteString("\nThe block to explain (lines marked with > ), with a few lines of context:\n")
	from := max(first-contextLines, 1)
	to := min(first+len(code)-1+contextLines, len(lines))
	for n := from; n <= to; n++ {
		mark := "  "
		if n >= first && n < first+len(code) {
			mark = "> "
		}
		fmt.Fprintf(&b, "%s%d | %s\n", mark, n, lines[n-1])
	}
	if d := e.diff(a); d != "" {
		b.WriteString("\nThe recorded diff of this change (unified format):\n" + d)
	}
	fmt.Fprintf(&b, "\nIn `summary`, say what the block does now. In `lines`, explain the block from line %d to line %d "+
		"in consecutive groups of related lines (a statement, a condition with its branch...), using the line numbers above. "+
		"Keep the summary to two sentences and each line note to one or two short sentences; say only what a reviewer would not see at a glance.\n",
		first, first+len(code)-1)
	return b.String()
}

func writeNumbered(b *strings.Builder, code []string, first int, mark string) {
	for i, l := range code {
		fmt.Fprintf(b, "%s%d | %s\n", mark, first+i, l)
	}
}

// diff renders the hunks of the annotation's edits, capped in size.
func (e *Explainer) diff(a model.Annotation) string {
	edits := e.edits(a)
	var b strings.Builder
	n := 0
	for _, ed := range edits {
		for _, h := range ed.Patch {
			if n > maxDiffLines {
				b.WriteString("... (diff truncated)\n")
				return b.String()
			}
			fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", h.OldStart, h.OldLines, h.NewStart, h.NewLines)
			for _, l := range h.Lines {
				b.WriteString(l + "\n")
				n++
			}
		}
	}
	return b.String()
}

func (e *Explainer) edits(a model.Annotation) []model.Edit {
	ids := map[string]bool{a.EditID: a.EditID != ""}
	for _, id := range a.EditIDs {
		ids[id] = true
	}
	all, _ := e.Store.Edits()
	var out []model.Edit
	for _, ed := range all {
		if ids[ed.ID] {
			out = append(out, ed)
		}
	}
	return out
}

// removedText finds the removed declaration in the annotation's edits.
func (e *Explainer) removedText(a model.Annotation) []string {
	for _, ed := range e.edits(a) {
		for _, rm := range patch.Removals(ed.Patch) {
			if d, ok := anchor.FindDecl(a.Anchor.File, rm.Lines, a.Anchor.Symbol, nil); ok {
				return rm.Lines[d.Range.StartLine-1 : d.Range.EndLine]
			}
		}
	}
	return nil
}
