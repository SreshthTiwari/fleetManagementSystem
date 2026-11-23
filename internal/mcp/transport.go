package mcp

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net/http"
	"sync"
)

func bytesReader(b []byte) io.Reader { return bytes.NewReader(b) }

// ServeStdio reads newline-delimited JSON-RPC messages from r and writes
// responses to w until r is closed or ctx is cancelled.
func (s *Server) ServeStdio(ctx context.Context, r io.Reader, w io.Writer) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	var mu sync.Mutex
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		if out, ok := s.Handle(ctx, line); ok {
			mu.Lock()
			w.Write(append(out, '\n'))
			mu.Unlock()
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return sc.Err()
}

// HTTPHandler implements the MCP Streamable HTTP transport in its simple
// request/response form: each POST carries one JSON-RPC message and receives
// one JSON response (202 for notifications). If token is non-empty the caller
// must present it as a bearer token.
func (s *Server) HTTPHandler(token string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		if token != "" && r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil {
			http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
			return
		}
		out, ok := s.Handle(r.Context(), body)
		if !ok {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(out)
	})
}
