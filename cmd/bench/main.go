// Command bench provides load-test and verification helpers for the benchmark
// scripts in scripts/bench-*.sh.
//
//	bench dispatch -url http://127.0.0.1:8080 -token T -concurrency 64 -duration 20s
//	bench verify   -seq-base 1000000 -emitted 3000000
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"math/rand"
	"net/http"
	"os"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/config"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/db"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/readmodel"
)

func main() {
	if len(os.Args) < 2 {
		log.Fatal("usage: bench dispatch|verify [flags]")
	}
	switch os.Args[1] {
	case "dispatch":
		dispatchLoad(os.Args[2:])
	case "verify":
		verify(os.Args[2:])
	default:
		log.Fatalf("unknown subcommand %q", os.Args[1])
	}
}

type dispatchOut struct {
	Concurrency int     `json:"concurrency"`
	DurationS   float64 `json:"duration_s"`
	Requests    int64   `json:"requests"`
	Assigned    int64   `json:"assigned"`
	NoVehicle   int64   `json:"no_vehicle_409"`
	Errors      int64   `json:"errors"`
	RPS         float64 `json:"requests_per_s"`
	P50Ms       float64 `json:"p50_ms"`
	P95Ms       float64 `json:"p95_ms"`
	P99Ms       float64 `json:"p99_ms"`
	// DoubleAssigned is the number of vehicles that ended up with more than one
	// active trip in PostgreSQL. It must be zero.
	DoubleAssigned int `json:"double_assigned_vehicles"`
	ActiveTrips    int `json:"active_trips_in_db"`
}

func dispatchLoad(args []string) {
	fs := flag.NewFlagSet("dispatch", flag.ExitOnError)
	url := fs.String("url", "http://127.0.0.1:8080", "API base URL")
	token := fs.String("token", "", "operator bearer token")
	conc := fs.Int("concurrency", 64, "concurrent clients")
	dur := fs.Duration("duration", 20*time.Second, "test duration")
	out := fs.String("out", "", "write JSON here")
	_ = fs.Parse(args)

	hc := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: *conc * 2}}
	var wg sync.WaitGroup
	var reqs, ok, none, errs atomic.Int64
	var mu sync.Mutex
	var lats []float64
	end := time.Now().Add(*dur)
	for w := 0; w < *conc; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			r := rand.New(rand.NewSource(int64(w) + time.Now().UnixNano()))
			for time.Now().Before(end) {
				lat := 37.70 + r.Float64()*0.11
				lon := -122.51 + r.Float64()*0.13
				body, _ := json.Marshal(map[string]float64{"pickup_lat": lat, "pickup_lon": lon,
					"drop_lat": lat + 0.01, "drop_lon": lon + 0.01})
				req, _ := http.NewRequest("POST", *url+"/api/v1/trips", bytes.NewReader(body))
				req.Header.Set("Authorization", "Bearer "+*token)
				req.Header.Set("Idempotency-Key", fmt.Sprintf("bench-%d-%d-%d", time.Now().UnixNano(), w, r.Int()))
				t := time.Now()
				resp, err := hc.Do(req)
				d := time.Since(t)
				reqs.Add(1)
				if err != nil {
					errs.Add(1)
					continue
				}
				io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
				switch resp.StatusCode {
				case 201:
					ok.Add(1)
				case 409:
					none.Add(1)
				default:
					errs.Add(1)
				}
				mu.Lock()
				lats = append(lats, float64(d.Microseconds())/1000)
				mu.Unlock()
			}
		}(w)
	}
	wg.Wait()
	sort.Float64s(lats)
	q := func(p float64) float64 {
		if len(lats) == 0 {
			return 0
		}
		return lats[min(len(lats)-1, int(float64(len(lats))*p))]
	}
	res := dispatchOut{Concurrency: *conc, DurationS: dur.Seconds(), Requests: reqs.Load(), Assigned: ok.Load(),
		NoVehicle: none.Load(), Errors: errs.Load(), RPS: float64(reqs.Load()) / dur.Seconds(),
		P50Ms: q(0.50), P95Ms: q(0.95), P99Ms: q(0.99)}

	ctx := context.Background()
	if pg, err := db.Connect(ctx, config.Str("POSTGRES_URL", config.DefaultPostgres), 2); err == nil {
		defer pg.Close()
		_ = pg.QueryRow(ctx, `SELECT count(*) FROM trips WHERE status IN ('assigned','picked_up')`).Scan(&res.ActiveTrips)
		_ = pg.QueryRow(ctx, `SELECT count(*) FROM (SELECT vehicle_id FROM trips WHERE status IN ('assigned','picked_up')
			GROUP BY vehicle_id HAVING count(*) > 1) x`).Scan(&res.DoubleAssigned)
	}
	b, _ := json.MarshalIndent(res, "", "  ")
	fmt.Println(string(b))
	if *out != "" {
		_ = os.WriteFile(*out, b, 0o644)
	}
}

// verify reconciles what the simulator emitted against what the platform
// recorded. For each vehicle the read model holds last_seq (highest applied)
// and missed (sequence gaps the processor observed). With a known seq base,
// applied = last_seq - base, and loss = emitted - applied (gaps in the middle
// are included in `missed`, so they are not double counted).
func verify(args []string) {
	fs := flag.NewFlagSet("verify", flag.ExitOnError)
	base := fs.Uint64("seq-base", 0, "simulator -seq-base")
	emitted := fs.Uint64("emitted", 0, "samples the simulator reports having emitted")
	out := fs.String("out", "", "write JSON here")
	_ = fs.Parse(args)
	rm := readmodel.NewRedis(config.Str("REDIS_ADDR", config.DefaultRedis))
	defer rm.Close()
	states, err := rm.All(context.Background())
	if err != nil {
		log.Fatal(err)
	}
	var applied, missed, dup uint64
	for _, s := range states {
		if s.LastSeq > *base {
			applied += s.LastSeq - *base
		}
		missed += s.Missed
		dup += s.Duplicates
	}
	res := map[string]any{"vehicles": len(states), "emitted": *emitted, "highest_seq_sum": applied,
		"gaps_observed": missed, "events_lost": int64(*emitted) - int64(applied), "duplicates_suppressed_after_restart": dup}
	b, _ := json.MarshalIndent(res, "", "  ")
	fmt.Println(string(b))
	if *out != "" {
		_ = os.WriteFile(*out, b, 0o644)
	}
}
