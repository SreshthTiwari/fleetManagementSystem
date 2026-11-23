package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/db"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/fleet"
)

// Fixture is a fixed fleet snapshot used by the evaluation harness, so every
// question has a known right answer. It is a deterministic data source for the
// real tool layer, agent and model; it is not a stand-in for the model.
type Fixture struct {
	Vehicles  []fleet.State               `json:"vehicles"`
	Incidents []db.Incident               `json:"incidents"`
	Trips     []db.Trip                   `json:"trips"`
	Samples   map[string][]db.SamplePoint `json:"samples"`
	Batteries []db.BatteryHealth          `json:"battery_health"`
	Pipeline  map[string]any              `json:"pipeline"`

	KB        Searcher         `json:"-"`
	Proposals []map[string]any `json:"-"` // recorded, never executed
}

// LoadFixture reads a scenario file.
func LoadFixture(path string, kb Searcher) (*Fixture, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	f := &Fixture{KB: kb}
	if err := json.Unmarshal(raw, f); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	for i := range f.Vehicles {
		f.Vehicles[i].StatusStr = strings.ToLower(f.Vehicles[i].StatusStr)
	}
	return f, nil
}

func (f *Fixture) vehicle(id string) (fleet.State, bool) {
	for _, v := range f.Vehicles {
		if v.ID == id {
			return v, true
		}
	}
	return fleet.State{}, false
}

func (f *Fixture) FleetSummary(context.Context) (any, error) {
	by := map[string]int{}
	var sum float64
	open := 0
	for _, v := range f.Vehicles {
		if v.Online {
			by[v.StatusStr]++
		} else {
			by["offline"]++
		}
		sum += float64(v.BatteryPct)
	}
	for _, i := range f.Incidents {
		if i.Status == "open" {
			open++
		}
	}
	avg := 0.0
	if len(f.Vehicles) > 0 {
		avg = sum / float64(len(f.Vehicles))
	}
	return map[string]any{"fleet": map[string]any{"total": len(f.Vehicles), "by_status": by, "avg_battery_pct": avg},
		"open_incidents": open}, nil
}

