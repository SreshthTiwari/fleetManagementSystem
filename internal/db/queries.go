package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Trip is a ride, from request to completion.
type Trip struct {
	ID          string     `json:"id"`
	VehicleID   *string    `json:"vehicle_id"`
	Status      string     `json:"status"`
	PickupLat   float64    `json:"pickup_lat"`
	PickupLon   float64    `json:"pickup_lon"`
	DropLat     float64    `json:"drop_lat"`
	DropLon     float64    `json:"drop_lon"`
	ETAPickupS  *float32   `json:"eta_pickup_s"`
	Score       *float32   `json:"score"`
	RequestedAt time.Time  `json:"requested_at"`
	AssignedAt  *time.Time `json:"assigned_at"`
	PickedUpAt  *time.Time `json:"picked_up_at"`
	CompletedAt *time.Time `json:"completed_at"`
	DistanceM   *float64   `json:"distance_m"`
}

const tripCols = `id, vehicle_id, status, pickup_lat, pickup_lon, drop_lat, drop_lon, eta_pickup_s, score,
	requested_at, assigned_at, picked_up_at, completed_at, distance_m`

func scanTrip(r pgx.Row) (Trip, error) {
	var t Trip
	err := r.Scan(&t.ID, &t.VehicleID, &t.Status, &t.PickupLat, &t.PickupLon, &t.DropLat, &t.DropLon,
		&t.ETAPickupS, &t.Score, &t.RequestedAt, &t.AssignedAt, &t.PickedUpAt, &t.CompletedAt, &t.DistanceM)
	return t, err
}

// ErrActiveTripConflict means the vehicle already has an active trip: the
// database-level guard against double assignment fired.
var ErrActiveTripConflict = errors.New("vehicle already has an active trip")

// InsertTrip records a trip. It maps the two unique violations to typed errors.
func InsertTrip(ctx context.Context, p *pgxpool.Pool, t Trip, idemKey string) error {
	var key *string
	if idemKey != "" {
		key = &idemKey
	}
	_, err := p.Exec(ctx, `INSERT INTO trips (id, vehicle_id, status, pickup_lat, pickup_lon, drop_lat, drop_lon,
		eta_pickup_s, score, requested_at, assigned_at, idempotency_key)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`,
		t.ID, t.VehicleID, t.Status, t.PickupLat, t.PickupLon, t.DropLat, t.DropLon,
		t.ETAPickupS, t.Score, t.RequestedAt, t.AssignedAt, key)
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23505" {
		if pe.ConstraintName == "one_active_trip_per_vehicle" {
			return ErrActiveTripConflict
		}
		return ErrDuplicateKey
	}
	return err
}

// ErrDuplicateKey is returned when an idempotency key was already used.
var ErrDuplicateKey = errors.New("duplicate idempotency key")

func TripByIdempotencyKey(ctx context.Context, p *pgxpool.Pool, key string) (Trip, error) {
	return scanTrip(p.QueryRow(ctx, `SELECT `+tripCols+` FROM trips WHERE idempotency_key=$1`, key))
}

func GetTrip(ctx context.Context, p *pgxpool.Pool, id string) (Trip, error) {
	return scanTrip(p.QueryRow(ctx, `SELECT `+tripCols+` FROM trips WHERE id=$1`, id))
}

func SetTripStatus(ctx context.Context, p *pgxpool.Pool, id, from, to string) (bool, error) {
	ct, err := p.Exec(ctx, `UPDATE trips SET status=$3 WHERE id=$1 AND status=$2`, id, from, to)
	return ct.RowsAffected() > 0, err
}

type TripFilter struct {
	Status, VehicleID string
	Limit             int
}

