// Package processor is the stateful stream-processing service. It consumes
// telemetry and trip events from Kafka as a consumer-group member and:
//
//   - deduplicates by (vehicle, seq) so redelivery is harmless,
//   - runs anomaly detection,
//   - maintains the Redis read model and PostgreSQL history,
//   - publishes incidents,
//   - routes poison messages to a dead-letter topic,
//   - commits offsets only after every sink has acknowledged the batch.
//
// Delivery is at-least-once; all sinks are idempotent, which yields effectively
// exactly-once state.
package processor

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"log"
	"math/rand"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/twmb/franz-go/pkg/kgo"
	"golang.org/x/sync/errgroup"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/anomaly"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/bus"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/db"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/events"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/fleet"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/obs"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/readmodel"
)

// Mode selects the processing strategy. "batched" is the optimised path;
// "naive" is the deliberately simple baseline used in benchmarks.
type Mode string

const (
	ModeBatched Mode = "batched"
	ModeNaive   Mode = "naive"
)

type Config struct {
	Brokers        []string
	Group          string
	Mode           Mode
	MaxPoll        int
	Workers        int
	SilenceTimeout time.Duration
	SampleEvery    uint64 // persist 1 in N telemetry samples to PostgreSQL
	Anomaly        anomaly.Config
	InstanceID     string
}

func DefaultConfig() Config {
	return Config{Group: "fleet-processor", Mode: ModeBatched, MaxPoll: 5000,
		Workers: runtime.GOMAXPROCS(0), SilenceTimeout: 8 * time.Second, SampleEvery: 30,
		Anomaly: anomaly.DefaultConfig()}
}

type Processor struct {
	cfg   Config
	Store *fleet.Store
	rm    *readmodel.Redis
	pg    *pgxpool.Pool
	prod  *bus.Producer
	cl    *kgo.Client

	Latency   *obs.Latency // cumulative, for benchmarks
	window    *obs.Latency // reset every heartbeat, for the dashboard
	lag       atomic.Int64
	lastBatch atomic.Int64 // unix nano of last completed poll loop iteration
	stats     Stats
}

// Stats are cumulative counters, exposed for tests and benchmarks.
type Stats struct {
	Processed  atomic.Uint64
	Duplicates atomic.Uint64
	DLQ        atomic.Uint64
	Gaps       atomic.Uint64
	Incidents  atomic.Uint64
	Retries    atomic.Uint64
	Batches    atomic.Uint64
}

func New(cfg Config, rm *readmodel.Redis, pg *pgxpool.Pool, prod *bus.Producer) *Processor {
	return &Processor{cfg: cfg, Store: fleet.NewStore(cfg.Anomaly), rm: rm, pg: pg, prod: prod,
		Latency: obs.NewLatency(), window: obs.NewLatency()}
}

func (p *Processor) Stats() *Stats { return &p.stats }

