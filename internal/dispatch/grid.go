package dispatch

import (
	"math"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/events"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/geo"
)

// claim states, held in an atomic so that claiming never takes a lock.
const (
	free uint32 = iota
	claimed
)

type gvehicle struct {
	id    string
	claim atomic.Uint32
	// claimedAt is unix-nano of the claim, 0 once the vehicle left idle.
	claimedAt atomic.Int64

	mu                sync.RWMutex // guards the fields below
	lat, lon, battery float64
	status            events.VehicleStatus
	online            bool
	cell              int
}

type cell struct {
	mu sync.RWMutex
	vs map[*gvehicle]struct{}
}

// Grid is the optimised matcher.
type Grid struct {
	p        Params
	box      geo.BBox
	rows     int
	cols     int
	dLat     float64 // degrees per cell, latitude
	dLon     float64
	cells    []cell
	mu       sync.RWMutex // guards the id -> vehicle map only (insertion)
	vehicles map[string]*gvehicle
	now      func() time.Time
}

// NewGrid builds an index covering box (positions outside are clamped to the
// border cells, so they are still found, just less selectively).
func NewGrid(p Params, box geo.BBox) *Grid {
	midLat := (box.MinLat + box.MaxLat) / 2
	dLat := p.CellM / 111_195.0
	dLon := p.CellM / (111_195.0 * math.Cos(midLat*math.Pi/180))
	rows := int(math.Ceil((box.MaxLat-box.MinLat)/dLat)) + 1
	cols := int(math.Ceil((box.MaxLon-box.MinLon)/dLon)) + 1
	g := &Grid{p: p, box: box, rows: rows, cols: cols, dLat: dLat, dLon: dLon,
		cells: make([]cell, rows*cols), vehicles: make(map[string]*gvehicle), now: time.Now}
	for i := range g.cells {
		g.cells[i].vs = make(map[*gvehicle]struct{}, 4)
	}
	return g
}

func (g *Grid) rc(lat, lon float64) (int, int) {
	r := int((lat - g.box.MinLat) / g.dLat)
	c := int((lon - g.box.MinLon) / g.dLon)
	return clamp(r, 0, g.rows-1), clamp(c, 0, g.cols-1)
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func (g *Grid) Len() int { g.mu.RLock(); defer g.mu.RUnlock(); return len(g.vehicles) }

func (g *Grid) Upsert(id string, lat, lon, battery float64, st events.VehicleStatus, online bool) {
	g.mu.RLock()
	v := g.vehicles[id]
	g.mu.RUnlock()
	if v == nil {
		g.mu.Lock()
		if v = g.vehicles[id]; v == nil {
			v = &gvehicle{id: id, cell: -1}
			g.vehicles[id] = v
		}
		g.mu.Unlock()
	}
	r, c := g.rc(lat, lon)
	newCell := r*g.cols + c

	v.mu.Lock()
	old := v.cell
	v.lat, v.lon, v.battery, v.status, v.online, v.cell = lat, lon, battery, st, online, newCell
	v.mu.Unlock()

	if old != newCell {
		if old >= 0 {
			g.cells[old].mu.Lock()
			delete(g.cells[old].vs, v)
			g.cells[old].mu.Unlock()
		}
		g.cells[newCell].mu.Lock()
		g.cells[newCell].vs[v] = struct{}{}
		g.cells[newCell].mu.Unlock()
	}

	// Claim lifecycle driven by telemetry.
	if v.claim.Load() == claimed {
		switch {
		case st != events.StatusIdle:
			v.claimedAt.Store(0) // accepted: now owned by the trip
		case v.claimedAt.Load() == 0:
			v.claim.Store(free) // trip finished
		case g.now().UnixNano()-v.claimedAt.Load() > int64(g.p.ClaimLease):
			v.claim.Store(free) // never accepted: lease expired
		}
	}
}

func (g *Grid) Release(id string) {
	g.mu.RLock()
	v := g.vehicles[id]
	g.mu.RUnlock()
	if v != nil {
		v.claimedAt.Store(0)
		v.claim.Store(free)
	}
}

type cand struct {
	v          *gvehicle
	score, eta float64
	dist       float64
	batt       float64
}

// Match searches outward ring by ring. Cost >= ETA >= f(distance), and every
// vehicle in ring k+1 or beyond is at least k*CellM away, so once the best
// candidate beats that bound no farther ring can improve on it.
func (g *Grid) Match(r Request) (Assignment, error) {
	tk := tripKm(&r, &g.p)
	pr, pc := g.rc(r.PickupLat, r.PickupLon)
	maxRing := int(g.p.MaxRadiusM/g.p.CellM) + 1
	for attempt := 0; attempt < 8; attempt++ {
		var cands []cand
		best := math.Inf(1)
		for ring := 0; ring <= maxRing; ring++ {
			if len(cands) > 0 && etaLowerBound(&g.p, float64(ring-1)*g.p.CellM) >= best {
				break
			}
			g.scanRing(pr, pc, ring, &r, tk, &cands, &best)
		}
		if len(cands) == 0 {
			return Assignment{}, ErrNoVehicle
		}
		sort.Slice(cands, func(i, j int) bool { return cands[i].score < cands[j].score })
		for _, c := range cands {
			if c.v.claim.CompareAndSwap(free, claimed) {
				c.v.claimedAt.Store(g.now().UnixNano())
				return Assignment{VehicleID: c.v.id, ETASeconds: c.eta, PickupDistM: c.dist,
					TripDistM: tk * 1000 / g.p.RoadFactor, Score: c.score, BatteryPct: c.batt}, nil
			}
		}
		// Every candidate was claimed by a concurrent request; look again.
	}
	return Assignment{}, ErrNoVehicle
}

func (g *Grid) scanRing(pr, pc, ring int, r *Request, tk float64, out *[]cand, best *float64) {
	visit := func(row, col int) {
		if row < 0 || row >= g.rows || col < 0 || col >= g.cols {
			return
		}
		c := &g.cells[row*g.cols+col]
		c.mu.RLock()
		for v := range c.vs {
			if v.claim.Load() != free || r.Exclude[v.id] {
				continue
			}
			v.mu.RLock()
			lat, lon, batt, st, on := v.lat, v.lon, v.battery, v.status, v.online
			v.mu.RUnlock()
			if !on || st != events.StatusIdle {
				continue
			}
			score, eta, dist, ok := cost(&g.p, lat, lon, batt, r.PickupLat, r.PickupLon, tk)
			if !ok {
				continue
			}
			*out = append(*out, cand{v, score, eta, dist, batt})
			if score < *best {
				*best = score
			}
		}
		c.mu.RUnlock()
	}
	if ring == 0 {
		visit(pr, pc)
		return
	}
	for dc := -ring; dc <= ring; dc++ {
		visit(pr-ring, pc+dc)
		visit(pr+ring, pc+dc)
	}
	for dr := -ring + 1; dr <= ring-1; dr++ {
		visit(pr+dr, pc-ring)
		visit(pr+dr, pc+ring)
	}
}
