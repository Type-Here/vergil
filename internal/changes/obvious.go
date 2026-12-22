package changes

import (
	"regexp"
	"strings"

	"github.com/Type-Here/vergil/internal/syntax"
)

// Fallback patterns, for languages without a bundled grammar and builds
// without cgo: a line that starts like an import or a comment.
var (
	importLine  = regexp.MustCompile(`^\s*(import\b|from\s+\S+\s+import\b|package\s+[\w.]+;?\s*$|using\s+[\w.=\s]+;\s*$|#\s*include\b|use\s+[\w:{}, *]+;\s*$|require(_once)?\b|@import\b)`)
	commentLine = regexp.MustCompile(`^\s*(//|/\*|\*/|\*(\s|$)|#(\s|!|$)|--\s|<!--|;;)`)
)

// Obvious reports whether a gap needs no explanation: each non-blank line
// is an import, a comment, or a line that only changed in whitespace.
func Obvious(f *File, g Gap) bool {
	if !f.Exists || g.Range.StartLine < 1 || g.Range.EndLine > len(f.Lines) {
		return false
	}
	reformatted := map[int]bool{}
	for _, c := range f.Changes {
		for _, l := range c.Reformatted {
			reformatted[l] = true
		}
	}
	trivia, parsed := syntax.Trivia(f.Path, strings.Join(f.Lines, "\n"))
	for l := g.Range.StartLine; l <= g.Range.EndLine; l++ {
		text := f.Lines[l-1]
		switch {
		case strings.TrimSpace(text) == "", reformatted[l]:
		case parsed && trivia[l]:
		case !parsed && (importLine.MatchString(text) || commentLine.MatchString(text)):
		default:
			return false
		}
	}
	return true
}