// Run consumes until ctx is cancelled, finishing and committing the in-flight
// batch before returning (graceful shutdown).
func (p *Processor) Run(ctx context.Context) error {
	opts := []kgo.Opt{
		kgo.SeedBrokers(p.cfg.Brokers...),
		kgo.ConsumerGroup(p.cfg.Group),
		kgo.ConsumeTopics(events.TopicTelemetry, events.TopicTrips),
		kgo.DisableAutoCommit(),
		kgo.BlockRebalanceOnPoll(),
		kgo.FetchMaxBytes(16 << 20),
		kgo.FetchMaxPartitionBytes(4 << 20),
		kgo.SessionTimeout(10 * time.Second),
		kgo.HeartbeatInterval(2 * time.Second),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()),
		kgo.OnPartitionsRevoked(func(_ context.Context, _ *kgo.Client, m map[string][]int32) {
			p.dropPartitions(m)
			mRebalances.WithLabelValues("revoked").Inc()
		}),
		kgo.OnPartitionsLost(func(_ context.Context, _ *kgo.Client, m map[string][]int32) {
			p.dropPartitions(m)
			mRebalances.WithLabelValues("lost").Inc()
		}),
		kgo.OnPartitionsAssigned(func(_ context.Context, _ *kgo.Client, m map[string][]int32) {
			mRebalances.WithLabelValues("assigned").Inc()
			log.Printf("[%s] assigned: %v", p.cfg.InstanceID, m)
		}),
	}
	cl, err := kgo.NewClient(opts...)
	if err != nil {
		return err
	}
	p.cl = cl
	defer cl.Close() // leaves the group so partitions are reassigned promptly

	var wg sync.WaitGroup
	sweepCtx, stopSweep := context.WithCancel(ctx)
	wg.Add(1)
	go func() { defer wg.Done(); p.sweepSilent(sweepCtx) }()
	go p.gaugeLoop(sweepCtx)
	go p.heartbeat(sweepCtx)
	defer func() { stopSweep(); wg.Wait() }()

	p.lastBatch.Store(time.Now().UnixNano())
	for ctx.Err() == nil {
		pollCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		fetches := cl.PollRecords(pollCtx, p.cfg.MaxPoll)
		cancel()
		if fetches.IsClientClosed() {
			return nil
		}
		fetches.EachError(func(t string, part int32, err error) {
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
				return
			}
			log.Printf("fetch error %s/%d: %v", t, part, err)
		})
		recs := fetches.Records()
		if len(recs) == 0 {
			p.lastBatch.Store(time.Now().UnixNano())
			cl.AllowRebalance()
			continue
		}
		p.recordLag(fetches)
		// Sinks use a context that survives shutdown so the batch we already
		// pulled is always completed and committed.
		bctx, bcancel := context.WithTimeout(context.WithoutCancel(ctx), 60*time.Second)
		var perr error
		if p.cfg.Mode == ModeNaive {
			perr = p.processNaive(bctx, recs)
		} else {
			perr = p.processBatch(bctx, recs)
		}
		bcancel()
		if perr != nil {
			// Not committed => redelivered after restart/rebalance.
			log.Printf("batch failed (will be redelivered): %v", perr)
			cl.AllowRebalance()
			if ctx.Err() == nil {
				time.Sleep(500 * time.Millisecond)
			}
			continue
		}
		cctx, ccancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		if err := cl.CommitRecords(cctx, recs...); err != nil {
			log.Printf("commit: %v", err)
		}
		ccancel()
		cl.AllowRebalance()
		p.stats.Batches.Add(1)
		mBatch.Observe(float64(len(recs)))
		p.lastBatch.Store(time.Now().UnixNano())
	}
	return nil
}

func (p *Processor) dropPartitions(m map[string][]int32) {
	parts := map[int32]bool{}
	for _, ps := range m[events.TopicTelemetry] {
		parts[ps] = true
	}
	if n := p.Store.EvictPartitions(parts); n > 0 {
		log.Printf("[%s] evicted %d vehicles from revoked partitions", p.cfg.InstanceID, n)
	}
}

func (p *Processor) recordLag(f kgo.Fetches) {
	var lag int64
	f.EachPartition(func(fp kgo.FetchTopicPartition) {
		if n := len(fp.Records); n > 0 {
			lag += fp.HighWatermark - (fp.Records[n-1].Offset + 1)
		}
	})
	mLag.Set(float64(lag))
	p.lag.Store(lag)
}

// ---- batched (optimised) path ---------------------------------------------

type partOut struct {
	states    map[string]fleet.State
	incidents []events.Incident
	resolves  []events.Incident
	samples   []events.Telemetry
	health    []db.HealthRow
	trips     []events.TripEvent
	dlq       []*kgo.Record
	prodTS    []time.Time
	dups, gap uint64
	ok        uint64
}

