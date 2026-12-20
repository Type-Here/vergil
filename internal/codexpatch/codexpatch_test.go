package codexpatch

import (
	"reflect"
	"strings"
	"testing"

	"github.com/Type-Here/vergil/internal/model"
	"github.com/Type-Here/vergil/internal/patch"
)

// Captured from a real Codex CLI 0.179 PostToolUse payload (tool_input.command).
const real = "*** Begin Patch\n*** Update File: a.js\n@@\n function add(a, b) {\n+  if (a < 0 || b < 0) {\n+    throw new Error('Negative numbers are not allowed');\n+  }\n   return a + b;\n }\n*** Add File: b.js\n+export function twice(x) {\n+  return x * 2;\n+}\n*** End Patch"

func TestParseReal(t *testing.T) {
	files, err := Parse(real)
	if err != nil || len(files) != 2 {
		t.Fatalf("%v %+v", err, files)
	}
	if files[0].Op != OpUpdate || files[0].Path != "a.js" || len(files[0].Chunks) != 1 || len(files[0].Chunks[0].Lines) != 6 {
		t.Fatalf("update: %+v", files[0])
	}
	if files[1].Op != OpAdd || files[1].Target() != "b.js" || len(files[1].Added) != 3 {
		t.Fatalf("add: %+v", files[1])
	}
	after := strings.Split("function add(a, b) {\n  if (a < 0 || b < 0) {\n    throw new Error('Negative numbers are not allowed');\n  }\n  return a + b;\n}", "\n")
	hunks, before, err := Hunks(files[0], after)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"function add(a, b) {", "  return a + b;", "}"}; !reflect.DeepEqual(before, want) {
		t.Fatalf("before: %q", before)
	}
	if got := patch.Touched(hunks, len(after)); !reflect.DeepEqual(got, []model.Range{{StartLine: 2, EndLine: 4}}) {
		t.Fatalf("touched: %v", got)
	}
	if got := AddHunks(files[1].Added); patch.Added(got)[2] != 3 {
		t.Fatalf("add hunks: %+v", got)
	}
}

func TestHunksAnchorsMovesAndOffsets(t *testing.T) {
	text := `*** Begin Patch
*** Update File: src/old.py
*** Move to: src/new.py
@@ class A
@@     def run(self):
-        return 1
+        return 2
@@
     def stop(self):
-        pass
-        pass
+        return None
*** End of File
*** Delete File: gone.py
*** End Patch`
	files, err := Parse(text)
	if err != nil || len(files) != 2 || files[0].Target() != "src/new.py" || files[1].Op != OpDelete {
		t.Fatalf("%v %+v", err, files)
	}
	c := files[0].Chunks
	if len(c) != 2 || !reflect.DeepEqual(c[0].Anchors, []string{"class A", "def run(self):"}) || !c[1].EOF {
		t.Fatalf("chunks: %+v", c)
	}
	after := strings.Split("class B:\n    def run(self):\n        return 2\nclass A:\n    def run(self):\n        return 2\n    def stop(self):\n        return None", "\n")
	hunks, before, err := Hunks(files[0], after)
	if err != nil {
		t.Fatal(err)
	}
	// The anchors pick A.run (line 6), not B.run (line 3).
	if hunks[0].NewStart != 6 || hunks[0].OldStart != 6 || hunks[1].NewStart != 7 || hunks[1].OldStart != 7 {
		t.Fatalf("hunks: %+v", hunks)
	}
	want := strings.Split("class B:\n    def run(self):\n        return 2\nclass A:\n    def run(self):\n        return 1\n    def stop(self):\n        pass\n        pass", "\n")
	if !reflect.DeepEqual(before, want) {
		t.Fatalf("before:\n%q", before)
	}
	// Removing two lines and adding one shifts later lines back by one.
	if n, ok := patch.MapLine(hunks, 9); n != 8 || ok {
		t.Fatalf("map removed line: %d %v", n, ok)
	}
}

func TestHunkNotFound(t *testing.T) {
	files, _ := Parse("*** Begin Patch\n*** Update File: a\n@@\n-x\n+y\n*** End Patch")
	if _, _, err := Hunks(files[0], []string{"z"}); err == nil {
		t.Fatal("missing hunk must fail")
	}
	if _, err := Parse("hello"); err == nil {
		t.Fatal("not a patch")
	}
}
