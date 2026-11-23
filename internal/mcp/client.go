package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync/atomic"
	"time"
)

// ToolDef is a tool as advertised by tools/list.
type ToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	Annotations struct {
		ReadOnly bool `json:"readOnlyHint"`
	} `json:"annotations"`
}

// Client is an MCP client: the assistant talks to tools only through it.
type Client interface {
	ListTools(ctx context.Context) ([]ToolDef, error)
	CallTool(ctx context.Context, name string, args map[string]any) (ToolResult, error)
}

// transport sends one JSON-RPC message and returns the raw response.
type transport func(ctx context.Context, msg []byte) ([]byte, error)

type rpcClient struct {
	send transport
	id   atomic.Int64
}

func (c *rpcClient) call(ctx context.Context, method string, params any, out any) error {
	id := c.id.Add(1)
	msg, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	raw, err := c.send(ctx, msg)
	if err != nil {
		return err
	}
	var resp struct {
		Result json.RawMessage `json:"result"`
		Error  *rpcError       `json:"error"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return fmt.Errorf("mcp: bad response: %w", err)
	}
	if resp.Error != nil {
		return fmt.Errorf("mcp error %d: %s", resp.Error.Code, resp.Error.Message)
	}
	return json.Unmarshal(resp.Result, out)
}

func (c *rpcClient) Initialize(ctx context.Context) error {
	var out map[string]any
	return c.call(ctx, "initialize", map[string]any{
		"protocolVersion": ProtocolVersion, "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "fleetmind-assistant", "version": "1"}}, &out)
}

func (c *rpcClient) ListTools(ctx context.Context) ([]ToolDef, error) {
	var out struct {
		Tools []ToolDef `json:"tools"`
	}
	if err := c.call(ctx, "tools/list", map[string]any{}, &out); err != nil {
		return nil, err
	}
	return out.Tools, nil
}

func (c *rpcClient) CallTool(ctx context.Context, name string, args map[string]any) (ToolResult, error) {
	var out ToolResult
	err := c.call(ctx, "tools/call", map[string]any{"name": name, "arguments": args}, &out)
	return out, err
}

// NewHTTPClient connects to an MCP server over HTTP.
func NewHTTPClient(url, token string) Client {
	hc := &http.Client{Timeout: 30 * time.Second}
	return &rpcClient{send: func(ctx context.Context, msg []byte) ([]byte, error) {
		req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(msg))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := hc.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		if resp.StatusCode != 200 {
			return nil, fmt.Errorf("mcp http %d: %s", resp.StatusCode, truncate(string(b), 200))
		}
		return b, nil
	}}
}

// NewInProcessClient talks to a Server in the same process. Messages still
// go through full JSON-RPC encoding, so behaviour matches the network path.
func NewInProcessClient(s *Server) Client {
	return &rpcClient{send: func(ctx context.Context, msg []byte) ([]byte, error) {
		out, ok := s.Handle(ctx, msg)
		if !ok {
			return nil, fmt.Errorf("no response")
		}
		return out, nil
	}}
}
