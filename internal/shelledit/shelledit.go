// Package shelledit detects files changed by shell commands (sed -i, a
// script, a code generator...), which the agents' edit hooks do not see.
//
// Before a command (PreToolUse) it saves the content of the files git
// reports as changed; after it (PostToolUse) it compares git's view again
// and diffs every file whose content moved. Files that were clean before
// the command are compared with HEAD. Projects without git are skipped.
package shelledit

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/pmezard/go-difflib/difflib"

	"github.com/Type-Here/vergil/internal/anchor"
	"github.com/Type-Here/vergil/internal/model"
	"github.com/Type-Here/vergil/internal/patch"
	"github.com/Type-Here/vergil/internal/store"
)

const (
	maxFileBytes  = 1 << 20  // larger files are not tracked
	maxTotalBytes = 16 << 20 // nor snapshots past this size
	snapshotTTL   = time.Hour
	contextLines  = 3
)

// snapshot is the state of the changed files before one command.
type snapshot struct {
	Time  time.Time         `json:"time"`
	Files map[string]string `json:"files"` // path -> content, for files git reported as changed
}

func dir(s *store.Store) string { return filepath.Join(s.Root, store.DirName, "snapshots") }

func snapshotPath(s *store.Store, toolUseID string) (string, error) {
	if toolUseID == "" || strings.ContainsAny(toolUseID, `/\.`) {
		return "", errors.New("invalid tool_use_id")
	}
	return filepath.Join(dir(s), toolUseID+".json"), nil
}

// changed lists the files git reports as modified, added or untracked,
// relative to the project root (deleted files are left out).
func changed(root string) ([]string, error) {
	cmd := exec.Command("git", "-C", root, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--no-renames", "--", ".")
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, rec := range strings.Split(string(out), "\x00") {
		if len(rec) < 4 {
			continue
		}
		status, path := rec[:2], filepath.ToSlash(rec[3:])
		if strings.Contains(status, "D") || strings.HasPrefix(path, store.DirName+"/") {
			continue
		}
		paths = append(paths, path)
	}
	return paths, nil
}

func headContent(root, path string) (string, bool) {
	out, err := exec.Command("git", "-C", root, "show", "HEAD:"+path).Output()
	if err != nil {
		return "", false // untracked, or no commit yet
	}
	return string(out), true
}

func readSmall(root, path string) (string, bool) {
	full := filepath.Join(root, filepath.FromSlash(path))
	info, err := os.Stat(full)
	if err != nil || info.IsDir() || info.Size() > maxFileBytes {
		return "", false
	}
	b, err := os.ReadFile(full)
	if err != nil || bytes.IndexByte(b, 0) >= 0 { // skip binary files
		return "", false
	}
	return string(b), true
}

// Before saves the state of the changed files ahead of a shell command.
func Before(s *store.Store, toolUseID string, now time.Time) error {
	path, err := snapshotPath(s, toolUseID)
	if err != nil {
		return err
	}
	paths, err := changed(s.Root)
	if err != nil {
		return nil // not a git repository: shell edits are not tracked
	}
	snap := snapshot{Time: now.UTC(), Files: map[string]string{}}
	total := 0
	for _, p := range paths {
		if c, ok := readSmall(s.Root, p); ok {
			total += len(c)
			if total > maxTotalBytes {
				return nil
			}
			snap.Files[p] = c
		}
	}
	prune(s, now)
	if err := os.MkdirAll(dir(s), 0o755); err != nil {
		return err
	}
	b, _ := json.Marshal(snap)
	return os.WriteFile(path, b, 0o644)
}

// prune drops snapshots of commands that never reported back.
func prune(s *store.Store, now time.Time) {
	entries, _ := os.ReadDir(dir(s))
	for _, e := range entries {
		if info, err := e.Info(); err == nil && now.Sub(info.ModTime()) > snapshotTTL {
			os.Remove(filepath.Join(dir(s), e.Name()))
		}
	}
}

// After returns one Edit per file the command changed, and drops the snapshot.
func After(s *store.Store, toolUseID string, base model.Edit) ([]model.Edit, error) {
	path, err := snapshotPath(s, toolUseID)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil // no snapshot: not a git repository, or PreToolUse did not run
	}
	if err != nil {
		return nil, err
	}
	os.Remove(path)
	var snap snapshot
	if err := json.Unmarshal(b, &snap); err != nil {
		return nil, err
	}
	paths, err := changed(s.Root)
	if err != nil {
		return nil, nil
	}
	var out []model.Edit
	for _, p := range paths {
		now, ok := readSmall(s.Root, p)
		if !ok {
			continue
		}
		before, known := snap.Files[p]
		if !known {
			before, _ = headContent(s.Root, p) // clean before the command (or new: empty)
		}
		if before == now {
			continue
		}
		e := base
		e.ID, e.File = store.NewID("edit_"), p
		after := anchor.Lines(now)
		old := anchor.Lines(before)
		e.Patch = Diff(old, after)
		e.Ranges = patch.Touched(e.Patch, len(after))
		e.AfterHash = anchor.Hash(after)
		if before != "" || known {
			e.BeforeHash = anchor.Hash(old)
		}
		out = append(out, e)
	}
	return out, nil
}

// Diff returns the unified-diff hunks turning a into b, with a few lines of
// context, in the structuredPatch shape.
func Diff(a, b []string) []model.Hunk {
	if len(a) == 0 {
		var h model.Hunk
		if len(b) > 0 {
			h = model.Hunk{NewStart: 1, NewLines: len(b)}
			for _, l := range b {
				h.Lines = append(h.Lines, "+"+l)
			}
			return []model.Hunk{h}
		}
		return nil
	}
	m := difflib.NewMatcherWithJunk(a, b, false, nil)
	var hunks []model.Hunk
	for _, group := range m.GetGroupedOpCodes(contextLines) {
		first, last := group[0], group[len(group)-1]
		h := model.Hunk{OldStart: first.I1 + 1, OldLines: last.I2 - first.I1, NewStart: first.J1 + 1, NewLines: last.J2 - first.J1}
		changedAny := false
		for _, op := range group {
			switch op.Tag {
			case 'e':
				for _, l := range a[op.I1:op.I2] {
					h.Lines = append(h.Lines, " "+l)
				}
			case 'd', 'r':
				for _, l := range a[op.I1:op.I2] {
					h.Lines = append(h.Lines, "-"+l)
				}
				changedAny = true
				if op.Tag == 'd' {
					break
				}
				fallthrough
			case 'i':
				for _, l := range b[op.J1:op.J2] {
					h.Lines = append(h.Lines, "+"+l)
				}
				changedAny = true
			}
		}
		if changedAny {
			hunks = append(hunks, h)
		}
	}
	return hunks
}
