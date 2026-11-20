package dispatch

import (
	"fmt"
	"math/rand"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/events"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/geo"
)

var box = geo.SanFrancisco

type vs struct {
	id       string
	lat, lon float64
	batt     float64
	st       events.VehicleStatus
	online   bool
}

func randomFleet(n int, seed int64) []vs {
	r := rand.New(rand.NewSource(seed))
	out := make([]vs, n)
	for i := range out {
		out[i] = vs{fmt.Sprintf("veh-%06d", i),
			box.MinLat + r.Float64()*(box.MaxLat-box.MinLat), box.MinLon + r.Float64()*(box.MaxLon-box.MinLon),
			30 + r.Float64()*70, events.StatusIdle, true}
	}
	return out
}

func matchers(fleet []vs) map[string]Matcher {
	p := DefaultParams()
	ms := map[string]Matcher{"naive": NewNaive(p), "grid": NewGrid(p, box)}
	for _, m := range ms {
		for _, v := range fleet {
			m.Upsert(v.id, v.lat, v.lon, v.batt, v.st, v.online)
		}
	}
	return ms
}

func req(id string, lat, lon float64) Request {
	dl, dn := geo.Offset(lat, lon, 3000, 2000)
	return Request{ID: id, PickupLat: lat, PickupLon: lon, DropLat: dl, DropLon: dn}
}

func TestNearestVehicleWins(t *testing.T) {
	fleet := []vs{
		{"far", 37.76, -122.45, 90, events.StatusIdle, true},
		{"near", 37.7505, -122.45, 90, events.StatusIdle, true},
	}
	for name, m := range matchers(fleet) {
		a, err := m.Match(req("r", 37.75, -122.45))
		if err != nil || a.VehicleID != "near" {
			t.Fatalf("%s: %+v %v", name, a, err)
		}
	}
}

func TestIneligibleVehiclesAreSkipped(t *testing.T) {
	fleet := []vs{
		{"busy", 37.7500, -122.45, 90, events.StatusOnTrip, true},
		{"offline", 37.7501, -122.45, 90, events.StatusIdle, false},
		{"lowbatt", 37.7502, -122.45, 20, events.StatusIdle, true},
		{"charging", 37.7503, -122.45, 90, events.StatusCharging, true},
		{"ok", 37.7600, -122.45, 60, events.StatusIdle, true},
	}
	for name, m := range matchers(fleet) {
		a, err := m.Match(req("r", 37.75, -122.45))
		if err != nil || a.VehicleID != "ok" {
			t.Fatalf("%s: %+v %v", name, a, err)
		}
		if _, err := m.Match(req("r2", 37.75, -122.45)); err != ErrNoVehicle {
			t.Fatalf("%s: second match should fail, got %v", name, err)
		}
	}
}

func TestBatteryMustCoverTrip(t *testing.T) {
	// 28% battery passes the 25% floor but cannot cover a long trip + reserve.
	fleet := []vs{{"v", 37.75, -122.45, 28, events.StatusIdle, true}}
	for name, m := range matchers(fleet) {
		r := req("r", 37.75, -122.45)
		r.DropLat, r.DropLon = geo.Offset(37.75, -122.45, 45000, 0)
		if _, err := m.Match(r); err != ErrNoVehicle {
			t.Fatalf("%s: got %v", name, err)
		}
	}
}

func TestExcludeAndRelease(t *testing.T) {
	fleet := []vs{{"a", 37.7500, -122.45, 90, events.StatusIdle, true}, {"b", 37.7510, -122.45, 90, events.StatusIdle, true}}
	for name, m := range matchers(fleet) {
		r := req("r", 37.75, -122.45)
		r.Exclude = map[string]bool{"a": true}
		a, err := m.Match(r)
		if err != nil || a.VehicleID != "b" {
			t.Fatalf("%s: %+v %v", name, a, err)
		}
		m.Release("b")
		a, err = m.Match(req("r2", 37.75, -122.45))
		if err != nil || a.VehicleID != "a" {
			t.Fatalf("%s: %+v %v", name, a, err)
		}
	}
}

func TestClaimLifecycleFromTelemetry(t *testing.T) {
	p := DefaultParams()
	now := time.Unix(1_000_000, 0)
	g, n := NewGrid(p, box), NewNaive(p)
	g.now, n.now = func() time.Time { return now }, func() time.Time { return now }
	for _, m := range []Matcher{g, n} {
		m.Upsert("v", 37.75, -122.45, 90, events.StatusIdle, true)
		if _, err := m.Match(req("r", 37.75, -122.45)); err != nil {
			t.Fatal(err)
		}
		// Idle telemetry inside the lease must NOT free the claim.
		m.Upsert("v", 37.75, -122.45, 90, events.StatusIdle, true)
		if _, err := m.Match(req("r2", 37.75, -122.45)); err != ErrNoVehicle {
			t.Fatalf("claim leaked inside lease: %v", err)
		}
	}
	now = now.Add(p.ClaimLease + time.Second)
	for _, m := range []Matcher{g, n} {
		m.Upsert("v", 37.75, -122.45, 90, events.StatusIdle, true) // lease expired, never accepted
		if _, err := m.Match(req("r3", 37.75, -122.45)); err != nil {
			t.Fatalf("lease expiry did not free vehicle: %v", err)
		}
		// Vehicle accepts (moves), then completes the trip.
		m.Upsert("v", 37.75, -122.45, 90, events.StatusEnRoute, true)
		m.Upsert("v", 37.75, -122.45, 90, events.StatusIdle, true)
		if _, err := m.Match(req("r4", 37.75, -122.45)); err != nil {
			t.Fatalf("completed trip did not free vehicle: %v", err)
		}
	}
}

