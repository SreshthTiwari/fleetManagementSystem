// Package agent implements the fleet operations assistant: a bounded, audited
// tool-calling loop over MCP with grounded structured output and prompt
// injection safeguards.
package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

// Block is one content block of a message (text, tool_use or tool_result).
type Block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	ID        string          `json:"id,omitempty"`          // tool_use
	Name      string          `json:"name,omitempty"`        // tool_use
	Input     json.RawMessage `json:"input,omitempty"`       // tool_use
	ToolUseID string          `json:"tool_use_id,omitempty"` // tool_result
	Content   string          `json:"content,omitempty"`     // tool_result
	IsError   bool            `json:"is_error,omitempty"`    // tool_result
	// Sig carries a Gemini thought signature on a tool_use block; Gemini
	// requires it to be echoed back on the next turn. Unused for Anthropic.
	Sig string `json:"thought_signature,omitempty"`
}

// Message is a conversation turn.
type Message struct {
	Role    string  `json:"role"`
	Content []Block `json:"content"`
}

// ToolSpec is a tool as presented to the model.
type ToolSpec struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"input_schema"`
}

// Usage is token accounting for one call.
type Usage struct {
	InputTokens       int `json:"input_tokens"`
	OutputTokens      int `json:"output_tokens"`
	CacheReadTokens   int `json:"cache_read_input_tokens"`
	CacheCreateTokens int `json:"cache_creation_input_tokens"`
}

// Request is a model call.
type Request struct {
	System    string
	Messages  []Message
	Tools     []ToolSpec
	ForceTool string // when set, the model must call this tool
	MaxTokens int
}

// Response is the model's reply.
type Response struct {
	Content    []Block `json:"content"`
	StopReason string  `json:"stop_reason"`
	Usage      Usage   `json:"usage"`
}

// LLM is the model abstraction. The production implementation is Anthropic.
type LLM interface {
	Complete(ctx context.Context, r Request) (Response, error)
}

// Anthropic calls the Messages API.
type Anthropic struct {
	APIKey  string
	Model   string
	BaseURL string
	HTTP    *http.Client
	Retries int
}

func NewAnthropic(key, model string) *Anthropic {
	return &Anthropic{APIKey: key, Model: model, BaseURL: "https://api.anthropic.com",
		HTTP: &http.Client{Timeout: 120 * time.Second}, Retries: 3}
}

type apiTool struct {
	Name         string         `json:"name"`
	Description  string         `json:"description"`
	InputSchema  map[string]any `json:"input_schema"`
	CacheControl map[string]any `json:"cache_control,omitempty"`
}

func (a *Anthropic) Complete(ctx context.Context, r Request) (Response, error) {
	tools := make([]apiTool, len(r.Tools))
	for i, t := range r.Tools {
		tools[i] = apiTool{t.Name, t.Description, t.InputSchema, nil}
	}
	if n := len(tools); n > 0 {
		tools[n-1].CacheControl = map[string]any{"type": "ephemeral"} // cache the stable tool prefix
	}
	body := map[string]any{
		"model": a.Model, "max_tokens": r.MaxTokens, "messages": r.Messages,
		"system": []map[string]any{{"type": "text", "text": r.System, "cache_control": map[string]any{"type": "ephemeral"}}},
	}
	if len(tools) > 0 {
		body["tools"] = tools
		if r.ForceTool != "" {
			body["tool_choice"] = map[string]any{"type": "tool", "name": r.ForceTool}
		} else {
			body["tool_choice"] = map[string]any{"type": "auto"}
		}
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return Response{}, err
	}
	var lastErr error
	for attempt := 0; attempt <= a.Retries; attempt++ {
		if attempt > 0 {
			wait := time.Duration(1<<attempt) * 500 * time.Millisecond
			if ra, ok := lastErr.(*apiError); ok && ra.retryAfter > 0 {
				wait = ra.retryAfter
			}
			select {
			case <-ctx.Done():
				return Response{}, ctx.Err()
			case <-time.After(wait):
			}
		}
		resp, err := a.once(ctx, payload)
		if err == nil {
			return resp, nil
		}
		lastErr = err
		if ae, ok := err.(*apiError); !ok || !ae.retryable() {
			return Response{}, err
		}
	}
	return Response{}, lastErr
}

type apiError struct {
	provider   string
	status     int
	msg        string
	retryAfter time.Duration
}

func (e *apiError) Error() string {
	if e.provider == "" {
		e.provider = "anthropic"
	}
	return fmt.Sprintf("%s API %d: %s", e.provider, e.status, e.msg)
}
func (e *apiError) retryable() bool {
	return e.status == 429 || e.status == 529 || e.status >= 500
}

func (a *Anthropic) once(ctx context.Context, payload []byte) (Response, error) {
	req, err := http.NewRequestWithContext(ctx, "POST", a.BaseURL+"/v1/messages", bytes.NewReader(payload))
	if err != nil {
		return Response{}, err
	}
	req.Header.Set("content-type", "application/json")
	req.Header.Set("x-api-key", a.APIKey)
	req.Header.Set("anthropic-version", "2023-06-01")
	hr, err := a.HTTP.Do(req)
	if err != nil {
		return Response{}, &apiError{status: 599, msg: err.Error()}
	}
	defer hr.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(hr.Body, 8<<20))
	if hr.StatusCode != 200 {
		var e struct {
			Error struct{ Message string } `json:"error"`
		}
		_ = json.Unmarshal(raw, &e)
		ae := &apiError{status: hr.StatusCode, msg: e.Error.Message}
		if s, err := strconv.Atoi(hr.Header.Get("retry-after")); err == nil {
			ae.retryAfter = time.Duration(s) * time.Second
		}
		return Response{}, ae
	}
	var out Response
	if err := json.Unmarshal(raw, &out); err != nil {
		return Response{}, fmt.Errorf("decode response: %w", err)
	}
	return out, nil
}
