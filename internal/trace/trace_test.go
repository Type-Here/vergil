package trace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Type-Here/vergil/internal/anchor"
	"github.com/Type-Here/vergil/internal/model"
	"github.com/Type-Here/vergil/internal/store"
)

const service = `export class OrderService {
  checkout(order) {
    const priced = this.applyDiscount(order);
    return this.repo.save(priced);
  }
}
`

const coupons = `export function validateCoupon(coupon) {
  if (coupon.expired) {
    return { valid: false, reason: "expired" };
  }
  return { valid: true };
}
`

func setup(t *testing.T) *store.Store {
	t.Helper()
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "src"), 0o755)
	os.WriteFile(filepath.Join(root, "src/service.ts"), []byte(service), 0o644)
	os.WriteFile(filepath.Join(root, "src/coupons.ts"), []byte(coupons), 0o644)
	s, _ := store.New(root)
	return s
}

func input() Input {
	return Input{Title: "Checkout", Query: "checkout of an order", Steps: []StepInput{
		{ID: "s1", File: "src/service.ts", Symbol: "OrderService.checkout", Text: "Entry point.", Next: []NextInput{{To: "s2"}}},
		{ID: "s2", File: "src/coupons.ts", Symbol: "validateCoupon", Text: "Branches here.",
			Next:     []NextInput{{To: "s3", Condition: "valid"}, {To: "s4", Condition: "expired"}},
			Branches: []BranchInput{{Line: `return { valid: false, reason: "expired" };`, Label: "expired"}, {Line: "return { valid: true };", Label: "valid"}}},
		{ID: "s3", File: "src/service.ts", Symbol: "OrderService.checkout", Text: "Saved."},
		{ID: "s4", File: "src/errors.ts", Symbol: "CouponError", Text: "Rejected."},
	}}
}

func TestBuild(t *testing.T) {
	s := setup(t)
	tr, warnings, err := Build(s, input(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if tr.Entry != "s1" || len(tr.Steps) != 4 || tr.Source != "agent" || tr.Query != "checkout of an order" {
		t.Fatalf("%+v", tr)
	}
	s2, _ := tr.Step("s2")
	if !s2.Verified || s2.Anchor.Range != (model.Range{StartLine: 1, EndLine: 6}) || s2.Anchor.ContentHash == "" {
		t.Fatalf("s2: %+v", s2)
	}
	if len(s2.Marks) != 2 || s2.Marks[0] != (model.BranchMark{Line: 3, Snippet: `return { valid: false, reason: "expired" };`, Label: "expired"}) || s2.Marks[1].Line != 5 {
		t.Fatalf("marks: %+v", s2.Marks)
	}
	s4, _ := tr.Step("s4")
	if s4.Verified || len(warnings) != 1 || !strings.Contains(warnings[0], "s4") {
		t.Fatalf("unverified: %+v %v", s4, warnings)
	}
	if got := DefaultPath(tr); strings.Join(got, ",") != "s1,s2,s3" {
		t.Fatalf("path: %v", got)
	}
}

func TestBuildRejects(t *testing.T) {
	s := setup(t)
	in := input()
	in.Steps[1].Next[1].Condition = ""
	in.Steps[2].ID = "s1"
	in.Steps[0].Next = append(in.Steps[0].Next, NextInput{To: "nope", Condition: "x"})
	_, _, err := Build(s, in, time.Now())
	if err == nil {
		t.Fatal("expected errors")
	}
	for _, want := range []string{`step id "s1" is used twice`, "step s2 branches: give each next step a condition", `unknown step "nope"`, "call trace again"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%q lacks %q", err, want)
		}
	}
}

func TestResolveFollowsMovedCode(t *testing.T) {
	s := setup(t)
	tr, _, _ := Build(s, input(), time.Now())
	os.WriteFile(filepath.Join(s.Root, "src/coupons.ts"), []byte("// header\n\n"+coupons), 0o644)
	r := Resolve(s, tr)
	s2 := r.Steps[1]
	if s2.State != anchor.Aligned || s2.Range.StartLine != 3 || len(s2.Lines) != 2 || s2.Lines[0] != (Mark{Line: 5, Label: "expired"}) {
		t.Fatalf("resolved: %+v", s2)
	}
	if r.Steps[3].State != anchor.Lost {
		t.Fatalf("unverified step should be lost: %+v", r.Steps[3])
	}
}

func TestCodeTourRoundTrip(t *testing.T) {
	s := setup(t)
	tr, _, _ := Build(s, input(), time.Now())
	rel, err := Export(s, Resolve(s, tr), []string{"s1", "s2", "s4"})
	if err != nil || rel != ".tours/checkout.tour" {
		t.Fatalf("%s %v", rel, err)
	}
	b, _ := os.ReadFile(filepath.Join(s.Root, rel))
	for _, want := range []string{`"$schema": "https://aka.ms/codetour-schema"`, `"line": 1`, `"description": "_expired_\n\nRejected."`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("tour lacks %s:\n%s", want, b)
		}
	}
	back, existing, err := Import(s, rel, time.Now())
	if err != nil || existing {
		t.Fatal(err)
	}
	if back.Source != "codetour" || len(back.Steps) != 3 || back.Steps[0].Anchor.Symbol != "checkout" || !back.Steps[1].Verified ||
		back.Steps[0].Next[0].To != "s2" || back.Steps[2].Verified {
		t.Fatalf("imported: %+v", back)
	}
	// Imported again after an edit: same flow, new text.
	s.SaveTrace(back)
	os.WriteFile(filepath.Join(s.Root, rel), []byte(strings.Replace(string(b), "Rejected.", "Refused.", 1)), 0o644)
	again, existing, err := Import(s, rel, time.Now())
	if err != nil || existing || again.ID != back.ID || !strings.Contains(again.Steps[2].Text, "Refused.") {
		t.Fatalf("again: %v %v %+v", err, existing, again)
	}
	// The flow it was exported from wins, unless the tour was edited.
	s.SaveTrace(tr)
	if got, existing, _ := Import(s, rel, time.Now()); existing || got.ID != back.ID {
		t.Fatalf("edited tour: %v %s", existing, got.ID)
	}
	os.WriteFile(filepath.Join(s.Root, rel), b, 0o644)
	if got, existing, _ := Import(s, rel, time.Now()); !existing || got.ID != tr.ID {
		t.Fatalf("own export: %v %s", existing, got.ID)
	}
	// Two branches that meet at the same step: both conditions head its text.
	tr.Steps[1].Next = append(tr.Steps[1].Next, model.TraceNext{To: "s4", Condition: "missing"})
	s.SaveTrace(tr)
	if _, err := Export(s, Resolve(s, tr), []string{"s1", "s2", "s4"}); err != nil {
		t.Fatal(err)
	}
	if got, existing, _ := Import(s, rel, time.Now()); !existing || got.ID != tr.ID {
		t.Fatalf("own export, branches meeting: %v %s", existing, got.ID)
	}
	if Slug("Checkout di un ordine!") != "checkout-di-un-ordine" {
		t.Fatal(Slug("Checkout di un ordine!"))
	}
}
