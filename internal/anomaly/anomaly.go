// Package anomaly implements stateful, per-vehicle telemetry anomaly detection.
//
// Detectors are edge-triggered: a finding is raised when a condition starts and
// a resolving finding is emitted when it clears, so a vehicle that stays broken
// produces one incident, not one per sample.
package anomaly

import (
	"fmt"
	"math"
	"time"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/events"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/geo"
)

// Incident kinds.
const (
	KindUnexpectedStop  = "unexpected_stop"
	KindBatteryDegraded = "battery_degradation"
	KindBatteryCritical = "battery_critical"
	KindOverheat        = "motor_overheat"
	KindSpeed           = "speed_anomaly"
	KindGPSJump         = "gps_anomaly"
	KindDiagnostic      = "diagnostic_critical"
	KindCommFailure     = "comm_failure"
	kindCount           = 6 // edge-triggered kinds tracked in Mem.active
)

// Config holds detector thresholds.
type Config struct {
	StopAfter       time.Duration // event-time standstill while on a trip before flagging
	MaxSpeedKph     float64
	MaxJumpMps      float64 // implied speed above which a position is considered corrupt
	OverheatC       float64
	CriticalBattery float64
	// Battery model: drain is flagged when measured drop exceeds
	// DrainFactor*expected + DrainSlackPct over a window.
	DrainPctPerKm   float64
	DrainIdlePctSec float64
	DrainFactor     float64
	DrainSlackPct   float64
	DrainWindowKm   float64
	DrainMaxSamples int
	DiagCooldown    time.Duration
}

// DefaultConfig returns thresholds calibrated against the simulator's
// physical model (see docs/anomaly-detection.md).
func DefaultConfig() Config {
	return Config{
		StopAfter: 90 * time.Second, MaxSpeedKph: 90, MaxJumpMps: 70, OverheatC: 105,
		CriticalBattery: 10, DrainPctPerKm: 0.30, DrainIdlePctSec: 0.0008,
		DrainFactor: 2.5, DrainSlackPct: 0.4, DrainWindowKm: 1.5, DrainMaxSamples: 30,
		DiagCooldown: 10 * time.Minute,
	}
}

// Finding is one detector output.
type Finding struct {
	Kind     string
	Severity uint8
	Resolved bool // true when a previously raised condition has cleared
	Summary  string
	Evidence map[string]any
}

// Result is the outcome of evaluating one sample.
type Result struct {
	Findings []Finding
	// SuspectPosition is true when the sample's coordinates are physically
	// impossible; callers should not update the vehicle's stored location.
	SuspectPosition bool
	// DrainPctPerKm is set when a battery window just closed, for health tracking.
	DrainPctPerKm float64
	HasDrain      bool
}

// Mem is the per-vehicle detector memory. The zero value is ready to use.
type Mem struct {
	have        bool
	lastTS      time.Time
	lastLat     float64
	lastLon     float64
	lastBatt    float32
	stopStart   time.Time
	winDrop     float64
	winExpected float64
	winKm       float64
	winN        int
	active      [kindCount]bool
	diagSeen    map[string]time.Time
}

func idx(kind string) int {
	switch kind {
	case KindUnexpectedStop:
		return 0
	case KindBatteryDegraded:
		return 1
	case KindBatteryCritical:
		return 2
	case KindOverheat:
		return 3
	case KindSpeed:
		return 4
	case KindGPSJump:
		return 5
	}
	return -1
}

// edge reports whether a condition transition should emit a finding, updating
// the active flag.
func (m *Mem) edge(kind string, cond bool) (raise, clear bool) {
	i := idx(kind)
	switch {
	case cond && !m.active[i]:
		m.active[i] = true
		return true, false
	case !cond && m.active[i]:
		m.active[i] = false
		return false, true
	}
	return false, false
}

// Active reports whether a given condition is currently raised.
func (m *Mem) Active(kind string) bool { return m.active[idx(kind)] }

