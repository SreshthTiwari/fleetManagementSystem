// Command assistant serves the AI operations assistant over HTTP. It talks to
// tools exclusively through the MCP server, so it can only do what those tools
// (and the agent role's API permissions) allow.
package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/agent"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/api"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/config"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/db"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/mcp"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/obs"
)

type askBody struct {
	Question string `json:"question"`
	History  []struct {
		Role string `json:"role"`
		Text string `json:"text"`
	} `json:"history"`
}

// limiter is a small per-key token bucket.
type limiter struct {
	mu      sync.Mutex
	buckets map[string]*bucket
	rate    float64 // tokens per second
	burst   float64
}
type bucket struct {
	tokens float64
	last   time.Time
}

func (l *limiter) allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.buckets[key]
	now := time.Now()
	if b == nil {
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	}
	b.tokens = min(l.burst, b.tokens+now.Sub(b.last).Seconds()*l.rate)
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

func main() {
	addr := flag_str("ASSISTANT_ADDR", ":8200")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer obs.InitTracing(ctx, "fleet-assistant")()
	defer stop()

	pg, err := db.Connect(ctx, config.Str("POSTGRES_URL", config.DefaultPostgres), 4)
	if err != nil {
		log.Fatal(err)
	}
	defer pg.Close()
	if err := db.Migrate(ctx, pg); err != nil {
		log.Fatal(err)
	}

	tools := mcp.NewHTTPClient(config.Str("MCP_URL", "http://127.0.0.1:8100/mcp"), config.Str("MCP_TOKEN", ""))
	var ag *agent.Agent
	llm, provider, model, haveLLM := agent.FromEnv()
	if !haveLLM {
		log.Printf("WARNING: no model key set (ANTHROPIC_API_KEY or GEMINI_API_KEY); /v1/ask will return 503 until one is")
	} else {
		log.Printf("assistant model: %s (%s)", model, provider)
		ag = &agent.Agent{LLM: llm, Tools: tools, Cfg: agent.DefaultConfig()}
	}

	auth := api.ParseTokens(config.Str("API_TOKENS", ""))
	lim := &limiter{buckets: map[string]*bucket{}, rate: 10.0 / 60, burst: 5}
	sem := make(chan struct{}, config.Int("ASSISTANT_CONCURRENCY", 4))

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	mux.HandleFunc("GET /v1/status", func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"enabled": ag != nil, "model": model, "provider": provider})
	})
	mux.HandleFunc("POST /v1/ask", auth.Require(func(w http.ResponseWriter, r *http.Request) {
		if ag == nil {
			http.Error(w, `{"error":"assistant disabled: no ANTHROPIC_API_KEY or GEMINI_API_KEY is configured"}`, http.StatusServiceUnavailable)
			return
		}
		who := string(api.RoleFrom(r)) + ":" + r.RemoteAddr
		if !lim.allow(who) {
			http.Error(w, `{"error":"rate limit exceeded (10 questions/minute)"}`, http.StatusTooManyRequests)
			return
		}
		select {
		case sem <- struct{}{}:
			defer func() { <-sem }()
		default:
			http.Error(w, `{"error":"assistant is busy, retry shortly"}`, http.StatusServiceUnavailable)
			return
		}
		var body askBody
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Question) == "" {
			http.Error(w, `{"error":"body must be {\"question\": string, \"history\": [...]}"}`, http.StatusBadRequest)
			return
		}
		var hist []agent.Turn
		for _, h := range body.History {
			if len(hist) >= 12 {
				break
			}
			hist = append(hist, agent.Turn{Role: h.Role, Text: h.Text})
		}

		stream := r.URL.Query().Get("stream") == "1"
		enc := json.NewEncoder(w)
		fl, _ := w.(http.Flusher)
		if stream {
			w.Header().Set("Content-Type", "application/x-ndjson")
		} else {
			w.Header().Set("Content-Type", "application/json")
		}
		rctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
		defer cancel()
		res := ag.Run(rctx, body.Question, hist, func(e agent.Event) {
			if stream {
				enc.Encode(e)
				if fl != nil {
					fl.Flush()
				}
			}
		})
		_ = db.Audit(context.Background(), pg, "assistant:"+string(api.RoleFrom(r)), "ask", map[string]any{
			"question": truncate(body.Question, 500), "steps": res.Steps, "tool_calls": res.ToolCalls,
			"tokens_in": res.Usage.InputTokens, "tokens_out": res.Usage.OutputTokens,
			"injections": res.Injections, "proposed": res.ProposedAction, "error": res.Error, "ms": res.LatencyMs})
		if stream {
			enc.Encode(map[string]any{"type": "result", "result": res})
			return
		}
		enc.Encode(res)
	}, api.RoleOperator, api.RoleAgent, api.RoleViewer))

	mux.Handle("/", http.NotFoundHandler())
	srv := &http.Server{Addr: addr, Handler: cors(mux), ReadHeaderTimeout: 5 * time.Second}
	obs.Serve(ctx, config.Str("OPS_ADDR", ":9102"), nil)
	go func() { <-ctx.Done(); srv.Close() }()
	log.Printf("assistant listening on %s", addr)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}

func flag_str(key, def string) string { return config.Str(key, def) }

func truncate(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func cors(next http.Handler) http.Handler {
	origin := config.Str("CORS_ORIGIN", "*")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
