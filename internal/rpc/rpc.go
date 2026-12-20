// Package rpc implements "vergil serve": newline-delimited JSON-RPC 2.0 over
// stdio, used by the IDE frontends.
//
// Methods:
//
//	annotations/list      {}                    -> Annotation[]
//	anchors/resolve       {file, text}          -> Resolved[] (annotations of file, located in text)
//	annotations/setStatus {id, status}          -> Annotation
package rpc

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/Type-Here/vergil/internal/anchor"
	"github.com/Type-Here/vergil/internal/model"
	"github.com/Type-Here/vergil/internal/store"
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
}

type Handler struct {
	Store *store.Store
}

type resolveParams struct {
	File string `json:"file"`
	Text string `json:"text"`
}

type statusParams struct {
	ID     string       `json:"id"`
	Status model.Status `json:"status"`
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
				out = append(out, Resolved{ID: a.ID, Range: r.Range, State: r.State})
			}
		}
		return out, nil
	case "annotations/setStatus":
		var p statusParams
		if json.Unmarshal(params, &p) != nil || p.ID == "" || !p.Status.Valid() {
			return nil, errInvalidParams
		}
		return h.Store.SetStatus(p.ID, p.Status)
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
	write := func(resp response) {
		mu.Lock()
		defer mu.Unlock()
		_ = enc.Encode(resp)
	}
	for {
		line, err := in.ReadBytes('\n')
		if len(line) > 1 {
			h.handle(line, write)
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
