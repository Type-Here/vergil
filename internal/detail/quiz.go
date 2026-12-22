package detail

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"strings"

	"github.com/Type-Here/vergil/internal/anchor"
	"github.com/Type-Here/vergil/internal/model"
)

var quizSchema = json.RawMessage(`{"type":"object","properties":{` +
	`"question":{"type":"string"},` +
	`"choices":{"type":"array","items":{"type":"string"},"minItems":3,"maxItems":4},` +
	`"correct":{"type":"integer","description":"index of the right choice, from 0"},` +
	`"explanation":{"type":"string","description":"why the right choice is right, in two sentences at most"},` +
	`"start":{"type":"integer","description":"first line that shows the answer"},` +
	`"end":{"type":"integer","description":"last line that shows the answer"}},` +
	`"required":["question","choices","correct","explanation","start","end"]}`)

type quizAnswer struct {
	Question    string   `json:"question"`
	Choices     []string `json:"choices"`
	Correct     int      `json:"correct"`
	Explanation string   `json:"explanation"`
	Start       int      `json:"start"`
	End         int      `json:"end"`
}

// Quiz writes a new multiple-choice question about an annotated block,
// different from the ones asked before, saves it and returns the annotation.
func (e *Explainer) Quiz(ctx context.Context, id string) (model.Annotation, error) {
	a, err := e.Store.Annotation(id)
	if err != nil {
		return a, fmt.Errorf("annotation %s: %w", id, err)
	}
	if a.Kind == model.KindRemoved {
		return a, fmt.Errorf("removed code has nothing left to quiz on")
	}
	b, err := os.ReadFile(e.Store.Abs(a.Anchor.File))
	if err != nil {
		return a, err
	}
	text := string(b)
	lines := anchor.Lines(text)
	loc := anchor.Locate(text, a.Anchor)
	if loc.State == anchor.Lost {
		return a, fmt.Errorf("the code of this explanation can no longer be found in %s", a.Anchor.File)
	}
	first, last := loc.Range.StartLine, loc.Range.EndLine
	code := lines[first-1 : last]

	var p strings.Builder
	sym := a.Anchor.Symbol
	if sym == "" {
		sym = "(code outside any declaration)"
	}
	fmt.Fprintf(&p, "File: %s\nSymbol: %s\n", a.Anchor.File, sym)
	if req := e.request(a); req != "" {
		fmt.Fprintf(&p, "What the developer asked for: %s\n", req)
	}
	if a.Why != "" {
		fmt.Fprintf(&p, "Why the author wrote it this way: %s\n", a.Why)
	}
	p.WriteString("\nThe code:\n")
	writeNumbered(&p, code, first, "")
	var asked []string
	for _, q := range a.Quizzes {
		asked = append(asked, "- "+q.Question)
	}
	if len(asked) > 0 {
		p.WriteString("\nAlready asked (ask about something else):\n" + strings.Join(asked, "\n") + "\n")
	}
	fmt.Fprintf(&p, "\nWrite one multiple-choice question that checks whether the developer understood what this code does: "+
		"its behaviour in a concrete case, an edge case, or why it is written this way. Not syntax, not names. "+
		"Give 3 or 4 short choices: one right, the others the mistakes a hasty reader would make. "+
		"In start and end give the lines (%d to %d) that show the answer.\n", first, last)
	system := "You write comprehension questions for a developer who is reviewing code before approving it. " +
		"The right answer must follow from the code shown, never from guesses. Write in " + e.language(a) + "."

	raw, err := e.Provider.Generate(ctx, Request{System: system, Prompt: p.String(), Schema: quizSchema})
	if err != nil {
		return a, err
	}
	var ans quizAnswer
	if err := json.Unmarshal(raw, &ans); err != nil {
		return a, fmt.Errorf("the detail model gave an unusable question: %.200s", raw)
	}
	q, err := e.toQuiz(ans, first, len(code))
	if err != nil {
		return a, fmt.Errorf("the detail model gave an unusable question (%v): %.200s", err, raw)
	}
	q.ContentHash = anchor.Hash(code)
	if cur, err := e.Store.Annotation(id); err == nil { // it may have changed meanwhile
		a = cur
	}
	a.Quizzes = append(a.Quizzes, q)
	return a, e.Store.SaveAnnotation(a)
}

// toQuiz checks the answer and shuffles the choices: models tend to put the
// right one first.
func (e *Explainer) toQuiz(ans quizAnswer, first, n int) (model.Quiz, error) {
	q := model.Quiz{Question: strings.TrimSpace(ans.Question), Explanation: strings.TrimSpace(ans.Explanation), Model: e.Provider.Name(), At: e.Now().UTC()}
	seen := map[string]bool{}
	for _, c := range ans.Choices {
		c = strings.TrimSpace(c)
		if c == "" || seen[c] {
			return q, fmt.Errorf("empty or repeated choice")
		}
		seen[c] = true
		q.Choices = append(q.Choices, c)
	}
	if q.Question == "" || len(q.Choices) < 2 || ans.Correct < 0 || ans.Correct >= len(q.Choices) {
		return q, fmt.Errorf("no question, too few choices or no right one")
	}
	right := q.Choices[ans.Correct]
	rand.Shuffle(len(q.Choices), func(i, j int) { q.Choices[i], q.Choices[j] = q.Choices[j], q.Choices[i] })
	for i, c := range q.Choices {
		if c == right {
			q.Answer = i
		}
	}
	s, end := ans.Start-first+1, ans.End-first+1
	if s >= 1 && s <= end && end <= n {
		q.Lines = [2]int{s, end}
	}
	return q, nil
}

// request is what the user asked the agent for, when it was recorded.
func (e *Explainer) request(a model.Annotation) string {
	if a.PromptID == "" {
		return ""
	}
	ps, _ := e.Store.Prompts()
	for _, p := range ps {
		if p.ID == a.PromptID {
			return p.Text
		}
	}
	return ""
}
