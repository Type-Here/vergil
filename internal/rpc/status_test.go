package rpc

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"

	"github.com/Type-Here/vergil/internal/model"
	"github.com/Type-Here/vergil/internal/store"
)

func TestApproveSeveral(t *testing.T) {
	root := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"config", "user.name", "Ann"}} {
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	st, _ := store.New(root)
	for _, id := range []string{"ann_1", "ann_2", "ann_3"} {
		st.SaveAnnotation(model.Annotation{ID: id, Kind: model.KindRemoved, Status: model.StatusPending})
	}
	call := func(params string) string {
		var out bytes.Buffer
		in := `{"jsonrpc":"2.0","id":1,"method":"annotations/setStatus","params":` + params + "}\n"
		if err := (&Handler{Store: st}).Serve(strings.NewReader(in), &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	got := call(`{"ids":["ann_1","gone","ann_2"],"status":"approved"}`)
	if strings.Count(got, `"approvedBy":"Ann"`) != 2 || !strings.Contains(got, `"priority":"high"`) {
		t.Fatal(got)
	}
	if a, _ := st.Annotation("ann_3"); a.Status != model.StatusPending {
		t.Fatal("approved one that was not named")
	}
	for _, bad := range []string{`{"status":"approved"}`, `{"id":"ann_1","ids":["ann_2"],"status":"approved"}`, `{"ids":["ann_1"],"status":"changes","feedback":"x"}`} {
		if got := call(bad); !strings.Contains(got, `"error"`) {
			t.Errorf("%s accepted: %s", bad, got)
		}
	}
}
