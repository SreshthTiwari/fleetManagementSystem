// Command processor runs one member of the stream-processing consumer group.
// Run several instances to scale horizontally (up to one per telemetry partition).
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/bus"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/config"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/db"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/obs"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/processor"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/readmodel"
)

func main() {
	cfg := processor.DefaultConfig()
	mode := flag.String("mode", config.Str("PROCESSOR_MODE", "batched"), "batched | naive (baseline)")
	flag.StringVar(&cfg.Group, "group", config.Str("PROCESSOR_GROUP", cfg.Group), "consumer group")
	flag.IntVar(&cfg.MaxPoll, "max-poll", cfg.MaxPoll, "max records per poll")
	flag.IntVar(&cfg.Workers, "workers", cfg.Workers, "partition worker goroutines")
	flag.DurationVar(&cfg.SilenceTimeout, "silence-timeout", config.Dur("SILENCE_TIMEOUT", cfg.SilenceTimeout), "declare comm failure after this much silence")
	sample := flag.Int("sample-every", int(cfg.SampleEvery), "persist 1 in N samples to Postgres (0 = off)")
	ops := flag.String("ops", config.Str("OPS_ADDR", ":9100"), "metrics/health listen address")
	id := flag.String("id", config.Str("HOSTNAME", "processor"), "instance id for logs")
	flag.Parse()
	cfg.Mode = processor.Mode(*mode)
	cfg.SampleEvery = uint64(*sample)
	cfg.InstanceID = *id
	cfg.Brokers = config.List("KAFKA_BROKERS", config.DefaultBrokers)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer obs.InitTracing(ctx, "fleet-processor")()
	defer stop()

	pool, err := db.Connect(ctx, config.Str("POSTGRES_URL", config.DefaultPostgres), 16)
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
	prod, err := bus.NewProducer(cfg.Brokers)
	if err != nil {
		log.Fatal(err)
	}

	p := processor.New(cfg, rm, pool, prod)
	obs.Serve(ctx, *ops, func(mux *http.ServeMux) {
		mux.HandleFunc("/debug/latency", obs.LatencyHandler(p.Latency))
		mux.HandleFunc("/debug/stats", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(p.Stats().Snapshot())
		})
	})
	log.Printf("[%s] processor starting: group=%s mode=%s workers=%d", cfg.InstanceID, cfg.Group, cfg.Mode, cfg.Workers)
	if err := p.Run(ctx); err != nil {
		log.Fatalf("run: %v", err)
	}
	log.Printf("[%s] drained; flushing producer", cfg.InstanceID)
	fctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = prod.Flush(fctx)
	prod.Close()
	log.Printf("[%s] shutdown complete: %s", cfg.InstanceID, fmt.Sprint(p.Stats().Snapshot()))
}
