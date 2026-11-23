// Package mcp implements a Model Context Protocol server (JSON-RPC 2.0 over
// stdio or HTTP) exposing fleet, telemetry, trip, incident, diagnostic and
// knowledge tools, plus a matching client used by the assistant.
package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"sync"
	"time"
)

const (
	ProtocolVersion = "2025-03-26"
	maxResultBytes  = 24 << 10
)

// JSON-RPC error codes.
const (
	errParse          = -32700
	errInvalidRequest = -32600
	errMethodNotFound = -32601
	errInvalidParams  = -32602
	errInternal       = -32603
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

// Content is one block of a tool result.
type Content struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// ToolResult is the payload of tools/call.
type ToolResult struct {
	Content []Content `json:"content"`
	IsError bool      `json:"isError,omitempty"`
}

// Tool describes one callable tool.
type Tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	ReadOnly    bool           `json:"-"` // exposed as annotations.readOnlyHint
	Handler     Handler        `json:"-"`
}

// Handler runs a tool with already-validated arguments.
type Handler func(ctx context.Context, args map[string]any) (any, error)

// CallRecord is reported to the audit hook after every tools/call.
type CallRecord struct {
	Tool     string
	Args     map[string]any
	Err      string
	Rejected bool // failed argument validation
	Duration time.Duration
}

// Server dispatches MCP requests to registered tools.
type Server struct {
	Name, Version string
	mu            sync.RWMutex
	tools         map[string]*Tool
	Audit         func(CallRecord)
}

func NewServer(name, version string) *Server {
	return &Server{Name: name, Version: version, tools: map[string]*Tool{}}
}

func (s *Server) Register(t *Tool) {
	s.mu.Lock()
	s.tools[t.Name] = t
	s.mu.Unlock()
}

func (s *Server) list() []map[string]any {
	s.mu.RLock()
	defer s.mu.RUnlock()
	names := make([]string, 0, len(s.tools))
	for n := range s.tools {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]map[string]any, 0, len(names))
	for _, n := range names {
		t := s.tools[n]
		out = append(out, map[string]any{
			"name": t.Name, "description": t.Description, "inputSchema": t.InputSchema,
			"annotations": map[string]any{"readOnlyHint": t.ReadOnly},
		})
	}
	return out
}

// Handle processes one JSON-RPC message. For notifications it returns
// (nil, false); otherwise the encoded response and true.
func (s *Server) Handle(ctx context.Context, raw []byte) ([]byte, bool) {
	var req request
	if err := json.Unmarshal(raw, &req); err != nil {
		return s.fail(nil, errParse, "parse error"), true
	}
	if req.JSONRPC != "2.0" || req.Method == "" {
		return s.fail(req.ID, errInvalidRequest, "invalid request"), true
	}
	isNotification := len(req.ID) == 0
	var result any
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		result = map[string]any{
			"protocolVersion": ProtocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": s.Name, "version": s.Version},
		}
	case "ping":
		result = map[string]any{}
	case "notifications/initialized", "notifications/cancelled":
		return nil, false
	case "tools/list":
		result = map[string]any{"tools": s.list()}
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
			return s.fail(req.ID, errInvalidParams, "tools/call requires {name, arguments}"), true
		}
		s.mu.RLock()
		tool := s.tools[p.Name]
		s.mu.RUnlock()
		if tool == nil {
			return s.fail(req.ID, errInvalidParams, fmt.Sprintf("unknown tool %q", p.Name)), true
		}
		result = s.call(ctx, tool, p.Arguments)
	default:
		if isNotification {
			return nil, false
		}
		return s.fail(req.ID, errMethodNotFound, "method not found: "+req.Method), true
	}
	if isNotification {
		return nil, false
	}
	b, err := json.Marshal(response{JSONRPC: "2.0", ID: req.ID, Result: result})
	if err != nil {
		return s.fail(req.ID, errInternal, "encode result"), true
	}
	return b, true
}

// call validates arguments, runs the handler and converts failures into
// tool-level errors (isError) the model can read and recover from, as the MCP
// specification recommends, rather than protocol errors.
func (s *Server) call(ctx context.Context, t *Tool, rawArgs json.RawMessage) ToolResult {
	start := time.Now()
	rec := CallRecord{Tool: t.Name}
	defer func() {
		rec.Duration = time.Since(start)
		if s.Audit != nil {
			s.Audit(rec)
		}
	}()
	args := map[string]any{}
	if len(rawArgs) > 0 && string(rawArgs) != "null" {
		dec := json.NewDecoder(bytesReader(rawArgs))
		if err := dec.Decode(&args); err != nil {
			rec.Err, rec.Rejected = err.Error(), true
			return errResult("invalid arguments: " + err.Error())
		}
	}
	rec.Args = args
	if err := Validate(t.InputSchema, args); err != nil {
		rec.Err, rec.Rejected = err.Error(), true
		return errResult("invalid arguments: " + err.Error())
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := t.Handler(cctx, args)
	if err != nil {
		rec.Err = err.Error()
		return errResult(err.Error())
	}
	b, err := json.Marshal(out)
	if err != nil {
		rec.Err = err.Error()
		return errResult("could not encode result")
	}
	text := string(b)
	if len(text) > maxResultBytes {
		text = text[:maxResultBytes] + `… [truncated: narrow the query with filters or a smaller limit]`
	}
	return ToolResult{Content: []Content{{Type: "text", Text: text}}}
}

func errResult(msg string) ToolResult {
	return ToolResult{Content: []Content{{Type: "text", Text: msg}}, IsError: true}
}

func (s *Server) fail(id json.RawMessage, code int, msg string) []byte {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	b, _ := json.Marshal(response{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: msg}})
	return b
}
