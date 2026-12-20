// Package syntax lists the declarations of a source file with a real parser
// (tree-sitter) for the languages vergil bundles a grammar for. Callers fall
// back to the heuristics in package anchor for every other language, and
// when vergil is built without cgo.
package syntax

import (
	"path/filepath"
	"strings"

	"github.com/Type-Here/vergil/internal/model"
)

// Decl is one declaration: a function, method, type, or top-level value.
type Decl struct {
	Name    string
	Parents []string // enclosing declarations, outermost first (Go and Rust: the receiver type)
	Range   model.Range
}

// Qualified returns the name with its innermost parent, e.g. "Order.total".
func (d Decl) Qualified() string {
	if n := len(d.Parents); n > 0 {
		return d.Parents[n-1] + "." + d.Name
	}
	return d.Name
}

// Call is a function or method call (or a constructor: new Foo()).
type Call struct {
	Name   string // callee's last segment: "validateCoupon" in this.coupons.validateCoupon(x)
	Line   int
	Caller string // qualified name of the innermost enclosing declaration, "" at top level
}

// Outline is the result of parsing one file.
type Outline struct {
	Decls    []Decl // in source order; a parent comes before its children
	Calls    []Call // in source order
	HasError bool   // the parser had to recover from syntax errors
}

// language returns the grammar key for a file path, or "".
func language(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".go":
		return "go"
	case ".ts", ".mts", ".cts":
		return "typescript"
	case ".tsx":
		return "tsx"
	case ".js", ".mjs", ".cjs", ".jsx":
		return "javascript"
	case ".py", ".pyi":
		return "python"
	case ".java":
		return "java"
	case ".rs":
		return "rust"
	case ".cs":
		return "csharp"
	}
	return ""
}

// Supported reports whether path has a bundled grammar in this build.
func Supported(path string) bool {
	return enabled && language(path) != ""
}
