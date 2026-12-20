// Package codexpatch reads the patches of Codex's apply_patch tool and turns
// them into line-numbered hunks, like the structuredPatch Claude Code sends.
//
// The format has no line numbers:
//
//	*** Begin Patch
//	*** Update File: src/a.ts
//	*** Move to: src/b.ts        (optional)
//	@@ class A                   (optional anchors: lines to seek to first)
//	 context
//	-removed
//	+added
//	*** Add File: src/new.ts
//	+line
//	*** Delete File: src/old.ts
//	*** End Patch
//
// The hook runs after the patch was applied, so the hunks are located in the
// file as it is now: the "after" side of each hunk (context and added lines)
// is searched for in order, which gives the new line numbers, and putting the
// "before" side back gives the file as it was.
package codexpatch

import (
	"errors"
	"fmt"
	"strings"

	"github.com/Type-Here/vergil/internal/model"
)

type Op string

const (
	OpAdd    Op = "add"
	OpUpdate Op = "update"
	OpDelete Op = "delete"
)

// Chunk is one hunk of an Update: anchors, then prefixed lines.
type Chunk struct {
	Anchors []string // "@@ <text>" lines, sought in order before the hunk
	Lines   []string // " context", "-removed", "+added"
	EOF     bool     // "*** End of File": the hunk ends the file
}

// File is the change to one file.
type File struct {
	Op     Op
	Path   string
	MoveTo string   // Update only, when the file was renamed
	Added  []string // Add only: the file content
	Chunks []Chunk  // Update only
}

// Target is the path the file has after the patch.
func (f File) Target() string {
	if f.MoveTo != "" {
		return f.MoveTo
	}
	return f.Path
}

// Parse reads an apply_patch document.
func Parse(text string) ([]File, error) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	var files []File
	var cur *File
	var chunk *Chunk
	flush := func() {
		if cur != nil {
			if chunk != nil && (len(chunk.Lines) > 0 || len(chunk.Anchors) > 0) {
				cur.Chunks = append(cur.Chunks, *chunk)
			}
			files = append(files, *cur)
		}
		cur, chunk = nil, nil
	}
	newChunk := func() {
		if chunk != nil && len(chunk.Lines) > 0 {
			cur.Chunks = append(cur.Chunks, *chunk)
			chunk = &Chunk{}
		} else if chunk == nil {
			chunk = &Chunk{}
		}
	}
	for _, l := range lines {
		switch {
		case l == "*** Begin Patch":
		case l == "*** End Patch":
			flush()
		case strings.HasPrefix(l, "*** Add File: "):
			flush()
			cur = &File{Op: OpAdd, Path: strings.TrimSpace(strings.TrimPrefix(l, "*** Add File: "))}
		case strings.HasPrefix(l, "*** Delete File: "):
			flush()
			cur = &File{Op: OpDelete, Path: strings.TrimSpace(strings.TrimPrefix(l, "*** Delete File: "))}
		case strings.HasPrefix(l, "*** Update File: "):
			flush()
			cur = &File{Op: OpUpdate, Path: strings.TrimSpace(strings.TrimPrefix(l, "*** Update File: "))}
		case cur == nil:
			// text outside a file section
		case strings.HasPrefix(l, "*** Move to: ") && cur.Op == OpUpdate:
			cur.MoveTo = strings.TrimSpace(strings.TrimPrefix(l, "*** Move to: "))
		case l == "*** End of File":
			if chunk != nil {
				chunk.EOF = true
			}
		case cur.Op == OpAdd:
			if strings.HasPrefix(l, "+") {
				cur.Added = append(cur.Added, l[1:])
			}
		case cur.Op == OpUpdate && (l == "@@" || strings.HasPrefix(l, "@@ ")):
			newChunk()
			if a := strings.TrimSpace(strings.TrimPrefix(l, "@@")); a != "" {
				chunk.Anchors = append(chunk.Anchors, a)
			}
		case cur.Op == OpUpdate:
			if chunk == nil {
				chunk = &Chunk{}
			}
			if l == "" {
				l = " " // some models drop the space of empty context lines
			}
			if c := l[0]; c == ' ' || c == '+' || c == '-' {
				chunk.Lines = append(chunk.Lines, l)
			}
		}
	}
	flush()
	if len(files) == 0 {
		return nil, errors.New("no file sections in the patch")
	}
	return files, nil
}

func sides(c Chunk) (before, after []string, added, removed int) {
	for _, l := range c.Lines {
		switch l[0] {
		case ' ':
			before = append(before, l[1:])
			after = append(after, l[1:])
		case '-':
			before = append(before, l[1:])
			removed++
		case '+':
			after = append(after, l[1:])
			added++
		}
	}
	return
}

// find returns the index where seq starts in lines at or after from, trying
// exact, then right-trimmed, then trimmed comparison (as apply_patch does).
// With eof, a match ending the file wins.
func find(lines, seq []string, from int, eof bool) int {
	norms := []func(string) string{
		func(s string) string { return s },
		func(s string) string { return strings.TrimRight(s, " \t") },
		strings.TrimSpace,
	}
	for _, norm := range norms {
		match := func(i int) bool {
			for k, s := range seq {
				if norm(lines[i+k]) != norm(s) {
					return false
				}
			}
			return true
		}
		if eof {
			if i := len(lines) - len(seq); i >= from && match(i) {
				return i
			}
		}
		for i := from; i+len(seq) <= len(lines); i++ {
			if match(i) {
				return i
			}
		}
	}
	return -1
}

// seek returns the line after the first one at or after from that matches
// the anchor: equal once trimmed, else starting with it (models often drop
// a trailing ":" or "{"). Not found: from, unchanged.
func seek(lines []string, anchor string, from int) int {
	for _, prefix := range []bool{false, true} {
		for i := from; i < len(lines); i++ {
			t := strings.TrimSpace(lines[i])
			if t == anchor || (prefix && strings.HasPrefix(t, anchor)) {
				return i + 1
			}
		}
	}
	return from
}

// Hunks locates the chunks of an Update in the file as it is after the patch
// and returns line-numbered hunks and the file as it was before.
func Hunks(f File, after []string) ([]model.Hunk, []string, error) {
	var hunks []model.Hunk
	var before []string
	pos, copied, delta := 0, 0, 0 // search position, lines of after already copied to before
	for n, c := range f.Chunks {
		for _, a := range c.Anchors {
			pos = seek(after, a, pos)
		}
		old, new_, added, removed := sides(c)
		start := pos
		if len(new_) > 0 {
			start = find(after, new_, pos, c.EOF)
			if start < 0 {
				return nil, nil, fmt.Errorf("hunk %d of %s not found in the file", n+1, f.Target())
			}
		}
		before = append(before, after[copied:start]...)
		before = append(before, old...)
		hunks = append(hunks, model.Hunk{
			OldStart: start + 1 - delta, OldLines: len(old),
			NewStart: start + 1, NewLines: len(new_),
			Lines: append([]string(nil), c.Lines...),
		})
		pos = start + len(new_)
		copied = pos
		delta += added - removed
	}
	before = append(before, after[copied:]...)
	return hunks, before, nil
}

// AddHunks describes a new file as one hunk of added lines.
func AddHunks(content []string) []model.Hunk {
	if len(content) == 0 {
		return nil
	}
	h := model.Hunk{NewStart: 1, NewLines: len(content)}
	for _, l := range content {
		h.Lines = append(h.Lines, "+"+l)
	}
	return []model.Hunk{h}
}
