// Package trace builds guided flows (traces) from what the agent writes,
// resolves them against the code as it is now, and converts them to and
// from CodeTour tours.
//
// As with annotations, the agent gives only names and text: the backend
// finds each symbol (tree-sitter, then heuristics), records its range and
// content hash, and marks the steps it cannot find as not verified.
package trace

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/Type-Here/vergil/internal/anchor"
	"github.com/Type-Here/vergil/internal/model"
	"github.com/Type-Here/vergil/internal/store"
)

// NextInput is an edge as the agent writes it.
type NextInput struct {
	To        string `json:"to" jsonschema:"id of the step that follows"`
	Condition string `json:"condition,omitempty" jsonschema:"when this path is taken; required when a step has more than one next step, e.g. if the coupon is valid"`
}

// BranchInput labels the line of a step where a branch is taken.
type BranchInput struct {
	Line  string `json:"line" jsonschema:"the exact text of the line, as it appears in the file (no line number)"`
	Label string `json:"label" jsonschema:"a short label for the branch taken at that line, e.g. expired"`
}

// StepInput is a step as the agent writes it.
type StepInput struct {
	ID       string        `json:"id" jsonschema:"short unique id, e.g. s1"`
	File     string        `json:"file" jsonschema:"path of the file, relative to the project root"`
	Symbol   string        `json:"symbol" jsonschema:"function, method or type of this step, as declared, e.g. OrderService.checkout"`
	Text     string        `json:"text" jsonschema:"one or two sentences: what happens at this step and why it matters for the flow"`
	Next     []NextInput   `json:"next,omitempty" jsonschema:"the steps that follow; several only where the flow branches"`
	Branches []BranchInput `json:"branches,omitempty" jsonschema:"optional: lines of this step where the flow branches"`
}

// Input is a whole trace as the agent writes it.
type Input struct {
	Title string      `json:"title" jsonschema:"short title of the flow, e.g. Checkout of an order"`
	Query string      `json:"query,omitempty" jsonschema:"the user's request, as given to /vergil:trace"`
	Entry string      `json:"entry,omitempty" jsonschema:"id of the first step; defaults to the first one listed"`
	Steps []StepInput `json:"steps" jsonschema:"the steps of the flow, from the entry point onwards"`
}

// Build validates the input and resolves every step. Problems that make the
// flow unusable are errors; steps that cannot be located are kept, marked
// as not verified, and reported as warnings.
func Build(s *store.Store, in Input, now time.Time) (model.Trace, []string, error) {
	var problems, warnings []string
	if strings.TrimSpace(in.Title) == "" {
		problems = append(problems, "title is required")
	}
	if len(in.Steps) == 0 {
		problems = append(problems, "steps is empty")
	}
	ids := map[string]bool{}
	for i, st := range in.Steps {
		switch {
		case strings.TrimSpace(st.ID) == "":
			problems = append(problems, fmt.Sprintf("step %d has no id", i+1))
		case ids[st.ID]:
			problems = append(problems, fmt.Sprintf("step id %q is used twice", st.ID))
		}
		ids[st.ID] = true
		if strings.TrimSpace(st.Text) == "" {
			problems = append(problems, fmt.Sprintf("step %s has no text", st.ID))
		}
		if strings.TrimSpace(st.File) == "" || strings.TrimSpace(st.Symbol) == "" {
			problems = append(problems, fmt.Sprintf("step %s needs file and symbol", st.ID))
		}
	}
	for _, st := range in.Steps {
		missing := false
		for _, n := range st.Next {
			if !ids[n.To] {
				problems = append(problems, fmt.Sprintf("step %s goes to unknown step %q", st.ID, n.To))
			}
			missing = missing || strings.TrimSpace(n.Condition) == ""
		}
		if len(st.Next) > 1 && missing {
			problems = append(problems, fmt.Sprintf("step %s branches: give each next step a condition", st.ID))
		}
	}
	entry := in.Entry
	if entry == "" && len(in.Steps) > 0 {
		entry = in.Steps[0].ID
	}
	if entry != "" && !ids[entry] {
		problems = append(problems, fmt.Sprintf("entry %q is not a step id", entry))
	}
	if len(problems) > 0 {
		return model.Trace{}, nil, errors.New("invalid trace: " + strings.Join(problems, "; ") + ". Fix these and call trace again.")
	}

	t := model.Trace{ID: store.NewID("trc_"), Title: strings.TrimSpace(in.Title), Query: strings.TrimSpace(in.Query),
		CreatedAt: now.UTC(), Source: "agent", Entry: entry}
	files := map[string][]string{}
	for _, in := range in.Steps {
		st := model.TraceStep{ID: in.ID, Text: strings.TrimSpace(in.Text)}
		for _, n := range in.Next {
			st.Next = append(st.Next, model.TraceNext{To: n.To, Condition: strings.TrimSpace(n.Condition)})
		}
		rel := s.Rel(in.File)
		st.Anchor = model.Anchor{File: rel, Symbol: strings.TrimSpace(in.Symbol)}
		lines, ok := files[rel]
		if !ok && !strings.HasPrefix(rel, "/") && !strings.HasPrefix(rel, "../") {
			if b, err := os.ReadFile(s.Abs(rel)); err == nil {
				lines = anchor.Lines(string(b))
			}
			files[rel] = lines
		}
		d, found := anchor.FindDecl(rel, lines, st.Anchor.Symbol, nil)
		if lines == nil || !found {
			warnings = append(warnings, fmt.Sprintf("step %s: %s not found in %s (kept, marked not verified)", st.ID, st.Anchor.Symbol, rel))
			st.Anchor.Range = model.Range{StartLine: 1, EndLine: 1}
		} else {
			st.Verified = true
			st.Anchor.Range = d.Range
			anchor.Fill(&st.Anchor, strings.Join(lines, "\n"))
			for _, b := range in.Branches {
				if rl, ok := findLine(lines, d.Range, b.Line); ok {
					st.Marks = append(st.Marks, model.BranchMark{Line: rl - d.Range.StartLine + 1, Snippet: strings.TrimSpace(b.Line), Label: strings.TrimSpace(b.Label)})
				} else {
					warnings = append(warnings, fmt.Sprintf("step %s: branch line %q not found in %s", st.ID, b.Line, st.Anchor.Symbol))
				}
			}
		}
		t.Steps = append(t.Steps, st)
	}
	for _, id := range unreachable(t) {
		warnings = append(warnings, fmt.Sprintf("step %s cannot be reached from the entry", id))
	}
	return t, warnings, nil
}

