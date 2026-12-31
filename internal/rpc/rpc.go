// Package rpc implements "vergil serve": newline-delimited JSON-RPC 2.0 over
// stdio, used by the IDE frontends.
//
// Methods:
//
//	annotations/list      {}                    -> Annotation[]
//	anchors/resolve       {file, text}          -> Resolved[] (annotations of file, located in text)
//	annotations/setStatus {id, status}          -> Annotation
//	history/at            {file, text, line}    -> History (every explanation about that line, newest first)
//	annotations/setStatus {ids, status}         -> Annotation[] (those that still exist)
//	watch/start           {}                    -> true, then a notification for every change of .vergil/:
//	                                               vergil/changed {kinds} (see package watch)
package rpc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/Type-Here/vergil/internal/anchor"
	"github.com/Type-Here/vergil/internal/config"
	"github.com/Type-Here/vergil/internal/detail"
	"github.com/Type-Here/vergil/internal/history"
	"github.com/Type-Here/vergil/internal/index"
	"github.com/Type-Here/vergil/internal/model"
	"github.com/Type-Here/vergil/internal/setup"
	"github.com/Type-Here/vergil/internal/step"
	"github.com/Type-Here/vergil/internal/store"
	"github.com/Type-Here/vergil/internal/trace"
	"github.com/Type-Here/vergil/internal/watch"
)

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type notification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

// Changed is the argument of vergil/changed.
type Changed struct {
	Kinds []string `json:"kinds"`
}

const (
	codeParse          = -32700
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeInternal       = -32603
)

// Resolved is where an annotation is in the given text.
type Resolved struct {
	ID    string       `json:"id"`
	Range model.Range  `json:"range"`
	State anchor.State `json:"state"`
	// DetailStale: the on-demand detail explains a different version of the block.
	DetailStale bool `json:"detailStale,omitempty"`
	// QuizStale: the newest question is about a different version of the block.
	QuizStale bool `json:"quizStale,omitempty"`
}

type Handler struct {
	Store   *store.Store
	Version string
	// NewProvider builds the detail model; nil means detail.NewProvider.
	NewProvider func(config.Detail) (detail.Provider, error)

	indexOnce sync.Once
	index     *index.Index

	watchOnce sync.Once
	watchErr  error
	// startWatch is set by Serve, which knows where notifications go.
	startWatch func() error
}

func (h *Handler) projectIndex() *index.Index {
	h.indexOnce.Do(func() { h.index = index.New(h.Store.Root) })
	return h.index
}

// slow methods run in their own goroutine so they do not hold up the others.
var slow = map[string]bool{"annotations/detail": true, "annotations/quiz": true, "setup/testDetail": true, "annotations/related": true, "symbols/explain": true, "lines/ask": true, "overview/request": true, "overview/file": true}

// DetailCheck is the answer of setup/testDetail.
type DetailCheck struct {
	OK     bool   `json:"ok"`
	Model  string `json:"model,omitempty"`
	Millis int64  `json:"millis"`
	Error  string `json:"error,omitempty"`
}

