// Package sim simulates a fleet of autonomous vehicles: movement, battery
// physics, trip execution, diagnostics and injectable failures.
package sim

import (
	"fmt"
	"math"
	"math/rand"
	"time"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/events"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/geo"
)

// FaultKind enumerates injectable failures.
type FaultKind string

const (
	FaultCommLoss    FaultKind = "comm_loss"     // vehicle stops reporting
	FaultStuck       FaultKind = "stuck"         // vehicle stops moving mid-route
	FaultBatteryDrop FaultKind = "battery_fault" // abnormally fast drain
	FaultGPSGlitch   FaultKind = "gps_glitch"    // one wildly wrong position
	FaultOverheat    FaultKind = "overheat"      // motor temperature climbs, diag raised
)

// AllFaults lists every fault kind.
var AllFaults = []FaultKind{FaultCommLoss, FaultStuck, FaultBatteryDrop, FaultGPSGlitch, FaultOverheat}

const (
	cruiseKph       = 42.0
	drainPctPerKm   = 0.30
	idleDrainPctSec = 0.0008
	chargePctPerSec = 0.06
	lowBatteryPct   = 18.0
	chargeDonePct   = 90.0
	arriveRadiusM   = 25.0
)

// Vehicle is a single simulated car. It is not safe for concurrent use; each
// vehicle is owned by exactly one fleet worker.
type Vehicle struct {
	ID string

	rng        *rand.Rand
	lat, lon   float64
	heading    float64
	speedKph   float64
	battery    float64
	motorTemp  float64
	status     events.VehicleStatus
	seq        uint64
	tripID     string
	pickup     [2]float64
	drop       [2]float64
	tripDistM  float64
	faultUntil map[FaultKind]time.Time // sim-time deadlines
	diagQueue  []events.DiagCode
	bbox       geo.BBox
}

// NewVehicle creates a vehicle at a random position.
// seqBase offsets the per-vehicle sequence so a restarted simulator keeps
// producing strictly increasing sequence numbers (as a real vehicle with
// persistent storage would); otherwise the platform would rightly treat the
// restarted stream as replays.
func NewVehicle(idx int, seed int64, bbox geo.BBox, seqBase uint64) *Vehicle {
	r := rand.New(rand.NewSource(seed + int64(idx)*7919))
	v := &Vehicle{
		ID:         fmt.Sprintf("veh-%06d", idx),
		rng:        r,
		battery:    45 + r.Float64()*55,
		motorTemp:  40,
		faultUntil: map[FaultKind]time.Time{},
		bbox:       bbox,
		seq:        seqBase,
	}
	v.lat, v.lon = v.randomPoint()
	return v
}

func (v *Vehicle) randomPoint() (float64, float64) {
	return v.bbox.MinLat + v.rng.Float64()*(v.bbox.MaxLat-v.bbox.MinLat),
		v.bbox.MinLon + v.rng.Float64()*(v.bbox.MaxLon-v.bbox.MinLon)
}

// Inject applies a fault for dur of simulated time.
func (v *Vehicle) Inject(k FaultKind, now time.Time, dur time.Duration) {
	v.faultUntil[k] = now.Add(dur)
	if k == FaultOverheat {
		v.diagQueue = append(v.diagQueue, events.DiagCode{Code: "MOTOR_COOLING_DEGRADED", Severity: 2})
	}
}

func (v *Vehicle) faulty(k FaultKind, now time.Time) bool {
	t, ok := v.faultUntil[k]
	if ok && now.Before(t) {
		return true
	}
	if ok {
		delete(v.faultUntil, k)
	}
	return false
}

// Apply handles a control-plane command.
func (v *Vehicle) Apply(c events.Command) {
	switch c.Kind {
	case "assign_trip":
		if v.status == events.StatusIdle {
			v.tripID = c.TripID
			v.pickup = [2]float64{c.PickupLat, c.PickupLon}
			v.drop = [2]float64{c.DropLat, c.DropLon}
			v.status = events.StatusEnRoute
			v.tripDistM = 0
		}
	case "cancel_trip":
		// A passenger is never abandoned mid-trip: only pre-pickup cancels apply.
		if v.status == events.StatusEnRoute && v.tripID == c.TripID {
			v.status, v.tripID, v.speedKph = events.StatusIdle, "", 0
		}
	case "force_charge", "return_to_depot":
		if v.status == events.StatusIdle {
			v.status = events.StatusCharging
		}
	case "resume":
		if v.status == events.StatusFault || v.status == events.StatusCharging {
			v.status = events.StatusIdle
		}
		delete(v.faultUntil, FaultStuck)
		delete(v.faultUntil, FaultOverheat)
	}
}

