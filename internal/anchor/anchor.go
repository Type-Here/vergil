// Package anchor computes content anchors for code ranges and relocates them
// after the file has changed.
package anchor

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"

	"github.com/Type-Here/vergil/internal/model"
)

// State tells how well an anchor still matches the code.
type State string

const (
	// Aligned: the anchored text is unchanged (possibly at another position).
	Aligned State = "aligned"
	// Changed: the code was found again, but its text differs from what was explained.
	Changed State = "changed"
	// Lost: the code could not be found any more.
	Lost State = "lost"
)

const snippetLines = 3

// Lines splits text into lines, dropping "\r" and a final empty line.
func Lines(text string) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	ls := strings.Split(text, "\n")
	if n := len(ls); n > 0 && ls[n-1] == "" {
		ls = ls[:n-1]
	}
	return ls
}

// Hash returns "sha256:<hex>" of lines, ignoring trailing whitespace.
func Hash(lines []string) string {
	h := sha256.New()
	for _, l := range lines {
		h.Write([]byte(strings.TrimRight(l, " \t")))
		h.Write([]byte{'\n'})
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

// Snippet returns the first non-blank lines of a block, trimmed.
func Snippet(lines []string) string {
	var out []string
	for _, l := range lines {
		if t := strings.TrimSpace(l); t != "" {
			out = append(out, t)
			if len(out) == snippetLines {
				break
			}
		}
	}
	return strings.Join(out, "\n")
}

func slice(lines []string, r model.Range) ([]string, bool) {
	if r.StartLine < 1 || r.EndLine < r.StartLine || r.EndLine > len(lines) {
		return nil, false
	}
	return lines[r.StartLine-1 : r.EndLine], true
}

// Fill sets ContentHash and Snippet of a from the current file text.
// It reports false if the range is outside the file.
func Fill(a *model.Anchor, text string) bool {
	ls, ok := slice(Lines(text), a.Range)
	if !ok {
		return false
	}
	a.ContentHash = Hash(ls)
	a.Snippet = Snippet(ls)
	return true
}

// Result is where an anchor points now.
type Result struct {
	Range model.Range `json:"range"`
	State State       `json:"state"`
}

func clamp(r model.Range, n int) model.Range {
	if n == 0 {
		return model.Range{StartLine: 1, EndLine: 1}
	}
	if r.StartLine < 1 {
		r.StartLine = 1
	}
	if r.StartLine > n {
		r.StartLine = n
	}
	if r.EndLine < r.StartLine {
		r.EndLine = r.StartLine
	}
	if r.EndLine > n {
		r.EndLine = n
	}
	return r
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// Locate finds the anchor in text: by hash at the stored position, by hash
// anywhere (nearest wins), by snippet, then by symbol name.
func Locate(text string, a model.Anchor) Result {
	lines := Lines(text)
	span := a.Range.EndLine - a.Range.StartLine
	if span < 0 {
		span = 0
	}
	if a.ContentHash == "" {
		// Nothing to verify against (e.g. removed code): trust the position.
		return Result{clamp(a.Range, len(lines)), Aligned}
	}
	if ls, ok := slice(lines, a.Range); ok && Hash(ls) == a.ContentHash {
		return Result{a.Range, Aligned}
	}
	best, bestDist := -1, 0
	for start := 1; start+span <= len(lines); start++ {
		if Hash(lines[start-1:start+span]) == a.ContentHash {
			if d := abs(start - a.Range.StartLine); best < 0 || d < bestDist {
				best, bestDist = start, d
			}
		}
	}
	if best > 0 {
		return Result{model.Range{StartLine: best, EndLine: best + span}, Aligned}
	}
	if start := findSnippet(lines, a.Snippet, a.Range.StartLine); start > 0 {
		return Result{clamp(model.Range{StartLine: start, EndLine: start + span}, len(lines)), Changed}
	}
	if start := findSymbol(lines, a.Symbol, a.Range.StartLine); start > 0 {
		return Result{clamp(model.Range{StartLine: start, EndLine: start + span}, len(lines)), Changed}
	}
	return Result{clamp(a.Range, len(lines)), Lost}
}

// findSnippet returns the 1-based line where the snippet's first line starts,
// requiring the following non-blank lines to match too. Nearest to near wins.
func findSnippet(lines []string, snippet string, near int) int {
	if snippet == "" {
		return 0
	}
	want := strings.Split(snippet, "\n")
	best, bestDist := 0, 0
	for i := range lines {
		if strings.TrimSpace(lines[i]) != want[0] {
			continue
		}
		k, j := 1, i+1
		for ; k < len(want) && j < len(lines); j++ {
			t := strings.TrimSpace(lines[j])
			if t == "" {
				continue
			}
			if t != want[k] {
				break
			}
			k++
		}
		if k == len(want) {
			if d := abs(i + 1 - near); best == 0 || d < bestDist {
				best, bestDist = i+1, d
			}
		}
	}
	return best
}

// findSymbol looks for a line that looks like the declaration of the last
// segment of a qualified symbol name (e.g. "applyDiscount" in
// "OrderService.applyDiscount"). It is a language-agnostic heuristic, to be
// replaced by tree-sitter queries.
func findSymbol(lines []string, symbol string, near int) int {
	name := symbol
	if i := strings.LastIndexAny(name, ".:#"); i >= 0 {
		name = name[i+1:]
	}
	name = strings.TrimSuffix(name, "()")
	if name == "" || !regexp.MustCompile(`^\w+$`).MatchString(name) {
		return 0
	}
	decl := regexp.MustCompile(`(^|[^\w.])` + regexp.QuoteMeta(name) + `\s*(\(|=|:|\{|<)|\b(func|function|def|class|interface|type|struct|enum|fn|const|let|var|val)\s+(\(\s*\w+\s+\*?\w+\s*\)\s*)?` + regexp.QuoteMeta(name) + `\b`)
	best, bestDist := 0, 0
	for i, l := range lines {
		if decl.MatchString(l) {
			if d := abs(i + 1 - near); best == 0 || d < bestDist {
				best, bestDist = i+1, d
			}
		}
	}
	return best
}
