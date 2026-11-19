// Package fleet maintains the real-time view of every vehicle: latest state,
// duplicate suppression and detector memory, sharded to keep lock contention
// low under tens of thousands of updates per second.
package fleet

import (
	"hash/fnv"
	"sync"
	"time"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/anomaly"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/events"
)

const numShards = 256

// State is the externally visible vehicle state.
type State struct {
	ID         string               `json:"id"`
	Lat        float64              `json:"lat"`
	Lon        float64              `json:"lon"`
	SpeedKph   float32              `json:"speed_kph"`
	HeadingDeg float32              `json:"heading_deg"`
	BatteryPct float32              `json:"battery_pct"`
	MotorTempC float32              `json:"motor_temp_c"`
	Status     events.VehicleStatus `json:"-"`
	StatusStr  string               `json:"status"`
	TripID     string               `json:"trip_id,omitempty"`
	LastSeq    uint64               `json:"last_seq"`
	VehicleTS  time.Time            `json:"vehicle_ts"`
	LastSeen   time.Time            `json:"last_seen"` // wall clock of last processed sample
	Online     bool                 `json:"online"`
	Partition  int32                `json:"-"`
	Missed     uint64               `json:"missed"`     // samples skipped (sequence gaps)
	Duplicates uint64               `json:"duplicates"` // replays suppressed
}

type entry struct {
	State State
	Mem   anomaly.Mem
}

type shard struct {
	mu sync.Mutex
	m  map[string]*entry
}

// Store is a sharded, concurrency-safe vehicle table.
type Store struct {
	shards [numShards]shard
	cfg    anomaly.Config
	now    func() time.Time
}

// NewStore creates a store using the given detector thresholds.
func NewStore(cfg anomaly.Config) *Store {
	s := &Store{cfg: cfg, now: time.Now}
	for i := range s.shards {
		s.shards[i].m = make(map[string]*entry, 64)
	}
	return s
}

// SetClock overrides the wall clock (tests).
func (s *Store) SetClock(f func() time.Time) { s.now = f }

func (s *Store) shardFor(id string) *shard {
	h := fnv.New32a()
	h.Write([]byte(id))
	return &s.shards[h.Sum32()%numShards]
}

// Outcome describes what Apply did with a sample.
type Outcome struct {
	Duplicate bool
	Gap       uint64 // samples missing before this one
	Recovered bool   // vehicle was marked offline and just came back
	Result    anomaly.Result
	State     State // state after applying (zero if Duplicate)
	First     bool  // first time this process has seen the vehicle
}

// Apply integrates a telemetry sample idempotently. Samples with a sequence
// number at or below the last applied one are duplicates (at-least-once
// delivery, replays) and are dropped without side effects.
func (s *Store) Apply(t events.Telemetry, partition int32) Outcome {
	sh := s.shardFor(t.VehicleID)
	sh.mu.Lock()
	defer sh.mu.Unlock()
	e := sh.m[t.VehicleID]
	var out Outcome
	if e == nil {
		e = &entry{State: State{ID: t.VehicleID}}
		sh.m[t.VehicleID] = e
		out.First = true
	}
	st := &e.State
	if t.Seq <= st.LastSeq && st.LastSeq != 0 {
		st.Duplicates++
		out.Duplicate = true
		return out
	}
	if st.LastSeq != 0 && t.Seq > st.LastSeq+1 {
		out.Gap = t.Seq - st.LastSeq - 1
		st.Missed += out.Gap
	}
	out.Recovered = st.LastSeq != 0 && !st.Online
	out.Result = anomaly.Evaluate(&s.cfg, &e.Mem, t)

	if !out.Result.SuspectPosition {
		st.Lat, st.Lon = t.Lat, t.Lon
	}
	st.SpeedKph, st.HeadingDeg, st.BatteryPct, st.MotorTempC = t.SpeedKph, t.HeadingDeg, t.BatteryPct, t.MotorTempC
	st.Status, st.StatusStr, st.TripID = t.Status, t.Status.String(), t.TripID
	st.LastSeq, st.VehicleTS, st.LastSeen, st.Online, st.Partition = t.Seq, t.TS, s.now(), true, partition
	out.State = *st
	return out
}

