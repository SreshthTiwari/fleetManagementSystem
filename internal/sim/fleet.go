package sim

import (
	"context"
	"fmt"
	"math/rand"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/events"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/geo"
)

// Chaos configures random failures as per-vehicle rates per simulated hour.
type Chaos struct {
	CommLossPerHour float64
	StuckPerHour    float64
	BatteryPerHour  float64
	GPSGlitchPerHr  float64
	OverheatPerHour float64
	FaultDuration   time.Duration // simulated duration of timed faults
}

// Config describes a simulation workload.
type Config struct {
	Vehicles    int
	Seed        int64
	ReportEvery time.Duration // wall-clock interval between samples per vehicle
	TimeScale   float64       // simulated seconds per wall second
	Workers     int
	BBox        geo.BBox
	Chaos       Chaos
	SeqBase     uint64 // initial sequence number; defaults to the current unix time in ms
}

// DefaultConfig returns a moderate workload.
func DefaultConfig() Config {
	return Config{
		Vehicles: 1000, Seed: 1, ReportEvery: time.Second, TimeScale: 20, Workers: 8,
		BBox:  geo.SanFrancisco,
		Chaos: Chaos{FaultDuration: 90 * time.Second},
	}
}

// Sink receives simulator output. Implementations must be goroutine-safe.
type Sink interface {
	Telemetry(events.Telemetry)
	Trip(events.TripEvent)
}

type worker struct {
	vehicles []*Vehicle
	cmds     chan events.Command
	faults   chan faultReq
}

type faultReq struct {
	id   string
	kind FaultKind
	dur  time.Duration
}

// Fleet owns all vehicles and drives them from a fixed pool of workers.
type Fleet struct {
	cfg     Config
	workers []*worker
	index   map[string]int // vehicle id -> worker
	emitted atomic.Uint64
	dropped atomic.Uint64 // commands dropped due to full worker queue
	simNow  atomic.Int64  // unix nano of simulated clock
}

// NewFleet builds the fleet. Vehicle i is owned by worker i%Workers.
func NewFleet(cfg Config) *Fleet {
	if cfg.Workers <= 0 {
		cfg.Workers = 1
	}
	if cfg.TimeScale <= 0 {
		cfg.TimeScale = 1
	}
	if cfg.SeqBase == 0 {
		cfg.SeqBase = uint64(time.Now().UnixMilli())
	}
	f := &Fleet{cfg: cfg, index: make(map[string]int, cfg.Vehicles)}
	for w := 0; w < cfg.Workers; w++ {
		f.workers = append(f.workers, &worker{
			cmds: make(chan events.Command, 4096), faults: make(chan faultReq, 256),
		})
	}
	for i := 0; i < cfg.Vehicles; i++ {
		v := NewVehicle(i, cfg.Seed, cfg.BBox, cfg.SeqBase)
		w := i % cfg.Workers
		f.workers[w].vehicles = append(f.workers[w].vehicles, v)
		f.index[v.ID] = w
	}
	f.simNow.Store(time.Now().UnixNano())
	return f
}

// Size is the number of vehicles.
func (f *Fleet) Size() int { return f.cfg.Vehicles }

// Emitted is the number of telemetry samples produced so far.
func (f *Fleet) Emitted() uint64 { return f.emitted.Load() }

// Send routes a command to the owning worker. It never blocks: if the queue is
// full the command is dropped and counted (the control plane retries).
func (f *Fleet) Send(c events.Command) error {
	w, ok := f.index[c.VehicleID]
	if !ok {
		return fmt.Errorf("unknown vehicle %q", c.VehicleID)
	}
	select {
	case f.workers[w].cmds <- c:
		return nil
	default:
		f.dropped.Add(1)
		return fmt.Errorf("worker queue full")
	}
}

// Inject schedules a fault on a vehicle.
func (f *Fleet) Inject(id string, k FaultKind, dur time.Duration) error {
	w, ok := f.index[id]
	if !ok {
		return fmt.Errorf("unknown vehicle %q", id)
	}
	if dur <= 0 {
		dur = f.cfg.Chaos.FaultDuration
	}
	select {
	case f.workers[w].faults <- faultReq{id, k, dur}:
		return nil
	default:
		return fmt.Errorf("fault queue full")
	}
}

