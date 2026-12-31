package rpc

import (
	"bufio"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/Type-Here/vergil/internal/model"
	"github.com/Type-Here/vergil/internal/store"
)

func TestWatchNotifies(t *testing.T) {
	st, _ := store.New(t.TempDir())
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- (&Handler{Store: st}).Serve(inR, outW)
		outW.Close()
	}()
	lines := make(chan string, 100)
	go func() {
		for sc := bufio.NewScanner(outR); sc.Scan(); {
			lines <- sc.Text()
		}
		close(lines)
	}()
	next := func() string {
		select {
		case l := <-lines:
			return l
		case <-time.After(10 * time.Second):
			t.Fatal("no message")
			return ""
		}
	}
	io.WriteString(inW, `{"jsonrpc":"2.0","id":1,"method":"watch/start"}`+"\n")
	if l := next(); !strings.Contains(l, `"result":true`) {
		t.Fatal(l)
	}
	if err := st.SaveAnnotation(model.Annotation{ID: "ann_1", Kind: model.KindAdded, Status: model.StatusPending, Anchor: model.Anchor{File: "a.ts"}}); err != nil {
		t.Fatal(err)
	}
	for l := next(); !strings.Contains(l, `"vergil/changed"`) || !strings.Contains(l, `"annotations"`); l = next() {
	}
	inW.Close() // the watcher must not keep the server alive
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the server did not stop")
	}
}
