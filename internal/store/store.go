// Package store reads and writes the .vergil/ directory of a project.
package store

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Type-Here/vergil/internal/model"
)

const DirName = ".vergil"

// Store is rooted at a project directory.
type Store struct {
	Root string // project root (absolute)
}

func New(root string) (*Store, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	return &Store{Root: abs}, nil
}

func (s *Store) dir(sub string) string { return filepath.Join(s.Root, DirName, sub) }

// FindRoot returns the project root for a directory: the nearest ancestor
// (or the directory itself) holding .vergil/, else the nearest holding .git,
// else the directory. Agents that start in a subfolder still share the
// project's .vergil/ with the IDE.
func FindRoot(start string) string {
	abs, err := filepath.Abs(start)
	if err != nil {
		return start
	}
	for _, marker := range []string{DirName, ".git"} {
		for dir := abs; ; dir = filepath.Dir(dir) {
			if _, err := os.Stat(filepath.Join(dir, marker)); err == nil {
				return dir
			}
			if filepath.Dir(dir) == dir {
				break
			}
		}
	}
	return abs
}

// Expanded reports whether an environment value is usable: set, and not a
// placeholder an agent left unexpanded (e.g. "${CLAUDE_PROJECT_DIR}").
func Expanded(v string) bool {
	return v != "" && !strings.Contains(v, "${")
}

// NewID returns a sortable unique id with the given prefix, e.g. "ann_".
func NewID(prefix string) string {
	var b [5]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("%s%013d%s", prefix, time.Now().UnixMilli(), hex.EncodeToString(b[:]))
}

// Rel converts a path to a project-relative, slash-separated path.
// Paths outside the project are returned cleaned but unchanged.
func (s *Store) Rel(p string) string {
	if !filepath.IsAbs(p) {
		return filepath.ToSlash(filepath.Clean(p))
	}
	r, err := filepath.Rel(s.Root, p)
	if err != nil || strings.HasPrefix(r, "..") {
		return filepath.ToSlash(filepath.Clean(p))
	}
	return filepath.ToSlash(r)
}

// Inside reports whether a path returned by Rel is inside the project.
func Inside(rel string) bool {
	return !strings.HasPrefix(rel, "/") && rel != ".." && !strings.HasPrefix(rel, "../") && !filepath.IsAbs(filepath.FromSlash(rel))
}

// Abs converts a project-relative path to an absolute one.
func (s *Store) Abs(rel string) string {
	if filepath.IsAbs(rel) {
		return rel
	}
	return filepath.Join(s.Root, filepath.FromSlash(rel))
}

func writeJSON(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := rename(tmp.Name(), path); err != nil { // atomic: watchers never see half-written files
		os.Remove(tmp.Name())
		return err
	}
	return nil
}

func readAll[T any](dir string) ([]T, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []T
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := readFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		var v T
		if err := json.Unmarshal(b, &v); err != nil {
			continue // skip corrupt or foreign files instead of failing the whole read
		}
		out = append(out, v)
	}
	return out, nil
}

func (s *Store) SaveAnnotation(a model.Annotation) error {
	return writeJSON(filepath.Join(s.dir("annotations"), a.ID+".json"), a)
}

func (s *Store) SaveEdit(e model.Edit) error {
	return writeJSON(filepath.Join(s.dir("edits"), e.ID+".json"), e)
}

