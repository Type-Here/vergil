package watch

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Type-Here/vergil/internal/model"
	"github.com/Type-Here/vergil/internal/store"
)

func start(t *testing.T, root string) <-chan []string {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	got := make(chan []string, 100)
	ready, done := make(chan struct{}), make(chan error, 1)
	go func() { done <- Run(ctx, root, func() { close(ready) }, func(k []string) { got <- k }) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	select {
	case <-ready:
	case err := <-done:
		done <- err
		t.Fatal("watcher stopped: ", err)
	}
	return got
}

// waitFor reads changes until kind is among them.
func waitFor(t *testing.T, got <-chan []string, kind string) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case k := <-got:
			if slices.Contains(k, kind) {
				return
			}
		case <-deadline:
			t.Fatalf("no change of %s reported", kind)
		}
	}
}

func save(t *testing.T, st *store.Store, id string) {
	t.Helper()
	if err := st.SaveAnnotation(model.Annotation{ID: id, Kind: model.KindAdded, Status: model.StatusPending, Anchor: model.Anchor{File: "a.ts"}}); err != nil {
		t.Fatal(err)
	}
}

func TestDirectoryAppearsLater(t *testing.T) {
	st, _ := store.New(t.TempDir())
	got := start(t, st.Root)
	save(t, st, "ann_1")
	waitFor(t, got, "annotations")
	save(t, st, "ann_2") // the new directories are watched too
	waitFor(t, got, "annotations")
}

func TestDirectoryComesBack(t *testing.T) {
	st, _ := store.New(t.TempDir())
	save(t, st, "ann_1")
	got := start(t, st.Root)
	if err := os.RemoveAll(filepath.Join(st.Root, store.DirName)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, got, "annotations")
	save(t, st, "ann_2")
	waitFor(t, got, "annotations")
}

func TestCachesAreIgnored(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, store.DirName)
	for _, d := range []string{"details", "state"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	got := start(t, root)
	for _, f := range []string{"details/x.json", "state/.tmp-1", "state/agents.json"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if k := <-got; !slices.Equal(k, []string{"state"}) {
		t.Fatalf("got %v", k)
	}
}
