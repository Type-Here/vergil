// Package changes turns the edits recorded by the hooks into facts about the
// file as it is now: which lines each edit touched or added, what it removed,
// and which of those lines no explanation covers yet.
package changes

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/Type-Here/vergil/internal/anchor"
	"github.com/Type-Here/vergil/internal/model"
	"github.com/Type-Here/vergil/internal/patch"
	"github.com/Type-Here/vergil/internal/store"
)

// Window limits how old an edit can be to count as part of the current work.
const Window = time.Hour

// Change is one recorded edit expressed in the current coordinates of its file.
type Change struct {
	Edit    model.Edit
	Touched []int // touched lines still present (deletion points included)
	Added   []int // added lines still present
	Removed []patch.Removal
	// Reformatted: added lines that only changed in whitespace
	Reformatted []int
}

// ForFile maps the edits of one file (oldest first) to the file as it is
// now. Edits recorded before a break in the hash chain (the file changed in
// a way no hook saw) cannot be mapped and are dropped.
func ForFile(edits []model.Edit, totalLines int) []Change {
	start := 0
	for i := len(edits) - 1; i > 0; i-- {
		a, b := edits[i-1].AfterHash, edits[i].BeforeHash
		if a != "" && b != "" && a != b || b == "" { // unknown previous content: cannot map through
			start = i
			break
		}
	}
	edits = edits[start:]
	out := make([]Change, 0, len(edits))
	for i, e := range edits {
		later := edits[i+1:]
		c := Change{Edit: e}
		mapAll := func(lines []int) []int {
			var res []int
			for _, l := range lines {
				if n, ok := forward(later, l); ok && n >= 1 && (totalLines == 0 || n <= totalLines) {
					res = append(res, n)
				}
			}
			return res
		}
		var touched []int
		if len(e.Patch) > 0 {
			for _, r := range patch.Touched(e.Patch, 0) {
				for l := r.StartLine; l <= r.EndLine; l++ {
					touched = append(touched, l)
				}
			}
		} else {
			for _, r := range e.Ranges { // edits recorded before patches were stored
				for l := r.StartLine; l <= r.EndLine; l++ {
					touched = append(touched, l)
				}
			}
		}
		c.Touched = mapAll(touched)
		c.Added = mapAll(patch.Added(e.Patch))
		c.Reformatted = mapAll(patch.Reformatted(e.Patch))
		for _, rm := range patch.Removals(e.Patch) {
			at, _ := forward(later, rm.At)
			if totalLines > 0 && at > totalLines {
				at = totalLines
			}
			if at < 1 {
				at = 1
			}
			c.Removed = append(c.Removed, patch.Removal{At: at, Lines: rm.Lines})
		}
		out = append(out, c)
	}
	return out
}

// forward maps a line through the patches of later edits. A line that a
// later edit removed reports ok=false (and the deletion point).
func forward(later []model.Edit, line int) (int, bool) {
	for _, e := range later {
		n, ok := patch.MapLine(e.Patch, line)
		if !ok {
			return n, false
		}
		line = n
	}
	return line, true
}

// Turn identifies the current unit of work: the session and user prompt of
// the newest recorded edit.
type Turn struct {
	SessionID string
	PromptID  string
}

// CurrentTurn returns the turn of the newest edit not older than Window.
func CurrentTurn(edits []model.Edit, now time.Time) (Turn, bool) {
	if n := len(edits); n > 0 && now.Sub(edits[n-1].Timestamp) <= Window {
		return Turn{SessionID: edits[n-1].SessionID, PromptID: edits[n-1].PromptID}, true
	}
	return Turn{}, false
}

// SessionTurn returns the turn of the newest edit of a session.
func SessionTurn(edits []model.Edit, session string) (Turn, bool) {
	for i := len(edits) - 1; i >= 0; i-- {
		if edits[i].SessionID == session {
			return Turn{SessionID: session, PromptID: edits[i].PromptID}, true
		}
	}
	return Turn{}, false
}

