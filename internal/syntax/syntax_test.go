//go:build cgo

package syntax

import (
	"fmt"
	"strings"
	"testing"
)

// outline renders declarations as "Parent.Name 3-5" for compact comparisons.
func outline(t *testing.T, path, src string) []string {
	t.Helper()
	o, ok := Parse(path, src)
	if !ok {
		t.Fatalf("%s: not parsed", path)
	}
	if o.HasError {
		t.Errorf("%s: unexpected syntax error", path)
	}
	var out []string
	for _, d := range o.Decls {
		q := strings.Join(append(append([]string(nil), d.Parents...), d.Name), ".")
		out = append(out, fmt.Sprintf("%s %d-%d", q, d.Range.StartLine, d.Range.EndLine))
	}
	return out
}

func expect(t *testing.T, path, src string, want ...string) {
	t.Helper()
	got := outline(t, path, src)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("%s:\ngot  %q\nwant %q", path, got, want)
	}
}

func TestGo(t *testing.T) {
	expect(t, "a.go", `package p

const Max = 3

type Server struct {
	n int
}

// Annotate does x.
func (s *Server) Annotate(x int) int {
	const local = 1
	return x + local
}

func helper() {}
`, "Max 3-3", "Server 5-7", "Server.Annotate 10-13", "helper 15-15")
}

func TestTypeScript(t *testing.T) {
	expect(t, "a.ts", `import { x } from "x";

export class OrderService {
  private rate = 2;

  applyDiscount(order: Order): Order {
    const total = order.subtotal * this.rate;
    return { ...order, total };
  }
}

export const add = (a: number) => {
  const inner = 1;
  return a + inner;
};

interface Shape {
  area(): number;
}
`, "OrderService 3-10", "OrderService.rate 4-4", "OrderService.applyDiscount 6-9", "add 12-15", "Shape 17-19", "Shape.area 18-18")
}

func TestTSXAndJavaScript(t *testing.T) {
	expect(t, "a.tsx", "export function App() {\n  return <div>hi</div>;\n}\n", "App 1-3")
	expect(t, "a.js", "class A {\n  #count = 0;\n  inc() {\n    this.#count++;\n  }\n}\nfunction f() {}\n",
		"A 1-6", "A.count 2-2", "A.inc 3-5", "f 7-7")
}

func TestPython(t *testing.T) {
	expect(t, "a.py", `class A:
    @property
    def name(self):
        return "a"

    def run(self, x):
        if x:
            return 1
        return 2


def top():
    pass
`, "A 1-9", "A.name 2-4", "A.run 6-9", "top 12-13")
}

func TestJava(t *testing.T) {
	expect(t, "A.java", `public class A {
  private int count = 0;

  public A() {}

  @Override
  public String name(int n) {
    int local = n;
    return "a";
  }
}
`, "A 1-11", "A.count 2-2", "A.A 4-4", "A.name 6-10")
}

func TestRust(t *testing.T) {
	expect(t, "a.rs", `struct Foo<T> {
    x: T,
}

impl<T> Foo<T> {
    fn get(&self) -> &T {
        &self.x
    }
}

impl std::fmt::Display for Foo<i32> {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(f, "{}", self.x)
    }
}
`, "Foo 1-3", "Foo 5-9", "Foo.get 6-8", "Foo 11-15", "Foo.fmt 12-14")
}

func TestCSharp(t *testing.T) {
	expect(t, "a.cs", `namespace Shop.Orders
{
    public class Order
    {
        private int count = 0;
        public int Total { get; set; }

        public int Apply(int x)
        {
            var local = x;
            return local;
        }
    }
}
`, "Orders 1-14", "Orders.Order 3-13", "Orders.Order.count 5-5", "Orders.Order.Total 6-6", "Orders.Order.Apply 8-12")
}

func TestUnsupportedAndBroken(t *testing.T) {
	if _, ok := Parse("a.rb", "def x; end\n"); ok {
		t.Fatal("ruby has no bundled grammar")
	}
	o, ok := Parse("a.ts", "function ok() {}\nfunction broken( {\n")
	if !ok || !o.HasError || len(o.Decls) == 0 || o.Decls[0].Name != "ok" {
		t.Fatalf("broken file: %+v", o)
	}
}

func calls(t *testing.T, path, src string) []string {
	t.Helper()
	o, _ := Parse(path, src)
	var out []string
	for _, c := range o.Calls {
		out = append(out, fmt.Sprintf("%s:%d<-%s", c.Name, c.Line, c.Caller))
	}
	return out
}

func TestCalls(t *testing.T) {
	cases := []struct {
		path, src string
		want      []string
	}{
		{"a.ts", "class S {\n  run(o) {\n    const c = validateCoupon(o);\n    this.repo.save(new Order<X>(c));\n  }\n}\nsetup();\n",
			[]string{"validateCoupon:3<-S.run", "save:4<-S.run", "Order:4<-S.run", "setup:7<-"}},
		{"a.go", "package p\n\nfunc (s *Srv) Run() {\n\ts.store.Save(x)\n\thelper()\n}\n", []string{"Save:4<-Srv.Run", "helper:5<-Srv.Run"}},
		{"a.py", "def f():\n    g(1)\n    obj.method()\n", []string{"g:2<-f", "method:3<-f"}},
		{"A.java", "class A {\n  void m() {\n    b.run();\n    new java.util.ArrayList<String>();\n  }\n}\n", []string{"run:3<-A.m", "ArrayList:4<-A.m"}},
		{"a.rs", "fn f() {\n    g();\n    crate::util::h();\n}\n", []string{"g:2<-f", "h:3<-f"}},
		{"a.cs", "class A {\n  void M() {\n    x.Run();\n    new B();\n  }\n}\n", []string{"Run:3<-A.M", "B:4<-A.M"}},
	}
	for _, c := range cases {
		if got := calls(t, c.path, c.src); strings.Join(got, " ") != strings.Join(c.want, " ") {
			t.Errorf("%s: got %q want %q", c.path, got, c.want)
		}
	}
}

func TestTrivia(t *testing.T) {
	cases := []struct {
		path, src string
		want      []int
	}{
		{"a.go", "package a\n\nimport (\n\t\"fmt\"\n)\n\n// Doc.\nfunc f() { fmt.Println() } // tail\n", []int{1, 3, 4, 5, 7}},
		{"a.ts", "import { x } from \"./x\";\n/* a\n * b */\nconst y = x; // c\n", []int{1, 2, 3}},
		{"a.py", "from os import path\nimport sys\n# note\nx = 1\n", []int{1, 2, 3}},
		{"a.rs", "use std::io;\n/// doc\nfn f() {}\n", []int{1, 2}},
		{"a.cs", "using System;\nclass A {}\n", []int{1}},
	}
	for _, c := range cases {
		got, ok := Trivia(c.path, c.src)
		if !ok {
			t.Fatalf("%s: not supported", c.path)
		}
		var lines []int
		for l := 1; l <= strings.Count(c.src, "\n")+1; l++ {
			if got[l] {
				lines = append(lines, l)
			}
		}
		if fmt.Sprint(lines) != fmt.Sprint(c.want) {
			t.Errorf("%s: got %v want %v", c.path, lines, c.want)
		}
	}
}
