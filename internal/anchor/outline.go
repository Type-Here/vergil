package anchor

import (
	"strings"

	"github.com/Type-Here/vergil/internal/syntax"
)

// OutlineDecl is one declaration of a file, with its parent when nested.
type OutlineDecl struct {
	Decl
	Parent string // innermost enclosing declaration, "" at top level
	Depth  int    // 0 at top level
}

// Outline lists the declarations of a file in source order: with the
// parser when the language has a grammar, else with the heuristics (which
// see only declarations that start a line).
func Outline(path string, lines []string) []OutlineDecl {
	if o, ok := syntax.Parse(path, strings.Join(lines, "\n")); ok && !o.HasError {
		out := make([]OutlineDecl, 0, len(o.Decls))
		for _, d := range o.Decls {
			od := OutlineDecl{Decl: Decl{Name: d.Name, Range: d.Range, Qualified: d.Qualified()}, Depth: len(d.Parents)}
			if n := len(d.Parents); n > 0 {
				od.Parent = d.Parents[n-1]
			}
			out = append(out, od)
		}
		return out
	}
	var out []OutlineDecl
	var open []OutlineDecl // enclosing declarations of the current line
	for n := 1; n <= len(lines); n++ {
		d, ok := declAt(lines, n)
		if !ok {
			continue
		}
		for len(open) > 0 && open[len(open)-1].Range.EndLine < n {
			open = open[:len(open)-1]
		}
		od := OutlineDecl{Decl: d, Depth: len(open)}
		if len(open) > 0 {
			od.Parent = open[len(open)-1].Name
			od.Qualified = od.Parent + "." + d.Name
		}
		out = append(out, od)
		open = append(open, od)
	}
	return out
}
