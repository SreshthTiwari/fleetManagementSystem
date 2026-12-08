// Command mcp runs the MCP server that exposes fleet tools to AI clients,
// over stdio (for local MCP clients such as desktop assistants) or HTTP (for the
// assistant service).
package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/config"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/db"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/mcp"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/rag"
	"github.com/SreshthTiwari/fleetManagementSystem/knowledge"
)

func main() {
	transport := flag.String("transport", config.Str("MCP_TRANSPORT", "http"), "stdio | http")
	addr := flag.String("addr", config.Str("MCP_ADDR", ":8100"), "HTTP listen address")
	apiURL := flag.String("api", config.Str("API_URL", "http://127.0.0.1:8080"), "control-plane base URL")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pg, err := db.Connect(ctx, config.Str("POSTGRES_URL", config.DefaultPostgres), 4)
	if err != nil {
		log.Fatal(err)
	}
	defer pg.Close()
	if err := db.Migrate(ctx, pg); err != nil {
		log.Fatal(err)
	}
	store := rag.NewStore(pg, rag.HashEmbedder{})
	if _, err := store.IndexDir(ctx, knowledge.FS, "docs", "runbook"); err != nil {
		log.Fatalf("index runbooks: %v", err)
	}
	if _, err := store.IndexDir(ctx, knowledge.FS, "incidents", "postmortem"); err != nil {
		log.Fatalf("index postmortems: %v", err)
	}
	go func() { // fold resolved live incidents into the knowledge base
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			if n, err := store.IndexResolvedIncidents(ctx, 200); err != nil {
				log.Printf("index incidents: %v", err)
			} else if n > 0 {
				log.Printf("indexed %d resolved incidents", n)
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()

	backend := mcp.NewRESTBackend(*apiURL, config.Str("API_TOKEN", ""), mcp.StoreSearcher{S: store})
	srv := mcp.NewServer("fleet-mcp-server", "1.0.0")
	srv.Audit = func(r mcp.CallRecord) {
		actx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = db.Audit(actx, pg, "mcp", "tool_call", map[string]any{"tool": r.Tool, "args": r.Args,
			"error": r.Err, "rejected": r.Rejected, "ms": r.Duration.Milliseconds()})
	}
	mcp.RegisterTools(srv, backend)

	if *transport == "stdio" {
		log.SetOutput(os.Stderr) // stdout is the protocol channel
		if err := srv.ServeStdio(ctx, os.Stdin, os.Stdout); err != nil && ctx.Err() == nil {
			log.Fatal(err)
		}
		return
	}
	mux := http.NewServeMux()
	mux.Handle("/mcp", srv.HTTPHandler(config.Str("MCP_TOKEN", "")))
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	hs := &http.Server{Addr: *addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { <-ctx.Done(); hs.Close() }()
	log.Printf("MCP server on %s (tools: %v)", *addr, srv.ToolNames())
	if err := hs.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}
