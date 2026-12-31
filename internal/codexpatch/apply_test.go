package codexpatch

import (
	"strings"
	"testing"
)

func TestApply(t *testing.T) {
	const file = "class A {\n  f() {\n    return 1;\n  }\n}\nclass B {\n  f() {\n    return 1;\n  }\n}"
	for name, c := range map[string]struct{ patch, want string }{
		"anchor picks the second": {"@@ class B {\n   f() {\n-    return 1;\n+    return 2;\n", strings.Replace(file, "return 1;\n  }\n}\nclass B {\n  f() {\n    return 1", "return 1;\n  }\n}\nclass B {\n  f() {\n    return 2", 1)},
		"only additions":          {"@@\n+// end\n", file + "\n// end"},
		"other indentation":       {"@@\n-return 1;\n+    return 3;\n", strings.Replace(file, "return 1", "return 3", 1)},
		"not there":               {"@@\n-return 9;\n+return 3;\n", ""},
	} {
		fs, err := Parse("*** Begin Patch\n*** Update File: a.ts\n" + c.patch + "*** End Patch")
		if err != nil {
			t.Fatal(err)
		}
		out, ok := Apply(fs[0], strings.Split(file, "\n"))
		if got := strings.Join(out, "\n"); got != c.want || ok != (c.want != "") {
			t.Errorf("%s: %v\n%s", name, ok, got)
		}
	}
}
