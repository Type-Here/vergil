// Package history finds every saved explanation about a piece of code, from
// any session: annotations are kept when the code changes, so together they
// tell why it became what it is.
package history

import (
	"sort"
	"strings"

	"github.com/Type-Here/vergil/internal/anchor"
	"github.com/Type-Here/vergil/internal/model"
)

// Entry is one explanation, with where its code is now.
type Entry struct {
	Annotation model.Annotation `json:"annotation"`
	Range      model.Range      `json:"range"`
	// State against the code as it is now: older entries of a block that
	// changed since are normally "changed".
	State anchor.State `json:"state"`
}

// File answers questions about one file, parsed once.
type File struct {
	path  string
	text  string
	lines []string
	decls []anchor.OutlineDecl
	anns  []model.Annotation
}

// New prepares a file: its path in the project, its text now, and the
// project's annotations.
func New(path, text string, all []model.Annotation) *File {
	f := &File{path: path, text: text, lines: anchor.Lines(text)}
	for _, a := range all {
		if a.Anchor.File == path {
			f.anns = append(f.anns, a)
		}
	}
	if len(f.anns) > 0 {
		f.decls = anchor.Outline(path, f.lines)
	}
	return f
}

// Symbol returns the innermost declaration at a line, comments above it
// included; "" outside any.
func (f *File) Symbol(line int) string {
	decls := f.decls
	if decls == nil {
		decls = anchor.Outline(f.path, f.lines)
	}
	name, size := "", 0
	for _, d := range decls {
		r := anchor.WithLead(f.lines, d.Range)
		if n := r.EndLine - r.StartLine; contains(r, line) && (name == "" || n <= size) {
			name, size = d.Full(), n
		}
	}
	return name
}

// At returns the explanations about a line, newest first: those of the
// declarations around it, by name, and those without a declaration that
// cover it. Imports, comments and spacing recorded without a why are left out.
func (f *File) At(line int) []Entry {
	return f.entries(func(r model.Range) bool { return contains(r, line) })
}

// All returns the explanations of the whole file whose code is still there.
func (f *File) All() []Entry {
	return f.entries(func(model.Range) bool { return true })
}

func (f *File) entries(wanted func(model.Range) bool) []Entry {
	out := []Entry{}
	for _, a := range f.anns {
		if a.Skipped == model.SkippedTrivial {
			continue
		}
		loc := anchor.Locate(f.text, a.Anchor)
		if d, ok := f.decl(a); ok {
			if wanted(anchor.WithLead(f.lines, d.Range)) {
				if loc.State != anchor.Aligned || a.Kind == model.KindRemoved {
					loc = anchor.Result{Range: d.Range, State: anchor.Changed}
				}
				out = append(out, Entry{a, loc.Range, loc.State})
			}
			continue
		}
		// No declaration, or one renamed since: only the text can tell. The
		// name must not count here, or Locate would settle for its namesakes.
		if a.Anchor.Symbol != "" {
			byText := a.Anchor
			byText.Symbol = ""
			loc = anchor.Locate(f.text, byText)
		}
		if a.Kind != model.KindRemoved && a.Anchor.ContentHash != "" && loc.State != anchor.Lost && wanted(loc.Range) {
			out = append(out, Entry{a, loc.Range, loc.State})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Annotation.CreatedAt.After(out[j].Annotation.CreatedAt)
	})
	return out
}

// decl finds the declaration an annotation names. Unlike anchor.FindDecl it
// never settles for the same name in another type: that is another history.
func (f *File) decl(a model.Annotation) (anchor.OutlineDecl, bool) {
	if a.Anchor.Symbol == "" {
		return anchor.OutlineDecl{}, false
	}
	parent, name := anchor.SplitSymbol(a.Anchor.Symbol)
	var best anchor.OutlineDecl
	found, bestExact, bestDist := false, false, 0
	for _, d := range f.decls {
		if d.Name != name || parent != "" && d.Parent != "" && d.Parent != parent {
			continue
		}
		exact := d.Parent == parent
		dist := d.Range.StartLine - a.Anchor.Range.StartLine
		if dist < 0 {
			dist = -dist
		}
		if !found || exact && !bestExact || exact == bestExact && dist < bestDist {
			best, found, bestExact, bestDist = d, true, exact, dist
		}
	}
	return best, found
}

func contains(r model.Range, line int) bool { return r.StartLine <= line && line <= r.EndLine }

// Request is the title of the request a change came from, "" when unknown:
// requests stay on the computer they were made on.
func Request(prompts []model.Prompt, id string) string {
	if id == "" {
		return ""
	}
	for _, p := range prompts {
		if p.ID == id {
			first, _, _ := strings.Cut(strings.TrimSpace(p.Text), "\n")
			return first
		}
	}
	return ""
}