func (p *Processor) processBatch(ctx context.Context, recs []*kgo.Record) error {
	ctx, span := obs.Tracer("fleet/processor").Start(ctx, "processor.batch",
		trace.WithAttributes(attribute.Int("records", len(recs)), attribute.String("instance", p.cfg.InstanceID)))
	defer span.End()
	// 1. Group by partition: a vehicle always maps to one partition, so
	// processing partitions in parallel preserves per-vehicle order.
	type key struct {
		topic string
		part  int32
	}
	groups := map[key][]*kgo.Record{}
	for _, r := range recs {
		k := key{r.Topic, r.Partition}
		groups[k] = append(groups[k], r)
	}

	// 2. Hydrate unseen vehicles from Redis so restarts keep dedupe state.
	if err := p.hydrate(ctx, recs); err != nil {
		return fmt.Errorf("hydrate: %w", err)
	}

	// 3. Process partitions concurrently, bounded by Workers.
	outs := make([]*partOut, 0, len(groups))
	var mu sync.Mutex
	g, _ := errgroup.WithContext(ctx)
	g.SetLimit(p.cfg.Workers)
	for k, rs := range groups {
		k, rs := k, rs
		g.Go(func() error {
			o := p.processPartition(k.topic, rs)
			mu.Lock()
			outs = append(outs, o)
			mu.Unlock()
			return nil
		})
	}
	_ = g.Wait()

	// 4. Merge.
	merged := &partOut{states: map[string]fleet.State{}}
	for _, o := range outs {
		for id, s := range o.states {
			merged.states[id] = s
		}
		merged.incidents = append(merged.incidents, o.incidents...)
		merged.resolves = append(merged.resolves, o.resolves...)
		merged.samples = append(merged.samples, o.samples...)
		merged.health = append(merged.health, o.health...)
		merged.trips = append(merged.trips, o.trips...)
		merged.dlq = append(merged.dlq, o.dlq...)
		merged.prodTS = append(merged.prodTS, o.prodTS...)
		p.stats.Duplicates.Add(o.dups)
		p.stats.Gaps.Add(o.gap)
		p.stats.Processed.Add(o.ok)
		mRecords.WithLabelValues("ok").Add(float64(o.ok))
		mRecords.WithLabelValues("duplicate").Add(float64(o.dups))
	}

	// 5. Flush all sinks concurrently; every one must succeed before commit.
	states := make([]fleet.State, 0, len(merged.states))
	for _, s := range merged.states {
		states = append(states, s)
	}
	g2, gctx := errgroup.WithContext(ctx)
	g2.Go(func() error {
		return p.retry(gctx, "redis", func() error {
			_, sp := obs.Tracer("fleet/processor").Start(gctx, "sink.redis")
			t := time.Now()
			err := p.rm.Write(gctx, states)
			sp.End()
			mFlush.WithLabelValues("redis").Observe(time.Since(t).Seconds())
			return err
		})
	})
	g2.Go(func() error {
		return p.retry(gctx, "postgres", func() error {
			_, sp := obs.Tracer("fleet/processor").Start(gctx, "sink.postgres")
			t := time.Now()
			err := db.WriteBatch(gctx, p.pg, &db.Batch{Incidents: merged.incidents,
				Resolutions: merged.resolves, Samples: merged.samples, Health: merged.health, Trips: merged.trips})
			sp.End()
			mFlush.WithLabelValues("postgres").Observe(time.Since(t).Seconds())
			return err
		})
	})
	g2.Go(func() error {
		return p.publishIncidents(gctx, append(merged.incidents, merged.resolves...), merged.dlq)
	})
	if err := g2.Wait(); err != nil {
		return err
	}

	// 6. Latency: produce timestamp -> visible in the read model.
	now := time.Now()
	lat := make([]time.Duration, len(merged.prodTS))
	for i, ts := range merged.prodTS {
		lat[i] = now.Sub(ts)
		mE2E.Observe(lat[i].Seconds())
	}
	p.Latency.RecordMany(lat)
	p.window.RecordMany(lat)
	return nil
}

