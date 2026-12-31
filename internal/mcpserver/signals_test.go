package mcpserver

import (
	"context"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Type-Here/vergil/internal/config"
	"github.com/Type-Here/vergil/internal/signals"
	"github.com/Type-Here/vergil/internal/store"
)

func connect(t *testing.T, st *store.Store, client, protocol string) *mcp.ClientSession {
	t.Helper()
	ct, srvT := mcp.NewInMemoryTransports()
	if _, err := New(st, config.Config{}).Connect(context.Background(), srvT, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: client}, nil).Connect(context.Background(), ct, &mcp.ClientSessionOptions{ProtocolVersion: protocol})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func TestServerStartWaitsForTheProject(t *testing.T) {
	defer func(d time.Duration) { waitProject = d }(waitProject)
	waitProject = 5 * time.Millisecond
	// Clients up to 2025-11-25 send initialize, later ones server/discover.
	for _, protocol := range []string{"2025-11-25", "2026-07-28"} {
		t.Run(protocol, func(t *testing.T) { serverStart(t, protocol) })
	}
}

func serverStart(t *testing.T, protocol string) {
	st, _ := store.New(t.TempDir())
	connect(t, st, "claude-code", protocol)
	time.Sleep(30 * time.Millisecond)
	if signals.Exists(st) {
		t.Fatal("starting the server created .vergil")
	}
	signals.Mark(st, signals.Claude, time.Now(), signals.Hook) // the first request
	for end := time.Now().Add(5 * time.Second); signals.Load(st)[signals.Claude].MCP.IsZero(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the server start was not recorded")
		}
	}
}

func TestAnnotateLeavesASignal(t *testing.T) {
	e := setup(t)
	e.edit(t, "edit_1", "p1", "", v1, created(v1))
	e.cs = connect(t, e.st, "codex-mcp-client", "")
	if !signals.Load(e.st)[signals.Codex].MCP.IsZero() {
		t.Fatal("Codex's server does not know the project when it starts")
	}
	if msg, bad := e.annotate(t, map[string]any{"file": "a.ts", "symbol": "f", "why": "x"}); bad {
		t.Fatal(msg)
	}
	if got := signals.Load(e.st)[signals.Codex]; got.MCP.IsZero() || got.Annotate.IsZero() {
		t.Fatalf("%+v", got)
	}
}
