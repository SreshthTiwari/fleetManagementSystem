// Package dispatch matches ride requests to vehicles.
//
// Two interchangeable implementations share the Matcher interface:
//
//   - Naive: one global mutex and a linear scan over the whole fleet. Simple and
//     obviously correct; it is the benchmark baseline.
//   - Grid: a spatial grid index searched in expanding rings with a provable
//     early-exit bound, and lock-free per-vehicle claims (CAS). Requests for
//     different areas never contend, and two requests can never claim the same
//     vehicle.
//
// Both rank candidates with the same cost function so they pick the same
// vehicle for the same fleet state (verified by a property test).
package dispatch

import (
	"errors"
	"math"
	"time"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/events"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/geo"
)

var (
	ErrNoVehicle = errors.New("dispatch: no eligible vehicle in range")
	ErrUnknown   = errors.New("dispatch: unknown vehicle")
)

// Params tune eligibility and scoring.
type Params struct {
	CruiseKph      float64 // assumed average speed for ETA
	RoadFactor     float64 // detour multiplier over great-circle distance
	MinBatteryPct  float64 // never dispatch below this
	ReservePct     float64 // battery that must remain after the trip
	DrainPctPerKm  float64
	BatteryWeightS float64 // seconds of cost added at 0% remaining battery
	MaxRadiusM     float64
	CellM          float64 // grid cell edge length (Grid only)
	ClaimLease     time.Duration
}

func DefaultParams() Params {
	return Params{CruiseKph: 35, RoadFactor: 1.3, MinBatteryPct: 25, ReservePct: 12,
		DrainPctPerKm: 0.30, BatteryWeightS: 120, MaxRadiusM: 8000, CellM: 500,
		ClaimLease: 45 * time.Second}
}

// Request asks for a vehicle to serve a trip.
type Request struct {
	ID        string
	PickupLat float64
	PickupLon float64
	DropLat   float64
	DropLon   float64
	Exclude   map[string]bool // vehicles already rejected (e.g. lost a cross-instance race)
}

// Assignment is a successful match. The vehicle is claimed until Release or
// until its lease expires without the vehicle leaving idle.
type Assignment struct {
	VehicleID   string
	ETASeconds  float64
	PickupDistM float64
	TripDistM   float64
	Score       float64
	BatteryPct  float64
}

// Matcher is the dispatch contract.
type Matcher interface {
	// Upsert records the latest vehicle state.
	Upsert(id string, lat, lon, battery float64, status events.VehicleStatus, online bool)
	// Match finds and atomically claims the best vehicle.
	Match(Request) (Assignment, error)
	// Release frees a claim (trip finished, cancelled or failed to persist).
	Release(id string)
	// Len is the number of tracked vehicles.
	Len() int
}

// cost returns the ranking cost (lower is better) and whether the vehicle can
// serve the request at all. Pure function: shared by both matchers.
func cost(p *Params, vLat, vLon, battery float64, pLat, pLon, tripKm float64) (score, etaS, distM float64, ok bool) {
	distM = geo.HaversineM(vLat, vLon, pLat, pLon)
	if distM > p.MaxRadiusM {
		return 0, 0, distM, false
	}
	roadKm := distM * p.RoadFactor / 1000
	need := (roadKm + tripKm) * p.DrainPctPerKm
	after := battery - need
	if battery < p.MinBatteryPct || after < p.ReservePct {
		return 0, 0, distM, false
	}
	etaS = roadKm / p.CruiseKph * 3600
	score = etaS + p.BatteryWeightS*(1-math.Min(after, 100)/100)
	return score, etaS, distM, true
}

// etaLowerBound is the smallest possible score for any vehicle at least
// distM away (battery penalty >= 0): used for the ring-search early exit.
func etaLowerBound(p *Params, distM float64) float64 {
	return distM * p.RoadFactor / 1000 / p.CruiseKph * 3600
}

func tripKm(r *Request, p *Params) float64 {
	return geo.HaversineM(r.PickupLat, r.PickupLon, r.DropLat, r.DropLon) * p.RoadFactor / 1000
}
