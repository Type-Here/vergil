package changes

import (
	"reflect"
	"testing"

	"github.com/Type-Here/vergil/internal/model"
)

func TestForFileMapsThroughLaterEdits(t *testing.T) {
	// edit 1 adds line 3 of "a b X c"; edit 2 inserts two lines at the top.
	e1 := model.Edit{ID: "e1", Tool: "Edit", BeforeHash: "h0", AfterHash: "h1",
		Patch: []model.Hunk{{OldStart: 1, NewStart: 1, Lines: []string{" a", " b", "+X", " c"}}}}
	e2 := model.Edit{ID: "e2", Tool: "Edit", BeforeHash: "h1", AfterHash: "h2",
		Patch: []model.Hunk{{OldStart: 1, NewStart: 1, Lines: []string{"+n1", "+n2", " a"}}}}
	cs := ForFile([]model.Edit{e1, e2}, 6)
	if len(cs) != 2 || !reflect.DeepEqual(cs[0].Added, []int{5}) || !reflect.DeepEqual(cs[1].Added, []int{1, 2}) {
		t.Fatalf("got %+v", cs)
	}
	// A change no hook saw (h1 != hx) breaks the chain: e1 cannot be mapped.
	e2.BeforeHash = "hx"
	if cs := ForFile([]model.Edit{e1, e2}, 6); len(cs) != 1 || cs[0].Edit.ID != "e2" {
		t.Fatalf("chain break: %+v", cs)
	}
	// A line removed by a later edit disappears from the earlier one.
	e3 := model.Edit{ID: "e3", Tool: "Edit", BeforeHash: "h1", AfterHash: "h3",
		Patch: []model.Hunk{{OldStart: 2, NewStart: 2, Lines: []string{" b", "-X", " c"}}}}
	if cs := ForFile([]model.Edit{e1, e3}, 3); len(cs[0].Added) != 0 || cs[1].Removed[0].At != 3 {
		t.Fatalf("removed later: %+v", cs)
	}
}