// SavePrompt stores a user request, keyed by its prompt id.
func (s *Store) SavePrompt(p model.Prompt) error {
	if p.ID == "" || strings.ContainsAny(p.ID, `/\`) {
		return fmt.Errorf("invalid prompt id %q", p.ID)
	}
	return writeJSON(filepath.Join(s.dir("prompts"), p.ID+".json"), p)
}

// Prompts returns the recorded user requests, oldest first.
func (s *Store) Prompts() ([]model.Prompt, error) {
	ps, err := readAll[model.Prompt](s.dir("prompts"))
	sort.Slice(ps, func(i, j int) bool { return ps[i].Timestamp.Before(ps[j].Timestamp) })
	return ps, err
}

// Annotations returns all annotations, oldest first.
func (s *Store) Annotations() ([]model.Annotation, error) {
	as, err := readAll[model.Annotation](s.dir("annotations"))
	sort.Slice(as, func(i, j int) bool { return as[i].ID < as[j].ID })
	for i := range as {
		as[i] = as[i].WithPriority()
	}
	return as, err
}

// Edits returns all recorded edits, oldest first.
func (s *Store) Edits() ([]model.Edit, error) {
	es, err := readAll[model.Edit](s.dir("edits"))
	sort.Slice(es, func(i, j int) bool { return es[i].ID < es[j].ID })
	return es, err
}

func (s *Store) Annotation(id string) (model.Annotation, error) {
	var a model.Annotation
	if strings.ContainsAny(id, `/\`) {
		return a, fmt.Errorf("invalid annotation id %q", id)
	}
	b, err := readFile(filepath.Join(s.dir("annotations"), id+".json"))
	if err != nil {
		return a, err
	}
	err = json.Unmarshal(b, &a)
	return a.WithPriority(), err
}

// DeleteAnnotations removes annotations by id and returns how many it
// removed. Ids that do not exist are skipped: another window may have
// removed them first. The code and the recorded edits stay.
func (s *Store) DeleteAnnotations(ids []string) (int, error) {
	n := 0
	for _, id := range ids {
		if id == "" || strings.ContainsAny(id, `/\`) {
			return n, fmt.Errorf("invalid annotation id %q", id)
		}
		err := remove(filepath.Join(s.dir("annotations"), id+".json"))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// ReadState reads a small state file directly under .vergil/.
func (s *Store) ReadState(name string, v any) error {
	b, err := readFile(s.dir(name))
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// WriteState writes a small state file directly under .vergil/.
func (s *Store) WriteState(name string, v any) error { return writeJSON(s.dir(name), v) }

// StateTime returns when a state file was last written.
func (s *Store) StateTime(name string) (time.Time, error) {
	fi, err := os.Stat(s.dir(name))
	if err != nil {
		return time.Time{}, err
	}
	return fi.ModTime(), nil
}

// SetStatus updates the status of one annotation. The feedback is kept only
// when the user asks for changes, who approved and when only while approved.
func (s *Store) SetStatus(id string, st model.Status, feedback, by string) (model.Annotation, error) {
	if !st.Valid() {
		return model.Annotation{}, fmt.Errorf("invalid status %q", st)
	}
	a, err := s.Annotation(id)
	if err != nil {
		return a, err
	}
	if st != model.StatusChanges {
		feedback = ""
	}
	switch {
	case st != model.StatusApproved:
		a.ApprovedAt, a.ApprovedBy = time.Time{}, ""
	case a.Status != model.StatusApproved:
		a.ApprovedAt, a.ApprovedBy = time.Now().UTC(), by
	}
	a.Status, a.Feedback, a.FeedbackSent = st, feedback, false
	return a, s.SaveAnnotation(a)
}

// SaveTrace stores a guided flow.
func (s *Store) SaveTrace(t model.Trace) error {
	return writeJSON(filepath.Join(s.dir("traces"), t.ID+".json"), t)
}

// Traces returns all traces, oldest first.
func (s *Store) Traces() ([]model.Trace, error) {
	ts, err := readAll[model.Trace](s.dir("traces"))
	sort.Slice(ts, func(i, j int) bool { return ts[i].ID < ts[j].ID })
	return ts, err
}

// Trace returns one trace.
func (s *Store) Trace(id string) (model.Trace, error) {
	var t model.Trace
	if strings.ContainsAny(id, `/\`) || id == "" {
		return t, fmt.Errorf("invalid trace id %q", id)
	}
	b, err := readFile(filepath.Join(s.dir("traces"), id+".json"))
	if err != nil {
		return t, err
	}
	err = json.Unmarshal(b, &t)
	return t, err
}

// DeleteTrace removes a trace.
func (s *Store) DeleteTrace(id string) error {
	if strings.ContainsAny(id, `/\`) || id == "" {
		return fmt.Errorf("invalid trace id %q", id)
	}
	return remove(filepath.Join(s.dir("traces"), id+".json"))
}
