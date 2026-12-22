package anchor

import (
	"regexp"
	"strings"

	"github.com/Type-Here/vergil/internal/model"
	"github.com/Type-Here/vergil/internal/syntax"
)

// Declarations are found with tree-sitter (package syntax) for the bundled
// languages. The language-agnostic heuristics below are the fallback for
// every other language: they cover brace languages (C/C++, Kotlin, Swift,
// PHP...) and indentation languages, not those closed by "end" (Ruby, Lua).

const maxBlockScan = 5000

var (
	// keyword declarations: "func (r *T) Name", "class Name", "def Name"...
	// The name may be qualified by a receiver type or module, which is
	// skipped: "fun Foo.bar" (Kotlin), "fun <T> List<T>.second", "def self.foo"
	// (Ruby), "function M.foo" and "function M:foo" (Lua).
	strongDecl = regexp.MustCompile(`\b(func|function|def|class|interface|type|struct|enum|fn|fun|const|let|var|val|trait|module|object|record|protocol|namespace)\s+` +
		`(?:\(\s*[^)]*\)\s*)?(?:<[^>]*>\s*)?\*?` +
		`([A-Za-z_$][\w$]*(?:<[^>]*>)?(?:[.:][A-Za-z_$][\w$]*(?:<[^>]*>)?)*)`)
	generics = regexp.MustCompile(`<[^>]*>`)
	// method-like declarations without a keyword: "public int name(", "name(", "Foo::name(".
	looseDecl = regexp.MustCompile(`^\s*((?:@?[\w$<>\[\],?*&]+\s+)*)(?:[\w$]+::)*([A-Za-z_$][\w$]*)\s*(?:<[^>()]*>)?\s*\(`)
	// "name = (" / "name: function(" / "name = async (": arrow functions and object methods.
	assignDecl = regexp.MustCompile(`^\s*(?:(?:export|public|private|protected|static|readonly|async)\s+)*([A-Za-z_$][\w$]*)\s*[:=]\s*(?:async\s+)?(?:function\b|\(|[A-Za-z_$][\w$]*\s*=>)`)
	notNames   = map[string]bool{"if": true, "for": true, "while": true, "switch": true, "catch": true, "return": true,
		"else": true, "do": true, "try": true, "with": true, "new": true, "typeof": true, "sizeof": true, "await": true,
		"yield": true, "super": true, "this": true, "throw": true, "case": true, "elif": true, "except": true, "print": true,
		"match": true, "defer": true, "go": true, "select": true, "foreach": true, "using": true, "lock": true}
)

// declName returns the name declared on line i (0-based), or "".
// strong reports a keyword declaration, which needs no body to count.
func declName(lines []string, i int) (name string, strong bool) {
	code := stripLineComment(lines[i])
	if m := strongDecl.FindStringSubmatch(code); m != nil {
		if n := lastSegment(m[1], m[2]); n != "" && !notNames[n] {
			return n, true
		}
	}
	if m := assignDecl.FindStringSubmatch(code); m != nil && !notNames[m[1]] {
		return m[1], false
	}
	if m := looseDecl.FindStringSubmatch(code); m != nil && !notNames[m[2]] {
		for _, w := range strings.Fields(m[1]) {
			if notNames[w] {
				return "", false
			}
		}
		return m[2], false
	}
	return "", false
}

// lastSegment drops the qualifier of a declared name. ":" separates only
// after "function" (Lua methods); elsewhere it starts a type annotation.
func lastSegment(keyword, qualified string) string {
	q := generics.ReplaceAllString(qualified, "")
	if keyword != "function" {
		q, _, _ = strings.Cut(q, ":")
	} else {
		q = strings.ReplaceAll(q, ":", ".")
	}
	return q[strings.LastIndex(q, ".")+1:]
}

// SplitSymbol splits a qualified name into its parent and last segment:
// "OrderService.applyDiscount" -> ("OrderService", "applyDiscount").
// Go receivers like "(*Server).Annotate" give parent "Server".
func SplitSymbol(symbol string) (parent, name string) {
	s := strings.TrimSpace(symbol)
	s = strings.TrimSuffix(s, "()")
	if i := strings.LastIndexAny(s, ".:#"); i >= 0 {
		parent, s = s[:i], s[i+1:]
		parent = strings.TrimRight(parent, ".:#")
		if j := strings.LastIndexAny(parent, ".:#"); j >= 0 {
			parent = parent[j+1:]
		}
		parent = strings.Trim(parent, "()*& ")
	}
	return parent, s
}

// Decl is a declaration found in a file.
type Decl struct {
	Name  string
	Range model.Range
	// Qualified is the name with its innermost parent (Order.total), when
	// the parser found one; empty otherwise.
	Qualified string
}

