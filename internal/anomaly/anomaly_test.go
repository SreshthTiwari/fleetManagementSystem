package anomaly

import (
	"math"
	"testing"
	"time"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/events"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/geo"
)

var base = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

func sample(i int, mut func(*events.Telemetry)) events.Telemetry {
	t := events.Telemetry{
		VehicleID: "veh-1", Seq: uint64(i), TS: base.Add(time.Duration(i) * 20 * time.Second),
		Lat: 37.75, Lon: -122.45, SpeedKph: 40, BatteryPct: 80, MotorTempC: 60,
		Status: events.StatusOnTrip, TripID: "t1",
	}
	if mut != nil {
		mut(&t)
	}
	return t
}

func kinds(r Result, resolved bool) map[string]bool {
	m := map[string]bool{}
	for _, f := range r.Findings {
		if f.Resolved == resolved {
			m[f.Kind] = true
		}
	}
	return m
}

func TestHealthyDrivingRaisesNothing(t *testing.T) {
	cfg, m := DefaultConfig(), &Mem{}
	lat, lon, b := 37.75, -122.45, float32(80)
	for i := 1; i < 200; i++ {
		lat, lon = geo.Offset(lat, lon, 230, 0) // 11.5 m/s
		b -= 0.07
		r := Evaluate(&cfg, m, sample(i, func(x *events.Telemetry) { x.Lat, x.Lon, x.BatteryPct = lat, lon, b }))
		if len(r.Findings) != 0 {
			t.Fatalf("sample %d: unexpected %+v", i, r.Findings)
		}
	}
}

func TestUnexpectedStopRaisedOnceAndResolved(t *testing.T) {
	cfg, m := DefaultConfig(), &Mem{}
	raised := 0
	for i := 1; i <= 10; i++ {
		r := Evaluate(&cfg, m, sample(i, func(x *events.Telemetry) { x.SpeedKph = 0 }))
		if kinds(r, false)[KindUnexpectedStop] {
			raised++
			if r.Findings[0].Severity != 3 {
				t.Fatal("on-trip stop must be critical")
			}
		}
	}
	if raised != 1 {
		t.Fatalf("raised %d times, want exactly 1", raised)
	}
	r := Evaluate(&cfg, m, sample(11, nil))
	if !kinds(r, true)[KindUnexpectedStop] {
		t.Fatal("expected resolution when moving again")
	}
}

func TestIdleVehicleStoppedIsNormal(t *testing.T) {
	cfg, m := DefaultConfig(), &Mem{}
	for i := 1; i <= 50; i++ {
		r := Evaluate(&cfg, m, sample(i, func(x *events.Telemetry) { x.SpeedKph = 0; x.Status = events.StatusIdle; x.TripID = "" }))
		if kinds(r, false)[KindUnexpectedStop] {
			t.Fatal("idle vehicle flagged")
		}
	}
}

func TestGPSJumpSuspectsPositionAndRecovers(t *testing.T) {
	cfg, m := DefaultConfig(), &Mem{}
	Evaluate(&cfg, m, sample(1, nil))
	r := Evaluate(&cfg, m, sample(2, func(x *events.Telemetry) { x.Lat += 0.5 }))
	if !r.SuspectPosition || !kinds(r, false)[KindGPSJump] {
		t.Fatalf("jump not detected: %+v", r)
	}
	r = Evaluate(&cfg, m, sample(3, nil))
	if r.SuspectPosition || !kinds(r, true)[KindGPSJump] {
		t.Fatalf("expected recovery: %+v", r)
	}
}

func TestBatteryDrainFaultWhileDriving(t *testing.T) {
	cfg, m := DefaultConfig(), &Mem{}
	lat, lon, b := 37.75, -122.45, float32(90)
	got := false
	for i := 1; i < 60 && !got; i++ {
		lat, lon = geo.Offset(lat, lon, 230, 0)
		b -= 0.07 * 8 // 8x drain
		r := Evaluate(&cfg, m, sample(i, func(x *events.Telemetry) { x.Lat, x.Lon, x.BatteryPct = lat, lon, b }))
		got = kinds(r, false)[KindBatteryDegraded]
	}
	if !got {
		t.Fatal("battery degradation not detected")
	}
}

func TestBatteryDrainFaultWhileParked(t *testing.T) {
	cfg, m := DefaultConfig(), &Mem{}
	b := float32(90)
	got := false
	for i := 1; i < 60 && !got; i++ {
		b -= 0.128
		r := Evaluate(&cfg, m, sample(i, func(x *events.Telemetry) { x.Status, x.SpeedKph, x.TripID, x.BatteryPct = events.StatusIdle, 0, "", b }))
		got = kinds(r, false)[KindBatteryDegraded]
	}
	if !got {
		t.Fatal("parked drain not detected")
	}
}

func TestChargingNeverFlagsBatteryDegradation(t *testing.T) {
	cfg, m := DefaultConfig(), &Mem{}
	b := float32(20)
	for i := 1; i < 100; i++ {
		b += 1.2
		r := Evaluate(&cfg, m, sample(i, func(x *events.Telemetry) {
			x.Status, x.SpeedKph, x.TripID, x.BatteryPct = events.StatusCharging, 0, "", b
		}))
		if len(r.Findings) != 0 {
			t.Fatalf("%+v", r.Findings)
		}
	}
}

func TestOverheatHysteresis(t *testing.T) {
	cfg, m := DefaultConfig(), &Mem{}
	temps := []float32{60, 110, 108, 100, 96, 80}
	var raised, cleared int
	for i, tc := range temps {
		r := Evaluate(&cfg, m, sample(i+1, func(x *events.Telemetry) { x.MotorTempC = tc }))
		if kinds(r, false)[KindOverheat] {
			raised++
		}
		if kinds(r, true)[KindOverheat] {
			cleared++
			if tc > 95 {
				t.Fatalf("cleared too early at %v", tc)
			}
		}
	}
	if raised != 1 || cleared != 1 {
		t.Fatalf("raised=%d cleared=%d", raised, cleared)
	}
}

func TestNaNMotorTempIsIgnored(t *testing.T) {
	cfg, m := DefaultConfig(), &Mem{}
	r := Evaluate(&cfg, m, sample(1, func(x *events.Telemetry) { x.MotorTempC = float32(math.NaN()) }))
	if len(r.Findings) != 0 {
		t.Fatalf("%+v", r.Findings)
	}
}

func TestCriticalDiagnosticRateLimited(t *testing.T) {
	cfg, m := DefaultConfig(), &Mem{}
	n := 0
	for i := 1; i <= 20; i++ { // 20 samples * 20 s = 400 s < 10 min cooldown
		r := Evaluate(&cfg, m, sample(i, func(x *events.Telemetry) {
			x.Diag = []events.DiagCode{{Code: "MOTOR_OVERTEMP", Severity: 3}, {Code: "CAMERA_LENS_DIRTY", Severity: 1}}
		}))
		if kinds(r, false)[KindDiagnostic] {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("got %d diagnostics, want 1", n)
	}
}

func TestCriticalBatteryAndSpeed(t *testing.T) {
	cfg, m := DefaultConfig(), &Mem{}
	r := Evaluate(&cfg, m, sample(1, func(x *events.Telemetry) { x.BatteryPct = 5; x.SpeedKph = 120 }))
	k := kinds(r, false)
	if !k[KindBatteryCritical] || !k[KindSpeed] {
		t.Fatalf("%+v", r.Findings)
	}
}
