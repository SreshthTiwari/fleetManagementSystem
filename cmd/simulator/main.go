// Command simulator runs a configurable fleet of simulated vehicles and
// publishes their telemetry to Kafka. It also consumes dispatch commands so the
// control loop is closed: assigned vehicles actually drive to the pickup.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/bus"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/config"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/events"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/sim"
)

type sink struct {
	p     *bus.Producer
	codec string
	ctx   context.Context
	bufs  sync.Pool
}

func (s *sink) Telemetry(t events.Telemetry) {
	switch s.codec {
	case events.CTBinary:
		b := s.bufs.Get().(*[]byte)
		*b = t.AppendBinary((*b)[:0])
		// The producer retains the slice until acked, so copy out of the pool.
		out := append([]byte(nil), *b...)
		s.bufs.Put(b)
		s.p.Produce(s.ctx, events.TopicTelemetry, t.VehicleID, out, events.CTBinary)
	default:
		b, err := events.EncodeJSON(events.TypeTelemetry, events.TelemetryVersion, t)
		if err != nil {
			return
		}
		s.p.Produce(s.ctx, events.TopicTelemetry, t.VehicleID, b, events.CTJSON)
	}
}

func (s *sink) Trip(t events.TripEvent) {
	b, err := events.EncodeJSON(events.TypeTrip, events.TripVersion, t)
	if err != nil {
		return
	}
	s.p.Produce(s.ctx, events.TopicTrips, t.VehicleID, b, events.CTJSON)
}

func main() {
	cfg := sim.DefaultConfig()
	flag.IntVar(&cfg.Vehicles, "vehicles", config.Int("SIM_VEHICLES", 10000), "number of vehicles")
	flag.DurationVar(&cfg.ReportEvery, "report-every", config.Dur("SIM_REPORT_EVERY", time.Second), "per-vehicle reporting interval (10k vehicles @ 200ms = 50k events/s)")
	flag.Float64Var(&cfg.TimeScale, "time-scale", 20, "simulated seconds per wall second")
	flag.IntVar(&cfg.Workers, "workers", 8, "simulation worker goroutines")
	flag.Int64Var(&cfg.Seed, "seed", 1, "RNG seed (same seed => same fleet)")
	codec := flag.String("codec", config.Str("SIM_CODEC", events.CTJSON), "json | bin")
	admin := flag.String("admin", config.Str("SIM_ADMIN", ":8090"), "admin HTTP listen address")
	duration := flag.Duration("duration", 0, "stop after this long (0 = run until signalled)")
	flag.Float64Var(&cfg.Chaos.CommLossPerHour, "chaos-comm-loss", 0.2, "comm-loss faults per vehicle-hour (simulated)")
	flag.Float64Var(&cfg.Chaos.StuckPerHour, "chaos-stuck", 0.2, "stuck faults per vehicle-hour")
	flag.Float64Var(&cfg.Chaos.BatteryPerHour, "chaos-battery", 0.1, "battery faults per vehicle-hour")
	flag.Float64Var(&cfg.Chaos.GPSGlitchPerHr, "chaos-gps", 0.1, "GPS glitches per vehicle-hour")
	flag.Float64Var(&cfg.Chaos.OverheatPerHour, "chaos-overheat", 0.05, "motor overheat faults per vehicle-hour")
	flag.Uint64Var(&cfg.SeqBase, "seq-base", 0, "initial per-vehicle sequence number (0 = unix ms at start); fixed value lets benchmarks account for every event")
	noCommands := flag.Bool("no-commands", false, "do not consume the commands topic")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *duration > 0 {
		var c context.CancelFunc
		ctx, c = context.WithTimeout(ctx, *duration)
		defer c()
	}

	brokers := config.List("KAFKA_BROKERS", config.DefaultBrokers)
	p, err := bus.NewProducer(brokers)
	if err != nil {
		log.Fatal(err)
	}
	// Producer uses a context that outlives ctx so shutdown can flush.
	s := &sink{p: p, codec: *codec, ctx: context.Background(),
		bufs: sync.Pool{New: func() any { b := make([]byte, 0, 256); return &b }}}

	fleet := sim.NewFleet(cfg)
	log.Printf("simulator: %d vehicles, report-every=%s, codec=%s, workers=%d",
		cfg.Vehicles, cfg.ReportEvery, *codec, cfg.Workers)

	if !*noCommands {
		go consumeCommands(ctx, brokers, fleet)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	mux.HandleFunc("/stats", func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"vehicles": fleet.Size(), "emitted": fleet.Emitted(),
			"kafka_acked": p.Sent.Load(), "kafka_errors": p.Errors.Load(),
		})
	})
	// POST /inject?vehicle=veh-000001&fault=stuck&duration=2m
	mux.HandleFunc("/inject", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		k, err := sim.ParseFaultKind(r.URL.Query().Get("fault"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		d, _ := time.ParseDuration(r.URL.Query().Get("duration"))
		if err := fleet.Inject(r.URL.Query().Get("vehicle"), k, d); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	})
	srv := &http.Server{Addr: *admin, Handler: mux}
	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Printf("admin: %v", err)
		}
	}()

	go func() { // periodic progress line
		t := time.NewTicker(5 * time.Second)
		defer t.Stop()
		var last uint64
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				n := fleet.Emitted()
				log.Printf("emitted=%d (%.0f ev/s) acked=%d errors=%d", n, float64(n-last)/5, p.Sent.Load(), p.Errors.Load())
				last = n
			}
		}
	}()

	fleet.Run(ctx, s)

	log.Printf("shutting down: flushing producer")
	fctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := p.Flush(fctx); err != nil {
		log.Printf("flush: %v", err)
	}
	p.Close()
	_ = srv.Shutdown(fctx)
	log.Printf("done: emitted=%d acked=%d errors=%d", fleet.Emitted(), p.Sent.Load(), p.Errors.Load())
}

func consumeCommands(ctx context.Context, brokers []string, fleet *sim.Fleet) {
	cl, err := kgo.NewClient(
		kgo.SeedBrokers(brokers...),
		kgo.ConsumerGroup("simulator"),
		kgo.ConsumeTopics(events.TopicCommands),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtEnd()),
	)
	if err != nil {
		log.Printf("commands consumer: %v", err)
		return
	}
	defer cl.Close()
	for ctx.Err() == nil {
		fetches := cl.PollFetches(ctx)
		fetches.EachRecord(func(r *kgo.Record) {
			env, err := events.DecodeEnvelope(r.Value)
			if err != nil || env.Type != events.TypeCommand {
				return
			}
			var c events.Command
			if json.Unmarshal(env.Payload, &c) == nil {
				if err := fleet.Send(c); err != nil {
					log.Printf("command %s: %v", c.ID, err)
				}
			}
		})
	}
}
