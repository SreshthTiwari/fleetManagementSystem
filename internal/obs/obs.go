// Package obs provides the shared observability plumbing: a Prometheus
// registry, an exact (HDR) latency recorder for benchmarks, and an HTTP server
// exposing /metrics, /healthz and pprof.
package obs

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/pprof"
	"sync"
	"time"

	"github.com/HdrHistogram/hdrhistogram-go"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Reg is the process-wide registry.
var Reg = func() *prometheus.Registry {
	r := prometheus.NewRegistry()
	r.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	return r
}()

// Latency records durations with microsecond resolution up to 10 minutes and
// reports exact percentiles. Unlike a Prometheus histogram it does not bucket,
// which matters when quoting p99 in benchmark results.
type Latency struct {
	mu sync.Mutex
	h  *hdrhistogram.Histogram
}

func NewLatency() *Latency {
	return &Latency{h: hdrhistogram.New(1, int64(10*time.Minute/time.Microsecond), 3)}
}

// RecordMany records a batch of observations under one lock acquisition.
func (l *Latency) RecordMany(ds []time.Duration) {
	l.mu.Lock()
	for _, d := range ds {
		us := d.Microseconds()
		if us < 1 {
			us = 1
		}
		_ = l.h.RecordValue(us)
	}
	l.mu.Unlock()
}

// Summary is a percentile snapshot in milliseconds.
type Summary struct {
	Count  int64   `json:"count"`
	MeanMs float64 `json:"mean_ms"`
	P50Ms  float64 `json:"p50_ms"`
	P95Ms  float64 `json:"p95_ms"`
	P99Ms  float64 `json:"p99_ms"`
	MaxMs  float64 `json:"max_ms"`
}

func (l *Latency) Snapshot() Summary {
	l.mu.Lock()
	defer l.mu.Unlock()
	ms := func(v int64) float64 { return float64(v) / 1000 }
	return Summary{Count: l.h.TotalCount(), MeanMs: l.h.Mean() / 1000,
		P50Ms: ms(l.h.ValueAtQuantile(50)), P95Ms: ms(l.h.ValueAtQuantile(95)),
		P99Ms: ms(l.h.ValueAtQuantile(99)), MaxMs: ms(l.h.Max())}
}

func (l *Latency) Reset() { l.mu.Lock(); l.h.Reset(); l.mu.Unlock() }

// Serve runs the ops HTTP server until ctx is cancelled. extra may register
// additional handlers.
func Serve(ctx context.Context, addr string, extra func(*http.ServeMux)) {
	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.HandlerFor(Reg, promhttp.HandlerOpts{}))
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	if extra != nil {
		extra(mux)
	}
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Printf("obs server: %v", err)
		}
	}()
	go func() {
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		srv.Shutdown(c)
	}()
}

// LatencyHandler serves a Latency as JSON; ?reset=1 clears it afterwards.
func LatencyHandler(l *Latency) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s := l.Snapshot()
		if r.URL.Query().Get("reset") == "1" {
			l.Reset()
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(s)
	}
}