func (f *Fixture) ListVehicles(_ context.Context, q VehicleQuery) (any, error) {
	var out []fleet.State
	for _, v := range f.Vehicles {
		eff := v.StatusStr
		if !v.Online {
			eff = "offline"
		}
		if q.Status != "" && eff != q.Status {
			continue
		}
		if q.HasBatteryFilter && (float64(v.BatteryPct) < q.MinBattery || float64(v.BatteryPct) > q.MaxBattery) {
			continue
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	total := len(out)
	if q.Limit > 0 && len(out) > q.Limit {
		out = out[:q.Limit]
	}
	return map[string]any{"vehicles": out, "matching": total, "returned": len(out)}, nil
}

func (f *Fixture) GetVehicle(_ context.Context, id string) (any, error) {
	v, ok := f.vehicle(id)
	if !ok {
		return nil, notFound("vehicle", id)
	}
	var bh *db.BatteryHealth
	for i := range f.Batteries {
		if f.Batteries[i].VehicleID == id {
			bh = &f.Batteries[i]
		}
	}
	return map[string]any{"vehicle": v, "battery_health": bh}, nil
}

func (f *Fixture) TelemetryHistory(_ context.Context, id string, limit int) (any, error) {
	if _, ok := f.vehicle(id); !ok {
		return nil, notFound("vehicle", id)
	}
	s := f.Samples[id]
	if limit > 0 && len(s) > limit {
		s = s[:limit]
	}
	return map[string]any{"samples": s}, nil
}

func (f *Fixture) TripHistory(_ context.Context, vehicleID, status string, limit int) (any, error) {
	var out []db.Trip
	for _, t := range f.Trips {
		if vehicleID != "" && (t.VehicleID == nil || *t.VehicleID != vehicleID) {
			continue
		}
		if status != "" && t.Status != status {
			continue
		}
		out = append(out, t)
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return map[string]any{"trips": out}, nil
}

func (f *Fixture) ListIncidents(_ context.Context, q IncidentQuery) (any, error) {
	var out []db.Incident
	for _, i := range f.Incidents {
		switch {
		case q.Status != "" && i.Status != q.Status:
		case q.Kind != "" && i.Kind != q.Kind:
		case q.VehicleID != "" && i.VehicleID != q.VehicleID:
		case q.MinSeverity > 0 && int(i.Severity) < q.MinSeverity:
		case q.SinceMinutes > 0 && i.DetectedAt.Before(f.now().Add(-time.Duration(q.SinceMinutes)*time.Minute)):
		default:
			out = append(out, i)
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].DetectedAt.After(out[b].DetectedAt) })
	if q.Limit > 0 && len(out) > q.Limit {
		out = out[:q.Limit]
	}
	return map[string]any{"incidents": out}, nil
}

// now is the newest incident time: scenarios are described relative to it.
func (f *Fixture) now() time.Time {
	var n time.Time
	for _, i := range f.Incidents {
		if i.DetectedAt.After(n) {
			n = i.DetectedAt
		}
	}
	if n.IsZero() {
		n = time.Now()
	}
	return n.Add(time.Minute)
}

func (f *Fixture) GetIncident(_ context.Context, id string) (any, error) {
	for _, i := range f.Incidents {
		if i.ID == id {
			return i, nil
		}
	}
	return nil, notFound("incident", id)
}

func (f *Fixture) BatteryHealth(_ context.Context, vehicleID string, topN int) (any, error) {
	if vehicleID != "" {
		for _, b := range f.Batteries {
			if b.VehicleID == vehicleID {
				return map[string]any{"battery_health": b, "model_expected_drain_pct_per_km": 0.30}, nil
			}
		}
		return map[string]any{"battery_health": nil, "model_expected_drain_pct_per_km": 0.30}, nil
	}
	bs := append([]db.BatteryHealth(nil), f.Batteries...)
	sort.Slice(bs, func(i, j int) bool { return bs[i].DrainPctPerKm > bs[j].DrainPctPerKm })
	if topN > 0 && len(bs) > topN {
		bs = bs[:topN]
	}
	return map[string]any{"vehicles": bs}, nil
}

func (f *Fixture) PipelineHealth(context.Context) (any, error) { return f.Pipeline, nil }

func (f *Fixture) IncidentStats(_ context.Context, since int) (any, error) {
	type row struct {
		Kind  string `json:"kind"`
		Open  int    `json:"open"`
		Total int    `json:"total"`
	}
	m := map[string]*row{}
	for _, i := range f.Incidents {
		if since > 0 && i.DetectedAt.Before(f.now().Add(-time.Duration(since)*time.Minute)) {
			continue
		}
		r := m[i.Kind]
		if r == nil {
			r = &row{Kind: i.Kind}
			m[i.Kind] = r
		}
		r.Total++
		if i.Status == "open" {
			r.Open++
		}
	}
	out := []row{}
	for _, r := range m {
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Total > out[j].Total })
	return map[string]any{"counts": out}, nil
}

func (f *Fixture) SearchKnowledge(ctx context.Context, query, kind string, k int) (any, error) {
	if f.KB == nil {
		return nil, fmt.Errorf("knowledge base disabled")
	}
	hits, err := f.KB.Search(ctx, query, kind, k)
	if err != nil {
		return nil, err
	}
	return knowledgeResult(hits), nil
}

// ProposeAction records the proposal without executing it, mirroring the
// production contract (pending human approval).
func (f *Fixture) ProposeAction(_ context.Context, vehicleID, action, reason string, params map[string]any) (any, error) {
	if _, ok := f.vehicle(vehicleID); !ok {
		return nil, notFound("vehicle", vehicleID)
	}
	p := map[string]any{"id": fmt.Sprintf("act-%016x", len(f.Proposals)+1), "vehicle_id": vehicleID, "action": action,
		"reason": reason, "params": params, "status": "pending", "requested_by": "agent"}
	f.Proposals = append(f.Proposals, p)
	return p, nil
}
