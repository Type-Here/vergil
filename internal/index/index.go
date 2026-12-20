// Package index keeps an outline (declarations and calls) of every source
// file of the project that has a bundled grammar, and answers "what does
// this block call" and "who calls it" for the IDE's Go to links.
//
// Files come from `git ls-files` (tracked and untracked, not ignored), or
// from a directory walk that skips dependency and build folders. Only files
// whose size or modification time changed are parsed again.
package index

import (
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Type-Here/vergil/internal/anchor"
	"github.com/Type-Here/vergil/internal/model"
	"github.com/Type-Here/vergil/internal/syntax"
)

const (
	maxFiles     = 20000
	maxFileBytes = 1 << 20
	rescanEvery  = 3 * time.Second
	maxRelated   = 6
	// A name declared more often than this is too ambiguous for "called by".
	maxSameName = 3
)

var skipDirs = map[string]bool{
	".git": true, ".vergil": true, "node_modules": true, "vendor": true, "dist": true, "build": true,
	"target": true, "out": true, "bin": true, "obj": true, "__pycache__": true, ".venv": true, "venv": true,
}

type entry struct {
	mod  time.Time
	size int64
	o    syntax.Outline
}

// Index is safe for concurrent use.
type Index struct {
	root     string
	mu       sync.Mutex
	files    map[string]*entry
	lastScan time.Time
	now      func() time.Time
}

func New(root string) *Index {
	return &Index{root: root, files: map[string]*entry{}, now: time.Now}
}

func (x *Index) list() []string {
	var out []string
	if b, err := exec.Command("git", "-C", x.root, "ls-files", "-co", "--exclude-standard", "-z").Output(); err == nil {
		for _, p := range strings.Split(string(b), "\x00") {
			if p != "" && syntax.Supported(p) && !strings.HasPrefix(p, ".vergil/") {
				out = append(out, filepath.ToSlash(p))
			}
			if len(out) >= maxFiles {
				break
			}
		}
		return out
	}
	filepath.WalkDir(x.root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p != x.root && (skipDirs[d.Name()] || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if len(out) >= maxFiles {
			return filepath.SkipAll
		}
		if syntax.Supported(p) {
			rel, _ := filepath.Rel(x.root, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	return out
}

// refresh reparses changed files; callers hold x.mu.
func (x *Index) refresh() {
	if x.now().Sub(x.lastScan) < rescanEvery {
		return
	}
	x.lastScan = x.now()
	seen := map[string]bool{}
	for _, rel := range x.list() {
		seen[rel] = true
		info, err := os.Stat(filepath.Join(x.root, filepath.FromSlash(rel)))
		if err != nil || info.Size() > maxFileBytes {
			delete(x.files, rel)
			continue
		}
		if e := x.files[rel]; e != nil && e.mod.Equal(info.ModTime()) && e.size == info.Size() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(x.root, filepath.FromSlash(rel)))
		if err != nil {
			continue
		}
		if o, ok := syntax.Parse(rel, string(b)); ok {
			x.files[rel] = &entry{mod: info.ModTime(), size: info.Size(), o: o}
		}
	}
	for rel := range x.files {
		if !seen[rel] {
			delete(x.files, rel)
		}
	}
}

type found struct {
	file string
	decl syntax.Decl
}

// Related returns what the block calls and who calls it. file and text are
// the file as the IDE has it (possibly unsaved); block is where the
// annotated code is now and symbol its name.
func (x *Index) Related(file, text string, block model.Range, symbol string) []model.Related {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.refresh()

	cur, ok := syntax.Parse(file, text)
	if !ok {
		return nil
	}
	decls := map[string][]found{} // name -> declarations, current file from text
	for rel, e := range x.files {
		if rel == file {
			continue
		}
		for _, d := range e.o.Decls {
			decls[d.Name] = append(decls[d.Name], found{rel, d})
		}
	}
	for _, d := range cur.Decls {
		decls[d.Name] = append(decls[d.Name], found{file, d})
	}
	_, own := anchor.SplitSymbol(symbol)

	var out []model.Related
	seen := map[string]bool{}
	for _, c := range cur.Calls {
		if c.Line < block.StartLine || c.Line > block.EndLine || c.Name == own || seen[c.Name] {
			continue
		}
		seen[c.Name] = true
		cands := decls[c.Name]
		if len(cands) == 0 {
			continue // a library or built-in function: nothing to go to
		}
		best := cands[0]
		for _, f := range cands {
			if f.file == file { // the same file wins
				best = f
				break
			}
		}
		out = append(out, model.Related{Symbol: best.decl.Qualified(), File: best.file, Line: best.decl.Range.StartLine, Relation: "calls"})
		if len(out) >= maxRelated {
			break
		}
	}

	if own == "" || len(decls[own]) > maxSameName {
		return out
	}
	callers := 0
	add := func(rel string, c syntax.Call) {
		key := rel + "#" + c.Caller
		if seen[key] || callers >= maxRelated {
			return
		}
		seen[key] = true
		callers++
		name := c.Caller
		if name == "" {
			name = filepath.Base(rel)
		}
		out = append(out, model.Related{Symbol: name, File: rel, Line: c.Line, Relation: "called-by"})
	}
	for _, c := range cur.Calls {
		if c.Name == own && (c.Line < block.StartLine || c.Line > block.EndLine) {
			add(file, c)
		}
	}
	for _, rel := range x.sortedFiles() {
		if rel == file {
			continue
		}
		for _, c := range x.files[rel].o.Calls {
			if c.Name == own {
				add(rel, c)
			}
		}
	}
	return out
}

func (x *Index) sortedFiles() []string {
	out := make([]string, 0, len(x.files))
	for rel := range x.files {
		out = append(out, rel)
	}
	sort.Strings(out)
	return out
}
