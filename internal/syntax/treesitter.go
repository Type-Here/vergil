//go:build cgo

package syntax

import (
	"strings"
	"unsafe"

	sitter "github.com/tree-sitter/go-tree-sitter"
	tscsharp "github.com/tree-sitter/tree-sitter-c-sharp/bindings/go"
	tsgo "github.com/tree-sitter/tree-sitter-go/bindings/go"
	tsjava "github.com/tree-sitter/tree-sitter-java/bindings/go"
	tsjs "github.com/tree-sitter/tree-sitter-javascript/bindings/go"
	tspython "github.com/tree-sitter/tree-sitter-python/bindings/go"
	tsrust "github.com/tree-sitter/tree-sitter-rust/bindings/go"
	tsts "github.com/tree-sitter/tree-sitter-typescript/bindings/go"

	"github.com/Type-Here/vergil/internal/model"
)

const enabled = true

// grammar tells which node kinds are declarations and where their name is.
type grammar struct {
	lang     func() unsafe.Pointer
	decls    map[string]string // node kind -> field holding the name
	values   map[string]bool   // variables and fields: ignored inside function bodies
	wrappers map[string]bool   // nodes whose range replaces a sole declaration child
	calls    map[string]string // node kind -> field holding the callee
}

// triviaKinds are the node kinds of imports and comments, in every bundled
// grammar: lines made only of them never need an explanation.
var triviaKinds = map[string]bool{
	"comment": true, "line_comment": true, "block_comment": true,
	"import_declaration": true, "package_clause": true, "package_declaration": true, // Go, Java
	"import_statement": true, "import_from_statement": true, "future_import_statement": true, // TS, JS, Python
	"use_declaration": true, "extern_crate_declaration": true, // Rust
	"using_directive": true, // C#
}

// Trivia returns the lines (1-based) that hold only imports and comments.
// ok is false when the language has no bundled grammar.
func Trivia(path, text string) (map[int]bool, bool) {
	g, found := grammars[language(path)]
	if !found {
		return nil, false
	}
	parser := sitter.NewParser()
	defer parser.Close()
	if err := parser.SetLanguage(sitter.NewLanguage(g.lang())); err != nil {
		return nil, false
	}
	src := []byte(text)
	tree := parser.Parse(src, nil)
	if tree == nil {
		return nil, false
	}
	defer tree.Close()
	lines := strings.Split(text, "\n")
	out := map[int]bool{}
	var visit func(n *sitter.Node)
	visit = func(n *sitter.Node) {
		if triviaKinds[n.Kind()] {
			start, end := n.StartPosition(), n.EndPosition()
			for row := start.Row; row <= end.Row && int(row) < len(lines); row++ {
				line := lines[row]
				if row == start.Row && strings.TrimSpace(line[:min(int(start.Column), len(line))]) != "" {
					continue // code before the comment on the same line
				}
				if row == end.Row {
					if end.Column == 0 && row > start.Row {
						continue
					}
					if rest := strings.TrimSpace(line[min(int(end.Column), len(line)):]); rest != "" && rest != ";" {
						continue // code after it
					}
				}
				out[int(row)+1] = true
			}
			return
		}
		for i := uint(0); i < n.ChildCount(); i++ {
			visit(n.Child(i))
		}
	}
	visit(tree.RootNode())
	return out, true
}