func (h *Handler) testDetail() DetailCheck {
	start := time.Now()
	done := func(c DetailCheck) DetailCheck {
		c.Millis = time.Since(start).Milliseconds()
		return c
	}
	cfg, err := config.Load(h.Store.Root)
	if err != nil {
		return done(DetailCheck{Error: err.Error()})
	}
	newProvider := h.NewProvider
	if newProvider == nil {
		newProvider = detail.NewProvider
	}
	p, err := newProvider(cfg.Detail)
	if err != nil {
		return done(DetailCheck{Error: err.Error()})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := detail.Check(ctx, p); err != nil {
		return done(DetailCheck{Model: p.Name(), Error: err.Error()})
	}
	return done(DetailCheck{OK: true, Model: p.Name()})
}

const detailTimeout = 3 * time.Minute

// explainer builds the detail generator from the current configuration.
func (h *Handler) explainer() (*detail.Explainer, error) {
	cfg, err := config.Load(h.Store.Root) // read on every call: edits apply without a restart
	if err != nil {
		return nil, err
	}
	newProvider := h.NewProvider
	if newProvider == nil {
		newProvider = detail.NewProvider
	}
	p, err := newProvider(cfg.Detail)
	if err != nil {
		return nil, err
	}
	return &detail.Explainer{Store: h.Store, Provider: p, Language: cfg.Language, Now: time.Now}, nil
}

type explainSymbolParams struct {
	File       string `json:"file"`
	Text       string `json:"text"`
	Line       int    `json:"line"`
	Regenerate bool   `json:"regenerate"`
}

// explainSymbol explains the declaration that contains a line.
func (h *Handler) explainSymbol(p explainSymbolParams) (detail.CodeDetail, error) {
	rel := h.Store.Rel(p.File)
	lines := anchor.Lines(p.Text)
	d, ok := anchor.Enclosing(rel, lines, p.Line)
	if !ok {
		return detail.CodeDetail{}, fmt.Errorf("no function or type contains line %d", p.Line)
	}
	e, err := h.explainer()
	if err != nil {
		return detail.CodeDetail{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), detailTimeout)
	defer cancel()
	return e.ExplainCode(ctx, rel, lines, d.Range, d.Name, p.Regenerate)
}

type askParams struct {
	ID       string      `json:"id,omitempty"` // annotation to store the answer in, if any
	File     string      `json:"file"`
	Text     string      `json:"text"`
	Block    model.Range `json:"block"`
	Step     model.Range `json:"step"`
	Symbol   string      `json:"symbol"`
	Question string      `json:"question"`
}

// ask answers a question about some lines; with an annotation id the
// question and answer are stored in it.
func (h *Handler) ask(p askParams) (model.QA, error) {
	e, err := h.explainer()
	if err != nil {
		return model.QA{}, err
	}
	q := detail.Question{File: h.Store.Rel(p.File), Lines: anchor.Lines(p.Text), Block: p.Block, Step: p.Step, Symbol: p.Symbol, Question: p.Question}
	var a model.Annotation
	if p.ID != "" {
		if a, err = h.Store.Annotation(p.ID); err != nil {
			return model.QA{}, err
		}
		q.Context = strings.TrimSpace(strings.Join([]string{a.Why, a.Summary}, " "))
	}
	ctx, cancel := context.WithTimeout(context.Background(), detailTimeout)
	defer cancel()
	answer, err := e.Ask(ctx, q)
	if err != nil {
		return model.QA{}, err
	}
	qa := model.QA{
		Lines:    [2]int{p.Step.StartLine - p.Block.StartLine + 1, p.Step.EndLine - p.Block.StartLine + 1},
		Question: strings.TrimSpace(p.Question), Answer: answer, Model: e.Provider.Name(), At: time.Now().UTC(),
	}
	if p.ID != "" {
		if cur, err := h.Store.Annotation(p.ID); err == nil { // re-read: it may have changed meanwhile
			a = cur
		}
		a.QA = append(a.QA, qa)
		if err := h.Store.SaveAnnotation(a); err != nil {
			return qa, err
		}
	}
	return qa, nil
}

// TraceSummary is one entry of traces/list.
type TraceSummary struct {
	ID         string    `json:"id"`
	Title      string    `json:"title"`
	Query      string    `json:"query,omitempty"`
	CreatedAt  time.Time `json:"createdAt"`
	Source     string    `json:"source"`
	Steps      int       `json:"steps"`
	Branches   int       `json:"branches"`
	Unverified int       `json:"unverified"`
	// Existing: traces/import found the tour among the saved flows.
	Existing bool `json:"existing,omitempty"`
}

func summarize(t model.Trace) TraceSummary {
	out := TraceSummary{ID: t.ID, Title: t.Title, Query: t.Query, CreatedAt: t.CreatedAt, Source: t.Source, Steps: len(t.Steps)}
	for _, st := range t.Steps {
		if len(st.Next) > 1 {
			out.Branches++
		}
		if !st.Verified {
			out.Unverified++
		}
	}
	return out
}

// StepMode is the answer of step/get and the argument of step/set.
type StepMode struct {
	Enabled bool `json:"enabled"`
}

type traceParams struct {
	ID   string   `json:"id"`
	Path []string `json:"path,omitempty"` // traces/export: the steps followed, in order
	File string   `json:"file,omitempty"` // traces/import: the .tour file
}

func (h *Handler) traces(method string, params json.RawMessage) (any, error) {
	var p traceParams
	if len(params) > 0 && json.Unmarshal(params, &p) != nil {
		return nil, errInvalidParams
	}
	switch method {
	case "traces/list":
		ts, err := h.Store.Traces()
		out := []TraceSummary{}
		for i := len(ts) - 1; i >= 0; i-- { // newest first
			out = append(out, summarize(ts[i]))
		}
		return out, err
	case "traces/import":
		if p.File == "" {
			return nil, errInvalidParams
		}
		t, existing, err := trace.Import(h.Store, p.File, time.Now())
		if err != nil {
			return nil, err
		}
		out := summarize(t)
		if out.Existing = existing; existing {
			return out, nil
		}
		return out, h.Store.SaveTrace(t)
	}
	if p.ID == "" {
		return nil, errInvalidParams
	}
	t, err := h.Store.Trace(p.ID)
	if err != nil {
		return nil, err
	}
	switch method {
	case "traces/get":
		return trace.Resolve(h.Store, t), nil
	case "traces/delete":
		return true, h.Store.DeleteTrace(p.ID)
	case "traces/export":
		rel, err := trace.Export(h.Store, trace.Resolve(h.Store, t), p.Path)
		return map[string]string{"path": rel}, err
	}
	return nil, errMethodNotFound{method}
}

func (h *Handler) explain(id string) (model.Annotation, error) {
	cfg, err := config.Load(h.Store.Root) // read on every call: edits apply without a restart
	if err != nil {
		return model.Annotation{}, err
	}
	newProvider := h.NewProvider
	if newProvider == nil {
		newProvider = detail.NewProvider
	}
	p, err := newProvider(cfg.Detail)
	if err != nil {
		return model.Annotation{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), detailTimeout)
	defer cancel()
	e := &detail.Explainer{Store: h.Store, Provider: p, Language: cfg.Language, Now: time.Now}
	return e.Explain(ctx, id)
}

type resolveParams struct {
	File string `json:"file"`
	Text string `json:"text"`
}

type statusParams struct {
	ID       string       `json:"id"`
	IDs      []string     `json:"ids"` // instead of id: all of them, no feedback
	Status   model.Status `json:"status"`
	Feedback string       `json:"feedback"` // with status "changes"
}

// History is the answer of history/at.
type History struct {
	File    string         `json:"file"`
	Line    int            `json:"line"`
	Symbol  string         `json:"symbol,omitempty"` // innermost declaration at the line
	Entries []HistoryEntry `json:"entries"`
}

type HistoryEntry struct {
	history.Entry
	Request string `json:"request,omitempty"` // what the user had asked, when known here
}

func (h *Handler) historyAt(file, text string, line int) (any, error) {
	as, err := h.Store.Annotations()
	if err != nil {
		return nil, err
	}
	prompts, _ := h.Store.Prompts() // only titles: the history is useful without them
	rel := h.Store.Rel(file)
	f := history.New(rel, text, as)
	out := History{File: rel, Line: line, Symbol: f.Symbol(line), Entries: []HistoryEntry{}}
	for _, e := range f.At(line) {
		out.Entries = append(out.Entries, HistoryEntry{e, history.Request(prompts, e.Annotation.PromptID)})
	}
	return out, nil
}

func (h *Handler) setStatus(p statusParams) (any, error) {
	by := ""
	if p.Status == model.StatusApproved {
		by = gitUser(h.Store.Root)
	}
	if p.ID != "" {
		a, err := h.Store.SetStatus(p.ID, p.Status, strings.TrimSpace(p.Feedback), by)
		return a, err
	}
	out := []model.Annotation{}
	for _, id := range p.IDs {
		a, err := h.Store.SetStatus(id, p.Status, "", by)
		if errors.Is(err, fs.ErrNotExist) {
			continue // removed meanwhile, e.g. from another window
		}
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}

// gitUser is the name the user signs commits with, "" when git has none.
func gitUser(root string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "-C", root, "config", "user.name").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

var errInvalidParams = errors.New("invalid params")

func (h *Handler) call(method string, params json.RawMessage) (any, error) {
	switch method {
	case "annotations/list":
		as, err := h.Store.Annotations()
		if as == nil {
			as = []model.Annotation{}
		}
		return as, err
	case "anchors/resolve":
		var p resolveParams
		if json.Unmarshal(params, &p) != nil || p.File == "" {
			return nil, errInvalidParams
		}
		rel := h.Store.Rel(p.File)
		as, err := h.Store.Annotations()
		if err != nil {
			return nil, err
		}
		out := []Resolved{}
		for _, a := range as {
			if a.Anchor.File == rel {
				r := anchor.Locate(p.Text, a.Anchor)
				res := Resolved{ID: a.ID, Range: r.Range, State: r.State}
				if a.Detail != nil && a.Kind != model.KindRemoved && r.State != anchor.Lost {
					lines := anchor.Lines(p.Text)
					if r.Range.EndLine <= len(lines) {
						res.DetailStale = anchor.Hash(lines[r.Range.StartLine-1:r.Range.EndLine]) != a.Detail.ContentHash
					}
				}
				if n := len(a.Quizzes); n > 0 && r.State != anchor.Lost {
					lines := anchor.Lines(p.Text)
					if r.Range.EndLine <= len(lines) {
						res.QuizStale = anchor.Hash(lines[r.Range.StartLine-1:r.Range.EndLine]) != a.Quizzes[n-1].ContentHash
					}
				}
				out = append(out, res)
			}
		}
		return out, nil
	case "history/at":
		var p struct {
			File string `json:"file"`
			Text string `json:"text"`
			Line int    `json:"line"`
		}
		if json.Unmarshal(params, &p) != nil || p.File == "" || p.Line < 1 {
			return nil, errInvalidParams
		}
		return h.historyAt(p.File, p.Text, p.Line)
	case "annotations/related":
		// What each annotated block of a file calls and who calls it, for the
		// IDE's Go to links. The first call indexes the project.
		var p resolveParams
		if json.Unmarshal(params, &p) != nil || p.File == "" {
			return nil, errInvalidParams
		}
		rel := h.Store.Rel(p.File)
		as, err := h.Store.Annotations()
		if err != nil {
			return nil, err
		}
		out := map[string][]model.Related{}
		for _, a := range as {
			if a.Anchor.File != rel || a.Kind == model.KindRemoved {
				continue
			}
			r := anchor.Locate(p.Text, a.Anchor)
			if r.State == anchor.Lost {
				continue
			}
			if rs := h.projectIndex().Related(rel, p.Text, r.Range, a.Anchor.Symbol); len(rs) > 0 {
				out[a.ID] = rs
			}
		}
		return out, nil
	case "symbols/explain":
		var p explainSymbolParams
		if json.Unmarshal(params, &p) != nil || p.File == "" || p.Line < 1 {
			return nil, errInvalidParams
		}
		return h.explainSymbol(p)
	case "overview/request":
		var p struct {
			IDs        []string `json:"ids"`
			Regenerate bool     `json:"regenerate"`
		}
		if json.Unmarshal(params, &p) != nil || len(p.IDs) == 0 {
			return nil, errInvalidParams
		}
		e, err := h.explainer()
		if err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), detailTimeout)
		defer cancel()
		return e.RequestOverview(ctx, p.IDs, p.Regenerate)
	case "overview/file":
		var p struct {
			File       string `json:"file"`
			Text       string `json:"text"`
			Line       int    `json:"line"` // 0: the whole file; else the class around it, if any
			Regenerate bool   `json:"regenerate"`
		}
		if json.Unmarshal(params, &p) != nil || p.File == "" || p.Line < 0 {
			return nil, errInvalidParams
		}
		e, err := h.explainer()
		if err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), detailTimeout)
		defer cancel()
		return e.FileOverview(ctx, h.Store.Rel(p.File), anchor.Lines(p.Text), p.Line, p.Regenerate)
	case "lines/ask":
		var p askParams
		if json.Unmarshal(params, &p) != nil || p.File == "" || p.Question == "" {
			return nil, errInvalidParams
		}
		return h.ask(p)
	case "traces/list", "traces/get", "traces/delete", "traces/export", "traces/import":
		return h.traces(method, params)
	case "setup/status":
		return setup.Read(h.Store.Root, h.Version, setup.DefaultEnv()), nil
	case "setup/testDetail":
		return h.testDetail(), nil
	case "prompts/list":
		ps, err := h.Store.Prompts()
		if ps == nil {
			ps = []model.Prompt{}
		}
		return ps, err
	case "annotations/delete":
		var p struct {
			IDs []string `json:"ids"`
		}
		if json.Unmarshal(params, &p) != nil || len(p.IDs) == 0 {
			return nil, errInvalidParams
		}
		n, err := h.Store.DeleteAnnotations(p.IDs)
		return map[string]int{"deleted": n}, err
	case "annotations/detail":
		var p struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(params, &p) != nil || p.ID == "" {
			return nil, errInvalidParams
		}
		return h.explain(p.ID)
	case "annotations/quiz":
		var p struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(params, &p) != nil || p.ID == "" {
			return nil, errInvalidParams
		}
		e, err := h.explainer()
		if err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), detailTimeout)
		defer cancel()
		return e.Quiz(ctx, p.ID)
	case "annotations/answerQuiz":
		var p struct {
			ID     string `json:"id"`
			Index  int    `json:"index"`
			Choice int    `json:"choice"`
		}
		if json.Unmarshal(params, &p) != nil || p.ID == "" {
			return nil, errInvalidParams
		}
		a, err := h.Store.Annotation(p.ID)
		if err != nil {
			return nil, err
		}
		if p.Index < 0 || p.Index >= len(a.Quizzes) || p.Choice < 0 || p.Choice >= len(a.Quizzes[p.Index].Choices) {
			return nil, errInvalidParams
		}
		if a.Quizzes[p.Index].Chosen == nil { // the first answer counts
			a.Quizzes[p.Index].Chosen = &p.Choice
			err = h.Store.SaveAnnotation(a)
		}
		return a, err
	case "annotations/setStatus":
		var p statusParams
		if json.Unmarshal(params, &p) != nil || (p.ID == "") == (len(p.IDs) == 0) || !p.Status.Valid() {
			return nil, errInvalidParams
		}
		if p.Status == model.StatusChanges && (strings.TrimSpace(p.Feedback) == "" || p.ID == "") {
			return nil, errInvalidParams
		}
		return h.setStatus(p)
	case "watch/start":
		if h.startWatch == nil {
			return nil, errors.New("watching needs a running server")
		}
		h.watchOnce.Do(func() { h.watchErr = h.startWatch() })
		return h.watchErr == nil, h.watchErr
	case "step/get":
		return StepMode{step.Enabled(h.Store)}, nil
	case "step/set":
		var p StepMode
		if json.Unmarshal(params, &p) != nil {
			return nil, errInvalidParams
		}
		return p, step.Set(h.Store, p.Enabled)
	case "whysToAgent/set":
		var p struct {
			Enabled bool `json:"enabled"`
		}
		if json.Unmarshal(params, &p) != nil {
			return nil, errInvalidParams
		}
		value := "off" // written out: it must win over the user file
		if p.Enabled {
			value = "on"
		}
		return p, config.SetProject(h.Store.Root, "whysToAgent", value)
	case "explanations/set":
		var p struct {
			Level string `json:"level"`
		}
		if json.Unmarshal(params, &p) != nil {
			return nil, errInvalidParams
		}
		switch p.Level {
		case config.ExplainAlways, config.ExplainEssential, config.ExplainOff:
		default:
			return nil, errInvalidParams
		}
		return p, config.SetProject(h.Store.Root, "explanations", p.Level)
	}
	return nil, errMethodNotFound{method}
}