func (p *Processor) hydrate(ctx context.Context, recs []*kgo.Record) error {
	seen := map[string]int32{}
	for _, r := range recs {
		if r.Topic != events.TopicTelemetry {
			continue
		}
		id := string(r.Key)
		if _, ok := seen[id]; ok || p.Store.Known(id) {
			continue
		}
		seen[id] = r.Partition
	}
	if len(seen) == 0 {
		return nil
	}
	ids := make([]string, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	var states []fleet.State
	err := p.retry(ctx, "redis", func() (e error) { states, e = p.rm.LoadMany(ctx, ids); return })
	if err != nil {
		return err
	}
	for _, st := range states {
		p.Store.Hydrate(st, seen[st.ID])
	}
	return nil
}

func (p *Processor) processPartition(topic string, rs []*kgo.Record) *partOut {
	o := &partOut{states: map[string]fleet.State{}}
	for _, r := range rs {
		if topic == events.TopicTrips {
			p.handleTrip(o, r)
			continue
		}
		p.handleTelemetry(o, r)
	}
	return o
}

func (p *Processor) handleTrip(o *partOut, r *kgo.Record) {
	defer p.recoverToDLQ(o, r)
	env, err := events.DecodeEnvelope(r.Value)
	if err != nil || env.Type != events.TypeTrip {
		p.toDLQ(o, r, "bad trip envelope")
		return
	}
	var te events.TripEvent
	if err := json.Unmarshal(env.Payload, &te); err != nil {
		p.toDLQ(o, r, "bad trip payload: "+err.Error())
		return
	}
	o.trips = append(o.trips, te)
	o.ok++
}

func (p *Processor) handleTelemetry(o *partOut, r *kgo.Record) {
	defer p.recoverToDLQ(o, r)
	t, err := events.DecodeTelemetry(bus.Header(r, "ct"), r.Value)
	if err != nil {
		p.toDLQ(o, r, err.Error())
		return
	}
	// Partition key must equal the vehicle: a mismatch means a misrouted or
	// forged record that would corrupt another vehicle's ordering guarantees.
	if string(r.Key) != t.VehicleID {
		p.toDLQ(o, r, "key/vehicle_id mismatch")
		return
	}
	out := p.Store.Apply(t, r.Partition)
	if out.Duplicate {
		o.dups++
		return
	}
	o.ok++
	o.gap += out.Gap
	o.states[t.VehicleID] = out.State
	// Remember the broker/producer timestamp; latency is measured once the
	// sinks have acknowledged the batch.
	o.prodTS = append(o.prodTS, r.Timestamp)

	if out.Recovered {
		o.resolves = append(o.resolves, events.Incident{VehicleID: t.VehicleID,
			Kind: anomaly.KindCommFailure, DetectedAt: t.TS, Resolved: true})
	}
	for _, f := range out.Result.Findings {
		inc := p.incident(t, f)
		if f.Resolved {
			o.resolves = append(o.resolves, inc)
		} else {
			o.incidents = append(o.incidents, inc)
			p.stats.Incidents.Add(1)
			mIncidents.WithLabelValues(f.Kind).Inc()
		}
	}
	if out.Result.HasDrain {
		o.health = append(o.health, db.HealthRow{VehicleID: t.VehicleID, DrainPctPerKm: out.Result.DrainPctPerKm})
	}
	if p.cfg.SampleEvery > 0 && t.Seq%p.cfg.SampleEvery == 0 {
		o.samples = append(o.samples, t)
	}
}

func (p *Processor) incident(t events.Telemetry, f anomaly.Finding) events.Incident {
	return events.Incident{
		ID:        IncidentID(t.VehicleID, f.Kind, t.Seq, f.Resolved),
		VehicleID: t.VehicleID, Kind: f.Kind, Severity: f.Severity,
		DetectedAt: t.TS, Summary: f.Summary, Evidence: f.Evidence, Resolved: f.Resolved,
	}
}

// IncidentID is deterministic in (vehicle, kind, triggering sequence number) so
// reprocessing the same sample yields the same row, not a duplicate.
func IncidentID(vehicle, kind string, seq uint64, resolved bool) string {
	h := sha1.Sum([]byte(fmt.Sprintf("%s|%s|%d|%t", vehicle, kind, seq, resolved)))
	return "inc-" + hex.EncodeToString(h[:8])
}

func (p *Processor) toDLQ(o *partOut, r *kgo.Record, reason string) {
	o.dlq = append(o.dlq, &kgo.Record{
		Topic: events.TopicDLQ, Key: r.Key, Value: r.Value,
		Headers: append(append([]kgo.RecordHeader(nil), r.Headers...),
			kgo.RecordHeader{Key: "dlq-reason", Value: []byte(reason)},
			kgo.RecordHeader{Key: "dlq-src-topic", Value: []byte(r.Topic)},
			kgo.RecordHeader{Key: "dlq-src-partition", Value: []byte(strconv.Itoa(int(r.Partition)))},
			kgo.RecordHeader{Key: "dlq-src-offset", Value: []byte(strconv.FormatInt(r.Offset, 10))},
		),
	})
	p.stats.DLQ.Add(1)
	mRecords.WithLabelValues("dlq").Inc()
}

func (p *Processor) recoverToDLQ(o *partOut, r *kgo.Record) {
	if rec := recover(); rec != nil {
		p.toDLQ(o, r, fmt.Sprintf("panic: %v", rec))
	}
}

func (p *Processor) publishIncidents(ctx context.Context, incs []events.Incident, dlq []*kgo.Record) error {
	if len(incs) == 0 && len(dlq) == 0 {
		return nil
	}
	rs := make([]*kgo.Record, 0, len(incs)+len(dlq))
	for _, in := range incs {
		b, err := events.EncodeJSON(events.TypeIncident, events.IncidentVersion, in)
		if err != nil {
			continue
		}
		rs = append(rs, &kgo.Record{Topic: events.TopicIncidents, Key: []byte(in.VehicleID), Value: b})
	}
	rs = append(rs, dlq...)
	return p.retry(ctx, "kafka", func() error {
		return p.prod.Client().ProduceSync(ctx, rs...).FirstErr()
	})
}

// ---- naive baseline --------------------------------------------------------

// processNaive handles records strictly one at a time with a Redis round trip,
// a Postgres statement and (via the caller) no batching. It exists only as the
// comparison baseline for the benchmark suite.
func (p *Processor) processNaive(ctx context.Context, recs []*kgo.Record) error {
	for _, r := range recs {
		if r.Topic == events.TopicTrips {
			o := &partOut{}
			p.handleTrip(o, r)
			if err := db.WriteBatch(ctx, p.pg, &db.Batch{Trips: o.trips}); err != nil {
				return err
			}
			continue
		}
		o := &partOut{states: map[string]fleet.State{}}
		if !p.Store.Known(string(r.Key)) {
			if err := p.hydrate(ctx, []*kgo.Record{r}); err != nil {
				return err
			}
		}
		p.handleTelemetry(o, r)
		for _, st := range o.states {
			if err := p.rm.WriteOne(ctx, st); err != nil {
				return err
			}
		}
		if err := db.WriteBatch(ctx, p.pg, &db.Batch{Incidents: o.incidents, Resolutions: o.resolves,
			Samples: o.samples, Health: o.health}); err != nil {
			return err
		}
		if err := p.publishIncidents(ctx, append(o.incidents, o.resolves...), o.dlq); err != nil {
			return err
		}
		p.stats.Duplicates.Add(o.dups)
		p.stats.Processed.Add(o.ok)
		if len(o.prodTS) > 0 {
			d := []time.Duration{time.Since(r.Timestamp)}
			p.Latency.RecordMany(d)
			p.window.RecordMany(d)
		}
	}
	return nil
}

// ---- retry / sweeper -------------------------------------------------------

// retry runs fn with exponential backoff and jitter until it succeeds or ctx
// ends. Sink failures are never skipped: the batch is not committed until they
// succeed, which applies backpressure to the poll loop.
func (p *Processor) retry(ctx context.Context, sink string, fn func() error) error {
	backoff := 50 * time.Millisecond
	for attempt := 0; ; attempt++ {
		err := fn()
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return fmt.Errorf("%s: %w (last error: %v)", sink, ctx.Err(), err)
		}
		p.stats.Retries.Add(1)
		mRetries.WithLabelValues(sink).Inc()
		if attempt%5 == 0 {
			log.Printf("sink %s failed (attempt %d): %v", sink, attempt+1, err)
		}
		sleep := backoff/2 + time.Duration(rand.Int63n(int64(backoff)))
		select {
		case <-ctx.Done():
			return fmt.Errorf("%s: %w (last error: %v)", sink, ctx.Err(), err)
		case <-time.After(sleep):
		}
		if backoff < 2*time.Second {
			backoff *= 2
		}
	}
}

