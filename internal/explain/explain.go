// Package explain turns blocks (file, symbol, why) into annotations: the
// lines, kind and edits of each block are computed from the turn's
// recorded changes. The annotate tool uses it for the agent's blocks, the
// Stop hook for the changes Vergil records without a why.
package explain

import (
	"fmt"
	"strings"
	"time"

	"github.com/Type-Here/vergil/internal/anchor"
	"github.com/Type-Here/vergil/internal/changes"
	"github.com/Type-Here/vergil/internal/model"
	"github.com/Type-Here/vergil/internal/patch"
	"github.com/Type-Here/vergil/internal/store"
)

// Block is one explanation to record.
type Block struct {
	File   string
	Symbol string // empty: changes outside any declaration
	Why    string
	Tags   []string // what to check in it (model.Tag*), with Check
	Check  string
	// Lines limits a block without symbol to these lines (default: every
	// change of the file left unexplained).
	Lines   []model.Range
	Skipped string // model.Skipped*, when Why is empty on purpose
}

// Options of one Record call.
type Options struct {
	Now        time.Time
	Turn       changes.Turn
	Language   string // language the why is requested in
	RequireWhy bool   // the agent's blocks: a why is mandatory
	// Fallback turns a named block whose symbol cannot be found into a
	// block without symbol, instead of reporting it.
	Fallback bool
}

// Result lists what was saved and the remarks for the agent.
type Result struct {
	Saved    []model.Annotation
	Notes    []string // "- ..." lines: saved, but worth a look
	Problems []string // "- block n (...): ..." lines: not saved
}

// Record resolves the blocks against the turn's changes and saves them.
func Record(st *store.Store, opt Options, blocks []Block) (Result, error) {
	edits, err := st.Edits()
	if err != nil {
		return Result{}, fmt.Errorf("could not read recorded edits: %w", err)
	}
	existing, _ := st.Annotations()
	c := &call{st: st, language: opt.Language, now: opt.Now, turn: opt.Turn,
		files: changes.Load(st, edits, opt.Turn, opt.Now), taken: map[string][]model.Range{}, existing: existing}

	var saved []resolved
	var res Result
	fail := func(i int, b Block, err error) {
		res.Problems = append(res.Problems, fmt.Sprintf("- block %d (%s %s): %v", i+1, b.File, b.Symbol, err))
	}
	unnamed := map[int]bool{} // named blocks turned into unnamed ones (Fallback)
	// Named blocks first, so unnamed ones get only the lines left over.
	for pass := 0; pass < 2; pass++ {
		for i, b := range blocks {
			b.Symbol, b.Why, b.Check = strings.TrimSpace(b.Symbol), strings.TrimSpace(b.Why), strings.TrimSpace(b.Check)
			if unnamed[i] {
				b.Symbol = ""
			}
			if (b.Symbol == "") != (pass == 1) {
				continue
			}
			rel := st.Rel(b.File)
			switch {
			case strings.TrimSpace(b.File) == "":
				fail(i, b, fmt.Errorf("file is required"))
				continue
			case !store.Inside(rel):
				fail(i, b, fmt.Errorf("file is outside the project"))
				continue
			case opt.RequireWhy && b.Why == "":
				fail(i, b, fmt.Errorf("why is required"))
				continue
			}
			var err error
			if b.Tags, err = model.CheckTags(b.Tags, b.Check); err != nil {
				fail(i, b, err)
				continue
			}
			f, err := c.file(rel)
			if err != nil {
				fail(i, b, err)
				continue
			}
			if pass == 0 {
				r, err := c.named(rel, f, b)
				if err != nil {
					if opt.Fallback {
						unnamed[i] = true
						continue
					}
					fail(i, b, err)
					continue
				}
				r.ann.Tags, r.ann.Check = b.Tags, b.Check
				saved = append(saved, r)
			} else {
				rs, err := c.unnamed(rel, f, b)
				if err != nil {
					fail(i, b, err)
					continue
				}
				for _, r := range rs {
					r.ann.Tags, r.ann.Check = b.Tags, b.Check
					saved = append(saved, r)
				}
			}
		}
	}

	for _, r := range saved {
		r.ann.Skipped = r.skipped
		r.ann.Priority = model.PriorityOf(r.ann, changedLines(c.files[r.ann.Anchor.File], r.ann.Anchor.Range))
		reuse(&r.ann, existing)
		if err := st.SaveAnnotation(r.ann); err != nil {
			return res, fmt.Errorf("could not save annotation: %w", err)
		}
		res.Saved = append(res.Saved, r.ann)
		if r.note != "" {
			res.Notes = append(res.Notes, "- "+r.note)
		}
	}
	return res, nil
}

