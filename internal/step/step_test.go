package step

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Type-Here/vergil/internal/changes"
	"github.com/Type-Here/vergil/internal/model"
	"github.com/Type-Here/vergil/internal/store"
)

var turn = changes.Turn{SessionID: "s", PromptID: "p"}

func setup(t *testing.T) (*store.Store, *Waiter) {
	t.Helper()
	s, _ := store.New(t.TempDir())
	if err := Set(s, true); err != nil {
		t.Fatal(err)
	}
	add := func(id, prompt string) {
		s.SaveAnnotation(model.Annotation{ID: id, SessionID: "s", PromptID: prompt, Status: model.StatusPending, Anchor: model.Anchor{File: "a.go", Symbol: id}})
	}
	add("ann_1", "p")
	add("ann_2", "p")
	add("ann_old", "earlier") // another request: nobody waits for it
	return s, &Waiter{Store: s, Poll: time.Millisecond, Grace: 30 * time.Millisecond}
}

// start runs Wait and returns a function that gives its reply.
func start(t *testing.T, w *Waiter) func() Reply {
	ch := make(chan Reply, 1)
	ready := make(chan struct{})
	w.waiting = func() { close(ready) }
	go func() {
		r, err := w.Wait(context.Background(), turn)
		if err != nil {
			t.Error(err)
		}
		ch <- r
	}()
	<-ready
	w.waiting = nil
	return func() Reply {
		t.Helper()
		select {
		case r := <-ch:
			return r
		case <-time.After(5 * time.Second):
			t.Fatal("still waiting")
			return Reply{}
		}
	}
}

func TestWaitForEveryAnswer(t *testing.T) {
	s, w := setup(t)
	reply := start(t, w)
	s.SetStatus("ann_1", model.StatusChanges, "use a constant", "")
	s.SetStatus("ann_2", model.StatusRead, "", "") // seen, not answered
	time.Sleep(20 * time.Millisecond)
	s.SetStatus("ann_2", model.StatusApproved, "", "")
	r := reply()
	if r.Outcome != Corrections || len(r.Corrections) != 1 || !strings.Contains(r.Message(), "a.go (ann_1): use a constant") {
		t.Fatalf("%+v", r)
	}
	// Told once: the agent may now edit.
	if r, _ := w.Wait(context.Background(), turn); r.Outcome != Nothing {
		t.Fatalf("again: %+v", r)
	}
	s.SetStatus("ann_1", model.StatusRead, "", "")
	reply = start(t, w)
	s.SetStatus("ann_1", model.StatusApproved, "", "")
	if r := reply(); r.Outcome != Approved {
		t.Fatalf("%+v", r)
	}
}

func TestWaitEndsWithoutAnswer(t *testing.T) {
	s, w := setup(t)
	reply := start(t, w)
	Set(s, false)
	if r := reply(); r.Outcome != Off {
		t.Fatalf("off: %+v", r)
	}
	Set(s, true)
	reply = start(t, w)
	old := time.Now().Add(-time.Minute)
	os.Chtimes(filepath.Join(s.Root, store.DirName, ideFile), old, old)
	if r := reply(); r.Outcome != Closed {
		t.Fatalf("closed: %+v", r)
	}
	if Active(s, time.Now()) {
		t.Fatal("active without an IDE")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	Set(s, true)
	if _, err := w.Wait(ctx, turn); err == nil {
		t.Fatal("cancelled wait must fail")
	}
}

func TestBeat(t *testing.T) {
	s, _ := store.New(t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	Beat(ctx, s)
	if _, err := os.Stat(filepath.Join(s.Root, store.DirName)); err == nil {
		t.Fatal("an unused step mode must not create .vergil")
	}
}
