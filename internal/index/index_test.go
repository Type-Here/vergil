package index

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Type-Here/vergil/internal/model"
	"github.com/Type-Here/vergil/internal/syntax"
)

func write(t *testing.T, root, path, text string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(filepath.Join(root, path)), 0o755)
	os.WriteFile(filepath.Join(root, path), []byte(text), 0o644)
}

func TestRelated(t *testing.T) {
	if !syntax.Supported("a.ts") {
		t.Skip("built without cgo")
	}
	root := t.TempDir() // no git: directory walk
	write(t, root, "src/coupons.ts", "export function validateCoupon(c) {\n  return true;\n}\n")
	write(t, root, "src/controller.ts", "import { OrderService } from './service';\nexport function submit(s) {\n  return s.checkout(1);\n}\n")
	write(t, root, "node_modules/lib/index.ts", "export function checkout() {}\n")
	service := "export class OrderService {\n  checkout(order) {\n    validateCoupon(order.coupon);\n    console.log(order);\n    return this.price(order);\n  }\n  price(o) {\n    return o;\n  }\n}\n"
	write(t, root, "src/service.ts", service)

	x := New(root)
	got := x.Related("src/service.ts", service, model.Range{StartLine: 2, EndLine: 6}, "OrderService.checkout")
	want := []model.Related{
		{Symbol: "validateCoupon", File: "src/coupons.ts", Line: 1, Relation: "calls"},
		{Symbol: "OrderService.price", File: "src/service.ts", Line: 7, Relation: "calls"},
		{Symbol: "submit", File: "src/controller.ts", Line: 3, Relation: "called-by"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%d: got %+v want %+v", i, got[i], want[i])
		}
	}

	// Edits are picked up after the rescan interval.
	write(t, root, "src/other.ts", "function again() {\n  svc.checkout(2);\n}\n")
	x.lastScan = time.Time{}
	got = x.Related("src/service.ts", service, model.Range{StartLine: 2, EndLine: 6}, "OrderService.checkout")
	if last := got[len(got)-1]; last.Symbol != "again" || last.File != "src/other.ts" {
		t.Fatalf("new caller not found: %+v", got)
	}
}
