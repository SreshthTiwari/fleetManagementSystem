package sim

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/events"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/geo"
)

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func newV() *Vehicle { return NewVehicle(1, 42, geo.SanFrancisco, 0) }

func TestDeterministicInitialState(t *testing.T) {
	a, b := NewVehicle(5, 7, geo.SanFrancisco, 0), NewVehicle(5, 7, geo.SanFrancisco, 0)
	la, lo, ba, _ := a.Snapshot()
	lb, lob, bb, _ := b.Snapshot()
	if la != lb || lo != lob || ba != bb {
		t.Fatal("same seed must give same vehicle")
	}
	if !geo.SanFrancisco.Contains(la, lo) {
		t.Fatal("outside bbox")
	}
}

func TestTripLifecycle(t *testing.T) {
	v := newV()
	v.SetPosition(37.75, -122.45)
	v.SetBattery(90)
	lat2, lon2 := geo.Offset(37.75, -122.45, 800, 0)
	lat3, lon3 := geo.Offset(lat2, lon2, 0, 900)
	v.Apply(events.Command{Kind: "assign_trip", TripID: "t1", PickupLat: lat2, PickupLon: lon2, DropLat: lat3, DropLon: lon3})
	var kinds []string
	now := t0
	for i := 0; i < 600 && len(kinds) < 2; i++ {
		now = now.Add(5 * time.Second)
		_, trips, _ := v.Step(now, 5)
		for _, te := range trips {
			kinds = append(kinds, te.Kind)
		}
	}
	if len(kinds) != 2 || kinds[0] != "pickup" || kinds[1] != "dropoff" {
		t.Fatalf("lifecycle = %v", kinds)
	}
	if _, _, _, st := v.Snapshot(); st != events.StatusIdle {
		t.Fatalf("expected idle after dropoff, got %v", st)
	}
}

func TestAssignIgnoredWhenNotIdle(t *testing.T) {
	v := newV()
	v.Apply(events.Command{Kind: "force_charge"})
	v.Apply(events.Command{Kind: "assign_trip", TripID: "x"})
	if _, _, _, st := v.Snapshot(); st != events.StatusCharging {
		t.Fatalf("got %v", st)
	}
}

func TestBatteryDrainsWhileDrivingAndRecharges(t *testing.T) {
	v := newV()
	v.SetBattery(50)
	lat2, lon2 := geo.Offset(37.75, -122.45, 5000, 0)
	v.SetPosition(37.75, -122.45)
	v.Apply(events.Command{Kind: "assign_trip", TripID: "t", PickupLat: lat2, PickupLon: lon2, DropLat: lat2, DropLon: lon2})
	now := t0
	for i := 0; i < 100; i++ {
		now = now.Add(5 * time.Second)
		v.Step(now, 5)
	}
	if _, _, b, _ := v.Snapshot(); b >= 50 {
		t.Fatalf("battery should drain, got %v", b)
	}
	w := newV()
	w.SetBattery(10)
	now = t0
	w.Step(now, 1) // idle + low battery -> charging
	if _, _, _, st := w.Snapshot(); st != events.StatusCharging {
		t.Fatalf("want charging, got %v", st)
	}
	for i := 0; i < 2000; i++ {
		now = now.Add(time.Second)
		w.Step(now, 1)
	}
	if _, _, b, st := w.Snapshot(); b < chargeDonePct-2 || st != events.StatusIdle {
		t.Fatalf("battery=%v status=%v", b, st)
	}
}

func TestCommLossSuppressesReportsAndKeepsSeqContiguous(t *testing.T) {
	v := newV()
	now := t0.Add(time.Second)
	_, _, ok := v.Step(now, 1)
	if !ok {
		t.Fatal("should report")
	}
	v.Inject(FaultCommLoss, now, 10*time.Second)
	reported := 0
	var last uint64
	for i := 0; i < 20; i++ {
		now = now.Add(time.Second)
		tel, _, ok := v.Step(now, 1)
		if ok {
			reported++
			if last != 0 && tel.Seq != last+1 {
				t.Fatalf("seq gap: %d -> %d", last, tel.Seq)
			}
			last = tel.Seq
		}
	}
	if reported < 8 || reported > 12 {
		t.Fatalf("reported %d of 20", reported)
	}
}