// Full returns the qualified name when known, the bare name otherwise.
func (d Decl) Full() string {
	if d.Qualified != "" {
		return d.Qualified
	}
	return d.Name
}

// declAt returns the declaration starting on 1-based line n, if any.
func declAt(lines []string, n int) (Decl, bool) {
	name, strong := declName(lines, n-1)
	if name == "" {
		return Decl{}, false
	}
	end, body := blockEnd(lines, n)
	if !strong && !body {
		return Decl{}, false // a call statement, not a declaration
	}
	return Decl{Name: name, Range: model.Range{StartLine: n, EndLine: end}}, true
}

// FindDecl finds the declaration of symbol in a file: with the bundled
// tree-sitter grammar when path has one, else (or when a file with syntax
// errors yields no match) with the heuristics below. Among several
// candidates it prefers one nested in the symbol's parent, then one
// overlapping a preferred range (the edited lines), then the nearest.
func FindDecl(path string, lines []string, symbol string, prefer []model.Range) (Decl, bool) {
	if o, ok := syntax.Parse(path, strings.Join(lines, "\n")); ok {
		if d, found := pickDecl(o.Decls, symbol, prefer); found {
			return d, true
		}
		if !o.HasError {
			return Decl{}, false
		}
	}
	return findDeclHeuristic(lines, symbol, prefer)
}

func pickDecl(decls []syntax.Decl, symbol string, prefer []model.Range) (Decl, bool) {
	parent, name := SplitSymbol(symbol)
	near := 1
	if len(prefer) > 0 {
		near = prefer[0].StartLine
	}
	var best Decl
	found, bestScore, bestDist := false, 0, 0
	for _, d := range decls {
		if d.Name != name {
			continue
		}
		s := 0
		for _, p := range d.Parents {
			if parent != "" && p == parent {
				s += 2
				break
			}
		}
		for _, p := range prefer {
			if p.Overlaps(d.Range) {
				s++
				break
			}
		}
		dist := abs(d.Range.StartLine - near)
		if !found || s > bestScore || (s == bestScore && dist < bestDist) {
			best, found, bestScore, bestDist = Decl{Name: d.Name, Range: d.Range}, true, s, dist
		}
	}
	return best, found
}

// findDeclHeuristic finds the declaration of symbol in lines. Among several
// candidates it prefers one inside the parent's block (e.g. the class),
// then one whose block overlaps a preferred range (the edited lines), then
// the one nearest to the first preferred range.
func findDeclHeuristic(lines []string, symbol string, prefer []model.Range) (Decl, bool) {
	parent, name := SplitSymbol(symbol)
	if name == "" || !regexp.MustCompile(`^[A-Za-z_$][\w$]*$`).MatchString(name) {
		return Decl{}, false
	}
	var parents []model.Range
	if parent != "" {
		for i := range lines {
			if strings.Contains(lines[i], parent) {
				if d, ok := declAt(lines, i+1); ok && d.Name == parent {
					parents = append(parents, d.Range)
				}
			}
		}
	}
	near := 1
	if len(prefer) > 0 {
		near = prefer[0].StartLine
	}
	score := func(d Decl) int {
		s := 0
		for _, p := range parents {
			if p.StartLine < d.Range.StartLine && d.Range.EndLine <= p.EndLine {
				s += 2
				break
			}
		}
		for _, p := range prefer {
			if p.Overlaps(d.Range) {
				s++
				break
			}
		}
		return s
	}
	var best Decl
	found, bestScore, bestDist := false, 0, 0
	for i := range lines {
		if !strings.Contains(lines[i], name) {
			continue
		}
		d, ok := declAt(lines, i+1)
		if !ok || d.Name != name {
			continue
		}
		s, dist := score(d), abs(d.Range.StartLine-near)
		if !found || s > bestScore || (s == bestScore && dist < bestDist) {
			best, found, bestScore, bestDist = d, true, s, dist
		}
	}
	return best, found
}

// Enclosing returns the innermost declaration whose block contains line,
// with the parser when the language has a bundled grammar.
func Enclosing(path string, lines []string, line int) (Decl, bool) {
	return Encloser(path, lines)(line)
}

// Encloser parses the file once and returns a function that gives the
// innermost declaration around a line, like Enclosing.
func Encloser(path string, lines []string) func(line int) (Decl, bool) {
	if o, ok := syntax.Parse(path, strings.Join(lines, "\n")); ok && !o.HasError {
		return func(line int) (Decl, bool) {
			var best Decl
			found := false
			for _, d := range o.Decls {
				if d.Range.StartLine <= line && line <= d.Range.EndLine &&
					(!found || d.Range.EndLine-d.Range.StartLine <= best.Range.EndLine-best.Range.StartLine) {
					best, found = Decl{Name: d.Name, Range: d.Range, Qualified: d.Qualified()}, true
				}
			}
			return best, found
		}
	}
	return func(line int) (Decl, bool) { return enclosingHeuristic(lines, line) }
}

