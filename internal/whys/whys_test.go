package whys

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Type-Here/vergil/internal/anchor"
	"github.com/Type-Here/vergil/internal/model"
	"github.com/Type-Here/vergil/internal/store"
)

const code = "function f() {\n  return 1;\n}\nfunction g() {\n  return 2;\n}\n"

func ann(id, symbol string, start int, over func(*model.Annotation)) model.Annotation {
	a := model.Annotation{ID: id, SessionID: "old", Kind: model.KindAdded, Why: "why " + id, Status: model.StatusApproved,
		Anchor: model.Anchor{File: "a.ts", Symbol: symbol, Range: model.Range{StartLine: start, EndLine: start + 2}}}
	anchor.Fill(&a.Anchor, code)
	if over != nil {
		over(&a)
	}
	return a
}

func ids(anns []model.Annotation) (out []string) {
	for _, a := range anns {
		out = append(out, a.ID)
	}
	return out
}

func TestTouched(t *testing.T) {
	all := []model.Annotation{
		ann("f", "f", 1, nil), ann("g", "g", 4, nil),
		ann("pending", "g", 4, func(a *model.Annotation) { a.Status = model.StatusRead }),
		ann("mine", "g", 4, func(a *model.Annotation) { a.SessionID = "now" }),
		ann("stale", "g", 4, func(a *model.Annotation) { a.Anchor.ContentHash = "sha256:x" }),
		ann("other file", "g", 4, func(a *model.Annotation) { a.Anchor.File = "b.ts" }),
	}
	for name, c := range map[string]struct {
		after string
		want  []string
	}{
		"changes g":           {strings.Replace(code, "return 2", "return 3", 1), []string{"g"}},
		"adds between them":   {strings.Replace(code, "function g", "function h() {}\nfunction g", 1), nil},
		"empties the file":    {"", []string{"f", "g"}},
		"only moves them":     {"// note\n\n" + code, nil},
		"inserts a line in f": {strings.Replace(code, "  return 1", "  log();\n  return 1", 1), []string{"f"}},
	} {
		if got := ids(Touched([]Edit{{"a.ts", code, c.after}}, all, "now")); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

func TestOnce(t *testing.T) {
	s, _ := store.New(t.TempDir())
	now := time.Now()
	f, f2, g := ann("f", "f", 1, nil), ann("f2", "f", 1, nil), ann("g", "g", 4, nil)
	step := func(session string, at time.Time, want []string, anns ...model.Annotation) {
		t.Helper()
		got, err := Once(s, session, anns, at)
		if err != nil || !slices.Equal(ids(got), want) {
			t.Fatalf("%v %v, want %v", ids(got), err, want)
		}
	}
	step("s1", now, []string{"f"}, f, f2)
	step("s1", now, []string{"g"}, f, g)
	step("s1", now, nil, f, g)
	step("s2", now, []string{"f"}, f)
	step("s3", now.Add(8*24*time.Hour), []string{"f"}, f) // forgets the idle ones
	step("s1", now.Add(8*24*time.Hour), []string{"g"}, g)
	var many []model.Annotation
	for _, n := range []string{"a", "b", "c", "d", "e"} {
		many = append(many, ann(n, n, 1, nil))
	}
	step("s4", now, []string{"a", "b", "c", "d"}, many...)
}

func TestAnswer(t *testing.T) {
	all := []model.Annotation{ann("f", "f", 1, func(a *model.Annotation) { a.Check = "cents" }), ann("g", "g", 4, func(a *model.Annotation) { a.Status = model.StatusPending })}
	changed := strings.Replace(code, "return 2", "return 3", 1)
	got := Answer("a.ts", changed, nil, all)
	for _, want := range []string{", approved] f (a.ts): why f To verify: cents", "not approved, the code changed since] g (a.ts): why g"} {
		if !strings.Contains(got, want) {
			t.Errorf("%s lacks %s", got, want)
		}
	}
	if got := Answer("a.ts", changed, []string{"f"}, all); strings.Contains(got, "why g") {
		t.Error(got)
	}
	if got := Answer("a.ts", changed, []string{"nope"}, all); !strings.HasPrefix(got, "No saved") {
		t.Error(got)
	}
	for _, c := range []struct {
		asked, symbol string
		want          bool
	}{{"total", "Order.total", true}, {"Order", "Order.total", true}, {"Cart.total", "Order.total", false}, {"Order.total", "total", true}, {"", "f", false}} {
		if names(c.asked, c.symbol) != c.want {
			t.Errorf("names(%q, %q)", c.asked, c.symbol)
		}
	}
}