func ListTrips(ctx context.Context, p *pgxpool.Pool, f TripFilter) ([]Trip, error) {
	if f.Limit <= 0 || f.Limit > 500 {
		f.Limit = 50
	}
	rows, err := p.Query(ctx, `SELECT `+tripCols+` FROM trips
		WHERE ($1='' OR status=$1) AND ($2='' OR vehicle_id=$2)
		ORDER BY requested_at DESC LIMIT $3`, f.Status, f.VehicleID, f.Limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Trip{}
	for rows.Next() {
		t, err := scanTrip(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Incident is a stored anomaly.
type Incident struct {
	ID         string          `json:"id"`
	VehicleID  string          `json:"vehicle_id"`
	Kind       string          `json:"kind"`
	Severity   int16           `json:"severity"`
	Status     string          `json:"status"`
	DetectedAt time.Time       `json:"detected_at"`
	ResolvedAt *time.Time      `json:"resolved_at"`
	Summary    string          `json:"summary"`
	Evidence   json.RawMessage `json:"evidence"`
}

type IncidentFilter struct {
	Status, Kind, VehicleID string
	Since                   time.Time
	MinSeverity             int
	Limit                   int
}

func ListIncidents(ctx context.Context, p *pgxpool.Pool, f IncidentFilter) ([]Incident, error) {
	if f.Limit <= 0 || f.Limit > 500 {
		f.Limit = 50
	}
	rows, err := p.Query(ctx, `SELECT id, vehicle_id, kind, severity, status, detected_at, resolved_at, summary, evidence
		FROM incidents
		WHERE ($1='' OR status=$1) AND ($2='' OR kind=$2) AND ($3='' OR vehicle_id=$3)
		  AND ($4::timestamptz IS NULL OR detected_at >= $4) AND severity >= $5
		ORDER BY detected_at DESC LIMIT $6`,
		f.Status, f.Kind, f.VehicleID, nullTime(f.Since), f.MinSeverity, f.Limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Incident{}
	for rows.Next() {
		var i Incident
		if err := rows.Scan(&i.ID, &i.VehicleID, &i.Kind, &i.Severity, &i.Status, &i.DetectedAt,
			&i.ResolvedAt, &i.Summary, &i.Evidence); err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

func nullTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t
}

func GetIncident(ctx context.Context, p *pgxpool.Pool, id string) (Incident, error) {
	var i Incident
	err := p.QueryRow(ctx, `SELECT id, vehicle_id, kind, severity, status, detected_at, resolved_at, summary, evidence
		FROM incidents WHERE id=$1`, id).Scan(&i.ID, &i.VehicleID, &i.Kind, &i.Severity, &i.Status,
		&i.DetectedAt, &i.ResolvedAt, &i.Summary, &i.Evidence)
	return i, err
}

func AckIncident(ctx context.Context, p *pgxpool.Pool, id string) (bool, error) {
	ct, err := p.Exec(ctx, `UPDATE incidents SET status='acknowledged' WHERE id=$1 AND status='open'`, id)
	return ct.RowsAffected() > 0, err
}

// SamplePoint is one stored telemetry sample.
type SamplePoint struct {
	Seq        int64     `json:"seq"`
	TS         time.Time `json:"ts"`
	Lat        float64   `json:"lat"`
	Lon        float64   `json:"lon"`
	SpeedKph   float32   `json:"speed_kph"`
	BatteryPct float32   `json:"battery_pct"`
	MotorTempC *float32  `json:"motor_temp_c"`
	Status     string    `json:"status"`
}

func TelemetryHistory(ctx context.Context, p *pgxpool.Pool, vehicle string, limit int) ([]SamplePoint, error) {
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	rows, err := p.Query(ctx, `SELECT seq, ts, lat, lon, speed_kph, battery_pct, motor_temp_c, status
		FROM telemetry_samples WHERE vehicle_id=$1 ORDER BY ts DESC LIMIT $2`, vehicle, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SamplePoint{}
	for rows.Next() {
		var s SamplePoint
		if err := rows.Scan(&s.Seq, &s.TS, &s.Lat, &s.Lon, &s.SpeedKph, &s.BatteryPct, &s.MotorTempC, &s.Status); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// BatteryHealth is the long-run drain estimate for a vehicle.
type BatteryHealth struct {
	VehicleID     string    `json:"vehicle_id"`
	DrainPctPerKm float32   `json:"drain_pct_per_km"`
	Windows       int       `json:"windows"`
	UpdatedAt     time.Time `json:"updated_at"`
}

func GetBatteryHealth(ctx context.Context, p *pgxpool.Pool, vehicle string) (*BatteryHealth, error) {
	var b BatteryHealth
	err := p.QueryRow(ctx, `SELECT vehicle_id, drain_pct_per_km, windows, updated_at FROM battery_health WHERE vehicle_id=$1`,
		vehicle).Scan(&b.VehicleID, &b.DrainPctPerKm, &b.Windows, &b.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &b, err
}

// WorstBatteries returns vehicles with the highest drain.
func WorstBatteries(ctx context.Context, p *pgxpool.Pool, limit int) ([]BatteryHealth, error) {
	rows, err := p.Query(ctx, `SELECT vehicle_id, drain_pct_per_km, windows, updated_at
		FROM battery_health ORDER BY drain_pct_per_km DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BatteryHealth{}
	for rows.Next() {
		var b BatteryHealth
		if err := rows.Scan(&b.VehicleID, &b.DrainPctPerKm, &b.Windows, &b.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// IncidentStats aggregates incidents for dashboards and the assistant.
type IncidentStats struct {
	Kind  string `json:"kind"`
	Open  int    `json:"open"`
	Total int    `json:"total"`
}

func IncidentCounts(ctx context.Context, p *pgxpool.Pool, since time.Time) ([]IncidentStats, error) {
	rows, err := p.Query(ctx, `SELECT kind, count(*) FILTER (WHERE status='open'), count(*)
		FROM incidents WHERE detected_at >= $1 GROUP BY kind ORDER BY count(*) DESC`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []IncidentStats{}
	for rows.Next() {
		var s IncidentStats
		if err := rows.Scan(&s.Kind, &s.Open, &s.Total); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// TripStats summarises dispatch outcomes.
type TripStats struct {
	Requested      int      `json:"requested"`
	Assigned       int      `json:"active"`
	Completed      int      `json:"completed"`
	Failed         int      `json:"failed"`
	AvgPickupETAs  *float64 `json:"avg_pickup_eta_s"`
	AvgDistanceM   *float64 `json:"avg_distance_m"`
	AvgTripSeconds *float64 `json:"avg_trip_seconds"`
}

func TripSummary(ctx context.Context, p *pgxpool.Pool, since time.Time) (TripStats, error) {
	var s TripStats
	err := p.QueryRow(ctx, `SELECT count(*),
		count(*) FILTER (WHERE status IN ('assigned','picked_up')),
		count(*) FILTER (WHERE status='completed'),
		count(*) FILTER (WHERE status='failed'),
		avg(eta_pickup_s), avg(distance_m),
		avg(EXTRACT(EPOCH FROM (completed_at - picked_up_at)))
		FROM trips WHERE requested_at >= $1`, since).
		Scan(&s.Requested, &s.Assigned, &s.Completed, &s.Failed, &s.AvgPickupETAs, &s.AvgDistanceM, &s.AvgTripSeconds)
	return s, err
}

// Action is a proposed state-changing operation awaiting human approval.
type Action struct {
	ID          string          `json:"id"`
	VehicleID   string          `json:"vehicle_id"`
	Action      string          `json:"action"`
	Params      json.RawMessage `json:"params"`
	Reason      string          `json:"reason"`
	Status      string          `json:"status"`
	RequestedBy string          `json:"requested_by"`
	DecidedBy   *string         `json:"decided_by"`
	CreatedAt   time.Time       `json:"created_at"`
	DecidedAt   *time.Time      `json:"decided_at"`
	Result      *string         `json:"result"`
}

const actionCols = `id, vehicle_id, action, params, reason, status, requested_by, decided_by, created_at, decided_at, result`

func scanAction(r pgx.Row) (Action, error) {
	var a Action
	err := r.Scan(&a.ID, &a.VehicleID, &a.Action, &a.Params, &a.Reason, &a.Status, &a.RequestedBy,
		&a.DecidedBy, &a.CreatedAt, &a.DecidedAt, &a.Result)
	return a, err
}

func InsertAction(ctx context.Context, p *pgxpool.Pool, a Action) error {
	if len(a.Params) == 0 {
		a.Params = json.RawMessage("{}")
	}
	_, err := p.Exec(ctx, `INSERT INTO pending_actions (id, vehicle_id, action, params, reason, requested_by)
		VALUES ($1,$2,$3,$4,$5,$6)`, a.ID, a.VehicleID, a.Action, a.Params, a.Reason, a.RequestedBy)
	return err
}

func GetAction(ctx context.Context, p *pgxpool.Pool, id string) (Action, error) {
	return scanAction(p.QueryRow(ctx, `SELECT `+actionCols+` FROM pending_actions WHERE id=$1`, id))
}

func ListActions(ctx context.Context, p *pgxpool.Pool, status string, limit int) ([]Action, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := p.Query(ctx, `SELECT `+actionCols+` FROM pending_actions
		WHERE ($1='' OR status=$1) ORDER BY created_at DESC LIMIT $2`, status, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Action{}
	for rows.Next() {
		a, err := scanAction(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// DecideAction atomically moves a pending action to a new status. It returns
// false if the action was no longer pending (e.g. approved twice).
func DecideAction(ctx context.Context, p *pgxpool.Pool, id, status, by string) (bool, error) {
	ct, err := p.Exec(ctx, `UPDATE pending_actions SET status=$2, decided_by=$3, decided_at=now()
		WHERE id=$1 AND status='pending'`, id, status, by)
	return ct.RowsAffected() > 0, err
}

func FinishAction(ctx context.Context, p *pgxpool.Pool, id, status, result string) error {
	_, err := p.Exec(ctx, `UPDATE pending_actions SET status=$2, result=$3 WHERE id=$1`, id, status, result)
	return err
}

// Audit appends an audit record.
func Audit(ctx context.Context, p *pgxpool.Pool, actor, event string, detail any) error {
	b, err := json.Marshal(detail)
	if err != nil {
		return fmt.Errorf("audit detail: %w", err)
	}
	_, err = p.Exec(ctx, `INSERT INTO audit_log (actor, event, detail) VALUES ($1,$2,$3)`, actor, event, b)
	return err
}
