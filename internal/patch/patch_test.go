package patch

import (
	"reflect"
	"testing"

	"github.com/Type-Here/vergil/internal/model"
)

// Real hunk shape captured from Claude Code 2.1.353 (see spike-findings).
var real = []model.Hunk{{OldStart: 2, NewStart: 2, Lines: []string{
	" ", " export class Order {", "   items: LineItem[] = [];", "+  private discountPercent = 0;", " ",
	"   addLine(item: LineItem): void {", "     this.items.push(item);", "   }", " ",
	"+  applyDiscount(percent: number): void {", "+    x;", "+  }", "+",
	"   subtotal(): number {", "-    return old;", "+    const gross = 1;", "+    return gross;", "   }", " }",
}}}

func TestTouched(t *testing.T) {
	want := []model.Range{{StartLine: 5, EndLine: 5}, {StartLine: 11, EndLine: 14}, {StartLine: 16, EndLine: 17}}
	if got := Touched(real, 30); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	// Pure deletion at the end of a 3-line file.
	got := Touched([]model.Hunk{{NewStart: 3, Lines: []string{" c", "-d", "-e"}}}, 3)
	if len(got) != 1 || got[0] != (model.Range{StartLine: 3, EndLine: 3}) {
		t.Fatalf("deletion: %v", got)
	}
}

func TestAddedAndRemovals(t *testing.T) {
	if got := Added(real); !reflect.DeepEqual(got, []int{5, 11, 12, 13, 14, 16, 17}) {
		t.Fatalf("added: %v", got)
	}
	want := []Removal{{At: 16, Lines: []string{"    return old;"}}}
	if got := Removals(real); !reflect.DeepEqual(got, want) {
		t.Fatalf("removals: %+v", got)
	}
}

func TestMapLine(t *testing.T) {
	// old: a b c d e f ; new: a X c d f Y (b replaced, e removed, Y appended)
	h := []model.Hunk{
		{OldStart: 1, OldLines: 3, NewStart: 1, NewLines: 3, Lines: []string{" a", "-b", "+X", " c"}},
		{OldStart: 4, OldLines: 3, NewStart: 4, NewLines: 3, Lines: []string{" d", "-e", " f", "+Y"}},
	}
	cases := []struct {
		in, out int
		ok      bool
	}{
		{1, 1, true}, {2, 2, false}, {3, 3, true}, {4, 4, true}, {5, 5, false}, {6, 5, true}, {7, 7, true},
	}
	for _, c := range cases {
		if n, ok := MapLine(h, c.in); n != c.out || ok != c.ok {
			t.Errorf("line %d: got %d %v, want %d %v", c.in, n, ok, c.out, c.ok)
		}
	}
	// Insertion before everything shifts all lines.
	ins := []model.Hunk{{OldStart: 1, NewStart: 1, Lines: []string{"+new", "+new2", " a"}}}
	if n, ok := MapLine(ins, 5); n != 7 || !ok {
		t.Fatalf("shift: %d %v", n, ok)
	}
}

func TestReformatted(t *testing.T) {
	h := []model.Hunk{{OldStart: 1, NewStart: 1, Lines: []string{
		" a", "-if (x) {", "-  y();", "+if (x){", "+    y(1);", "+    z();", " b", "-c", "+ c ",
	}}}
	// line 2 reformatted, line 3 changed, line 4 added, line 6 reformatted
	if got, want := Reformatted(h), []int{2, 6}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}
