package dispatch

import (
	"sync"
	"time"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/events"
)

type nvehicle struct {
	lat, lon, battery float64
	status            events.VehicleStatus
	online            bool
	claimed           bool
	claimedAt         time.Time
}

// Naive is the baseline: global lock + O(N) scan.
type Naive struct {
	mu  sync.Mutex
	p   Params
	v   map[string]*nvehicle
	now func() time.Time
}

func NewNaive(p Params) *Naive {
	return &Naive{p: p, v: make(map[string]*nvehicle), now: time.Now}
}

func (n *Naive) Len() int { n.mu.Lock(); defer n.mu.Unlock(); return len(n.v) }

func (n *Naive) Upsert(id string, lat, lon, battery float64, st events.VehicleStatus, online bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	v := n.v[id]
	if v == nil {
		v = &nvehicle{}
		n.v[id] = v
	}
	v.lat, v.lon, v.battery, v.status, v.online = lat, lon, battery, st, online
	if v.claimed && st != events.StatusIdle {
		v.claimedAt = time.Time{} // vehicle accepted the trip; claim now held by trip lifecycle
	}
	if v.claimed && st == events.StatusIdle && !v.claimedAt.IsZero() && n.now().Sub(v.claimedAt) > n.p.ClaimLease {
		v.claimed = false // never left idle: command lost, lease expired
	}
	if v.claimed && v.claimedAt.IsZero() && st == events.StatusIdle {
		v.claimed = false // trip finished
	}
}

func (n *Naive) Release(id string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if v := n.v[id]; v != nil {
		v.claimed = false
	}
}

func (n *Naive) Match(r Request) (Assignment, error) {
	tk := tripKm(&r, &n.p)
	n.mu.Lock()
	defer n.mu.Unlock()
	var best Assignment
	var bestV *nvehicle
	found := false
	for id, v := range n.v {
		if v.claimed || !v.online || v.status != events.StatusIdle || r.Exclude[id] {
			continue
		}
		score, eta, dist, ok := cost(&n.p, v.lat, v.lon, v.battery, r.PickupLat, r.PickupLon, tk)
		if !ok || (found && score >= best.Score) {
			continue
		}
		found, bestV = true, v
		best = Assignment{VehicleID: id, ETASeconds: eta, PickupDistM: dist, TripDistM: tk * 1000 / n.p.RoadFactor,
			Score: score, BatteryPct: v.battery}
	}
	if !found {
		return Assignment{}, ErrNoVehicle
	}
	bestV.claimed, bestV.claimedAt = true, n.now()
	return best, nil
}
