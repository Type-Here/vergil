package hook

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/Type-Here/vergil/internal/changes"
	"github.com/Type-Here/vergil/internal/codexpatch"
	"github.com/Type-Here/vergil/internal/step"
	"github.com/Type-Here/vergil/internal/store"
)

// The server segment depends on how the agent loads the plugin, e.g.
// mcp__plugin_vergil_vergil__annotate in Claude Code.
var annotateTool = regexp.MustCompile(`^mcp__(.*_)?vergil__annotate$`)

func isAnnotate(tool string) bool { return annotateTool.MatchString(tool) }

type hookOutput struct {
	HookEventName            string `json:"hookEventName"`
	AdditionalContext        string `json:"additionalContext,omitempty"`
	PermissionDecision       string `json:"permissionDecision,omitempty"`
	PermissionDecisionReason string `json:"permissionDecisionReason,omitempty"`
}

func write(w io.Writer, o hookOutput) error {
	return json.NewEncoder(w).Encode(map[string]hookOutput{"hookSpecificOutput": o})
}

func addContext(w io.Writer, event, text string) error {
	return write(w, hookOutput{HookEventName: event, AdditionalContext: text})
}

// stepAnswer waits for the user after annotate and reports their answer.
func stepAnswer(p Payload, s *store.Store, w io.Writer) error {
	if !step.Active(s, time.Now()) {
		return nil
	}
	reply, err := step.NewWaiter(s).Wait(context.Background(), p.turn())
	if err != nil || reply.Outcome == step.Nothing {
		return err
	}
	return addContext(w, "PostToolUse", reply.Message())
}

// stepGate holds an edit until the changes before it are explained and
// answered. When they are, it says nothing: whether the edit needs the
// user's permission is still up to the agent's own settings.
func stepGate(p Payload, s *store.Store, w io.Writer) error {
	if !editsProject(p, s) || !step.Active(s, time.Now()) {
		return nil
	}
	deny := func(reason string) error {
		return write(w, hookOutput{HookEventName: "PreToolUse", PermissionDecision: "deny", PermissionDecisionReason: reason})
	}
	gaps, err := turnGaps(p, s)
	if err != nil {
		return err
	}
	if len(gaps) > 0 {
		return deny(stepReason(gaps))
	}
	reply, err := step.NewWaiter(s).Wait(context.Background(), p.turn())
	if err != nil {
		return err
	}
	if reply.Outcome == step.Corrections || reply.Outcome == step.Closed {
		return deny(reply.Message())
	}
	return nil
}

// editsProject: other files (the agent's notes, for example) are never
// explained, so they do not wait.
func editsProject(p Payload, s *store.Store) bool {
	ours := func(path string) bool {
		rel := s.Rel(path)
		return path != "" && store.Inside(rel) && !strings.HasPrefix(rel, store.DirName+"/")
	}
	if p.ToolName != "apply_patch" {
		var in toolInput
		return json.Unmarshal(p.ToolInput, &in) == nil && ours(in.FilePath)
	}
	files, err := codexpatch.Parse(patchText(p.ToolInput))
	if err != nil {
		return true
	}
	for _, f := range files {
		if ours(f.Target()) {
			return true
		}
	}
	return false
}

func stepReason(gaps []changes.Gap) string {
	var b strings.Builder
	b.WriteString("Vergil step mode: this edit was not made, because the change before it has no explanation yet. Call annotate for:\n")
	for _, g := range gaps {
		fmt.Fprintf(&b, "- %s lines %d-%d", g.File, g.Range.StartLine, g.Range.EndLine)
		if g.Symbol != "" {
			fmt.Fprintf(&b, " (in %s)", g.Symbol)
		} else {
			b.WriteString(" (outside any declaration: leave symbol empty)")
		}
		b.WriteString("\n")
	}
	b.WriteString("The user's answer comes back with its result. Then make this edit again.")
	return b.String()
}
