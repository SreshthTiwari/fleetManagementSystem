// Command api is the control-plane service: REST, gRPC and WebSocket endpoints,
// ride dispatch and approval workflows.
package main

import (
	"context"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/api"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/bus"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/config"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/db"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/dispatch"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/geo"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/obs"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/readmodel"
)

func main() {
	httpAddr := flag.String("http", config.Str("HTTP_ADDR", ":8080"), "REST/WebSocket listen address")
	grpcAddr := flag.String("grpc", config.Str("GRPC_ADDR", ":9090"), "gRPC listen address")
	opsAddr := flag.String("ops", config.Str("OPS_ADDR", ":9101"), "metrics listen address")
	matcher := flag.String("matcher", config.Str("MATCHER", "grid"), "grid | naive")
	instance := flag.String("id", config.Str("HOSTNAME", "api-1"), "instance id (private consumer group suffix)")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer obs.InitTracing(ctx, "fleet-api")()
	defer stop()

	pool, err := db.Connect(ctx, config.Str("POSTGRES_URL", config.DefaultPostgres), 24)
	if err != nil {
		log.Fatal(err)
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool); err != nil {
		log.Fatal(err)
	}
	rm := readmodel.NewRedis(config.Str("REDIS_ADDR", config.DefaultRedis))
	defer rm.Close()
	if err := rm.Ping(ctx); err != nil {
		log.Fatalf("redis: %v", err)
	}
	brokers := config.List("KAFKA_BROKERS", config.DefaultBrokers)
	prod, err := bus.NewProducer(brokers)
	if err != nil {
		log.Fatal(err)
	}
	defer prod.Close()

	p := dispatch.DefaultParams()
	var m dispatch.Matcher
	if *matcher == "naive" {
		m = dispatch.NewNaive(p)
	} else {
		m = dispatch.NewGrid(p, geo.SanFrancisco)
	}
	view := api.NewView(m)
	hub := api.NewHub()
	svc := api.NewService(pool, rm, prod, m, view, hub)

	// Warm start from the Redis read model, then tail Kafka.
	if states, err := rm.All(ctx); err == nil {
		view.Preload(states)
		log.Printf("preloaded %d vehicles from redis", len(states))
	}
	ing := api.NewIngest(svc, brokers, *instance, config.Dur("SILENCE_TIMEOUT", 8*time.Second))
	go func() {
		if err := ing.Run(ctx); err != nil {
			log.Printf("ingest: %v", err)
		}
	}()

	tokens := config.Str("API_TOKENS", "")
	auth := api.ParseTokens(tokens)
	if tokens == "" {
		log.Printf("WARNING: API_TOKENS unset, authentication is DISABLED (every caller is an operator)")
	}

	srv := &http.Server{Addr: *httpAddr, Handler: svc.Handler(auth, config.Str("CORS_ORIGIN", "*")),
		ReadHeaderTimeout: 5 * time.Second}
	go func() {
		log.Printf("REST/WS listening on %s (matcher=%s)", *httpAddr, *matcher)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatal(err)
		}
	}()
	lis, err := net.Listen("tcp", *grpcAddr)
	if err != nil {
		log.Fatal(err)
	}
	gs := api.NewGRPCServer(svc, auth)
	go func() {
		log.Printf("gRPC listening on %s", *grpcAddr)
		if err := gs.Serve(lis); err != nil {
			log.Printf("grpc: %v", err)
		}
	}()
	obs.Serve(ctx, *opsAddr, nil)

	<-ctx.Done()
	log.Printf("shutting down")
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	gs.GracefulStop()
	_ = srv.Shutdown(sctx)
}
