package anchor

import (
	"fmt"
	"testing"

	"github.com/Type-Here/vergil/internal/model"
	"github.com/Type-Here/vergil/internal/syntax"
)

func TestFindDeclAcrossLanguages(t *testing.T) {
	cases := []struct {
		name, src, symbol string
		want              model.Range
	}{
		{"go method", "package p\n\nfunc (s *Svc) Apply(x int) int {\n\treturn x\n}\n", "Svc.Apply", model.Range{StartLine: 3, EndLine: 5}},
		{"go type", "package p\n\ntype ID string\n\ntype T struct {\n\tA int\n}\n", "T", model.Range{StartLine: 5, EndLine: 7}},
		{"go one-line type", "package p\n\ntype ID string\n", "ID", model.Range{StartLine: 3, EndLine: 3}},
		{"ts class method", src, "OrderService.applyDiscount", model.Range{StartLine: 4, EndLine: 7}},
		{"ts class", src, "OrderService", model.Range{StartLine: 3, EndLine: 8}},
		{"ts multi-line signature", "export function f(\n  a: number,\n  b: number,\n): number {\n  return a + b;\n}\n", "f", model.Range{StartLine: 1, EndLine: 6}},
		{"ts arrow", "const g = 1;\nexport const add = (a: number) => {\n  return a + g;\n};\n", "add", model.Range{StartLine: 2, EndLine: 4}},
		{"ts braces in strings", "function q() {\n  const s = \"}{\";\n  return `${s}}`;\n}\nfunction r() {}\n", "q", model.Range{StartLine: 1, EndLine: 4}},
		{"java method", "public class A {\n  @Override\n  public List<String> names(int n) {\n    return List.of();\n  }\n}\n", "A.names", model.Range{StartLine: 3, EndLine: 5}},
		{"allman braces", "class A\n{\n  void run()\n  {\n    go();\n  }\n}\n", "run", model.Range{StartLine: 3, EndLine: 6}},
		{"python method", "class A:\n    def run(self, x):\n        if x:\n            return 1\n\n        return 2\n\n    def other(self):\n        pass\n", "A.run", model.Range{StartLine: 2, EndLine: 6}},
		{"kotlin extension", "fun Foo.bar(x: Int): Int {\n  return x\n}\n", "Foo.bar", model.Range{StartLine: 1, EndLine: 3}},
		{"kotlin generic extension", "fun <T> List<T>.second(): T {\n  return this[1]\n}\n", "second", model.Range{StartLine: 1, EndLine: 3}},
		{"lua module function", "local M = {}\nfunction M.foo(a)\n  return a\nend\n", "M.foo", model.Range{StartLine: 2, EndLine: 2}},
		{"lua method", "function M:bar(a) return a end\n", "M:bar", model.Range{StartLine: 1, EndLine: 1}},
		{"ruby class method", "class A\n  def self.build(x)\n    new(x)\n  end\nend\n", "A.build", model.Range{StartLine: 2, EndLine: 2}},
		{"ts typed const is not qualified", "let total:number = 0;\n", "total", model.Range{StartLine: 1, EndLine: 1}},
		{"python multi-line def", "def f(\n    a,\n    b,\n):\n    return a\nx = 1\n", "f", model.Range{StartLine: 1, EndLine: 5}},
	}
	for _, c := range cases {
		d, ok := FindDecl("", Lines(c.src), c.symbol, nil)
		if !ok || d.Range != c.want {
			t.Errorf("%s: got %+v %v, want %+v", c.name, d.Range, ok, c.want)
		}
	}
}

func TestFindDeclSkipsCallsAndPrefersEditedAndParent(t *testing.T) {
	src := "function apply(x) {\n  return x;\n}\nfunction main() {\n  apply(1);\n  if (apply(2)) {\n  }\n}\n"
	d, ok := FindDecl("", Lines(src), "apply", []model.Range{{StartLine: 5, EndLine: 5}})
	if !ok || d.Range.StartLine != 1 {
		t.Fatalf("calls must not count as declarations: %+v", d)
	}
	two := "class A {\n  run() {\n  }\n}\nclass B {\n  run() {\n  }\n}\n"
	if d, _ := FindDecl("", Lines(two), "B.run", nil); d.Range.StartLine != 6 {
		t.Fatalf("parent B: %+v", d)
	}
	if d, _ := FindDecl("", Lines(two), "run", []model.Range{{StartLine: 7, EndLine: 7}}); d.Range.StartLine != 6 {
		t.Fatalf("edited block: %+v", d)
	}
	if _, ok := FindDecl("", Lines(two), "missing", nil); ok {
		t.Fatal("missing symbol found")
	}
}

func TestEnclosing(t *testing.T) {
	d, ok := Enclosing("", Lines(src), 5)
	if !ok || d.Name != "applyDiscount" {
		t.Fatalf("got %+v", d)
	}
	if d, ok := Enclosing("", Lines(src), 1); ok {
		t.Fatalf("import line has no enclosing decl, got %+v", d)
	}
}

func TestSplitSymbol(t *testing.T) {
	for in, want := range map[string][2]string{
		"OrderService.applyDiscount": {"OrderService", "applyDiscount"},
		"(*Server).Annotate":         {"Server", "Annotate"},
		"ns::Foo::bar":               {"Foo", "bar"},
		"f()":                        {"", "f"},
	} {
		if p, n := SplitSymbol(in); p != want[0] || n != want[1] {
			t.Errorf("%s: got %q %q", in, p, n)
		}
	}
}

func TestFindDeclUsesParserWhenAvailable(t *testing.T) {
	if !syntax.Supported("a.go") {
		t.Skip("built without cgo")
	}
	src := Lines("package p\n\nfunc (a A) Run() {\n}\n\nfunc (b *B) Run() {\n\tb.n++\n}\n")
	// Go methods live outside their type's block: only the parser knows the receiver.
	if d, ok := FindDecl("p.go", src, "B.Run", nil); !ok || d.Range != (model.Range{StartLine: 6, EndLine: 8}) {
		t.Fatalf("B.Run: %+v %v", d, ok)
	}
	if d, ok := FindDecl("p.go", src, "A.Run", []model.Range{{StartLine: 7, EndLine: 7}}); !ok || d.Range.StartLine != 3 {
		t.Fatalf("parent beats edited lines: %+v", d)
	}
	// A call is never a declaration for the parser.
	if _, ok := FindDecl("a.ts", Lines("describe(\"x\", () => {\n});\n"), "describe", nil); ok {
		t.Fatal("call taken as declaration")
	}
	// Fragments with syntax errors fall back to the heuristics.
	if d, ok := FindDecl("a.ts", Lines("function f(a) {\n  return a;\n"), "f", nil); !ok || d.Range.StartLine != 1 {
		t.Fatalf("fragment: %+v %v", d, ok)
	}
}

func TestOutline(t *testing.T) {
	src := "export class Order {\n  total(): number {\n    return 1;\n  }\n}\n\nexport function make(): Order {\n  return new Order();\n}\n"
	for _, path := range []string{"a.ts", "a.unknownlang"} {
		var got []string
		for _, d := range Outline(path, Lines(src)) {
			got = append(got, fmt.Sprintf("%s/%s/%d/%d-%d", d.Full(), d.Parent, d.Depth, d.Range.StartLine, d.Range.EndLine))
		}
		want := "[Order//0/1-5 Order.total/Order/1/2-4 make//0/7-9]"
		if fmt.Sprint(got) != want {
			t.Errorf("%s: got %v want %s", path, got, want)
		}
	}
}
