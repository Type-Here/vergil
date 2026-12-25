package detail

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Type-Here/vergil/internal/anchor"
	"github.com/Type-Here/vergil/internal/model"
	"github.com/Type-Here/vergil/internal/store"
	"github.com/Type-Here/vergil/internal/syntax"
)

// Overview explains several pieces of code together: the changes of one
// request, or a file or class. It sits between the line-by-line detail of
// one block and a guided flow.
type Overview struct {
	Kind        string         `json:"kind"`  // OverviewRequest, OverviewFile, OverviewClass
	Title       string         `json:"title"` // the request, the file path or the class name
	File        string         `json:"file,omitempty"`
	Summary     string         `json:"summary"`
	Items       []OverviewItem `json:"items"` // in reading order
	Model       string         `json:"model"`
	Language    string         `json:"language,omitempty"`
	GeneratedAt time.Time      `json:"generatedAt"`
	Cached      bool           `json:"cached"`
}

// OverviewItem is one function, method or type, with its part in the whole.
type OverviewItem struct {
	Symbol       string     `json:"symbol"`
	File         string     `json:"file"`
	Line         int        `json:"line"` // current first line, 0 for removed code
	Role         string     `json:"role"`
	AnnotationID string     `json:"annotationId,omitempty"`
	Kind         model.Kind `json:"kind,omitempty"`
}

const (
	OverviewRequest = "request"
	OverviewFile    = "file"
	OverviewClass   = "class"

	maxPartLines   = 60  // code shown for each block of a request
	maxFileLines   = 400 // code shown for a file or class
	maxFileItems   = 40  // declarations listed for a file
	maxReadingList = 12
)

var overviewSchema = json.RawMessage(`{"type":"object","properties":{` +
	`"summary":{"type":"string","description":"3 to 5 sentences: what the code does as a whole and how the parts fit together"},` +
	`"order":{"type":"array","description":"the parts in the order to read them","items":{"type":"object","properties":{` +
	`"part":{"type":"integer","description":"the number of the part, as listed"},` +
	`"role":{"type":"string","description":"one short sentence: its part in the whole"}},"required":["part","role"]}}},` +
	`"required":["summary","order"]}`)

type overviewAnswer struct {
	Summary string `json:"summary"`
	Order   []struct {
		Part int    `json:"part"`
		Role string `json:"role"`
	} `json:"order"`
}

// part is one numbered piece of code in the prompt.
type part struct {
	item OverviewItem
	head string   // e.g. "src/a.ts · Order.total (added)"
	note string   // the author's why, if any
	code []string // nil: listed without code
	from int      // first line of code in its file (0: removed code)
	name string   // last segment of the symbol, to match calls
}

// RequestOverview explains the changes of a request together. ids are its
// annotations, in the order they were made.
func (e *Explainer) RequestOverview(ctx context.Context, ids []string, regenerate bool) (Overview, error) {
	var parts []part
	var anns []model.Annotation
	texts := map[string][]string{}
	for _, id := range ids {
		a, err := e.Store.Annotation(id)
		if err != nil {
			return Overview{}, fmt.Errorf("annotation %s: %w", id, err)
		}
		anns = append(anns, a)
		p := part{item: OverviewItem{Symbol: a.Anchor.Symbol, File: a.Anchor.File, AnnotationID: a.ID, Kind: a.Kind}, note: a.Why}
		if p.item.Symbol == "" {
			p.item.Symbol = "(top level)"
		}
		p.head = fmt.Sprintf("%s \u00b7 %s (%s)", a.Anchor.File, p.item.Symbol, a.Kind)
		_, p.name = anchor.SplitSymbol(a.Anchor.Symbol)
		if a.Kind == model.KindRemoved {
			p.code = anchor.Lines(a.Anchor.Snippet)
		} else {
			lines, ok := texts[a.Anchor.File]
			if !ok {
				if b, err := os.ReadFile(e.Store.Abs(a.Anchor.File)); err == nil {
					lines = anchor.Lines(string(b))
				}
				texts[a.Anchor.File] = lines
			}
			if loc := anchor.Locate(strings.Join(lines, "\n"), a.Anchor); loc.State != anchor.Lost {
				p.from, p.item.Line = loc.Range.StartLine, loc.Range.StartLine
				p.code = lines[loc.Range.StartLine-1 : loc.Range.EndLine]
			}
		}
		parts = append(parts, p)
	}
	if len(parts) == 0 {
		return Overview{}, fmt.Errorf("this request has no explanations")
	}
	title, lang := "", e.codeLanguage()
	if len(anns) > 0 {
		title = e.request(anns[0])
		if anns[0].Language != "" {
			lang = anns[0].Language
		} else if l := e.requestLanguage(anns[0].PromptID); l != "" && e.Language == "" {
			lang = l
		}
	}

	var b strings.Builder
	if title != "" {
		fmt.Fprintf(&b, "What the developer asked for: %s\n\n", title)
	}
	b.WriteString("The changes made for it, numbered:\n")
	writeParts(&b, parts, maxPartLines)
	writeCalls(&b, parts, texts)
	b.WriteString("\nIn summary, explain what these changes do together, for a developer who will then read each part: " +
		"the behaviour they add or change, and how the parts work together (who calls whom, where the data goes). " +
		"In order, list every part once, in the order to read them: where the behaviour starts first, the helpers after. " +
		"For each, one short sentence on its part in the whole, not a description of its lines.\n")
	ans, cached, at, err := e.overviewAnswer(ctx, b.String(), lang, regenerate)
	if err != nil {
		return Overview{}, err
	}
	o := Overview{Kind: OverviewRequest, Title: title, Summary: strings.TrimSpace(ans.Summary), Model: e.Provider.Name(), Language: lang, GeneratedAt: at, Cached: cached}
	o.Items = order(parts, ans, true)
	return o, nil
}