func enclosingHeuristic(lines []string, line int) (Decl, bool) {
	for n := line; n >= 1 && line-n < maxBlockScan; n-- {
		if d, ok := declAt(lines, n); ok && d.Range.EndLine >= line {
			return d, true
		}
	}
	return Decl{}, false
}

// BlockEnd estimates the last line of the declaration starting at start
// (1-based): the matching closing brace, the end of an indented block, or
// the end of the statement.
func BlockEnd(lines []string, start int) int {
	end, _ := blockEnd(lines, start)
	return end
}

// blockEnd also reports whether the declaration has a body (braces or an
// indented block), which tells a function declaration from a call.
func blockEnd(lines []string, start int) (int, bool) {
	if start < 1 || start > len(lines) {
		return start, false
	}
	var sc scanner
	for i := start - 1; i < len(lines) && i-start < maxBlockScan; i++ {
		code := sc.line(lines[i])
		if sc.depth > 0 || sc.inBacktick || sc.inBlockComment {
			continue
		}
		t := strings.TrimSpace(code)
		if strings.HasSuffix(t, ":") && !strings.HasSuffix(t, "::") {
			return indentEnd(lines, start, i), true
		}
		if sc.seenCurly {
			return i + 1, true
		}
		if continues(t) {
			continue
		}
		if next := nextCode(lines, i+1); strings.HasPrefix(next, "{") {
			continue // brace on its own line (Allman style)
		}
		return i + 1, false
	}
	return start, false
}

// indentEnd returns the last line indented deeper than the declaration line,
// looking from header (0-based index of the line ending with ":").
func indentEnd(lines []string, start, header int) int {
	base := indentOf(lines[start-1])
	end := header + 1
	for j := header + 1; j < len(lines); j++ {
		if strings.TrimSpace(lines[j]) == "" {
			continue
		}
		if indentOf(lines[j]) <= base {
			break
		}
		end = j + 1
	}
	return end
}

func indentOf(l string) int {
	n := 0
	for _, c := range l {
		switch c {
		case ' ':
			n++
		case '\t':
			n += 4
		default:
			return n
		}
	}
	return n
}

func nextCode(lines []string, from int) string {
	for j := from; j < len(lines) && j < from+3; j++ {
		if t := strings.TrimSpace(stripLineComment(lines[j])); t != "" {
			return t
		}
	}
	return ""
}

// continues reports a line that cannot end a statement.
func continues(t string) bool {
	for _, s := range []string{"=", ",", "(", "[", "=>", "->", "+", "-", "*", "/", "&&", "||", "|", "&", ".", "?", "\\"} {
		if strings.HasSuffix(t, s) {
			return !strings.HasSuffix(t, "++") && !strings.HasSuffix(t, "--")
		}
	}
	return false
}

func stripLineComment(l string) string {
	var sc scanner
	return sc.line(l)
}

// scanner counts brackets outside strings and comments, line by line.
type scanner struct {
	depth          int
	seenCurly      bool
	inBacktick     bool
	inBlockComment bool
}

// line consumes one line and returns its code with any // comment removed.
func (s *scanner) line(l string) string {
	cut := len(l)
	for i := 0; i < len(l); i++ {
		c := l[i]
		switch {
		case s.inBlockComment:
			if c == '*' && i+1 < len(l) && l[i+1] == '/' {
				s.inBlockComment = false
				i++
			}
		case s.inBacktick:
			if c == '\\' {
				i++
			} else if c == '`' {
				s.inBacktick = false
			}
		case c == '/' && i+1 < len(l) && l[i+1] == '/':
			return l[:i]
		case c == '/' && i+1 < len(l) && l[i+1] == '*':
			s.inBlockComment = true
			i++
		case c == '`':
			s.inBacktick = true
		case c == '"' || c == '\'':
			// Skip to the closing quote on the same line; an unmatched quote
			// (Rust lifetime, apostrophe) is not a string.
			if j := closingQuote(l, i); j > 0 {
				i = j
			}
		case c == '(' || c == '[' || c == '{':
			s.depth++
			if c == '{' {
				s.seenCurly = true
			}
		case c == ')' || c == ']' || c == '}':
			if s.depth > 0 {
				s.depth--
			}
		}
	}
	return l[:cut]
}

func closingQuote(l string, i int) int {
	q := l[i]
	for j := i + 1; j < len(l); j++ {
		switch l[j] {
		case '\\':
			j++
		case q:
			return j
		}
	}
	return -1
}