// Run drives the simulation until ctx is cancelled.
func (f *Fleet) Run(ctx context.Context, sink Sink) {
	var wg sync.WaitGroup
	for i, w := range f.workers {
		wg.Add(1)
		go func(i int, w *worker) {
			defer wg.Done()
			f.runWorker(ctx, i, w, sink)
		}(i, w)
	}
	wg.Wait()
}

func (f *Fleet) runWorker(ctx context.Context, wi int, w *worker, sink Sink) {
	byID := make(map[string]*Vehicle, len(w.vehicles))
	for _, v := range w.vehicles {
		byID[v.ID] = v
	}
	rng := rand.New(rand.NewSource(f.cfg.Seed ^ int64(wi+1)*104729))
	interval := f.cfg.ReportEvery
	// Spread vehicles across the interval so output is smooth, not bursty.
	n := len(w.vehicles)
	if n == 0 {
		<-ctx.Done()
		return
	}
	slice := interval / time.Duration(n)
	if slice < 20*time.Microsecond {
		slice = 0 // too fine to sleep between vehicles; emit per-tick batch
	}
	simDt := interval.Seconds() * f.cfg.TimeScale
	hours := simDt / 3600
	c := f.cfg.Chaos
	simNow := time.Now()
	next := time.Now()
	for {
		drain(w, byID, simNow, f.cfg.Chaos.FaultDuration)
		simNow = simNow.Add(time.Duration(simDt * float64(time.Second)))
		f.simNow.Store(simNow.UnixNano())
		for _, v := range w.vehicles {
			maybe := func(rate float64, k FaultKind) {
				if rate > 0 && rng.Float64() < rate*hours {
					v.Inject(k, simNow, c.FaultDuration)
				}
			}
			maybe(c.CommLossPerHour, FaultCommLoss)
			maybe(c.StuckPerHour, FaultStuck)
			maybe(c.BatteryPerHour, FaultBatteryDrop)
			maybe(c.GPSGlitchPerHr, FaultGPSGlitch)
			maybe(c.OverheatPerHour, FaultOverheat)
			t, trips, ok := v.Step(simNow, simDt)
			for _, te := range trips {
				sink.Trip(te)
			}
			if ok {
				// Stamp with wall time so end-to-end latency is meaningful.
				t.TS = time.Now().UTC()
				sink.Telemetry(t)
				f.emitted.Add(1)
			}
			if slice > 0 {
				next = next.Add(slice)
				if d := time.Until(next); d > 0 {
					select {
					case <-ctx.Done():
						return
					case <-time.After(d):
					}
				}
			}
		}
		if slice == 0 {
			next = next.Add(interval)
			if d := time.Until(next); d > 0 {
				select {
				case <-ctx.Done():
					return
				case <-time.After(d):
				}
			} else if ctx.Err() != nil {
				return
			}
		}
		if ctx.Err() != nil {
			return
		}
	}
}

func drain(w *worker, byID map[string]*Vehicle, now time.Time, _ time.Duration) {
	for {
		select {
		case c := <-w.cmds:
			if v := byID[c.VehicleID]; v != nil {
				v.Apply(c)
			}
		case fr := <-w.faults:
			if v := byID[fr.id]; v != nil {
				v.Inject(fr.kind, now, fr.dur)
			}
		default:
			return
		}
	}
}

// ParseFaultKind validates a user-supplied fault name.
func ParseFaultKind(s string) (FaultKind, error) {
	for _, k := range AllFaults {
		if string(k) == s {
			return k, nil
		}
	}
	names := make([]string, len(AllFaults))
	for i, k := range AllFaults {
		names[i] = string(k)
	}
	return "", fmt.Errorf("unknown fault %q (want one of %s)", s, strings.Join(names, ", "))
}

// VehicleIndex parses "veh-000123" into 123.
func VehicleIndex(id string) (int, bool) {
	n, err := strconv.Atoi(strings.TrimPrefix(id, "veh-"))
	return n, err == nil && strings.HasPrefix(id, "veh-")
}
