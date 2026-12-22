package detail

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Type-Here/vergil/internal/anchor"
	"github.com/Type-Here/vergil/internal/model"
	"github.com/Type-Here/vergil/internal/store"
	"github.com/Type-Here/vergil/internal/syntax"
)

const shipping = "export const FEE = 4.99;\n\nexport function shippingFee(subtotal: number): number {\n  return subtotal >= 50 ? 0 : FEE;\n}\n"
const service = "import { shippingFee } from \"./shipping\";\n\nexport class Service {\n  total(sub: number): number {\n    return sub + shippingFee(sub);\n  }\n\n  name(): string {\n    return \"s\";\n  }\n}\n"

func overviewStore(t *testing.T) *store.Store {
	t.Helper()
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "shipping.ts"), []byte(shipping), 0o644)
	os.WriteFile(filepath.Join(root, "service.ts"), []byte(service), 0o644)
	st, _ := store.New(root)
	st.SavePrompt(model.Prompt{ID: "p1", SessionID: "s1", Text: "Add a shipping fee"})
	add := func(id, file, text, symbol string, r model.Range, why string) {
		a := model.Annotation{ID: id, PromptID: "p1", Kind: model.KindAdded, Why: why, Anchor: model.Anchor{File: file, Symbol: symbol, Range: r}}
		anchor.Fill(&a.Anchor, text)
		st.SaveAnnotation(a)
	}
	add("ann_1", "shipping.ts", shipping, "shippingFee", model.Range{StartLine: 3, EndLine: 5}, "Inclusive threshold")
	add("ann_2", "service.ts", service, "Service.total", model.Range{StartLine: 4, EndLine: 6}, "")
	add("ann_3", "shipping.ts", shipping, "FEE", model.Range{StartLine: 1, EndLine: 1}, "")
	return st
}

func TestRequestOverview(t *testing.T) {
	st := overviewStore(t)
	f := &fake{answer: `{"summary":"Adds a fee.","order":[{"part":2,"role":"Adds the fee to the total."},{"part":1,"role":"Decides the fee."},{"part":9,"role":"bogus"},{"part":1,"role":"again"}]}`}
	e := &Explainer{Store: st, Provider: f, Now: time.Now}
	o, err := e.RequestOverview(context.Background(), []string{"ann_1", "ann_2", "ann_3"}, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"What the developer asked for: Add a shipping fee", "[1] shipping.ts \u00b7 shippingFee (added)",
		"Why the author wrote it: Inclusive threshold", "return sub + shippingFee(sub);", "Calls between the parts (from the parser): [2] calls [1]"} {
		if strings.HasPrefix(want, "Calls") && !syntax.Supported("a.ts") {
			continue // no parser without cgo
		}
		if !strings.Contains(f.got.Prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, f.got.Prompt)
		}
	}
	if o.Title != "Add a shipping fee" || o.Summary != "Adds a fee." || len(o.Items) != 3 {
		t.Fatalf("%+v", o)
	}
	if it := o.Items[0]; it.Symbol != "Service.total" || it.Line != 4 || it.AnnotationID != "ann_2" || it.Role != "Adds the fee to the total." {
		t.Fatalf("first item: %+v", it)
	}
	if it := o.Items[2]; it.Symbol != "FEE" || it.Role != "" {
		t.Fatalf("a part the model left out must follow: %+v", it)
	}

	// Cached, even after the code moved; the lines follow the code.
	os.WriteFile(filepath.Join(st.Root, "service.ts"), []byte("// top\n"+service), 0o644)
	f.answer = `{"summary":"other","order":[]}`
	o, err = e.RequestOverview(context.Background(), []string{"ann_1", "ann_2", "ann_3"}, false)
	if err != nil || !o.Cached || o.Summary != "Adds a fee." || o.Items[0].Line != 5 {
		t.Fatalf("cache: %+v %v", o, err)
	}
	if o, _ = e.RequestOverview(context.Background(), []string{"ann_1", "ann_2", "ann_3"}, true); o.Cached || o.Summary != "other" {
		t.Fatalf("regenerate: %+v", o)
	}
}

func TestFileOverview(t *testing.T) {
	st := overviewStore(t)
	f := &fake{answer: `{"summary":"A service.","order":[{"part":1,"role":"Computes the total."}]}`}
	e := &Explainer{Store: st, Provider: f, Language: "Italian", Now: time.Now}
	lines := anchor.Lines(service)
	o, err := e.FileOverview(context.Background(), "service.ts", lines, 5, false)
	if err != nil {
		t.Fatal(err)
	}
	if o.Kind != OverviewClass || o.Title != "Service" || len(o.Items) != 1 || o.Items[0].Symbol != "Service.total" || o.Items[0].Line != 4 {
		t.Fatalf("%+v", o)
	}
	if !strings.Contains(f.got.Prompt, "[2] Service.name (lines 8-10)") || strings.Contains(f.got.Prompt, "import {") || !strings.Contains(f.got.System, "Italian") {
		t.Fatalf("class prompt:\n%s", f.got.Prompt)
	}
	o, err = e.FileOverview(context.Background(), "service.ts", lines, 0, false)
	if err != nil || o.Kind != OverviewFile || !strings.Contains(f.got.Prompt, "[1] Service.total (lines 4-6)") || strings.Contains(f.got.Prompt, "] Service (lines") || !strings.Contains(f.got.Prompt, "import {") {
		t.Fatalf("file: %+v %v\n%s", o, err, f.got.Prompt)
	}
	if _, err := e.FileOverview(context.Background(), "empty.ts", []string{""}, 0, false); err == nil {
		t.Fatal("a file without declarations must be reported")
	}
}