// FileOverview explains a file, or the class or type around line when it
// has members (line 0: always the whole file). lines are the file's text as
// the IDE has it.
func (e *Explainer) FileOverview(ctx context.Context, file string, lines []string, line int, regenerate bool) (Overview, error) {
	decls := anchor.Outline(file, lines)
	kind, title, scope := OverviewFile, file, model.Range{StartLine: 1, EndLine: len(lines)}
	var members []anchor.OutlineDecl
	if line > 0 {
		// the innermost declaration around line that has members
		for i := len(decls) - 1; i >= 0; i-- {
			d := decls[i]
			if d.Range.StartLine > line || line > d.Range.EndLine {
				continue
			}
			var ms []anchor.OutlineDecl
			for _, c := range decls[i+1:] {
				if c.Range.StartLine >= d.Range.StartLine && c.Range.EndLine <= d.Range.EndLine && c.Depth == d.Depth+1 {
					ms = append(ms, c)
				}
			}
			if len(ms) > 0 {
				kind, title, scope, members = OverviewClass, d.Full(), d.Range, ms
				break
			}
		}
	}
	if kind == OverviewFile {
		// Top-level declarations and their members; a type whose members
		// are listed is not listed itself: its members say more.
		hasMembers := map[string]bool{}
		for _, d := range decls {
			if d.Depth == 1 {
				hasMembers[d.Parent] = true
			}
		}
		for _, d := range decls {
			if (d.Depth == 1 || d.Depth == 0 && !hasMembers[d.Name]) && len(members) < maxFileItems {
				members = append(members, d)
			}
		}
	}
	if len(members) == 0 {
		return Overview{}, fmt.Errorf("no functions or types found in %s", file)
	}
	parts := make([]part, len(members))
	for i, d := range members {
		parts[i] = part{item: OverviewItem{Symbol: d.Full(), File: file, Line: d.Range.StartLine}, from: d.Range.StartLine, name: d.Name,
			head: fmt.Sprintf("%s (lines %d-%d)", d.Full(), d.Range.StartLine, d.Range.EndLine)}
	}

	var b strings.Builder
	if kind == OverviewClass {
		fmt.Fprintf(&b, "File: %s\nThe type to explain: %s\n\nIts members, numbered:\n", file, title)
	} else {
		fmt.Fprintf(&b, "The file to explain: %s\n\nIts declarations, numbered:\n", file)
	}
	writeParts(&b, parts, 0)
	code := lines[scope.StartLine-1 : scope.EndLine]
	b.WriteString("\nThe code:\n")
	if len(code) > maxFileLines {
		b.WriteString(strings.Join(code[:maxFileLines], "\n"))
		fmt.Fprintf(&b, "\n... (%d more lines)\n", len(code)-maxFileLines)
	} else {
		b.WriteString(strings.Join(code, "\n") + "\n")
	}
	for i := range parts { // calls are matched within each part's lines
		d := members[i]
		parts[i].code = lines[d.Range.StartLine-1 : d.Range.EndLine]
	}
	writeCalls(&b, parts, map[string][]string{file: lines})
	what := "this file is for"
	if kind == OverviewClass {
		what = "this type is for"
	}
	fmt.Fprintf(&b, "\nIn summary, explain what %s, its main responsibilities and how its parts work together, "+
		"for a developer about to read it for the first time. "+
		"In order, list the parts worth reading (at most %d, skip the trivial ones), in the order to read them: "+
		"the entry points first, the helpers after. For each, one short sentence on its part in the whole.\n", what, maxReadingList)
	lang := e.codeLanguage()
	ans, cached, at, err := e.overviewAnswer(ctx, b.String(), lang, regenerate)
	if err != nil {
		return Overview{}, err
	}
	o := Overview{Kind: kind, Title: title, File: file, Summary: strings.TrimSpace(ans.Summary), Model: e.Provider.Name(), Language: lang, GeneratedAt: at, Cached: cached}
	o.Items = order(parts, ans, false)
	return o, nil
}

