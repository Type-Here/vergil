// Command vergil-probe is a phase 0 spike: a fake "annotate" MCP tool that
// only records each call, so we can measure how often Claude calls it.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type AnnotateInput struct {
	File      string `json:"file" jsonschema:"path of the edited file, relative to the project root"`
	Symbol    string `json:"symbol" jsonschema:"qualified name of the function, method or type that was changed, e.g. OrderService.applyDiscount"`
	StartLine int    `json:"startLine" jsonschema:"first changed line (1-based)"`
	EndLine   int    `json:"endLine" jsonschema:"last changed line (1-based, inclusive)"`
	Kind      string `json:"kind" jsonschema:"one of: added, modified, removed"`
	Summary   string `json:"summary" jsonschema:"one sentence: what this code does now"`
	Why       string `json:"why" jsonschema:"one or two sentences: why the change was made this way"`
}

type AnnotateOutput struct {
	ID string `json:"id"`
}

func projectDir() string {
	if d := os.Getenv("VERGIL_PROJECT_DIR"); d != "" {
		return d
	}
	d, _ := os.Getwd()
	return d
}

func validate(in AnnotateInput) error {
	var problems []string
	if strings.TrimSpace(in.File) == "" {
		problems = append(problems, "file is required")
	}
	if in.StartLine < 1 || in.EndLine < in.StartLine {
		problems = append(problems, "startLine must be >= 1 and endLine >= startLine")
	}
	switch in.Kind {
	case "added", "modified", "removed":
	default:
		problems = append(problems, `kind must be "added", "modified" or "removed"`)
	}
	if strings.TrimSpace(in.Summary) == "" {
		problems = append(problems, "summary is required")
	}
	if len(problems) > 0 {
		return errors.New("invalid annotation: " + strings.Join(problems, "; ") + ". Fix these fields and call annotate again.")
	}
	return nil
}

func annotate(ctx context.Context, req *mcp.CallToolRequest, in AnnotateInput) (*mcp.CallToolResult, AnnotateOutput, error) {
	now := time.Now()
	id := fmt.Sprintf("ann_%d", now.UnixNano())
	record := map[string]any{"id": id, "at": now.Format(time.RFC3339Nano), "input": in}
	if err := validate(in); err != nil {
		record["error"] = err.Error()
	}
	dir := filepath.Join(projectDir(), ".vergil", "spike-calls")
	if err := os.MkdirAll(dir, 0o755); err == nil {
		b, _ := json.MarshalIndent(record, "", "  ")
		_ = os.WriteFile(filepath.Join(dir, id+".json"), b, 0o644)
	}
	if e, ok := record["error"].(string); ok {
		// Returned as a tool error so Claude sees the message and can retry.
		return nil, AnnotateOutput{}, errors.New(e)
	}
	return nil, AnnotateOutput{ID: id}, nil
}

func main() {
	server := mcp.NewServer(&mcp.Implementation{Name: "vergil-probe", Version: "0.0.1"}, nil)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "annotate",
		Description: "Record an explanation of a block of code you just added, modified or removed. Call once per changed function or block, right after the edit.",
	}, annotate)
	if err := server.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		log.Fatal(err)
	}
}
