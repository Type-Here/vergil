// Package patch reads unified-diff hunks (Claude Code's structuredPatch):
// which lines were touched, added or removed, and how line numbers move.
package patch

import (
	"sort"
	"strings"

	"github.com/Type-Here/vergil/internal/model"
)

// Removal is a run of consecutive removed lines.
type Removal struct {
	At    int      `json:"at"` // line of the new file where the removed lines used to be
	Lines []string `json:"lines"`
}

type lineKind int

const (
	context lineKind = iota
	added
	removed
	marker // "\ No newline at end of file"
)

func kindOf(l string) lineKind {
	switch {
	case strings.HasPrefix(l, "+"):
		return added
	case strings.HasPrefix(l, "-"):
		return removed
	case strings.HasPrefix(l, `\`):
		return marker
	}
	return context
}

// walk calls f for every line of every hunk with the old and new line
// numbers it sits at. For a removed line, n is the deletion point.
func walk(hunks []model.Hunk, f func(k lineKind, o, n int, text string)) {
	for _, h := range hunks {
		o, n := h.OldStart, h.NewStart
		for _, l := range h.Lines {
			k := kindOf(l)
			f(k, o, n, l)
			switch k {
			case added:
				n++
			case removed:
				o++
			case context:
				o++
				n++
			}
		}
	}
}

// Touched returns the lines of the new file touched by a patch, merged into
// ranges. Pure deletions are reported as the line where the removed code
// used to be. totalLines clamps the result (0 disables clamping).
func Touched(hunks []model.Hunk, totalLines int) []model.Range {
	var lines []int
	walk(hunks, func(k lineKind, _, n int, _ string) {
		if k == added || k == removed {
			lines = append(lines, n)
		}
	})
	return Merge(lines, totalLines)
}

// Added returns the line numbers, in the new file, of the added lines.
func Added(hunks []model.Hunk) []int {
	var out []int
	walk(hunks, func(k lineKind, _, n int, _ string) {
		if k == added {
			out = append(out, n)
		}
	})
	return out
}

// Removals returns the runs of removed lines, without their "-" prefix.
func Removals(hunks []model.Hunk) []Removal {
	var out []Removal
	prev := lineKind(-1)
	walk(hunks, func(k lineKind, _, n int, text string) {
		if k == removed {
			if prev == removed {
				out[len(out)-1].Lines = append(out[len(out)-1].Lines, text[1:])
			} else {
				out = append(out, Removal{At: n, Lines: []string{text[1:]}})
			}
		}
		if k != marker {
			prev = k
		}
	})
	return out
}

// MapLine maps a line of the file before the patch to the file after it.
// When the line was removed it returns the deletion point and ok=false.
// Hunks must be sorted by OldStart, as diff tools produce them.
func MapLine(hunks []model.Hunk, line int) (int, bool) {
	offset := 0
	for _, h := range hunks {
		if line < h.OldStart {
			break
		}
		o, n := h.OldStart, h.NewStart
		for _, l := range h.Lines {
			switch kindOf(l) {
			case added:
				n++
			case removed:
				if o == line {
					return n, false
				}
				o++
			case context:
				if o == line {
					return n, true
				}
				o++
				n++
			}
		}
		offset = n - o
	}
	return line + offset, true
}

// Merge sorts line numbers and joins adjacent ones into ranges, clamping
// them to [1, total] when total > 0.
func Merge(lines []int, total int) []model.Range {
	if len(lines) == 0 {
		return nil
	}
	ls := append([]int(nil), lines...)
	sort.Ints(ls)
	var out []model.Range
	for _, l := range ls {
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

// Reformatted returns the lines of the new file that only changed in
// whitespace: within a run of removed lines followed by a run of added
// lines, the i-th added line equals the i-th removed one once spaces are
// ignored.
func Reformatted(hunks []model.Hunk) []int {
	var out []int
	var gone []string
	pairing := false
	walk(hunks, func(k lineKind, _, n int, text string) {
		switch k {
		case removed:
			if pairing { // a new run of removals
				gone, pairing = nil, false
			}
			gone = append(gone, squash(text[1:]))
		case added:
			pairing = true
			if len(gone) > 0 {
				if squash(text[1:]) == gone[0] {
					out = append(out, n)
				}
				gone = gone[1:]
			}
		case context:
			gone, pairing = nil, false
		}
	})
	return out
}

// squash drops every whitespace character.
func squash(s string) string {
	return strings.Join(strings.Fields(s), "")
}