func TestStuckStopsMovement(t *testing.T) {
	v := newV()
	v.SetPosition(37.75, -122.45)
	lat2, lon2 := geo.Offset(37.75, -122.45, 5000, 0)
	v.Apply(events.Command{Kind: "assign_trip", TripID: "t", PickupLat: lat2, PickupLon: lon2, DropLat: lat2, DropLon: lon2})
	now := t0
	v.Inject(FaultStuck, now, time.Hour)
	for i := 0; i < 10; i++ {
		now = now.Add(5 * time.Second)
		tel, _, _ := v.Step(now, 5)
		if tel.SpeedKph != 0 {
			t.Fatalf("stuck vehicle moving at %v", tel.SpeedKph)
		}
	}
	if lat, _, _, _ := v.Snapshot(); lat != 37.75 {
		t.Fatal("position changed")
	}
}

func TestGPSGlitchIsSingleSample(t *testing.T) {
	v := newV()
	now := t0.Add(time.Second)
	v.Inject(FaultGPSGlitch, now, time.Hour)
	first, _, _ := v.Step(now, 1)
	second, _, _ := v.Step(now.Add(time.Second), 1)
	if geo.BBox(geo.SanFrancisco).Contains(first.Lat, first.Lon) {
		t.Fatal("first sample should be glitched")
	}
	if !geo.SanFrancisco.Contains(second.Lat, second.Lon) {
		t.Fatal("second sample should be back in range")
	}
}

type collect struct {
	mu   sync.Mutex
	tel  map[string]uint64
	last map[string]uint64
	bad  int
	n    int
}

func (c *collect) Telemetry(t events.Telemetry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.n++
	if p, ok := c.last[t.VehicleID]; ok && t.Seq != p+1 {
		c.bad++
	}
	c.last[t.VehicleID] = t.Seq
}
func (c *collect) Trip(events.TripEvent) {}

func TestFleetRunEmitsAtConfiguredRate(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Vehicles, cfg.ReportEvery, cfg.Workers = 200, 100*time.Millisecond, 4
	f := NewFleet(cfg)
	c := &collect{last: map[string]uint64{}}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	f.Run(ctx, c)
	// ~200 vehicles * 10 ticks. Allow generous slack for scheduling.
	if c.n < 1200 || c.n > 2400 {
		t.Fatalf("emitted %d", c.n)
	}
	if c.bad != 0 {
		t.Fatalf("%d seq gaps", c.bad)
	}
	if uint64(c.n) != f.Emitted() {
		t.Fatal("counter mismatch")
	}
}

func TestFleetCommandRoutingAndUnknownVehicle(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Vehicles, cfg.ReportEvery = 10, 20*time.Millisecond
	f := NewFleet(cfg)
	if err := f.Send(events.Command{VehicleID: "veh-999999", Kind: "resume"}); err == nil {
		t.Fatal("expected error")
	}
	if err := f.Inject("nope", FaultStuck, 0); err == nil {
		t.Fatal("expected error")
	}
	if _, err := ParseFaultKind("bogus"); err == nil {
		t.Fatal("expected error")
	}
	if k, err := ParseFaultKind("stuck"); err != nil || k != FaultStuck {
		t.Fatal("parse stuck")
	}
}

func TestCancelOnlyBeforePickup(t *testing.T) {
	v := newV()
	v.SetPosition(37.75, -122.45)
	lat2, lon2 := geo.Offset(37.75, -122.45, 3000, 0)
	v.Apply(events.Command{Kind: "assign_trip", TripID: "t1", PickupLat: lat2, PickupLon: lon2, DropLat: lat2, DropLon: lon2})
	v.Apply(events.Command{Kind: "cancel_trip", TripID: "other"})
	if _, _, _, st := v.Snapshot(); st != events.StatusEnRoute {
		t.Fatal("wrong trip id must not cancel")
	}
	v.Apply(events.Command{Kind: "cancel_trip", TripID: "t1"})
	if _, _, _, st := v.Snapshot(); st != events.StatusIdle {
		t.Fatalf("got %v", st)
	}
	// Once the passenger is on board, cancel is ignored.
	v.Apply(events.Command{Kind: "assign_trip", TripID: "t2", PickupLat: 37.75, PickupLon: -122.45, DropLat: lat2, DropLon: lon2})
	now := t0
	for i := 0; i < 5; i++ {
		now = now.Add(5 * time.Second)
		v.Step(now, 5)
	}
	if _, _, _, st := v.Snapshot(); st != events.StatusOnTrip {
		t.Fatalf("expected on_trip, got %v", st)
	}
	v.Apply(events.Command{Kind: "cancel_trip", TripID: "t2"})
	if _, _, _, st := v.Snapshot(); st != events.StatusOnTrip {
		t.Fatal("cancel must not abandon a passenger")
	}
}
