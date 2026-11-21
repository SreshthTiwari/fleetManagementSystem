// Package api implements the control-plane service: it keeps a live in-memory
// view of the fleet from the Kafka stream, serves REST, gRPC and WebSocket
// clients, dispatches rides, and manages human-approved actions.
package api

import (
	"hash/fnv"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/dispatch"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/events"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/fleet"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/geo"
)

const viewShards = 64

type vshard struct {
	mu    sync.RWMutex
	m     map[string]*fleet.State
	dirty map[string]struct{}
}

// View is the API's latest-state table, fed by the telemetry stream. Updates
// also flow into the dispatch index.
type View struct {
	shards   [viewShards]vshard
	matcher  dispatch.Matcher
	now      func() time.Time
	Ingested atomic.Uint64
	Rejected atomic.Uint64 // stale/duplicate samples
	maxJump  float64
}

func NewView(m dispatch.Matcher) *View {
	v := &View{matcher: m, now: time.Now, maxJump: 70}
	for i := range v.shards {
		v.shards[i].m = make(map[string]*fleet.State, 256)
		v.shards[i].dirty = make(map[string]struct{}, 256)
	}
	return v
}

func (v *View) shard(id string) *vshard {
	h := fnv.New32a()
	h.Write([]byte(id))
	return &v.shards[h.Sum32()%viewShards]
}

// Apply integrates a sample. Stale or duplicate sequence numbers are ignored,
// and positions implying impossible speed (GPS glitches) do not move the vehicle.
func (v *View) Apply(t events.Telemetry) {
	sh := v.shard(t.VehicleID)
	sh.mu.Lock()
	st := sh.m[t.VehicleID]
	if st == nil {
		st = &fleet.State{ID: t.VehicleID}
		sh.m[t.VehicleID] = st
	} else if t.Seq <= st.LastSeq {
		sh.mu.Unlock()
		v.Rejected.Add(1)
		return
	}
	lat, lon := t.Lat, t.Lon
	if st.LastSeq != 0 {
		if dt := t.TS.Sub(st.VehicleTS).Seconds(); dt > 0 &&
			geo.HaversineM(st.Lat, st.Lon, lat, lon)/dt > v.maxJump {
			lat, lon = st.Lat, st.Lon
		}
	}
	st.Lat, st.Lon = lat, lon
	st.SpeedKph, st.HeadingDeg, st.BatteryPct, st.MotorTempC = t.SpeedKph, t.HeadingDeg, t.BatteryPct, t.MotorTempC
	st.Status, st.StatusStr, st.TripID = t.Status, t.Status.String(), t.TripID
	st.LastSeq, st.VehicleTS, st.LastSeen, st.Online = t.Seq, t.TS, v.now(), true
	sh.dirty[t.VehicleID] = struct{}{}
	snap := *st
	sh.mu.Unlock()
	v.Ingested.Add(1)
	v.matcher.Upsert(snap.ID, snap.Lat, snap.Lon, float64(snap.BatteryPct), snap.Status, true)
}

// Preload seeds the view (e.g. from Redis at start-up).
func (v *View) Preload(states []fleet.State) {
	for _, s := range states {
		s.Status = events.ParseStatus(s.StatusStr)
		s.LastSeen = v.now()
		sh := v.shard(s.ID)
		sh.mu.Lock()
		if _, ok := sh.m[s.ID]; !ok {
			c := s
			sh.m[s.ID] = &c
			sh.dirty[s.ID] = struct{}{}
		}
		sh.mu.Unlock()
		v.matcher.Upsert(s.ID, s.Lat, s.Lon, float64(s.BatteryPct), s.Status, true)
	}
}

// DrainDirty returns and clears the set of vehicles changed since the last call.
func (v *View) DrainDirty() []fleet.State {
	var out []fleet.State
	for i := range v.shards {
		sh := &v.shards[i]
		sh.mu.Lock()
		for id := range sh.dirty {
			if s := sh.m[id]; s != nil {
				out = append(out, *s)
			}
		}
		clear(sh.dirty)
		sh.mu.Unlock()
	}
	return out
}

// MarkSilent flags vehicles with no recent samples as offline (and removes them
// from dispatch). It returns the vehicles whose online flag changed.
func (v *View) MarkSilent(timeout time.Duration) []fleet.State {
	cutoff := v.now().Add(-timeout)
	var out []fleet.State
	for i := range v.shards {
		sh := &v.shards[i]
		sh.mu.Lock()
		for id, s := range sh.m {
			if s.Online && s.LastSeen.Before(cutoff) {
				s.Online = false
				sh.dirty[id] = struct{}{}
				out = append(out, *s)
			}
		}
		sh.mu.Unlock()
	}
	for _, s := range out {
		v.matcher.Upsert(s.ID, s.Lat, s.Lon, float64(s.BatteryPct), events.StatusOffline, false)
	}
	return out
}

// Grace refreshes LastSeen for every online vehicle (consumer stall recovery).
func (v *View) Grace() {
	now := v.now()
	for i := range v.shards {
		sh := &v.shards[i]
		sh.mu.Lock()
		for _, s := range sh.m {
			if s.Online {
				s.LastSeen = now
			}
		}
		sh.mu.Unlock()
	}
}

func (v *View) Get(id string) (fleet.State, bool) {
	sh := v.shard(id)
	sh.mu.RLock()
	defer sh.mu.RUnlock()
	s, ok := sh.m[id]
	if !ok {
		return fleet.State{}, false
	}
	return *s, true
}

// Snapshot copies every vehicle.
func (v *View) Snapshot() []fleet.State {
	var out []fleet.State
	for i := range v.shards {
		sh := &v.shards[i]
		sh.mu.RLock()
		for _, s := range sh.m {
			out = append(out, *s)
		}
		sh.mu.RUnlock()
	}
	return out
}

// List returns a stable, filtered, paginated page plus the unpaginated total.
func (v *View) List(status string, limit, offset int) ([]fleet.State, int) {
	all := v.Snapshot()
	filtered := all[:0]
	for _, s := range all {
		eff := s.StatusStr
		if !s.Online {
			eff = "offline"
		}
		if status == "" || eff == status {
			filtered = append(filtered, s)
		}
	}
	sort.Slice(filtered, func(i, j int) bool { return filtered[i].ID < filtered[j].ID })
	total := len(filtered)
	if offset > total {
		offset = total
	}
	end := total
	if limit > 0 && offset+limit < end {
		end = offset + limit
	}
	return filtered[offset:end], total
}

// Summary is an aggregate over the fleet.
type Summary struct {
	Total      int            `json:"total"`
	ByStatus   map[string]int `json:"by_status"`
	AvgBattery float64        `json:"avg_battery_pct"`
	LowBattery int            `json:"low_battery"`
}

func (v *View) Summary() Summary {
	s := Summary{ByStatus: map[string]int{}}
	var sum float64
	for i := range v.shards {
		sh := &v.shards[i]
		sh.mu.RLock()
		for _, st := range sh.m {
			s.Total++
			if st.Online {
				s.ByStatus[st.StatusStr]++
			} else {
				s.ByStatus["offline"]++
			}
			sum += float64(st.BatteryPct)
			if st.BatteryPct < 20 {
				s.LowBattery++
			}
		}
		sh.mu.RUnlock()
	}
	if s.Total > 0 {
		s.AvgBattery = sum / float64(s.Total)
	}
	return s
}