// Step advances the vehicle by dt seconds of simulated time ending at now.
// It returns a telemetry sample (if the vehicle is able to report) and any
// trip lifecycle events produced during the step.
func (v *Vehicle) Step(now time.Time, dt float64) (t events.Telemetry, trips []events.TripEvent, report bool) {
	stuck := v.faulty(FaultStuck, now)
	overheat := v.faulty(FaultOverheat, now)
	drainFault := v.faulty(FaultBatteryDrop, now)

	var movedM float64
	switch v.status {
	case events.StatusEnRoute, events.StatusOnTrip:
		target := v.pickup
		if v.status == events.StatusOnTrip {
			target = v.drop
		}
		if stuck {
			v.speedKph = 0
		} else {
			v.speedKph = cruiseKph * (0.85 + 0.3*v.rng.Float64())
			movedM = v.speedKph / 3.6 * dt
			var arrived bool
			v.heading = geo.BearingDeg(v.lat, v.lon, target[0], target[1])
			v.lat, v.lon, arrived = geo.MoveToward(v.lat, v.lon, target[0], target[1], movedM)
			if v.status == events.StatusOnTrip {
				v.tripDistM += movedM
			}
			if arrived || geo.HaversineM(v.lat, v.lon, target[0], target[1]) < arriveRadiusM {
				if v.status == events.StatusEnRoute {
					v.status = events.StatusOnTrip
					trips = append(trips, v.tripEvent("pickup", now))
				} else {
					trips = append(trips, v.tripEvent("dropoff", now))
					v.status, v.tripID, v.speedKph = events.StatusIdle, "", 0
				}
			}
		}
	case events.StatusCharging:
		v.speedKph = 0
		v.battery = math.Min(100, v.battery+chargePctPerSec*dt)
		if v.battery >= chargeDonePct {
			v.status = events.StatusIdle
		}
	default:
		v.speedKph = 0
	}

	// Battery.
	drain := idleDrainPctSec*dt + drainPctPerKm*movedM/1000
	if drainFault {
		drain *= 8
	}
	if v.status != events.StatusCharging {
		v.battery = math.Max(0, v.battery-drain)
	}
	if v.status == events.StatusIdle && v.battery < lowBatteryPct {
		v.status = events.StatusCharging
	}
	if v.battery <= 0 && v.status != events.StatusFault {
		v.status = events.StatusFault
		v.diagQueue = append(v.diagQueue, events.DiagCode{Code: "BATTERY_DEPLETED", Severity: 3})
	}

	// Thermal model.
	target := 45 + v.speedKph*0.35
	if overheat {
		target = 118
	}
	v.motorTemp += (target - v.motorTemp) * math.Min(1, dt/20)
	if overheat && v.motorTemp > 105 {
		v.diagQueue = append(v.diagQueue, events.DiagCode{Code: "MOTOR_OVERTEMP", Severity: 3})
	}

	// Occasional benign diagnostics.
	if v.rng.Float64() < 0.0004*dt {
		v.diagQueue = append(v.diagQueue, events.DiagCode{Code: "CAMERA_LENS_DIRTY", Severity: 1})
	}

	if v.faulty(FaultCommLoss, now) {
		return t, trips, false
	}

	v.seq++
	lat, lon := v.lat, v.lon
	if v.faulty(FaultGPSGlitch, now) {
		lat, lon = geo.Offset(lat, lon, 40000+v.rng.Float64()*20000, 0)
		delete(v.faultUntil, FaultGPSGlitch) // glitch lasts exactly one sample
	}
	t = events.Telemetry{
		VehicleID: v.ID, Seq: v.seq, TS: now, Lat: lat, Lon: lon,
		SpeedKph: float32(v.speedKph), HeadingDeg: float32(v.heading),
		BatteryPct: float32(v.battery), BatteryV: float32(300 + v.battery*1.1 + v.rng.NormFloat64()*0.4),
		MotorTempC: float32(v.motorTemp + v.rng.NormFloat64()*0.5),
		Status:     v.status, TripID: v.tripID, Diag: v.diagQueue,
	}
	v.diagQueue = nil
	return t, trips, true
}

func (v *Vehicle) tripEvent(kind string, now time.Time) events.TripEvent {
	return events.TripEvent{
		TripID: v.tripID, VehicleID: v.ID, Kind: kind, TS: now,
		Lat: v.lat, Lon: v.lon, DistanceM: v.tripDistM,
	}
}

// Snapshot returns state without advancing time (used by tests).
func (v *Vehicle) Snapshot() (lat, lon, battery float64, st events.VehicleStatus) {
	return v.lat, v.lon, v.battery, v.status
}

// SetBattery overrides battery level (used by tests and scenarios).
func (v *Vehicle) SetBattery(p float64) { v.battery = p }

// SetPosition overrides position (used by tests and scenarios).
func (v *Vehicle) SetPosition(lat, lon float64) { v.lat, v.lon = lat, lon }
