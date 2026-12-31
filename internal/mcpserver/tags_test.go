package mcpserver

import (
	"slices"
	"strings"
	"testing"

	"github.com/Type-Here/vergil/internal/model"
)

func TestAnnotateTags(t *testing.T) {
	e := setup(t)
	e.edit(t, "edit_1", "p1", "", v1, created(v1))
	tagged := func(symbol, check string, tags ...string) map[string]any {
		b := block(symbol, "why")
		b["tags"], b["check"] = tags, check
		return b
	}
	msg, bad := e.annotate(t, tagged("f", "Amounts are in cents.", "assumption"), tagged("g", "", "security"), tagged("", "x", "nope"))
	if !bad || !strings.Contains(msg, "Saved 1 explanation(s).") || !strings.Contains(msg, "check is required") || !strings.Contains(msg, `unknown tag "nope"`) {
		t.Fatal(msg)
	}
	if msg, bad := e.annotate(t, block("g", "why")); bad {
		t.Fatal(msg)
	}
	got := bySymbol(t, e.st)
	if f := got["f"]; !slices.Equal(f.Tags, []string{"assumption"}) || f.Check != "Amounts are in cents." || f.Priority != model.PriorityHigh {
		t.Fatalf("%+v", f)
	}
	if got["g"].Priority != model.PriorityNormal {
		t.Fatalf("%+v", got["g"])
	}
}
