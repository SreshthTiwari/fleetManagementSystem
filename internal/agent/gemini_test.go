package agent

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCleanSchemaDropsUnsupportedKeywords(t *testing.T) {
	in := map[string]any{
		"type": "object", "additionalProperties": false, "$schema": "x",
		"properties": map[string]any{
			"id":    map[string]any{"type": "string", "pattern": "^veh-", "default": "x", "description": "vehicle"},
			"limit": map[string]any{"type": []any{"integer", "null"}, "minimum": 1.0},
			"tags":  map[string]any{"type": "array", "items": map[string]any{"type": "string", "format": "uuid"}},
		},
		"required": []any{"id"},
	}
	b, _ := json.Marshal(cleanSchema(in))
	s := string(b)
	for _, bad := range []string{"additionalProperties", "$schema", "pattern", "default", "uuid"} {
		if strings.Contains(s, bad) {
			t.Errorf("schema still contains %q: %s", bad, s)
		}
	}
	for _, want := range []string{`"nullable":true`, `"required":["id"]`, `"minimum":1`, `"description":"vehicle"`} {
		if !strings.Contains(s, want) {
			t.Errorf("schema lost %q: %s", want, s)
		}
	}
}

func TestGeminiRoundTrip(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-goog-api-key") != "k" || strings.Contains(r.URL.String(), "key=") {
			t.Errorf("key must travel in the header only: %s", r.URL)
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got)
		io.WriteString(w, `{"candidates":[{"content":{"role":"model","parts":[
			{"text":"thinking","thought":true},
			{"functionCall":{"name":"get_vehicle","args":{"id":"veh-000001"}},"thoughtSignature":"sig-1"}]},
			"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":3,"thoughtsTokenCount":5}}`)
	}))
	defer srv.Close()
	g := NewGemini("k", "gemini-test")
	g.BaseURL = srv.URL

	msgs := []Message{
		{Role: "user", Content: []Block{{Type: "text", Text: "status of veh-000001?"}}},
		{Role: "assistant", Content: []Block{{Type: "tool_use", ID: "call-9", Name: "list_vehicles", Input: json.RawMessage(`{}`), Sig: "prev"}}},
		{Role: "user", Content: []Block{{Type: "tool_result", ToolUseID: "call-9", Content: "ok"}}},
	}
	tools := []ToolSpec{{Name: "get_vehicle", Description: "d", InputSchema: map[string]any{
		"type": "object", "additionalProperties": false, "properties": map[string]any{"id": map[string]any{"type": "string"}}}}}
	resp, err := g.Complete(context.Background(), Request{System: "sys", Messages: msgs, Tools: tools, ForceTool: "get_vehicle", MaxTokens: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Content) != 1 || resp.Content[0].Type != "tool_use" || resp.Content[0].Name != "get_vehicle" ||
		resp.Content[0].Sig != "sig-1" || resp.StopReason != "tool_use" {
		t.Fatalf("response not translated: %+v", resp)
	}
	if resp.Usage.InputTokens != 10 || resp.Usage.OutputTokens != 8 {
		t.Fatalf("usage: %+v", resp.Usage)
	}
	raw, _ := json.Marshal(got)
	s := string(raw)
	for _, want := range []string{`"mode":"ANY"`, `"allowedFunctionNames":["get_vehicle"]`, `"thoughtSignature":"prev"`,
		`"functionResponse":{"name":"list_vehicles"`, `"role":"model"`, `"systemInstruction"`} {
		if !strings.Contains(s, want) {
			t.Errorf("request missing %s\n%s", want, s)
		}
	}
	if strings.Contains(s, "additionalProperties") {
		t.Errorf("unsupported schema keyword leaked into request: %s", s)
	}
}

func TestGeminiRetriesOn429ThenFailsWithoutLeakingKey(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(429)
		io.WriteString(w, `{"error":{"message":"quota"}}`)
	}))
	defer srv.Close()
	g := NewGemini("secret-key", "m")
	g.BaseURL, g.Retries = srv.URL, 1
	_, err := g.Complete(context.Background(), Request{Messages: []Message{{Role: "user", Content: []Block{{Type: "text", Text: "x"}}}}, MaxTokens: 10})
	if err == nil || calls != 2 {
		t.Fatalf("want error after 2 calls, got err=%v calls=%d", err, calls)
	}
	if strings.Contains(err.Error(), "secret-key") {
		t.Fatal("error leaks the API key")
	}
}

// A daily-quota 429 carries a retry delay of hours. The client must return at
// once instead of sleeping through it until the caller's deadline.
func TestGeminiDailyQuotaFailsFast(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(429)
		io.WriteString(w, `{"error":{"message":"daily limit"},"details":[{"retryDelay":"30447s"}]}`)
	}))
	defer srv.Close()
	g := NewGemini("k", "m")
	g.BaseURL = srv.URL
	start := time.Now()
	_, err := g.Complete(context.Background(), Request{Messages: []Message{{Role: "user", Content: []Block{{Type: "text", Text: "x"}}}}, MaxTokens: 10})
	if err == nil || !strings.Contains(err.Error(), "quota exhausted") {
		t.Fatalf("want a quota error, got %v", err)
	}
	if calls != 1 || time.Since(start) > 2*time.Second {
		t.Fatalf("should fail on the first call without waiting: calls=%d after %s", calls, time.Since(start))
	}
}