var (
	tsDecls = map[string]string{
		"function_declaration": "name", "generator_function_declaration": "name", "class_declaration": "name",
		"abstract_class_declaration": "name", "interface_declaration": "name", "type_alias_declaration": "name",
		"enum_declaration": "name", "method_definition": "name", "method_signature": "name",
		"abstract_method_signature": "name", "function_signature": "name", "public_field_definition": "name",
		"internal_module": "name", "module": "name", "variable_declarator": "name",
	}
	jsWrappers = map[string]bool{"export_statement": true, "lexical_declaration": true, "variable_declaration": true}
	jsCalls    = map[string]string{"call_expression": "function", "new_expression": "constructor"}
	jsValues   = map[string]bool{"variable_declarator": true}

	grammars = map[string]grammar{
		"go": {
			lang: tsgo.Language,
			decls: map[string]string{"function_declaration": "name", "method_declaration": "name", "type_spec": "name",
				"type_alias": "name", "const_spec": "name", "var_spec": "name"},
			values:   map[string]bool{"const_spec": true, "var_spec": true},
			wrappers: map[string]bool{"type_declaration": true, "const_declaration": true, "var_declaration": true},
			calls:    map[string]string{"call_expression": "function"},
		},
		"typescript": {lang: tsts.LanguageTypescript, decls: tsDecls, values: jsValues, wrappers: jsWrappers, calls: jsCalls},
		"tsx":        {lang: tsts.LanguageTSX, decls: tsDecls, values: jsValues, wrappers: jsWrappers, calls: jsCalls},
		"javascript": {
			lang: tsjs.Language,
			decls: map[string]string{"function_declaration": "name", "generator_function_declaration": "name",
				"class_declaration": "name", "method_definition": "name", "field_definition": "property", "variable_declarator": "name"},
			values: jsValues, wrappers: jsWrappers, calls: jsCalls,
		},
		"python": {
			lang:     tspython.Language,
			decls:    map[string]string{"function_definition": "name", "class_definition": "name"},
			wrappers: map[string]bool{"decorated_definition": true},
			calls:    map[string]string{"call": "function"},
		},
		"java": {
			lang: tsjava.Language,
			decls: map[string]string{"class_declaration": "name", "interface_declaration": "name", "enum_declaration": "name",
				"record_declaration": "name", "annotation_type_declaration": "name", "method_declaration": "name",
				"constructor_declaration": "name", "variable_declarator": "name"},
			values:   map[string]bool{"variable_declarator": true},
			wrappers: map[string]bool{"field_declaration": true},
			calls:    map[string]string{"method_invocation": "name", "object_creation_expression": "type"},
		},
		"rust": {
			lang: tsrust.Language,
			decls: map[string]string{"function_item": "name", "function_signature_item": "name", "struct_item": "name",
				"enum_item": "name", "union_item": "name", "trait_item": "name", "impl_item": "type", "mod_item": "name",
				"const_item": "name", "static_item": "name", "type_item": "name", "macro_definition": "name"},
			calls: map[string]string{"call_expression": "function"},
		},
		"csharp": {
			lang: tscsharp.Language,
			decls: map[string]string{"class_declaration": "name", "struct_declaration": "name", "interface_declaration": "name",
				"enum_declaration": "name", "record_declaration": "name", "method_declaration": "name",
				"constructor_declaration": "name", "property_declaration": "name", "namespace_declaration": "name",
				"file_scoped_namespace_declaration": "name", "delegate_declaration": "name", "variable_declarator": "name"},
			values:   map[string]bool{"variable_declarator": true},
			wrappers: map[string]bool{"field_declaration": true, "variable_declaration": true},
			calls:    map[string]string{"invocation_expression": "function", "object_creation_expression": "type"},
		},
	}
)

// Parse lists the declarations of a file. ok is false when the language
// has no bundled grammar.
func Parse(path, text string) (Outline, bool) {
	g, found := grammars[language(path)]
	if !found {
		return Outline{}, false
	}
	parser := sitter.NewParser()
	defer parser.Close()
	if err := parser.SetLanguage(sitter.NewLanguage(g.lang())); err != nil {
		return Outline{}, false
	}
	src := []byte(text)
	tree := parser.Parse(src, nil)
	if tree == nil {
		return Outline{}, false
	}
	defer tree.Close()
	root := tree.RootNode()
	w := walker{g: g, src: src}
	w.walk(root, nil, false)
	return Outline{Decls: w.out, Calls: w.calls, HasError: root.HasError()}, true
}

type walker struct {
	g     grammar
	src   []byte
	out   []Decl
	calls []Call
}