// resolved is a block turned into one or more annotations.
type resolved struct {
	ann     model.Annotation
	note    string // non-fatal remark for the model
	skipped string
}

type call struct {
	st       *store.Store
	language string
	now      time.Time
	turn     changes.Turn
	files    map[string]*changes.File
	taken    map[string][]model.Range // ranges claimed by named blocks, per file
	existing []model.Annotation
}

func (c *call) file(rel string) (*changes.File, error) {
	if f, ok := c.files[rel]; ok {
		return f, nil
	}
	return nil, fmt.Errorf("no recorded edit of %s in this turn; annotate only files you changed with Edit or Write", rel)
}

func (c *call) newAnnotation(rel, symbol, why string, kind model.Kind, r model.Range, f *changes.File) model.Annotation {
	a := model.Annotation{
		ID: store.NewID("ann_"), CreatedAt: c.now.UTC(), SessionID: c.turn.SessionID, PromptID: c.turn.PromptID, Kind: kind,
		Why: why, Status: model.StatusPending, Language: c.language,
		Anchor: model.Anchor{File: rel, Symbol: symbol, Range: r},
	}
	if kind != model.KindRemoved {
		anchor.Fill(&a.Anchor, strings.Join(f.Lines, "\n"))
	}
	if symbol != "" && kind != model.KindRemoved {
		r = anchor.WithLead(f.Lines, r) // an edit of its doc comment counts
	}
	for _, ch := range f.Changes {
		if overlapsAny(ch.Touched, r) {
			a.EditIDs = append(a.EditIDs, ch.Edit.ID)
		}
	}
	if n := len(a.EditIDs); n > 0 {
		a.EditID = a.EditIDs[n-1]
	}
	return a
}

// changedLines counts the lines of a range that the turn touched.
func changedLines(f *changes.File, r model.Range) int {
	seen := map[int]bool{}
	for _, ch := range f.Changes {
		for _, l := range ch.Touched {
			if r.StartLine <= l && l <= r.EndLine {
				seen[l] = true
			}
		}
	}
	return len(seen)
}

func overlapsAny(lines []int, r model.Range) bool {
	for _, l := range lines {
		if r.StartLine <= l && l <= r.EndLine {
			return true
		}
	}
	return false
}

// named resolves a block that names a symbol: present in the file now
// (added or modified), or found among the lines the turn removed.
func (c *call) named(rel string, f *changes.File, b Block) (resolved, error) {
	var touched, added []int
	for _, ch := range f.Changes {
		touched = append(touched, ch.Touched...)
		added = append(added, ch.Added...)
	}
	prefer := patch.Merge(touched, len(f.Lines))
	if d, ok := anchor.FindDecl(rel, f.Lines, b.Symbol, prefer); ok && f.Exists {
		kind := model.KindModified
		if contains(added, d.Range.StartLine) && !c.removedDecl(f, b.Symbol) {
			kind = model.KindAdded
		}
		res := resolved{ann: c.newAnnotation(rel, b.Symbol, b.Why, kind, d.Range, f), skipped: b.Skipped}
		if len(res.ann.EditIDs) == 0 {
			res.note = fmt.Sprintf("%s in %s has no recorded change in this turn; saved anyway, check the symbol name", b.Symbol, rel)
		}
		c.taken[rel] = append(c.taken[rel], anchor.WithLead(f.Lines, d.Range))
		return res, nil
	}
	for i := len(f.Changes) - 1; i >= 0; i-- {
		ch := f.Changes[i]
		for _, rm := range ch.Removed {
			if d, ok := anchor.FindDecl(rel, rm.Lines, b.Symbol, nil); ok {
				r := model.Range{StartLine: rm.At, EndLine: rm.At}
				a := c.newAnnotation(rel, b.Symbol, b.Why, model.KindRemoved, r, f)
				a.Anchor.Snippet = anchor.Snippet(rm.Lines[d.Range.StartLine-1 : d.Range.EndLine])
				if !containsStr(a.EditIDs, ch.Edit.ID) {
					a.EditIDs = append(a.EditIDs, ch.Edit.ID)
					a.EditID = ch.Edit.ID
				}
				c.taken[rel] = append(c.taken[rel], r)
				return resolved{ann: a, skipped: b.Skipped}, nil
			}
		}
	}
	return resolved{}, fmt.Errorf("symbol %q is not declared in %s and was not removed in this turn; use the name as declared (e.g. Class.method), or leave symbol empty for changes outside any declaration", b.Symbol, rel)
}