// sweepSilent raises comm_failure incidents for vehicles that stopped
// reporting. It is suspended while the consumer itself is stalled.
func (p *Processor) sweepSilent(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	stalled := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		age := time.Since(time.Unix(0, p.lastBatch.Load()))
		if age > p.cfg.SilenceTimeout/2 {
			stalled = true
			continue
		}
		if stalled {
			p.Store.Grace()
			stalled = false
			continue
		}
		silent := p.Store.Silent(p.cfg.SilenceTimeout)
		if len(silent) == 0 {
			continue
		}
		now := time.Now().UTC()
		var incs []events.Incident
		for _, s := range silent {
			incs = append(incs, events.Incident{
				ID:        IncidentID(s.ID, anomaly.KindCommFailure, s.LastSeq, false),
				VehicleID: s.ID, Kind: anomaly.KindCommFailure, Severity: 3, DetectedAt: now,
				Summary: fmt.Sprintf("no telemetry for %s (last seq %d, status %s, battery %.0f%%)",
					p.cfg.SilenceTimeout, s.LastSeq, s.StatusStr, s.BatteryPct),
				Evidence: map[string]any{"last_seq": s.LastSeq, "last_status": s.StatusStr,
					"battery_pct": s.BatteryPct, "lat": s.Lat, "lon": s.Lon},
			})
			p.stats.Incidents.Add(1)
			mIncidents.WithLabelValues(anomaly.KindCommFailure).Inc()
		}
		fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		if err := p.retry(fctx, "postgres", func() error {
			return db.WriteBatch(fctx, p.pg, &db.Batch{Incidents: incs})
		}); err != nil {
			log.Printf("comm-failure persist: %v", err)
		}
		if err := p.publishIncidents(fctx, incs, nil); err != nil {
			log.Printf("comm-failure publish: %v", err)
		}
		cancel()
	}
}

