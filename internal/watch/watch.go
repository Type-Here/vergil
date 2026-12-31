// Package watch reports changes in the .vergil/ directory of a project, for
// frontends whose own file watching is slow: JetBrains IDEs may not look at
// files written by another process until something makes them refresh.
package watch

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/Type-Here/vergil/internal/store"
)

// Kinds are the parts of .vergil/ that are watched. Caches (details,
// snapshots) are left out: only the backend reads them.
var kinds = []string{"annotations", "edits", "prompts", "state", "traces"}

// Settings is the kind of the files directly in .vergil/ (config.json, step.json).
const Settings = "settings"

const (
	quiet   = 100 * time.Millisecond // an agent writes several files in a row
	maxWait = 500 * time.Millisecond // but a steady stream still gets through
)

// Run calls changed with the sorted kinds that changed, until ctx is done.
// .vergil/ may appear, disappear and come back meanwhile. ready, if not nil,
// is called once: what changes from then on is reported.
func Run(ctx context.Context, root string, ready func(), changed func(kinds []string)) error {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	defer w.Close()
	dir := filepath.Join(root, store.DirName)

	pending := map[string]bool{}
	// attach watches what exists of .vergil/. Files written before a new
	// directory was watched gave no event, so a new directory counts as changed.
	attach := func(report bool) error {
		if err := w.Add(dir); err != nil {
			return w.Add(root) // not there yet: wait for it
		}
		_ = w.Remove(root)
		if report {
			pending[Settings] = true
		}
		for _, k := range kinds {
			if w.Add(filepath.Join(dir, k)) == nil && report {
				pending[k] = true
			}
		}
		return nil
	}
	if err := attach(false); err != nil {
		return err
	}
	// .vergil/ may have been created while the root was being added.
	if _, err := os.Stat(dir); err == nil {
		if err := attach(false); err != nil {
			return err
		}
	}
	if ready != nil {
		ready()
	}

	var timer <-chan time.Time
	var first time.Time
	for {
		select {
		case <-ctx.Done():
			return nil
		case ev, ok := <-w.Events:
			if !ok {
				return nil
			}
			if ev.Op == fsnotify.Chmod {
				continue
			}
			switch {
			case ev.Name == dir:
				if ev.Has(fsnotify.Remove) || ev.Has(fsnotify.Rename) {
					for _, k := range append(kinds, Settings) {
						pending[k] = true
					}
				}
				if err := attach(ev.Has(fsnotify.Create)); err != nil {
					return err
				}
			case filepath.Dir(ev.Name) == dir:
				name := filepath.Base(ev.Name)
				if slices.Contains(kinds, name) {
					pending[name] = true
					if ev.Has(fsnotify.Create) {
						_ = w.Add(ev.Name)
					}
				} else if strings.HasSuffix(name, ".json") {
					pending[Settings] = true
				}
			default:
				// Only final names: files are written as .tmp-* and renamed.
				if k := filepath.Base(filepath.Dir(ev.Name)); slices.Contains(kinds, k) && strings.HasSuffix(ev.Name, ".json") {
					pending[k] = true
				}
			}
		case _, ok := <-w.Errors:
			if !ok {
				return nil
			}
			// Events were lost (queue overflow): anything may have changed.
			for _, k := range append(kinds, Settings) {
				pending[k] = true
			}
		case <-timer:
			out := make([]string, 0, len(pending))
			for k := range pending {
				out = append(out, k)
			}
			slices.Sort(out)
			clear(pending)
			timer, first = nil, time.Time{}
			changed(out)
			continue
		}
		if len(pending) > 0 {
			if first.IsZero() {
				first = time.Now()
			}
			timer = time.After(max(0, min(quiet, maxWait-time.Since(first))))
		}
	}
}
