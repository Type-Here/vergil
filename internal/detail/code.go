package detail

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Type-Here/vergil/internal/anchor"
	"github.com/Type-Here/vergil/internal/model"
	"github.com/Type-Here/vergil/internal/store"
)

// CodeDetail explains a piece of code that no annotation covers (any
// function the user points at). It is cached by content, model and language.
type CodeDetail struct {
	Symbol      string           `json:"symbol"`
	File        string           `json:"file"`
	Range       model.Range      `json:"range"` // where the code was when explained
	Summary     string           `json:"summary"`
	LineByLine  []model.LineNote `json:"lineByLine"` // relative to Range
	Model       string           `json:"model"`
	Language    string           `json:"language,omitempty"`
	GeneratedAt time.Time        `json:"generatedAt"`
	Cached      bool             `json:"cached"`
}

func (e *Explainer) codeLanguage() string {
	if e.Language != "" {
		return e.Language
	}
	// Follow the language of the latest explanation, if any.
	if anns, err := e.Store.Annotations(); err == nil {
		for i := len(anns) - 1; i >= 0; i-- {
			if anns[i].Language != "" {
				return anns[i].Language
			}
		}
	}
	if l := e.requestLanguage(""); l != "" {
		return l
	}
	return "English"
}

func (e *Explainer) cachePath(code []string, language string) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\n%s\n%s\n", anchor.Hash(code), e.Provider.Name(), language)
	return filepath.Join(e.Store.Root, store.DirName, "details", hex.EncodeToString(h.Sum(nil))[:32]+".json")
}

// ExplainCode explains the block r of a file (lines as the IDE has them).
// Unless regenerate is set, a cached explanation of the same code is reused.
func (e *Explainer) ExplainCode(ctx context.Context, file string, lines []string, r model.Range, symbol string, regenerate bool) (CodeDetail, error) {
	if r.StartLine < 1 || r.EndLine > len(lines) || r.EndLine < r.StartLine {
		return CodeDetail{}, fmt.Errorf("lines %d-%d are outside %s", r.StartLine, r.EndLine, file)
	}
	code := lines[r.StartLine-1 : r.EndLine]
	lang := e.codeLanguage()
	cache := e.cachePath(code, lang)
	if !regenerate {
		if b, err := os.ReadFile(cache); err == nil {
			var d CodeDetail
			if json.Unmarshal(b, &d) == nil {
				d.Cached, d.Range, d.File = true, r, file
				return d, nil
			}
		}
	}

	var b strings.Builder
	sym := symbol
	if sym == "" {
		sym = "(code outside any declaration)"
	}
	fmt.Fprintf(&b, "File: %s\nSymbol: %s\n\nThe code to explain (lines marked with > ), with a few lines of context:\n", file, sym)
	from, to := max(r.StartLine-contextLines, 1), min(r.EndLine+contextLines, len(lines))
	for n := from; n <= to; n++ {
		mark := "  "
		if n >= r.StartLine && n <= r.EndLine {
			mark = "> "
		}
		fmt.Fprintf(&b, "%s%d | %s\n", mark, n, lines[n-1])
	}
	fmt.Fprintf(&b, "\nIn `summary`, say what this code does and why a caller would use it. In `lines`, explain it from line %d to line %d "+
		"in consecutive groups of related lines, using the line numbers above. "+
		"Keep the summary to two sentences and each line note to one or two short sentences; say only what a reader would not see at a glance.\n",
		r.StartLine, r.EndLine)
	system := "You explain code to a developer who is reading it to understand it. " +
		"Be precise and concrete; explain intent, effects and pitfalls, not syntax a developer already knows. " +
		"Do not invent behaviour that the code does not show. Write in " + lang + "."

	raw, err := e.Provider.Generate(ctx, Request{System: system, Prompt: b.String(), Schema: Schema})
	if err != nil {
		return CodeDetail{}, err
	}
	var ans answer
	if err := json.Unmarshal(raw, &ans); err != nil || strings.TrimSpace(ans.Summary) == "" {
		return CodeDetail{}, fmt.Errorf("the detail model gave an unusable answer: %.200s", raw)
	}
	d := CodeDetail{Symbol: symbol, File: file, Range: r, Summary: strings.TrimSpace(ans.Summary), Model: e.Provider.Name(), Language: lang, GeneratedAt: e.Now().UTC()}
	d.LineByLine = relativeNotes(ans, r.StartLine, len(code))
	if err := os.MkdirAll(filepath.Dir(cache), 0o755); err == nil {
		if out, err := json.MarshalIndent(d, "", "  "); err == nil {
			_ = os.WriteFile(cache, append(out, '\n'), 0o644)
		}
	}
	return d, nil
}