func (p *Processor) gaugeLoop(ctx context.Context) {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			for _, s := range []string{"idle", "en_route", "on_trip", "charging", "fault", "offline"} {
				mVehicles.WithLabelValues(s).Set(0)
			}
			for s, n := range p.Store.Counts() {
				mVehicles.WithLabelValues(s).Set(float64(n))
			}
		}
	}
}

// Snapshot returns plain counter values.
func (s *Stats) Snapshot() map[string]uint64 {
	return map[string]uint64{
		"processed": s.Processed.Load(), "duplicates": s.Duplicates.Load(), "dlq": s.DLQ.Load(),
		"gaps": s.Gaps.Load(), "incidents": s.Incidents.Load(), "retries": s.Retries.Load(),
		"batches": s.Batches.Load(),
	}
}

// Heartbeat is the per-instance health record written to Redis (TTL 5s) for
// the dashboard.
type Heartbeat struct {
	Instance   string      `json:"instance"`
	EventsPerS float64     `json:"events_per_s"`
	Lag        int64       `json:"lag"`
	Vehicles   int         `json:"vehicles"`
	Latency    obs.Summary `json:"latency"`
	Mode       string      `json:"mode"`
	DLQ        uint64      `json:"dlq"`
	At         time.Time   `json:"at"`
}

func (p *Processor) heartbeat(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	last, lastAt := p.stats.Processed.Load(), time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			cur := p.stats.Processed.Load()
			hb := Heartbeat{Instance: p.cfg.InstanceID, Lag: p.lag.Load(), Vehicles: p.Store.Len(),
				EventsPerS: float64(cur-last) / now.Sub(lastAt).Seconds(), Latency: p.window.Snapshot(),
				Mode: string(p.cfg.Mode), DLQ: p.stats.DLQ.Load(), At: now.UTC()}
			p.window.Reset()
			last, lastAt = cur, now
			b, _ := json.Marshal(hb)
			cctx, cancel := context.WithTimeout(ctx, time.Second)
			_ = p.rm.C.Set(cctx, "sys:processor:"+p.cfg.InstanceID, b, 5*time.Second).Err()
			cancel()
		}
	}
}
