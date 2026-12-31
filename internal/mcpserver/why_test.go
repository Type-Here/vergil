package mcpserver

import (
	"context"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Type-Here/vergil/internal/config"
)

func TestWhyTool(t *testing.T) {
	e := setup(t)
	e.edit(t, "edit_1", "p1", "", v1, created(v1))
	e.annotate(t, block("f", "why f"), block("g", "why g"))
	tools, err := e.cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools.Tools {
		if tool.Name == "why" {
			t.Fatal("the why tool is there with the setting off")
		}
	}

	ct, srvT := mcp.NewInMemoryTransports()
	if _, err := New(e.st, config.Config{WhysToAgent: "on"}).Connect(context.Background(), srvT, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(context.Background(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	ask := func(args map[string]any) (string, bool) {
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "why", Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		return res.Content[0].(*mcp.TextContent).Text, res.IsError
	}
	if got, bad := ask(map[string]any{"file": "a.ts", "symbols": []string{"f"}}); bad || !strings.Contains(got, "why f") || strings.Contains(got, "why g") {
		t.Fatal(got)
	}
	for _, file := range []string{"../x.ts", "", "missing.ts"} {
		if got, bad := ask(map[string]any{"file": file}); !bad {
			t.Errorf("%q accepted: %s", file, got)
		}
	}
}
