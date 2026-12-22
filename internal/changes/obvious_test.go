package changes

import (
	"testing"

	"github.com/Type-Here/vergil/internal/model"
	"github.com/Type-Here/vergil/internal/syntax"
)

func TestObvious(t *testing.T) {
	lines := []string{
		`import { Coupon } from "./coupon";`, // 1
		``,                                   // 2
		`// Applies the coupon.`,             // 3
		`export function total(o: Order) {`,  // 4
		`  return o.sum(  );`,                // 5 reformatted
		`  return o.sum() * 2;`,              // 6 real change
		`}`,                                  // 7
	}
	f := &File{Path: "src/a.ts", Lines: lines, Exists: true, Changes: []Change{{Reformatted: []int{5}}}}
	cases := []struct {
		from, to int
		want     bool
	}{{1, 3, true}, {5, 5, true}, {6, 6, false}, {3, 4, false}, {1, 6, false}}
	for _, c := range cases {
		if got := Obvious(f, Gap{File: f.Path, Range: model.Range{StartLine: c.from, EndLine: c.to}}); got != c.want {
			t.Errorf("lines %d-%d: got %v want %v", c.from, c.to, got, c.want)
		}
	}
}

func TestObviousFallback(t *testing.T) {
	if syntax.Supported("a.rb") {
		t.Skip("ruby has a grammar")
	}
	lines := []string{`require "json"`, `# parse it`, `data = JSON.parse(s)`}
	f := &File{Path: "a.rb", Lines: lines, Exists: true}
	if !Obvious(f, Gap{Range: model.Range{StartLine: 1, EndLine: 2}}) {
		t.Error("require and comment should be obvious")
	}
	if Obvious(f, Gap{Range: model.Range{StartLine: 3, EndLine: 3}}) {
		t.Error("code is not obvious")
	}
}