func (w *walker) walk(n *sitter.Node, parents []string, inFunction bool) {
	kind := n.Kind()
	if field, ok := w.g.decls[kind]; ok && !(inFunction && w.g.values[kind]) {
		if name := w.name(n, field); name != "" {
			ps := parents
			if kind == "method_declaration" && w.g.wrappers["type_declaration"] { // Go: the receiver type
				if t := descendant(n.ChildByFieldName("receiver"), "type_identifier"); t != nil {
					ps = []string{t.Utf8Text(w.src)}
				}
			}
			w.out = append(w.out, Decl{Name: name, Parents: append([]string(nil), ps...), Range: w.rangeOf(n)})
			parents = append(ps, name)
		}
	}
	if field, ok := w.g.calls[kind]; ok {
		if callee := rightmostName(n.ChildByFieldName(field), w.src); callee != "" {
			w.calls = append(w.calls, Call{Name: callee, Line: int(n.StartPosition().Row) + 1, Caller: strings.Join(parents, ".")})
		}
	}
	if isFunction(kind) {
		inFunction = true
	}
	for i := uint(0); i < n.NamedChildCount(); i++ {
		w.walk(n.NamedChild(i), parents, inFunction)
	}
}

func (w *walker) name(n *sitter.Node, field string) string {
	f := n.ChildByFieldName(field)
	if f == nil {
		return ""
	}
	s := f.Utf8Text(w.src)
	if i := strings.IndexByte(s, '<'); i > 0 { // Rust impl type "Foo<T>"
		s = s[:i]
	}
	if i := strings.LastIndexAny(s, ".:"); i >= 0 { // C# "A.B", Rust "a::Foo"
		s = s[i+1:]
	}
	return strings.TrimPrefix(strings.TrimSpace(s), "#")
}

// rangeOf returns the node's lines, widened to a wrapper (export statement,
// decorators, the "type" keyword...) when the node is its only declaration.
func (w *walker) rangeOf(n *sitter.Node) model.Range {
	for p := n.Parent(); p != nil && w.g.wrappers[p.Kind()] && soleOfKind(p, n.Kind()); p = n.Parent() {
		n = p
	}
	start, end := n.StartPosition(), n.EndPosition()
	r := model.Range{StartLine: int(start.Row) + 1, EndLine: int(end.Row) + 1}
	if end.Column == 0 && r.EndLine > r.StartLine {
		r.EndLine--
	}
	return r
}

func soleOfKind(p *sitter.Node, kind string) bool {
	count := 0
	for i := uint(0); i < p.NamedChildCount(); i++ {
		if p.NamedChild(i).Kind() == kind {
			count++
		}
	}
	return count <= 1
}

func isFunction(kind string) bool {
	return strings.Contains(kind, "function") || strings.Contains(kind, "method") ||
		strings.Contains(kind, "constructor") || strings.Contains(kind, "lambda") || kind == "func_literal"
}

// rightmostName returns the last identifier of a callee expression:
// "c" in a.b.c, "Foo" in pkg::Foo, "List" in java.util.List<String>.
func rightmostName(n *sitter.Node, src []byte) string {
	if n == nil {
		return ""
	}
	kind := n.Kind()
	if strings.Contains(kind, "identifier") && n.NamedChildCount() == 0 {
		return strings.TrimPrefix(n.Utf8Text(src), "#")
	}
	for i := int(n.NamedChildCount()) - 1; i >= 0; i-- {
		c := n.NamedChild(uint(i))
		if k := c.Kind(); strings.Contains(k, "argument") || strings.Contains(k, "type_parameters") {
			continue // generic arguments: Foo<Bar>() calls Foo
		}
		if name := rightmostName(c, src); name != "" {
			return name
		}
	}
	return ""
}

func descendant(n *sitter.Node, kind string) *sitter.Node {
	if n == nil {
		return nil
	}
	if n.Kind() == kind {
		return n
	}
	for i := uint(0); i < n.NamedChildCount(); i++ {
		if d := descendant(n.NamedChild(i), kind); d != nil {
			return d
		}
	}
	return nil
}
