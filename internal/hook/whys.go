package hook

import (
	"encoding/json"
	"os"
	"strings"
	"time"

	"github.com/Type-Here/vergil/internal/codexpatch"
	"github.com/Type-Here/vergil/internal/config"
	"github.com/Type-Here/vergil/internal/store"
	"github.com/Type-Here/vergil/internal/whys"
)

// tellWhys returns the approved reasons of the code an edit is about to
// change, "" when there are none or the setting is off. It never blocks the
// edit, so any trouble just means no message.
func tellWhys(p Payload, s *store.Store, now time.Time) string {
	if cfg, _ := config.Load(s.Root); !cfg.TellsWhys() {
		return ""
	}
	edits := upcoming(p, s)
	if len(edits) == 0 {
		return ""
	}
	all, err := s.Annotations()
	if err != nil {
		return ""
	}
	anns, _ := whys.Once(s, p.SessionID, whys.Touched(edits, all, p.SessionID), now)
	if len(anns) == 0 {
		return ""
	}
	return whys.Message(anns)
}

// upcoming works out what each file will look like after the tool call.
// Files it cannot tell about are left out.
func upcoming(p Payload, s *store.Store) []whys.Edit {
	read := func(path string) (rel, text string, ok bool) {
		rel = s.Rel(path)
		if path == "" || !store.Inside(rel) {
			return rel, "", false
		}
		b, err := os.ReadFile(s.Abs(rel))
		return rel, strings.ReplaceAll(string(b), "\r\n", "\n"), err == nil
	}
	if p.ToolName != "apply_patch" {
		var in struct {
			FilePath   string `json:"file_path"`
			Content    string `json:"content"`
			OldString  string `json:"old_string"`
			NewString  string `json:"new_string"`
			ReplaceAll bool   `json:"replace_all"`
		}
		if json.Unmarshal(p.ToolInput, &in) != nil {
			return nil
		}
		rel, before, ok := read(in.FilePath)
		if !ok {
			return nil
		}
		if p.ToolName == "Write" {
			return []whys.Edit{{File: rel, Before: before, New: in.Content}}
		}
		old := strings.ReplaceAll(in.OldString, "\r\n", "\n")
		if old == "" || !strings.Contains(before, old) {
			return nil
		}
		n := 1
		if in.ReplaceAll {
			n = -1
		}
		return []whys.Edit{{File: rel, Before: before, New: strings.Replace(before, old, in.NewString, n)}}
	}
	files, err := codexpatch.Parse(patchText(p.ToolInput))
	if err != nil {
		return nil
	}
	var out []whys.Edit
	for _, f := range files {
		rel, before, ok := read(f.Path)
		if !ok {
			continue
		}
		e := whys.Edit{File: rel, Before: before}
		if f.Op == codexpatch.OpUpdate {
			lines, ok := codexpatch.Apply(f, strings.Split(before, "\n"))
			if !ok {
				continue
			}
			e.New = strings.Join(lines, "\n")
		} else if f.Op == codexpatch.OpAdd {
			e.New = strings.Join(f.Added, "\n")
		}
		out = append(out, e)
	}
	return out
}
