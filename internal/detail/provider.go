// Package detail writes, on demand, the summary and the line-by-line
// explanation of an annotated block with a cheap, configurable model. The
// model reads only what is on disk (code, recorded diff, the saved why):
// nothing comes from the main agent's context.
package detail

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"strings"

	"github.com/Type-Here/vergil/internal/config"
)

// Request is one generation: instructions, input and the JSON Schema the
// answer must follow.
type Request struct {
	System string
	Prompt string
	Schema json.RawMessage
}

// Provider generates a JSON answer for a request.
type Provider interface {
	Generate(ctx context.Context, r Request) (json.RawMessage, error)
	Name() string // recorded with the detail, e.g. "claude:haiku"
}

// ErrDisabled is returned when the configuration turns the detail off.
var ErrDisabled = errors.New("detail generation is turned off (detail.provider is \"off\")")

// NewProvider builds the provider the configuration names.
func NewProvider(c config.Detail) (Provider, error) {
	switch c.Provider {
	case config.ProviderClaude:
		return &ClaudeCLI{Command: c.Command, Model: c.Model}, nil
	case config.ProviderOpenAI, config.ProviderOllama:
		if c.Model == "" {
			return nil, fmt.Errorf("detail.model is required for provider %q", c.Provider)
		}
		key := ""
		if c.APIKeyEnv != "" {
			key = os.Getenv(c.APIKeyEnv)
			if key == "" && c.Provider == config.ProviderOpenAI {
				return nil, fmt.Errorf("environment variable %s (detail.apiKeyEnv) is empty", c.APIKeyEnv)
			}
		}
		return &OpenAI{BaseURL: c.BaseURL, Model: c.Model, APIKey: key, Label: c.Provider}, nil
	case config.ProviderOff:
		return nil, ErrDisabled
	}
	return nil, fmt.Errorf("unknown detail.provider %q (use claude, openai, ollama or off)", c.Provider)
}

// ClaudeCLI runs the Claude Code CLI in print mode, so the user's
// subscription pays. Tools, MCP servers, settings (and with them plugins and
// hooks) and slash commands are turned off: the model only reads the prompt.
type ClaudeCLI struct {
	Command string
	Model   string
}

func (c *ClaudeCLI) Name() string { return "claude:" + c.Model }

func (c *ClaudeCLI) Generate(ctx context.Context, r Request) (json.RawMessage, error) {
	cmd := exec.CommandContext(ctx, c.Command, "-p", "--model", c.Model,
		"--tools", "", "--strict-mcp-config", "--setting-sources", "", "--disable-slash-commands",
		"--no-session-persistence", "--output-format", "json",
		"--json-schema", string(r.Schema), "--system-prompt", r.System)
	cmd.Stdin = strings.NewReader(r.Prompt)
	cmd.Dir = os.TempDir() // no project CLAUDE.md or settings
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil && len(out) == 0 {
		msg := strings.TrimSpace(stderr.String())
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
			msg = "Claude Code CLI not found; install it or set detail.command"
		}
		return nil, fmt.Errorf("claude: %v: %s", err, msg)
	}
	var res struct {
		IsError    bool            `json:"is_error"`
		Result     string          `json:"result"`
		Structured json.RawMessage `json:"structured_output"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		return nil, fmt.Errorf("claude: unexpected output: %.200s", out)
	}
	if res.IsError {
		return nil, fmt.Errorf("claude: %s", res.Result)
	}
	if len(res.Structured) > 0 && string(res.Structured) != "null" {
		return res.Structured, nil
	}
	return extractJSON(res.Result)
}

// OpenAI calls an OpenAI-compatible chat completions endpoint (OpenAI,
// Ollama, LM Studio, vLLM, OpenRouter...).
type OpenAI struct {
	BaseURL string
	Model   string
	APIKey  string
	Label   string
	Client  *http.Client
}

func (o *OpenAI) Name() string { return o.Label + ":" + o.Model }

func (o *OpenAI) Generate(ctx context.Context, r Request) (json.RawMessage, error) {
	body := map[string]any{
		"model": o.Model,
		"messages": []map[string]string{
			{"role": "system", "content": r.System},
			{"role": "user", "content": r.Prompt + "\n\nAnswer with a single JSON object matching this JSON Schema:\n" + string(r.Schema)},
		},
		"response_format": map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": "explanation", "schema": r.Schema}},
	}
	out, status, err := o.post(ctx, body)
	if status == http.StatusBadRequest { // server without structured outputs: rely on the prompt
		delete(body, "response_format")
		out, status, err = o.post(ctx, body)
	}
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("%s: HTTP %d: %.300s", o.Label, status, out)
	}
	var res struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(out, &res); err != nil || len(res.Choices) == 0 {
		return nil, fmt.Errorf("%s: unexpected response: %.300s", o.Label, out)
	}
	return extractJSON(res.Choices[0].Message.Content)
}

func (o *OpenAI) post(ctx context.Context, body any) ([]byte, int, error) {
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(o.BaseURL, "/")+"/chat/completions", bytes.NewReader(b))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if o.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+o.APIKey)
	}
	client := o.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("%s: %w", o.Label, err)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return out, resp.StatusCode, err
}

// extractJSON returns the JSON object in a model's text answer, tolerating
// code fences and prose around it.
func extractJSON(text string) (json.RawMessage, error) {
	start, end := strings.Index(text, "{"), strings.LastIndex(text, "}")
	if start < 0 || end < start {
		return nil, fmt.Errorf("the model answered without JSON: %.200s", text)
	}
	raw := json.RawMessage(text[start : end+1])
	if !json.Valid(raw) {
		return nil, fmt.Errorf("the model answered with invalid JSON: %.200s", text)
	}
	return raw, nil
}

// Check makes the smallest possible request, to tell the user whether the
// configured provider answers (CLI missing, key missing, server down...).
func Check(ctx context.Context, p Provider) error {
	raw, err := p.Generate(ctx, Request{
		System: "You are a health check. Answer through the structured output only.",
		Prompt: `Set "ok" to true.`,
		Schema: json.RawMessage(`{"type":"object","properties":{"ok":{"type":"boolean"}},"required":["ok"]}`),
	})
	if err != nil {
		return err
	}
	var ans struct {
		OK bool `json:"ok"`
	}
	if json.Unmarshal(raw, &ans) != nil || !ans.OK {
		return fmt.Errorf("unexpected answer: %.200s", raw)
	}
	return nil
}