// writeParts lists the numbered parts, with their code when they have some
// and maxLines > 0.
func writeParts(b *strings.Builder, parts []part, maxLines int) {
	for i, p := range parts {
		fmt.Fprintf(b, "\n[%d] %s\n", i+1, p.head)
		if p.note != "" {
			fmt.Fprintf(b, "Why the author wrote it: %s\n", p.note)
		}
		if maxLines == 0 {
			continue
		}
		switch {
		case p.code == nil:
			b.WriteString("(code not found)\n")
		case p.item.Kind == model.KindRemoved:
			b.WriteString("Removed code:\n")
		}
		code := p.code
		if len(code) > maxLines {
			code = code[:maxLines]
		}
		if len(code) > 0 {
			b.WriteString(strings.Join(code, "\n") + "\n")
		}
		if n := len(p.code) - len(code); n > 0 {
			fmt.Fprintf(b, "... (%d more lines)\n", n)
		}
	}
}

// writeCalls lists the calls from one part to another, found by the parser
// in the current code: the model gets the structure from facts, not guesses.
func writeCalls(b *strings.Builder, parts []part, texts map[string][]string) {
	byName := map[string][]int{}
	for i, p := range parts {
		if p.name != "" && p.item.Kind != model.KindRemoved {
			byName[p.name] = append(byName[p.name], i)
		}
	}
	seen := map[[2]int]bool{}
	var calls []string
	for file, lines := range texts {
		o, ok := syntax.Parse(file, strings.Join(lines, "\n"))
		if !ok {
			continue
		}
		for _, c := range o.Calls {
			for i, p := range parts {
				if p.item.File != file || p.from == 0 || c.Line < p.from || c.Line >= p.from+len(p.code) {
					continue
				}
				for _, j := range byName[c.Name] {
					if j != i && !seen[[2]int{i, j}] {
						seen[[2]int{i, j}] = true
						calls = append(calls, fmt.Sprintf("[%d] calls [%d]", i+1, j+1))
					}
				}
			}
		}
	}
	sort.Strings(calls)
	if len(calls) > 0 {
		b.WriteString("\nCalls between the parts (from the parser): " + strings.Join(calls, ", ") + "\n")
	}
}

// order turns the model's reading order into items. Unknown or repeated
// numbers are dropped; with all set, the parts the model left out follow,
// without a role, so nothing of a request goes missing.
func order(parts []part, ans overviewAnswer, all bool) []OverviewItem {
	var out []OverviewItem
	used := map[int]bool{}
	for _, o := range ans.Order {
		i := o.Part - 1
		if i < 0 || i >= len(parts) || used[i] {
			continue
		}
		used[i] = true
		it := parts[i].item
		it.Role = strings.TrimSpace(o.Role)
		out = append(out, it)
	}
	if all {
		for i, p := range parts {
			if !used[i] {
				out = append(out, p.item)
			}
		}
	}
	return out
}

type cachedOverview struct {
	Answer      overviewAnswer `json:"answer"`
	GeneratedAt time.Time      `json:"generatedAt"`
}

// overviewAnswer asks the model, or reuses the answer to the same prompt:
// the prompt holds the code without line numbers, so moving the code does
// not invalidate it, and the items' lines are always computed afresh.
func (e *Explainer) overviewAnswer(ctx context.Context, prompt, language string, regenerate bool) (overviewAnswer, bool, time.Time, error) {
	system := "You explain code to a developer who wants the big picture before reading the details. " +
		"Be concrete: name the behaviour and the data, not generic qualities. Do not invent behaviour that the code does not show. " +
		"Write in " + language + "."
	h := sha256.New()
	fmt.Fprintf(h, "overview\n%s\n%s\n%s\n", e.Provider.Name(), system, prompt)
	cache := filepath.Join(e.Store.Root, store.DirName, "details", "ov_"+hex.EncodeToString(h.Sum(nil))[:32]+".json")
	if !regenerate {
		if b, err := os.ReadFile(cache); err == nil {
			var c cachedOverview
			if json.Unmarshal(b, &c) == nil && c.Answer.Summary != "" {
				return c.Answer, true, c.GeneratedAt, nil
			}
		}
	}
	raw, err := e.Provider.Generate(ctx, Request{System: system, Prompt: prompt, Schema: overviewSchema})
	if err != nil {
		return overviewAnswer{}, false, time.Time{}, err
	}
	var ans overviewAnswer
	if err := json.Unmarshal(raw, &ans); err != nil || strings.TrimSpace(ans.Summary) == "" {
		return ans, false, time.Time{}, fmt.Errorf("the detail model gave an unusable overview: %.200s", raw)
	}
	c := cachedOverview{Answer: ans, GeneratedAt: e.Now().UTC()}
	if b, err := json.Marshal(c); err == nil {
		os.MkdirAll(filepath.Dir(cache), 0o755)
		os.WriteFile(cache, b, 0o644)
	}
	return ans, false, c.GeneratedAt, nil
}
