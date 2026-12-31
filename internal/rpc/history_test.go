package rpc

import (
	"bytes"
	"strings"
	"testing"

	"github.com/Type-Here/vergil/internal/model"
	"github.com/Type-Here/vergil/internal/store"
)

func TestHistoryAt(t *testing.T) {
	st, _ := store.New(t.TempDir())
	st.SavePrompt(model.Prompt{ID: "p1", Text: "Add f"})
	st.SaveAnnotation(model.Annotation{ID: "ann_1", PromptID: "p1", Kind: model.KindAdded, Why: "because",
		Anchor: model.Anchor{File: "a.ts", Symbol: "f", Range: model.Range{StartLine: 1, EndLine: 3}}})
	call := func(params string) string {
		var out bytes.Buffer
		in := `{"jsonrpc":"2.0","id":1,"method":"history/at","params":` + params + "}\n"
		if err := (&Handler{Store: st}).Serve(strings.NewReader(in), &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	got := call(`{"file":"a.ts","text":"function f() {\n  return 1;\n}\nlet x;\n","line":2}`)
	for _, want := range []string{`"symbol":"f"`, `"request":"Add f"`, `"why":"because"`, `"state":"aligned"`} {
		if !strings.Contains(got, want) {
			t.Errorf("%s lacks %s", got, want)
		}
	}
	if got := call(`{"file":"a.ts","text":"let x;","line":1}`); !strings.Contains(got, `"entries":[]`) {
		t.Error(got)
	}
	if got := call(`{"file":"a.ts","line":0}`); !strings.Contains(got, `"error"`) {
		t.Error(got)
	}
}