// The optimised matcher must agree exactly with the naive one.
func TestGridAgreesWithNaive(t *testing.T) {
	fleet := randomFleet(3000, 7)
	ms := matchers(fleet)
	r := rand.New(rand.NewSource(99))
	for i := 0; i < 300; i++ {
		lat := box.MinLat + r.Float64()*(box.MaxLat-box.MinLat)
		lon := box.MinLon + r.Float64()*(box.MaxLon-box.MinLon)
		rq := req(fmt.Sprint(i), lat, lon)
		an, en := ms["naive"].Match(rq)
		ag, eg := ms["grid"].Match(rq)
		if (en == nil) != (eg == nil) {
			t.Fatalf("q%d: naive err=%v grid err=%v", i, en, eg)
		}
		if en == nil && an.VehicleID != ag.VehicleID {
			t.Fatalf("q%d: naive=%s (%.2f) grid=%s (%.2f)", i, an.VehicleID, an.Score, ag.VehicleID, ag.Score)
		}
	}
}

func TestSparseFleetExpandsRings(t *testing.T) {
	fleet := []vs{{"only", 37.78, -122.41, 90, events.StatusIdle, true}}
	g := matchers(fleet)["grid"]
	a, err := g.Match(req("r", 37.73, -122.45))
	if err != nil || a.VehicleID != "only" {
		t.Fatalf("%+v %v", a, err)
	}
}

func TestMovingVehicleChangesCell(t *testing.T) {
	g := NewGrid(DefaultParams(), box)
	g.Upsert("v", 37.71, -122.50, 90, events.StatusIdle, true)
	g.Upsert("v", 37.80, -122.39, 90, events.StatusIdle, true)
	a, err := g.Match(req("r", 37.80, -122.39))
	if err != nil || a.PickupDistM > 1 {
		t.Fatalf("%+v %v", a, err)
	}
	total := 0
	for i := range g.cells {
		total += len(g.cells[i].vs)
	}
	if total != 1 {
		t.Fatalf("vehicle present in %d cells", total)
	}
}

// Concurrency: far more simultaneous requests than vehicles. No vehicle may be
// assigned twice, and every vehicle that could be assigned must be.
func TestConcurrentMatchNeverDoubleAssigns(t *testing.T) {
	for name, mk := range map[string]func([]vs) Matcher{
		"naive": func(f []vs) Matcher { return matchers(f)["naive"] },
		"grid":  func(f []vs) Matcher { return matchers(f)["grid"] },
	} {
		t.Run(name, func(t *testing.T) {
			fleet := randomFleet(500, 3)
			m := mk(fleet)
			const requests = 3000
			var mu sync.Mutex
			assigned := map[string]string{}
			var ok, none atomic.Int32
			var wg sync.WaitGroup
			for i := 0; i < requests; i++ {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					r := rand.New(rand.NewSource(int64(i)))
					rq := req(fmt.Sprintf("r%d", i), box.MinLat+r.Float64()*(box.MaxLat-box.MinLat), box.MinLon+r.Float64()*(box.MaxLon-box.MinLon))
					a, err := m.Match(rq)
					if err != nil {
						none.Add(1)
						return
					}
					ok.Add(1)
					mu.Lock()
					if prev, dup := assigned[a.VehicleID]; dup {
						t.Errorf("%s assigned to both %s and %s", a.VehicleID, prev, rq.ID)
					}
					assigned[a.VehicleID] = rq.ID
					mu.Unlock()
				}(i)
			}
			wg.Wait()
			// The fleet is dense enough that all vehicles with battery >= ~40% are
			// reachable from anywhere; assert most were used and none twice.
			if int(ok.Load())+int(none.Load()) != requests {
				t.Fatal("lost requests")
			}
			if ok.Load() < 400 {
				t.Fatalf("only %d of 500 vehicles assigned under contention", ok.Load())
			}
		})
	}
}

// Concurrent upserts (telemetry) and matches must be race-free.
func TestConcurrentUpsertAndMatch(t *testing.T) {
	g := NewGrid(DefaultParams(), box)
	fleet := randomFleet(200, 5)
	for _, v := range fleet {
		g.Upsert(v.id, v.lat, v.lon, v.batt, v.st, v.online)
	}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			r := rand.New(rand.NewSource(int64(w)))
			for {
				select {
				case <-stop:
					return
				default:
				}
				v := fleet[r.Intn(len(fleet))]
				g.Upsert(v.id, box.MinLat+r.Float64()*0.1, box.MinLon+r.Float64()*0.1, 80, events.StatusIdle, true)
			}
		}(w)
	}
	for i := 0; i < 2000; i++ {
		a, err := g.Match(req("r", 37.75, -122.45))
		if err == nil {
			g.Release(a.VehicleID)
		}
	}
	close(stop)
	wg.Wait()
}

func benchFleet(b *testing.B, n int, mk string) Matcher {
	f := randomFleet(n, 1)
	return matchers(f)[mk]
}

func benchMatch(b *testing.B, mk string, n int) {
	m := benchFleet(b, n, mk)
	var ctr atomic.Int64
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		r := rand.New(rand.NewSource(ctr.Add(1)))
		for pb.Next() {
			lat := box.MinLat + r.Float64()*(box.MaxLat-box.MinLat)
			lon := box.MinLon + r.Float64()*(box.MaxLon-box.MinLon)
			a, err := m.Match(req("r", lat, lon))
			if err == nil {
				m.Release(a.VehicleID) // keep the fleet size constant across iterations
			}
		}
	})
}

func BenchmarkMatch(b *testing.B) {
	for _, n := range []int{1_000, 10_000, 50_000} {
		for _, mk := range []string{"naive", "grid"} {
			b.Run(fmt.Sprintf("%s/vehicles=%d", mk, n), func(b *testing.B) { benchMatch(b, mk, n) })
		}
	}
}