// Contains reports whether an edit belongs to the turn. Without a prompt id
// (older Claude Code) every edit of the session within Window counts.
func (t Turn) Contains(e model.Edit, now time.Time) bool {
	if e.SessionID != t.SessionID {
		return false
	}
	if t.PromptID != "" {
		return e.PromptID == t.PromptID
	}
	return now.Sub(e.Timestamp) <= Window
}

// File holds the current text of a file and the turn's changes to it.
type File struct {
	Path    string
	Lines   []string
	Exists  bool
	Changes []Change // only the changes of the turn
}

// Load reads every file the turn edited and maps the turn's changes onto it.
func Load(s *store.Store, edits []model.Edit, t Turn, now time.Time) map[string]*File {
	byFile := map[string][]model.Edit{}
	inTurn := map[string]bool{}
	for _, e := range edits {
		byFile[e.File] = append(byFile[e.File], e)
		if t.Contains(e, now) {
			inTurn[e.File] = true
		}
	}
	out := map[string]*File{}
	for path := range inTurn {
		f := &File{Path: path}
		if b, err := os.ReadFile(s.Abs(path)); err == nil {
			f.Exists, f.Lines = true, anchor.Lines(string(b))
		}
		for _, c := range ForFile(byFile[path], len(f.Lines)) {
			if t.Contains(c.Edit, now) {
				f.Changes = append(f.Changes, c)
			}
		}
		out[path] = f
	}
	return out
}

// Gap is a run of changed lines that no explanation covers.
type Gap struct {
	File   string
	Range  model.Range
	Symbol string // enclosing declaration, when one is found
}

// Gaps returns the lines changed in the turn that are not inside the
// current range of an annotation covering the same edit. Blank lines are
// ignored.
func Gaps(f *File, anns []model.Annotation) []Gap {
	if !f.Exists {
		return nil
	}
	text := strings.Join(f.Lines, "\n")
	covered := map[string][]model.Range{}
	for _, a := range anns {
		if a.Anchor.File != f.Path {
			continue
		}
		r := anchor.Locate(text, a.Anchor)
		if r.State == anchor.Lost {
			continue
		}
		if a.Anchor.Symbol != "" && a.Kind != model.KindRemoved {
			r.Range = anchor.WithLead(f.Lines, r.Range)
		}
		for _, id := range append([]string{a.EditID}, a.EditIDs...) {
			if id != "" {
				covered[id] = append(covered[id], r.Range)
			}
		}
	}
	var open []int
	for _, c := range f.Changes {
	lines:
		for _, l := range c.Touched {
			if strings.TrimSpace(f.Lines[l-1]) == "" {
				continue
			}
			for _, r := range covered[c.Edit.ID] {
				if r.StartLine <= l && l <= r.EndLine {
					continue lines
				}
			}
			open = append(open, l)
		}
	}
	runs := patch.Merge(dedupe(open), len(f.Lines))
	if len(runs) == 0 {
		return nil
	}
	enclosing := anchor.Encloser(f.Path, f.Lines)
	var out []Gap
	for _, r := range runs {
		// One gap per enclosing declaration: an import and the function
		// below it are reported apart.
		prev := ""
		for l := r.StartLine; l <= r.EndLine; l++ {
			d, ok := enclosing(l)
			key := ""
			if ok {
				key = fmt.Sprintf("%s@%d", d.Name, d.Range.StartLine)
			}
			if l > r.StartLine && key == prev {
				out[len(out)-1].Range.EndLine = l
				continue
			}
			g := Gap{File: f.Path, Range: model.Range{StartLine: l, EndLine: l}}
			if ok {
				g.Symbol = d.Full()
			}
			out = append(out, g)
			prev = key
		}
	}
	return out
}

func dedupe(ls []int) []int {
	sort.Ints(ls)
	out := ls[:0]
	for i, l := range ls {
		if i == 0 || l != ls[i-1] {
			out = append(out, l)
		}
	}
	return out
}

// Paths returns the keys of a file map in a stable order.
func Paths(files map[string]*File) []string {
	ps := make([]string, 0, len(files))
	for p := range files {
		ps = append(ps, p)
	}
	sort.Strings(ps)
	return ps
}
