package shelledit

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Type-Here/vergil/internal/model"
	"github.com/Type-Here/vergil/internal/patch"
	"github.com/Type-Here/vergil/internal/store"
)

func TestDiff(t *testing.T) {
	a := strings.Split("a b c d e f g h i j", " ")
	b := strings.Split("a b C d e f g h i j k", " ")
	h := Diff(a, b)
	if len(h) != 2 { // c->C and the appended k are more than 2*3 context lines apart
		t.Fatalf("hunks: %+v", h)
	}
	if got := patch.Added(h); !reflect.DeepEqual(got, []int{3, 11}) {
		t.Fatalf("added: %v", got)
	}
	if rm := patch.Removals(h); len(rm) != 1 || rm[0].Lines[0] != "c" || rm[0].At != 3 {
		t.Fatalf("removals: %+v", rm)
	}
	if n, ok := patch.MapLine(h, 10); n != 10 || !ok {
		t.Fatalf("map: %d %v", n, ok)
	}
	if Diff(a, a) != nil {
		t.Fatal("no change, no hunks")
	}
	if h := Diff(nil, []string{"x"}); len(h) != 1 || h[0].Lines[0] != "+x" {
		t.Fatalf("new file: %+v", h)
	}
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

func write(t *testing.T, root, path, text string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(filepath.Join(root, path)), 0o755)
	os.WriteFile(filepath.Join(root, path), []byte(text), 0o644)
}

func TestBeforeAfter(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	git(t, root, "init", "-q")
	write(t, root, "clean.js", "one\ntwo\nthree\n")
	write(t, root, "dirty.js", "a\nb\n")
	write(t, root, "same.js", "x\n")
	git(t, root, "add", "-A")
	git(t, root, "commit", "-qm", "init")
	write(t, root, "dirty.js", "a\nb\nc\n") // changed before the command (e.g. by apply_patch)
	write(t, root, "same.js", "y\n")        // changed before, untouched by the command
	s, _ := store.New(root)

	now := time.Now()
	if err := Before(s, "call_1", now); err != nil {
		t.Fatal(err)
	}
	// The "shell command".
	write(t, root, "clean.js", "one\nTWO\nthree\n")
	write(t, root, "dirty.js", "a\nb\nc\nd\n")
	write(t, root, "new.js", "fresh\n")
	write(t, root, ".vergil/annotations/x.json", "{}")

	edits, err := After(s, "call_1", model.Edit{SessionID: "s1", PromptID: "t1", Tool: "Bash"})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]model.Edit{}
	for _, e := range edits {
		got[e.File] = e
	}
	if len(got) != 3 || got["same.js"].ID != "" {
		t.Fatalf("want clean.js, dirty.js, new.js; got %+v", edits)
	}
	if r := got["clean.js"].Ranges; len(r) != 1 || r[0] != (model.Range{StartLine: 2, EndLine: 2}) || got["clean.js"].PromptID != "t1" {
		t.Fatalf("clean.js: %+v", got["clean.js"])
	}
	if r := got["dirty.js"].Ranges; len(r) != 1 || r[0].StartLine != 4 { // only the command's own change
		t.Fatalf("dirty.js: %+v", got["dirty.js"])
	}
	if e := got["new.js"]; e.BeforeHash != "" || len(e.Ranges) != 1 {
		t.Fatalf("new.js: %+v", e)
	}
	if again, _ := After(s, "call_1", model.Edit{}); again != nil {
		t.Fatal("snapshot must be consumed")
	}
}

func TestNoGit(t *testing.T) {
	root := t.TempDir()
	s, _ := store.New(root)
	if err := Before(s, "call_1", time.Now()); err != nil {
		t.Fatal(err)
	}
	if edits, err := After(s, "call_1", model.Edit{}); err != nil || edits != nil {
		t.Fatalf("no git: %v %v", edits, err)
	}
	if err := Before(s, "../x", time.Now()); err == nil {
		t.Fatal("unsafe id accepted")
	}
}
