package db

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/events"
)

// HealthRow is one closed battery-drain window.
type HealthRow struct {
	VehicleID     string
	DrainPctPerKm float64
}

// Batch is everything the processor persists for one poll. All statements are
// idempotent so a redelivered batch is harmless.
type Batch struct {
	Incidents   []events.Incident
	Resolutions []events.Incident // Resolved==true
	Samples     []events.Telemetry
	Health      []HealthRow
	Trips       []events.TripEvent
}

// Empty reports whether there is nothing to write.
func (b *Batch) Empty() bool {
	return len(b.Incidents)+len(b.Resolutions)+len(b.Samples)+len(b.Health)+len(b.Trips) == 0
}

// WriteBatch persists a batch in a single transaction and round trip.
func WriteBatch(ctx context.Context, pool *pgxpool.Pool, b *Batch) error {
	if b.Empty() {
		return nil
	}
	pb := &pgx.Batch{}
	for _, in := range b.Incidents {
		ev, _ := json.Marshal(in.Evidence)
		pb.Queue(`INSERT INTO incidents (id, vehicle_id, kind, severity, detected_at, summary, evidence)
			VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT (id) DO NOTHING`,
			in.ID, in.VehicleID, in.Kind, int16(in.Severity), in.DetectedAt, in.Summary, ev)
	}
	for _, r := range b.Resolutions {
		pb.Queue(`UPDATE incidents SET status='resolved', resolved_at=$3
			WHERE vehicle_id=$1 AND kind=$2 AND status='open'`, r.VehicleID, r.Kind, r.DetectedAt)
	}
	for _, t := range b.Samples {
		temp := &t.MotorTempC
		if t.MotorTempC != t.MotorTempC { // NaN
			temp = nil
		}
		pb.Queue(`INSERT INTO telemetry_samples (vehicle_id, seq, ts, lat, lon, speed_kph, battery_pct, motor_temp_c, status)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) ON CONFLICT DO NOTHING`,
			t.VehicleID, int64(t.Seq), t.TS, t.Lat, t.Lon, t.SpeedKph, t.BatteryPct, temp, t.Status.String())
	}
	for _, h := range b.Health {
		pb.Queue(`INSERT INTO battery_health (vehicle_id, drain_pct_per_km) VALUES ($1,$2)
			ON CONFLICT (vehicle_id) DO UPDATE SET
			  drain_pct_per_km = battery_health.drain_pct_per_km*0.8 + EXCLUDED.drain_pct_per_km*0.2,
			  windows = battery_health.windows + 1, updated_at = now()`, h.VehicleID, h.DrainPctPerKm)
	}
	for _, t := range b.Trips {
		switch t.Kind {
		case "pickup":
			pb.Queue(`UPDATE trips SET status='picked_up', picked_up_at=$2 WHERE id=$1 AND status='assigned'`, t.TripID, t.TS)
		case "dropoff":
			pb.Queue(`UPDATE trips SET status='completed', completed_at=$2, distance_m=$3
				WHERE id=$1 AND status IN ('assigned','picked_up')`, t.TripID, t.TS, t.DistanceM)
		}
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	br := tx.SendBatch(ctx, pb)
	for i := 0; i < pb.Len(); i++ {
		if _, err := br.Exec(); err != nil {
			br.Close()
			return err
		}
	}
	if err := br.Close(); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
