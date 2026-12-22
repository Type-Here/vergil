package anchor

import (
	"testing"

	"github.com/Type-Here/vergil/internal/model"
)

func TestWithLead(t *testing.T) {
	lines := []string{"import x", "/**", " * Doc.", " */", "@memo", "function f() {", "}", "g(); // why", "function h() {}", "// free", "", "function k() {}"}
	for start, want := range map[int]int{6: 2, 9: 9, 12: 12, 1: 1} {
		if got := WithLead(lines, model.Range{StartLine: start, EndLine: start}).StartLine; got != want {
			t.Errorf("%q: starts at %d, want %d", lines[start-1], got, want)
		}
	}
}