// Evaluate updates mem with sample t and returns any findings.
func Evaluate(cfg *Config, m *Mem, t events.Telemetry) Result {
	var res Result
	add := func(f Finding) { res.Findings = append(res.Findings, f) }
	raiseClear := func(kind string, cond bool, sev uint8, summary string, ev map[string]any) {
		r, c := m.edge(kind, cond)
		switch {
		case r:
			add(Finding{Kind: kind, Severity: sev, Summary: summary, Evidence: ev})
		case c:
			add(Finding{Kind: kind, Severity: sev, Resolved: true, Summary: kind + " cleared", Evidence: ev})
		}
	}

	dt := 0.0
	km := 0.0
	if m.have {
		dt = t.TS.Sub(m.lastTS).Seconds()
		if dt > 0 {
			d := geo.HaversineM(m.lastLat, m.lastLon, t.Lat, t.Lon)
			if mps := d / dt; mps > cfg.MaxJumpMps {
				res.SuspectPosition = true
				raiseClear(KindGPSJump, true, 2,
					fmt.Sprintf("position jumped %.0f m in %.0f s (implied %.0f m/s)", d, dt, mps),
					map[string]any{"jump_m": round(d), "dt_s": round(dt), "lat": t.Lat, "lon": t.Lon})
			} else {
				km = d / 1000
				raiseClear(KindGPSJump, false, 2, "", nil)
			}
		}
	}

	onTrip := t.Status == events.StatusEnRoute || t.Status == events.StatusOnTrip

	// Unexpected stop: stationary while a trip is in progress.
	if onTrip && t.SpeedKph < 1 && !res.SuspectPosition {
		if m.stopStart.IsZero() {
			m.stopStart = t.TS
		}
		stopped := t.TS.Sub(m.stopStart)
		sev := uint8(2)
		if t.Status == events.StatusOnTrip {
			sev = 3 // passenger on board
		}
		raiseClear(KindUnexpectedStop, stopped >= cfg.StopAfter, sev,
			fmt.Sprintf("vehicle stationary for %s during %s", stopped.Round(time.Second), t.Status),
			map[string]any{"stopped_s": round(stopped.Seconds()), "trip_id": t.TripID, "lat": t.Lat, "lon": t.Lon})
	} else {
		m.stopStart = time.Time{}
		raiseClear(KindUnexpectedStop, false, 2, "", nil)
	}

	// Speed.
	raiseClear(KindSpeed, float64(t.SpeedKph) > cfg.MaxSpeedKph, 2,
		fmt.Sprintf("speed %.0f km/h exceeds %.0f km/h", t.SpeedKph, cfg.MaxSpeedKph),
		map[string]any{"speed_kph": t.SpeedKph})

	// Thermal. NaN means the schema version did not carry the field.
	if mt := float64(t.MotorTempC); !math.IsNaN(mt) {
		hot := mt > cfg.OverheatC
		raiseClear(KindOverheat, hot || (m.active[idx(KindOverheat)] && mt > cfg.OverheatC-10), 3,
			fmt.Sprintf("motor temperature %.1f°C exceeds %.0f°C", mt, cfg.OverheatC),
			map[string]any{"motor_temp_c": round(mt)})
	}

	// Critical battery.
	crit := float64(t.BatteryPct) < cfg.CriticalBattery && t.Status != events.StatusCharging
	if m.active[idx(KindBatteryCritical)] && float64(t.BatteryPct) < cfg.CriticalBattery+5 && t.Status != events.StatusCharging {
		crit = true
	}
	raiseClear(KindBatteryCritical, crit, 2,
		fmt.Sprintf("battery at %.1f%% and not charging", t.BatteryPct),
		map[string]any{"battery_pct": round(float64(t.BatteryPct)), "status": t.Status.String()})

	// Battery degradation window.
	if m.have && dt > 0 && t.Status != events.StatusCharging && !res.SuspectPosition {
		drop := float64(m.lastBatt - t.BatteryPct)
		if drop < 0 {
			drop = 0
		}
		m.winDrop += drop
		m.winExpected += cfg.DrainPctPerKm*km + cfg.DrainIdlePctSec*dt
		m.winKm += km
		m.winN++
		if m.winKm >= cfg.DrainWindowKm || m.winN >= cfg.DrainMaxSamples {
			bad := m.winDrop > cfg.DrainFactor*m.winExpected+cfg.DrainSlackPct
			ev := map[string]any{
				"window_drop_pct": round(m.winDrop), "expected_pct": round(m.winExpected),
				"window_km": round(m.winKm), "samples": m.winN,
			}
			if m.winKm >= 0.5 {
				res.DrainPctPerKm, res.HasDrain = m.winDrop/m.winKm, true
				ev["drain_pct_per_km"] = round(m.winDrop / m.winKm)
			}
			raiseClear(KindBatteryDegraded, bad, 2,
				fmt.Sprintf("battery fell %.2f%% over %.1f km / %d samples; model expects %.2f%%",
					m.winDrop, m.winKm, m.winN, m.winExpected), ev)
			m.winDrop, m.winExpected, m.winKm, m.winN = 0, 0, 0, 0
		}
	} else if t.Status == events.StatusCharging {
		m.winDrop, m.winExpected, m.winKm, m.winN = 0, 0, 0, 0
	}

	// Critical diagnostics, rate-limited per code.
	for _, d := range t.Diag {
		if d.Severity < 3 {
			continue
		}
		if m.diagSeen == nil {
			m.diagSeen = make(map[string]time.Time, 2)
		}
		if last, ok := m.diagSeen[d.Code]; ok && t.TS.Sub(last) < cfg.DiagCooldown {
			continue
		}
		m.diagSeen[d.Code] = t.TS
		add(Finding{Kind: KindDiagnostic, Severity: 3, Summary: "critical diagnostic " + d.Code,
			Evidence: map[string]any{"code": d.Code}})
	}

	// Remember last-good sample.
	if !res.SuspectPosition {
		m.lastLat, m.lastLon = t.Lat, t.Lon
	}
	m.lastTS, m.lastBatt, m.have = t.TS, t.BatteryPct, true
	return res
}

func round(f float64) float64 { return math.Round(f*100) / 100 }
