package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// Gemini calls the Google Gemini generateContent API. It accepts and returns
// the same Anthropic-shaped messages the agent uses internally, translating
// to and from Gemini's wire format, so the agent loop is provider-agnostic.
type Gemini struct {
	APIKey  string
	Model   string
	BaseURL string
	HTTP    *http.Client
	Retries int
	// MinInterval spaces calls apart, for free-tier per-minute limits.
	MinInterval time.Duration

	mu   sync.Mutex
	last time.Time
	ids  atomic.Int64
}

func NewGemini(key, model string) *Gemini {
	return &Gemini{APIKey: key, Model: model, BaseURL: "https://generativelanguage.googleapis.com",
		HTTP: &http.Client{Timeout: 180 * time.Second}, Retries: 6}
}

// geminiSchemaKeys is the OpenAPI subset Gemini accepts for function parameters.
var geminiSchemaKeys = map[string]bool{"type": true, "description": true, "enum": true, "properties": true,
	"required": true, "items": true, "minimum": true, "maximum": true, "nullable": true,
	"minItems": true, "maxItems": true}

// cleanSchema drops JSON-Schema keywords Gemini rejects (additionalProperties,
// $schema, default, pattern, ...). Property names are never filtered.
func cleanSchema(v any) any {
	m, ok := v.(map[string]any)
	if !ok {
		return v
	}
	out := map[string]any{}
	for k, val := range m {
		if !geminiSchemaKeys[k] {
			continue
		}
		switch k {
		case "properties":
			props := map[string]any{}
			if pm, ok := val.(map[string]any); ok {
				for name, sub := range pm {
					props[name] = cleanSchema(sub)
				}
			}
			out[k] = props
		case "items":
			out[k] = cleanSchema(val)
		case "type":
			if arr, ok := val.([]any); ok { // ["string","null"] -> string + nullable
				for _, t := range arr {
					if t == "null" {
						out["nullable"] = true
					} else {
						out[k] = t
					}
				}
			} else {
				out[k] = val
			}
		default:
			out[k] = val
		}
	}
	return out
}

type gPart struct {
	Text             string         `json:"text,omitempty"`
	Thought          bool           `json:"thought,omitempty"`
	ThoughtSignature string         `json:"thoughtSignature,omitempty"`
	FunctionCall     *gFunctionCall `json:"functionCall,omitempty"`
	FunctionResponse *gFunctionResp `json:"functionResponse,omitempty"`
}
type gFunctionCall struct {
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"`
}
type gFunctionResp struct {
	Name     string         `json:"name"`
	Response map[string]any `json:"response"`
}
type gContent struct {
	Role  string  `json:"role,omitempty"`
	Parts []gPart `json:"parts"`
}

func (g *Gemini) toContents(msgs []Message) []gContent {
	names := map[string]string{} // tool_use id -> function name
	var out []gContent
	for _, m := range msgs {
		role := "user"
		if m.Role == "assistant" {
			role = "model"
		}
		var parts []gPart
		for _, b := range m.Content {
			switch b.Type {
			case "text":
				if b.Text != "" {
					parts = append(parts, gPart{Text: b.Text})
				}
			case "tool_use":
				names[b.ID] = b.Name
				args := b.Input
				if len(args) == 0 {
					args = json.RawMessage("{}")
				}
				parts = append(parts, gPart{FunctionCall: &gFunctionCall{Name: b.Name, Args: args}, ThoughtSignature: b.Sig})
			case "tool_result":
				resp := map[string]any{"result": b.Content}
				if b.IsError {
					resp = map[string]any{"error": b.Content}
				}
				parts = append(parts, gPart{FunctionResponse: &gFunctionResp{Name: names[b.ToolUseID], Response: resp}})
			}
		}
		if len(parts) == 0 {
			continue
		}
		// Consecutive same-role contents are merged (Gemini wants alternation).
		if n := len(out); n > 0 && out[n-1].Role == role {
			out[n-1].Parts = append(out[n-1].Parts, parts...)
		} else {
			out = append(out, gContent{Role: role, Parts: parts})
		}
	}
	return out
}

