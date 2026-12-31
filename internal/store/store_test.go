package store

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Type-Here/vergil/internal/model"
)

func TestRoundTripAndStatus(t *testing.T) {
	s, _ := New(t.TempDir())
	a := model.Annotation{ID: NewID("ann_"), Kind: model.KindAdded, Summary: "x", Status: model.StatusPending,
		Anchor: model.Anchor{File: "a.go", Range: model.Range{StartLine: 1, EndLine: 2}}}
	if err := s.SaveAnnotation(a); err != nil {
		t.Fatal(err)
	}
	// A corrupt file must not break reading.
	os.WriteFile(filepath.Join(s.Root, DirName, "annotations", "bad.json"), []byte("{"), 0o644)
	got, err := s.Annotations()
	if err != nil || len(got) != 1 || got[0].Summary != "x" {
		t.Fatalf("got %v %v", got, err)
	}
	if _, err := s.SetStatus(a.ID, model.StatusApproved, "", "Ann"); err != nil {
		t.Fatal(err)
	}
	b, _ := s.Annotation(a.ID)
	if b.Status != model.StatusApproved {
		t.Fatalf("status %s", b.Status)
	}
	s.SetStatus(a.ID, model.StatusApproved, "", "Bob") // already approved: the first one counts
	if c, _ := s.Annotation(a.ID); c.ApprovedBy != "Ann" || !c.ApprovedAt.Equal(b.ApprovedAt) || b.ApprovedAt.IsZero() {
		t.Fatalf("approval: %+v", c)
	}
	if c, _ := s.SetStatus(a.ID, model.StatusRead, "", ""); c.ApprovedBy != "" || !c.ApprovedAt.IsZero() {
		t.Fatalf("undone approval kept: %+v", c)
	}
	if _, err := s.SetStatus(a.ID, "nope", "", ""); err == nil {
		t.Fatal("expected invalid status error")
	}
	if _, err := s.Annotation("../x"); err == nil {
		t.Fatal("expected path rejection")
	}
}

func TestRel(t *testing.T) {
	dir := t.TempDir()
	s, _ := New(filepath.Join(dir, "root"))
	if r := s.Rel(filepath.Join(dir, "root", "src", "a.ts")); r != "src/a.ts" {
		t.Fatal(r)
	}
	out := filepath.Join(dir, "elsewhere", "a.ts")
	if r := s.Rel(out); r != filepath.ToSlash(out) {
		t.Fatal(r)
	}
}

func TestFindRoot(t *testing.T) {
	root := t.TempDir()
	deep := filepath.Join(root, "a", "b")
	os.MkdirAll(deep, 0o755)
	os.Mkdir(filepath.Join(root, ".git"), 0o755)
	if got := FindRoot(deep); got != root {
		t.Fatalf("git root: %s", got)
	}
	os.Mkdir(filepath.Join(root, "a", DirName), 0o755)
	if got := FindRoot(deep); got != filepath.Join(root, "a") {
		t.Fatalf(".vergil wins over .git: %s", got)
	}
	if Expanded("${CLAUDE_PROJECT_DIR}") || Expanded("") || !Expanded("/x") {
		t.Fatal("Expanded")
	}
}
