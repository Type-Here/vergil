package anchor

import (
	"strings"

	"github.com/Type-Here/vergil/internal/model"
)

// WithLead extends the range of a declaration up over the comments and
// decorators right above it: they belong to it, although parsers and the
// stored range leave them out.
func WithLead(lines []string, r model.Range) model.Range {
	for r.StartLine > 1 && r.StartLine-2 < len(lines) && isLead(lines[r.StartLine-2]) {
		r.StartLine--
	}
	return r
}

func isLead(line string) bool {
	line = strings.TrimSpace(line)
	if strings.HasSuffix(line, "*/") && !strings.Contains(line, "/*") {
		return true
	}
	for _, p := range []string{"//", "/*", "*", "#", "@"} {
		if strings.HasPrefix(line, p) {
			// "/* note */ code()" is code.
			return p != "/*" || !strings.Contains(line, "*/") || strings.HasSuffix(line, "*/")
		}
	}
	return false
}