// findLine returns the line of r whose trimmed text matches text (equal,
// else containing it).
func findLine(lines []string, r model.Range, text string) (int, bool) {
	want := strings.TrimSpace(text)
	if want == "" {
		return 0, false
	}
	for _, contains := range []bool{false, true} {
		for n := r.StartLine; n <= r.EndLine && n <= len(lines); n++ {
			got := strings.TrimSpace(lines[n-1])
			if got == want || (contains && strings.Contains(got, want)) {
				return n, true
			}
		}
	}
	return 0, false
}

func unreachable(t model.Trace) []string {
	seen := map[string]bool{}
	var visit func(string)
	visit = func(id string) {
		if seen[id] {
			return
		}
		seen[id] = true
		if st, ok := t.Step(id); ok {
			for _, n := range st.Next {
				visit(n.To)
			}
		}
	}
	visit(t.Entry)
	var out []string
	for _, st := range t.Steps {
		if !seen[st.ID] {
			out = append(out, st.ID)
		}
	}
	return out
}

// Mark is a branch label at a line of the file as it is now.
type Mark struct {
	Line  int    `json:"line"`
	Label string `json:"label"`
}

// ResolvedStep is a step with its current position.
type ResolvedStep struct {
	model.TraceStep
	Range model.Range  `json:"range"`
	State anchor.State `json:"state"`
	Lines []Mark       `json:"markLines,omitempty"`
}

// Resolved is a trace ready to be followed.
type Resolved struct {
	model.Trace
	Steps []ResolvedStep `json:"steps"`
}

// Resolve locates every step in the files as they are on disk.
func Resolve(s *store.Store, t model.Trace) Resolved {
	out := Resolved{Trace: t}
	texts := map[string]*string{}
	for _, st := range t.Steps {
		rs := ResolvedStep{TraceStep: st, Range: st.Anchor.Range, State: anchor.Lost}
		text, ok := texts[st.Anchor.File]
		if !ok {
			if b, err := os.ReadFile(s.Abs(st.Anchor.File)); err == nil {
				str := string(b)
				text = &str
			}
			texts[st.Anchor.File] = text
		}
		if text != nil && st.Verified {
			r := anchor.Locate(*text, st.Anchor)
			rs.Range, rs.State = r.Range, r.State
			lines := anchor.Lines(*text)
			for _, m := range st.Marks {
				line := r.Range.StartLine + m.Line - 1
				if l, ok := findLine(lines, r.Range, m.Snippet); ok {
					line = l // follow the line if the block changed
				}
				rs.Lines = append(rs.Lines, Mark{Line: line, Label: m.Label})
			}
		}
		out.Steps = append(out.Steps, rs)
	}
	return out
}

// DefaultPath follows the first next step from the entry, without cycles.
func DefaultPath(t model.Trace) []string {
	var path []string
	seen := map[string]bool{}
	for id := t.Entry; id != "" && !seen[id]; {
		seen[id] = true
		path = append(path, id)
		st, ok := t.Step(id)
		if !ok || len(st.Next) == 0 {
			break
		}
		id = st.Next[0].To
	}
	return path
}
