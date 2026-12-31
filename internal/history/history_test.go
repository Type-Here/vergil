package history

import (
	"slices"
	"testing"
	"time"

	"github.com/Type-Here/vergil/internal/anchor"
	"github.com/Type-Here/vergil/internal/model"
)

const old = `const RATE = 0.2;

class Order {
  total() {
    return 1;
  }
}

class Cart {
  total() {
    return 2;
  }
}
`

const now = `const RATE = 0.2;

class Order {
  // Rounded.
  total() {
    return Math.round(1);
  }
}

function helper() {
  return 3;
}
`

func ann(id, symbol, text string, start, end, minute int, kind model.Kind) model.Annotation {
	a := model.Annotation{ID: id, Kind: kind, Why: id, CreatedAt: time.Date(2027, 1, 1, 0, minute, 0, 0, time.UTC),
		Anchor: model.Anchor{File: "a.ts", Symbol: symbol, Range: model.Range{StartLine: start, EndLine: end}}}
	if kind != model.KindRemoved {
		anchor.Fill(&a.Anchor, text)
	}
	return a
}

func TestAt(t *testing.T) {
	trivial := ann("trivial", "", now, 1, 1, 9, model.KindAdded)
	trivial.Skipped = model.SkippedTrivial
	elsewhere := ann("elsewhere", "Order.total", now, 5, 7, 9, model.KindAdded)
	elsewhere.Anchor.File = "b.ts"
	f := New("a.ts", now, []model.Annotation{
		ann("rate", "", now, 1, 1, 1, model.KindAdded),
		ann("class", "Order", old, 3, 7, 1, model.KindAdded),
		ann("first", "Order.total", old, 4, 6, 2, model.KindAdded),
		ann("rounded", "total", now, 5, 7, 5, model.KindModified),
		ann("cart", "Cart.total", old, 10, 12, 3, model.KindAdded),
		ann("cart gone", "Cart.total", old, 9, 9, 6, model.KindRemoved),
		ann("helper gone", "helper", old, 9, 9, 4, model.KindRemoved),
		trivial, elsewhere,
	})
	for _, c := range []struct {
		line   int
		symbol string
		want   []string
	}{
		{1, "RATE", []string{"rate"}},
		{6, "Order.total", []string{"rounded", "first", "class"}},
		{4, "Order.total", []string{"rounded", "first", "class"}}, // its comment
		{3, "Order", []string{"class"}},
		{11, "helper", []string{"helper gone"}}, // removed, then written again
		{9, "", nil},
	} {
		var got []string
		for _, e := range f.At(c.line) {
			got = append(got, e.Annotation.ID)
		}
		if !slices.Equal(got, c.want) || f.Symbol(c.line) != c.symbol {
			t.Errorf("line %d: %q %v, want %q %v", c.line, f.Symbol(c.line), got, c.symbol, c.want)
		}
	}
	es := f.At(6)
	if es[0].State != anchor.Aligned || es[1].State != anchor.Changed || es[1].Range != (model.Range{StartLine: 5, EndLine: 7}) {
		t.Errorf("states: %+v", es)
	}
}

func TestRequest(t *testing.T) {
	ps := []model.Prompt{{ID: "p1", Text: "Add coupons\nand more"}}
	if Request(ps, "p1") != "Add coupons" || Request(ps, "p2") != "" || Request(ps, "") != "" {
		t.Fatal("wrong request")
	}
}