// relativeNotes converts the model's file line numbers to block-relative
// notes, dropping the ones outside the block.
func relativeNotes(ans answer, first, n int) []model.LineNote {
	var out []model.LineNote
	for _, note := range ans.Lines {
		s, t := note.Start-first+1, note.End-first+1
		if t < s {
			s, t = t, s
		}
		if t < 1 || s > n || strings.TrimSpace(note.Text) == "" {
			continue
		}
		out = append(out, model.LineNote{Lines: [2]int{max(s, 1), min(t, n)}, Text: strings.TrimSpace(note.Text)})
	}
	return out
}

// Question is a question about some lines of a block.
type Question struct {
	File     string
	Lines    []string    // the file as the IDE has it
	Block    model.Range // the function or annotated block
	Step     model.Range // the lines the question is about
	Symbol   string
	Context  string // the why and the summary, when known
	Question string
}

var answerSchema = json.RawMessage(`{"type":"object","properties":{"answer":{"type":"string"}},"required":["answer"]}`)

// Ask answers a question about some lines of code, in the explanations' language.
func (e *Explainer) Ask(ctx context.Context, q Question) (string, error) {
	if q.Block.StartLine < 1 || q.Block.EndLine > len(q.Lines) || q.Block.EndLine < q.Block.StartLine {
		return "", fmt.Errorf("lines %d-%d are outside %s", q.Block.StartLine, q.Block.EndLine, q.File)
	}
	if strings.TrimSpace(q.Question) == "" {
		return "", fmt.Errorf("the question is empty")
	}
	var b strings.Builder
	fmt.Fprintf(&b, "File: %s\nSymbol: %s\n", q.File, q.Symbol)
	if q.Context != "" {
		fmt.Fprintf(&b, "What is known about this code: %s\n", q.Context)
	}
	fmt.Fprintf(&b, "\nThe code (the lines the question is about are marked with > ):\n")
	for n := q.Block.StartLine; n <= q.Block.EndLine; n++ {
		mark := "  "
		if n >= q.Step.StartLine && n <= q.Step.EndLine {
			mark = "> "
		}
		fmt.Fprintf(&b, "%s%d | %s\n", mark, n, q.Lines[n-1])
	}
	fmt.Fprintf(&b, "\nQuestion about the marked lines: %s\n\nAnswer in `answer`, in at most four sentences. If the code does not show the answer, say so.\n", strings.TrimSpace(q.Question))
	system := "You answer a developer's question about the code they are reviewing. Be precise and concrete, and do not invent behaviour the code does not show. " +
		"Answer in the language of the question; if unsure, write in " + e.codeLanguage() + "."
	raw, err := e.Provider.Generate(ctx, Request{System: system, Prompt: b.String(), Schema: answerSchema})
	if err != nil {
		return "", err
	}
	var ans struct {
		Answer string `json:"answer"`
	}
	if json.Unmarshal(raw, &ans) != nil || strings.TrimSpace(ans.Answer) == "" {
		return "", fmt.Errorf("the detail model gave an unusable answer: %.200s", raw)
	}
	return strings.TrimSpace(ans.Answer), nil
}
