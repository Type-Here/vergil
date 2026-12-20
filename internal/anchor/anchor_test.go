package anchor

import (
	"strings"
	"testing"

	"github.com/Type-Here/vergil/internal/model"
)

const src = `import x from "x";

export class OrderService {
  applyDiscount(order: Order): Order {
    if (!order.coupon) return order;
    return { ...order, total: order.subtotal - 1 };
  }
}
`

func anchorFor(t *testing.T, text string, r model.Range, sym string) model.Anchor {
	t.Helper()
	a := model.Anchor{File: "a.ts", Symbol: sym, Range: r}
	if !Fill(&a, text) {
		t.Fatal("fill failed")
	}
	return a
}

func TestLocate(t *testing.T) {
	a := anchorFor(t, src, model.Range{StartLine: 4, EndLine: 7}, "OrderService.applyDiscount")

	cases := []struct {
		name  string
		text  string
		want  model.Range
		state State
	}{
		{"unchanged", src, model.Range{StartLine: 4, EndLine: 7}, Aligned},
		{"trailing spaces and CRLF", strings.ReplaceAll(src, "\n", "  \r\n"), model.Range{StartLine: 4, EndLine: 7}, Aligned},
		{"moved down", "// a\n// b\n" + src, model.Range{StartLine: 6, EndLine: 9}, Aligned},
		{"body changed", strings.Replace(src, "subtotal - 1", "subtotal - 2", 1), model.Range{StartLine: 4, EndLine: 7}, Changed},
		{"first lines changed, symbol found", "// new\n" + strings.Replace(src, "if (!order.coupon) return order;", "if (!ok) throw new Error();", 1), model.Range{StartLine: 5, EndLine: 8}, Changed},
		{"gone", "export const nothing = 1;\n", model.Range{StartLine: 1, EndLine: 1}, Lost},
	}
	for _, c := range cases {
		got := Locate(c.text, a)
		if got.Range != c.want || got.State != c.state {
			t.Errorf("%s: got %+v %s, want %+v %s", c.name, got.Range, got.State, c.want, c.state)
		}
	}
}

func TestLocateWithoutHashTrustsPosition(t *testing.T) {
	got := Locate("a\nb\n", model.Anchor{Range: model.Range{StartLine: 2, EndLine: 9}})
	if got.Range != (model.Range{StartLine: 2, EndLine: 2}) || got.State != Aligned {
		t.Fatal(got)
	}
}

func TestFindSymbolGo(t *testing.T) {
	lines := Lines("package p\n\nfunc (s *Svc) Apply(x int) int {\n\treturn x\n}\n")
	if got := findSymbol(lines, "Svc.Apply", 1); got != 3 {
		t.Fatal(got)
	}
}