type errMethodNotFound struct{ method string }

func (e errMethodNotFound) Error() string { return "method not found: " + e.method }

// Serve processes requests from r until EOF, writing responses to w.
func (h *Handler) Serve(r io.Reader, w io.Writer) error {
	in := bufio.NewReaderSize(r, 1<<20)
	var mu sync.Mutex
	enc := json.NewEncoder(w)
	send := func(v any) {
		mu.Lock()
		defer mu.Unlock()
		_ = enc.Encode(v)
	}
	write := func(resp response) { send(resp) }
	var wg sync.WaitGroup
	defer wg.Wait() // answer in-flight slow requests before returning
	ctx, stop := context.WithCancel(context.Background())
	defer stop() // before the wait: the watcher ends with the input
	h.startWatch = func() error {
		started := make(chan error, 2) // ready, then the end
		wg.Add(1)
		go func() {
			defer wg.Done()
			started <- watch.Run(ctx, h.Store.Root, func() { started <- nil }, func(kinds []string) {
				send(notification{"2.0", "vergil/changed", Changed{kinds}})
			})
		}()
		return <-started
	}
	for {
		line, err := in.ReadBytes('\n')
		if len(line) > 1 {
			var m struct {
				Method string `json:"method"`
			}
			if json.Unmarshal(line, &m) == nil && slow[m.Method] {
				wg.Add(1)
				go func() {
					defer wg.Done()
					h.handle(line, write)
				}()
			} else {
				h.handle(line, write)
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func (h *Handler) handle(line []byte, write func(response)) {
	var req request
	if err := json.Unmarshal(line, &req); err != nil {
		write(response{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcError{codeParse, "parse error"}})
		return
	}
	res, err := h.call(req.Method, req.Params)
	if req.ID == nil {
		return // notification
	}
	resp := response{JSONRPC: "2.0", ID: req.ID, Result: res}
	if err != nil {
		code := codeInternal
		var nf errMethodNotFound
		switch {
		case errors.Is(err, errInvalidParams):
			code = codeInvalidParams
		case errors.As(err, &nf):
			code = codeMethodNotFound
		}
		resp.Result, resp.Error = nil, &rpcError{code, fmt.Sprint(err)}
	}
	write(resp)
}