// removedDecl reports whether the turn removed a declaration with the same
// name: the symbol was rewritten or moved rather than added.
func (c *call) removedDecl(f *changes.File, symbol string) bool {
	for _, ch := range f.Changes {
		for _, rm := range ch.Removed {
			if _, ok := anchor.FindDecl(f.Path, rm.Lines, symbol, nil); ok {
				return true
			}
		}
	}
	return false
}

// unnamed resolves a block without symbol: every changed run of lines of the
// file that neither an earlier annotation nor a named block of this call
// explains.
func (c *call) unnamed(rel string, f *changes.File, b Block) ([]resolved, error) {
	var added []int
	for _, ch := range f.Changes {
		added = append(added, ch.Added...)
	}
	var free []int
	for _, g := range changes.Gaps(f, c.existing) {
	lines:
		for l := g.Range.StartLine; l <= g.Range.EndLine; l++ {
			if strings.TrimSpace(f.Lines[l-1]) == "" || len(b.Lines) > 0 && !within(b.Lines, l) {
				continue
			}
			for _, r := range c.taken[rel] {
				if r.StartLine <= l && l <= r.EndLine {
					continue lines
				}
			}
			free = append(free, l)
		}
	}
	var out []resolved
	for _, r := range patch.Merge(free, len(f.Lines)) {
		kind := model.KindAdded
		for l := r.StartLine; l <= r.EndLine; l++ {
			if strings.TrimSpace(f.Lines[l-1]) != "" && !contains(added, l) {
				kind = model.KindModified
				break
			}
		}
		out = append(out, resolved{ann: c.newAnnotation(rel, "", b.Why, kind, r, f), skipped: b.Skipped})
		c.taken[rel] = append(c.taken[rel], r)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("every change in %s is already explained; drop this block or name its symbol", rel)
	}
	return out, nil
}

func contains(ls []int, x int) bool {
	for _, l := range ls {
		if l == x {
			return true
		}
	}
	return false
}

func containsStr(ls []string, x string) bool {
	for _, l := range ls {
		if l == x {
			return true
		}
	}
	return false
}

// reuse keeps the id of an earlier annotation of the same symbol and edits,
// so annotating again (e.g. after a Stop reminder) replaces instead of
// duplicating.
func reuse(a *model.Annotation, existing []model.Annotation) {
	for i := len(existing) - 1; i >= 0; i-- {
		e := existing[i]
		if e.Anchor.File != a.Anchor.File || e.Anchor.Symbol != a.Anchor.Symbol || e.SessionID != a.SessionID {
			continue
		}
		if a.Anchor.Symbol == "" && !e.Anchor.Range.Overlaps(a.Anchor.Range) {
			continue
		}
		if e.Status == model.StatusChanges { // the correction the user asked for
			a.ID = e.ID
			return
		}
		for _, id := range e.EditIDs {
			if containsStr(a.EditIDs, id) {
				a.ID = e.ID
				return
			}
		}
	}
}

func within(rs []model.Range, l int) bool {
	for _, r := range rs {
		if r.StartLine <= l && l <= r.EndLine {
			return true
		}
	}
	return false
}
