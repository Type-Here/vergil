package trace

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Type-Here/vergil/internal/anchor"
	"github.com/Type-Here/vergil/internal/model"
	"github.com/Type-Here/vergil/internal/store"
)

// Tour is a CodeTour file (https://aka.ms/codetour-schema), reduced to the
// fields vergil reads and writes.
type Tour struct {
	Schema      string     `json:"$schema,omitempty"`
	Title       string     `json:"title"`
	Description string     `json:"description,omitempty"`
	Steps       []TourStep `json:"steps"`
}

type TourStep struct {
	File        string `json:"file,omitempty"`
	Line        int    `json:"line,omitempty"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description"`
}

const tourSchema = "https://aka.ms/codetour-schema"

// ToTour converts a path through the trace (step ids, in order) to a
// linear tour. The condition that led to each step heads its description.
func ToTour(r Resolved, path []string) Tour {
	tour := Tour{Schema: tourSchema, Title: r.Title, Description: r.Query}
	byID := map[string]ResolvedStep{}
	for _, st := range r.Steps {
		byID[st.ID] = st
	}
	for i, id := range path {
		st, ok := byID[id]
		if !ok {
			continue
		}
		desc := st.Text
		if i > 0 {
			if prev, ok := byID[path[i-1]]; ok {
				for _, n := range prev.Next {
					if n.To == id && n.Condition != "" {
						desc = withCondition(n.Condition, desc)
					}
				}
			}
		}
		tour.Steps = append(tour.Steps, TourStep{File: st.Anchor.File, Line: st.Range.StartLine, Title: st.Anchor.Symbol, Description: desc})
	}
	return tour
}

func withCondition(condition, text string) string {
	return "_" + condition + "_\n\n" + text
}

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

// Slug turns a title into a file name.
func Slug(title string) string {
	s := strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(title), "-"), "-")
	if s == "" {
		s = "flow"
	}
	return s
}

// Export writes the tour to <root>/.tours/<slug>.tour and returns its path
// relative to the project root.
func Export(s *store.Store, r Resolved, path []string) (string, error) {
	if len(path) == 0 {
		path = DefaultPath(r.Trace)
	}
	tour := ToTour(r, path)
	rel := ".tours/" + Slug(r.Title) + ".tour"
	b, err := json.MarshalIndent(tour, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Join(s.Root, ".tours"), 0o755); err != nil {
		return "", err
	}
	return rel, os.WriteFile(s.Abs(rel), append(b, '\n'), 0o644)
}

// Import reads a CodeTour file and turns it into a linear trace: each step
// is anchored to the declaration that contains its line. It does not save
// the trace. A tour that is already among the saved flows gives no second
// copy: one exported from a flow returns that flow (existing is true), one
// imported before returns a fresh reading under the same id.
func Import(s *store.Store, tourPath string, now time.Time) (t model.Trace, existing bool, err error) {
	t, tour, err := readTour(s, tourPath, now)
	if err != nil {
		return model.Trace{}, false, err
	}
	saved, err := s.Traces()
	if err != nil {
		return model.Trace{}, false, err
	}
	for _, o := range saved {
		if o.Source != "codetour" && comesFrom(tour, o) {
			return o, true, nil
		}
	}
	for _, o := range saved {
		if o.Source == "codetour" && (o.TourFile == t.TourFile || o.TourFile == "" && comesFrom(tour, o)) {
			t.ID, t.CreatedAt = o.ID, o.CreatedAt
			break
		}
	}
	return t, false, nil
}

// comesFrom reports whether the tour is an unedited export of a path
// through the trace. Lines are ignored: they move with the code.
func comesFrom(tour Tour, t model.Trace) bool {
	if tour.Title != t.Title || tour.Description != t.Query || len(tour.Steps) == 0 {
		return false
	}
	conditions := map[string]bool{}
	for _, st := range t.Steps {
		for _, n := range st.Next {
			conditions[strings.TrimSpace(withCondition(n.Condition, ""))] = true
		}
	}
	for _, ts := range tour.Steps {
		if !slices.ContainsFunc(t.Steps, func(st model.TraceStep) bool {
			if st.Anchor.File != ts.File {
				return false
			}
			// Several conditions head the text when branches meet again.
			head, ok := strings.CutSuffix(strings.TrimSpace(ts.Description), strings.TrimSpace(st.Text))
			if !ok {
				return false
			}
			for _, c := range strings.Split(strings.TrimSpace(head), "\n\n") {
				if c != "" && !conditions[c] {
					return false
				}
			}
			return true
		}) {
			return false
		}
	}
	return true
}

func readTour(s *store.Store, tourPath string, now time.Time) (model.Trace, Tour, error) {
	b, err := os.ReadFile(s.Abs(s.Rel(tourPath)))
	if err != nil {
		return model.Trace{}, Tour{}, err
	}
	var tour Tour
	if err := json.Unmarshal(b, &tour); err != nil {
		return model.Trace{}, Tour{}, fmt.Errorf("%s is not a CodeTour file: %v", tourPath, err)
	}
	t := model.Trace{ID: store.NewID("trc_"), Title: tour.Title, Query: tour.Description, CreatedAt: now.UTC(), Source: "codetour", TourFile: s.Rel(tourPath)}
	if t.Title == "" {
		t.Title = strings.TrimSuffix(filepath.Base(tourPath), filepath.Ext(tourPath))
	}
	files := map[string][]string{}
	for _, ts := range tour.Steps {
		if ts.File == "" || ts.Line < 1 {
			continue // content-only steps have no code to show
		}
		rel := s.Rel(ts.File)
		lines, ok := files[rel]
		if !ok {
			if b, err := os.ReadFile(s.Abs(rel)); err == nil {
				lines = anchor.Lines(string(b))
			}
			files[rel] = lines
		}
		st := model.TraceStep{ID: fmt.Sprintf("s%d", len(t.Steps)+1), Text: strings.TrimSpace(ts.Description),
			Anchor: model.Anchor{File: rel, Symbol: ts.Title, Range: model.Range{StartLine: ts.Line, EndLine: ts.Line}}}
		if lines != nil && ts.Line <= len(lines) {
			st.Verified = true
			if d, ok := anchor.Enclosing(rel, lines, ts.Line); ok {
				st.Anchor.Range, st.Anchor.Symbol = d.Range, d.Name
			}
			anchor.Fill(&st.Anchor, strings.Join(lines, "\n"))
		}
		if n := len(t.Steps); n > 0 {
			t.Steps[n-1].Next = []model.TraceNext{{To: st.ID}}
		}
		t.Steps = append(t.Steps, st)
	}
	if len(t.Steps) == 0 {
		return model.Trace{}, Tour{}, fmt.Errorf("%s has no steps with a file and a line", tourPath)
	}
	t.Entry = t.Steps[0].ID
	return t, tour, nil
}