func (g *Gemini) Complete(ctx context.Context, r Request) (Response, error) {
	body := map[string]any{
		"contents":          g.toContents(r.Messages),
		"systemInstruction": map[string]any{"parts": []map[string]any{{"text": r.System}}},
		// Thinking tokens count toward the output cap on Gemini 2.5+, so leave headroom.
		"generationConfig": map[string]any{"maxOutputTokens": r.MaxTokens + 4096},
	}
	if len(r.Tools) > 0 {
		decls := make([]map[string]any, len(r.Tools))
		for i, t := range r.Tools {
			d := map[string]any{"name": t.Name, "description": t.Description}
			if props, _ := t.InputSchema["properties"].(map[string]any); len(props) > 0 {
				d["parameters"] = cleanSchema(t.InputSchema)
			}
			decls[i] = d
		}
		body["tools"] = []map[string]any{{"functionDeclarations": decls}}
		cfg := map[string]any{"mode": "AUTO"}
		if r.ForceTool != "" {
			cfg = map[string]any{"mode": "ANY", "allowedFunctionNames": []string{r.ForceTool}}
		}
		body["toolConfig"] = map[string]any{"functionCallingConfig": cfg}
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return Response{}, err
	}
	var lastErr error
	for attempt := 0; attempt <= g.Retries; attempt++ {
		if attempt > 0 {
			wait := time.Duration(1<<min(attempt, 5)) * time.Second
			if ae, ok := lastErr.(*apiError); ok && ae.retryAfter > 0 {
				wait = ae.retryAfter
			}
			select {
			case <-ctx.Done():
				return Response{}, ctx.Err()
			case <-time.After(wait):
			}
		}
		if err := g.pace(ctx); err != nil {
			return Response{}, err
		}
		resp, err := g.once(ctx, payload)
		if err == nil {
			return resp, nil
		}
		lastErr = err
		ae, ok := err.(*apiError)
		if !ok || !ae.retryable() {
			return Response{}, err
		}
		// A retry delay of minutes means a daily quota, not a burst limit:
		// waiting would only stall the caller until its own deadline.
		if ae.retryAfter > 2*time.Minute {
			ae.msg = fmt.Sprintf("quota exhausted, retry in %s: %s", ae.retryAfter.Round(time.Minute), ae.msg)
			return Response{}, ae
		}
	}
	return Response{}, lastErr
}

func (g *Gemini) pace(ctx context.Context) error {
	if g.MinInterval <= 0 {
		return nil
	}
	g.mu.Lock()
	wait := g.MinInterval - time.Since(g.last)
	if wait < 0 {
		wait = 0
	}
	g.last = time.Now().Add(wait)
	g.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(wait):
		return nil
	}
}

var retryDelayRe = regexp.MustCompile(`"retryDelay":\s*"([0-9.]+)s"`)

func (g *Gemini) once(ctx context.Context, payload []byte) (Response, error) {
	url := fmt.Sprintf("%s/v1beta/models/%s:generateContent", g.BaseURL, g.Model)
	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(payload))
	if err != nil {
		return Response{}, err
	}
	req.Header.Set("content-type", "application/json")
	req.Header.Set("x-goog-api-key", g.APIKey) // header, not URL: keeps the key out of logs
	hr, err := g.HTTP.Do(req)
	if err != nil {
		return Response{}, &apiError{provider: "gemini", status: 599, msg: "request failed"} // the transport error text can embed the URL
	}
	defer hr.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(hr.Body, 8<<20))
	if hr.StatusCode != 200 {
		var e struct {
			Error struct{ Message string } `json:"error"`
		}
		_ = json.Unmarshal(raw, &e)
		ae := &apiError{provider: "gemini", status: hr.StatusCode, msg: e.Error.Message}
		if m := retryDelayRe.FindSubmatch(raw); m != nil {
			if f, err := strconv.ParseFloat(string(m[1]), 64); err == nil {
				ae.retryAfter = time.Duration(f*float64(time.Second)) + time.Second
			}
		}
		return Response{}, ae
	}
	var gr struct {
		Candidates []struct {
			Content      gContent `json:"content"`
			FinishReason string   `json:"finishReason"`
		} `json:"candidates"`
		Usage struct {
			Prompt   int `json:"promptTokenCount"`
			Cand     int `json:"candidatesTokenCount"`
			Thoughts int `json:"thoughtsTokenCount"`
			Cached   int `json:"cachedContentTokenCount"`
		} `json:"usageMetadata"`
		PromptFeedback struct {
			BlockReason string `json:"blockReason"`
		} `json:"promptFeedback"`
	}
	if err := json.Unmarshal(raw, &gr); err != nil {
		return Response{}, fmt.Errorf("decode response: %w", err)
	}
	out := Response{Usage: Usage{InputTokens: gr.Usage.Prompt, OutputTokens: gr.Usage.Cand + gr.Usage.Thoughts,
		CacheReadTokens: gr.Usage.Cached}, StopReason: "end_turn"}
	if len(gr.Candidates) == 0 {
		return Response{}, fmt.Errorf("gemini returned no candidates (block reason %q)", gr.PromptFeedback.BlockReason)
	}
	c := gr.Candidates[0]
	for _, p := range c.Content.Parts {
		switch {
		case p.FunctionCall != nil:
			out.StopReason = "tool_use"
			args := p.FunctionCall.Args
			if len(args) == 0 {
				args = json.RawMessage("{}")
			}
			out.Content = append(out.Content, Block{Type: "tool_use", ID: fmt.Sprintf("call-%d", g.ids.Add(1)),
				Name: p.FunctionCall.Name, Input: args, Sig: p.ThoughtSignature})
		case p.Text != "" && !p.Thought:
			out.Content = append(out.Content, Block{Type: "text", Text: p.Text})
		}
	}
	if c.FinishReason == "MAX_TOKENS" && out.StopReason != "tool_use" {
		out.StopReason = "max_tokens"
	}
	return out, nil
}