// Hydrate seeds state from a durable snapshot (e.g. Redis) the first time a
// vehicle is seen after a restart or rebalance. It never overwrites a vehicle
// the store already knows. LastSeen is reset to "now" to grant a grace period
// rather than instantly declaring the vehicle silent.
func (s *Store) Hydrate(st State, partition int32) {
	sh := s.shardFor(st.ID)
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if _, ok := sh.m[st.ID]; ok {
		return
	}
	st.Status = events.ParseStatus(st.StatusStr)
	st.LastSeen, st.Online, st.Partition = s.now(), true, partition
	sh.m[st.ID] = &entry{State: st}
}

// Known reports whether the vehicle is in memory.
func (s *Store) Known(id string) bool {
	sh := s.shardFor(id)
	sh.mu.Lock()
	defer sh.mu.Unlock()
	_, ok := sh.m[id]
	return ok
}

// Get returns a copy of the vehicle state.
func (s *Store) Get(id string) (State, bool) {
	sh := s.shardFor(id)
	sh.mu.Lock()
	defer sh.mu.Unlock()
	e, ok := sh.m[id]
	if !ok {
		return State{}, false
	}
	return e.State, true
}

// Range calls fn for a copy of every vehicle. fn must not call back into the store.
func (s *Store) Range(fn func(State)) {
	for i := range s.shards {
		sh := &s.shards[i]
		sh.mu.Lock()
		for _, e := range sh.m {
			fn(e.State)
		}
		sh.mu.Unlock()
	}
}

// Len is the number of vehicles tracked.
func (s *Store) Len() int {
	n := 0
	for i := range s.shards {
		s.shards[i].mu.Lock()
		n += len(s.shards[i].m)
		s.shards[i].mu.Unlock()
	}
	return n
}

// Silent returns vehicles that are online but have not reported within
// timeout, marking them offline (so each outage is reported once).
func (s *Store) Silent(timeout time.Duration) []State {
	cutoff := s.now().Add(-timeout)
	var out []State
	for i := range s.shards {
		sh := &s.shards[i]
		sh.mu.Lock()
		for _, e := range sh.m {
			if e.State.Online && e.State.LastSeen.Before(cutoff) {
				e.State.Online = false
				out = append(out, e.State)
			}
		}
		sh.mu.Unlock()
	}
	return out
}

// EvictPartitions drops vehicles belonging to partitions this consumer no
// longer owns, so the silence sweeper cannot raise false comm failures for
// vehicles that another instance now processes.
func (s *Store) EvictPartitions(parts map[int32]bool) int {
	n := 0
	for i := range s.shards {
		sh := &s.shards[i]
		sh.mu.Lock()
		for id, e := range sh.m {
			if parts[e.State.Partition] {
				delete(sh.m, id)
				n++
			}
		}
		sh.mu.Unlock()
	}
	return n
}

// Counts summarises fleet status for health displays.
func (s *Store) Counts() map[string]int {
	c := map[string]int{}
	s.Range(func(st State) {
		if !st.Online {
			c["offline"]++
		} else {
			c[st.StatusStr]++
		}
	})
	return c
}

// Grace resets every online vehicle's LastSeen to now. Called when the
// consumer itself was stalled, so a processing pause is not mistaken for
// fleet-wide communication failure.
func (s *Store) Grace() {
	now := s.now()
	for i := range s.shards {
		sh := &s.shards[i]
		sh.mu.Lock()
		for _, e := range sh.m {
			if e.State.Online {
				e.State.LastSeen = now
			}
		}
		sh.mu.Unlock()
	}
}
