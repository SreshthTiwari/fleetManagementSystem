package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"go.opentelemetry.io/otel/attribute"
	"log"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/bus"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/db"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/dispatch"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/events"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/obs"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/processor"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/readmodel"
)

var (
	mDispatch = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name: "fleet_dispatch_seconds", Help: "End-to-end ride request handling time.",
		Buckets: prometheus.ExponentialBuckets(0.0002, 2, 16)}, []string{"outcome"})
	mDispatchRetries = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "fleet_dispatch_conflicts_total", Help: "Claim conflicts resolved by retrying, by layer."}, []string{"layer"})
	mWS = prometheus.NewGauge(prometheus.GaugeOpts{Name: "fleet_ws_clients", Help: "Connected WebSocket clients."})
	mIn = prometheus.NewCounter(prometheus.CounterOpts{Name: "fleet_api_ingested_total", Help: "Telemetry samples applied to the API view."})
)

func init() { obs.Reg.MustRegister(mDispatch, mDispatchRetries, mWS, mIn) }

// Errors surfaced to clients.
var (
	ErrNoVehicle   = errors.New("no vehicle available")
	ErrBadRequest  = errors.New("bad request")
	ErrNotFound    = errors.New("not found")
	ErrConflict    = errors.New("conflict")
	ErrForbidden   = errors.New("forbidden")
	ErrUnavailable = errors.New("dependency unavailable")
)

// Service holds the control-plane business logic shared by REST and gRPC.
type Service struct {
	PG      *pgxpool.Pool
	RM      *readmodel.Redis
	Prod    *bus.Producer
	Matcher dispatch.Matcher
	View    *View
	Hub     *Hub

	DispatchLat *obs.Latency // windowed, for the dashboard
	claimTTL    time.Duration
}

func NewService(pg *pgxpool.Pool, rm *readmodel.Redis, prod *bus.Producer, m dispatch.Matcher, v *View, h *Hub) *Service {
	return &Service{PG: pg, RM: rm, Prod: prod, Matcher: m, View: v, Hub: h,
		DispatchLat: obs.NewLatency(), claimTTL: 90 * time.Second}
}

func newID(prefix string) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return prefix + "-" + hex.EncodeToString(b)
}

// RideRequest is the input to dispatch.
type RideRequest struct {
	PickupLat, PickupLon float64
	DropLat, DropLon     float64
	IdempotencyKey       string
}

func validCoord(lat, lon float64) bool {
	return lat >= -90 && lat <= 90 && lon >= -180 && lon <= 180 && !(lat == 0 && lon == 0)
}

// RequestRide matches and reserves a vehicle for a trip.
//
// Three independent layers prevent two trips from claiming one vehicle:
//
//  1. an in-memory atomic claim inside the matcher (same process),
//  2. a Redis SET NX claim with TTL (across API instances),
//  3. a PostgreSQL partial unique index (the durable source of truth).
//
// A loss at any layer excludes that vehicle and retries the match.
func (s *Service) RequestRide(ctx context.Context, rr RideRequest) (db.Trip, error) {
	start := time.Now()
	outcome := "error"
	ctx, span := obs.Tracer("fleet/api").Start(ctx, "dispatch.RequestRide")
	defer func() {
		span.SetAttributes(attribute.String("dispatch.outcome", outcome))
		span.End()
		d := time.Since(start)
		mDispatch.WithLabelValues(outcome).Observe(d.Seconds())
		s.DispatchLat.RecordMany([]time.Duration{d})
	}()
	if !validCoord(rr.PickupLat, rr.PickupLon) || !validCoord(rr.DropLat, rr.DropLon) {
		outcome = "invalid"
		return db.Trip{}, fmt.Errorf("%w: coordinates out of range", ErrBadRequest)
	}
	if rr.IdempotencyKey != "" {
		if t, err := db.TripByIdempotencyKey(ctx, s.PG, rr.IdempotencyKey); err == nil {
			outcome = "idempotent_replay"
			return t, nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return db.Trip{}, fmt.Errorf("%w: %v", ErrUnavailable, err)
		}
	}

	tripID := newID("trip")
	req := dispatch.Request{ID: tripID, PickupLat: rr.PickupLat, PickupLon: rr.PickupLon,
		DropLat: rr.DropLat, DropLon: rr.DropLon, Exclude: map[string]bool{}}
	now := time.Now().UTC()

	for attempt := 0; attempt < 6; attempt++ {
		_, mspan := obs.Tracer("fleet/api").Start(ctx, "dispatch.match")
		a, err := s.Matcher.Match(req)
		mspan.SetAttributes(attribute.Int("attempt", attempt), attribute.String("vehicle", a.VehicleID))
		mspan.End()
		if errors.Is(err, dispatch.ErrNoVehicle) {
			outcome = "no_vehicle"
			t := db.Trip{ID: tripID, Status: "failed", PickupLat: rr.PickupLat, PickupLon: rr.PickupLon,
				DropLat: rr.DropLat, DropLon: rr.DropLon, RequestedAt: now}
			if ierr := db.InsertTrip(ctx, s.PG, t, rr.IdempotencyKey); ierr != nil && !errors.Is(ierr, db.ErrDuplicateKey) {
				log.Printf("record failed trip: %v", ierr)
			}
			return t, ErrNoVehicle
		}
		if err != nil {
			return db.Trip{}, err
		}

		// Layer 2: cross-instance claim.
		claimKey := "claim:veh:" + a.VehicleID
		ok, rerr := s.RM.C.SetNX(ctx, claimKey, tripID, s.claimTTL).Result()
		if rerr != nil {
			s.Matcher.Release(a.VehicleID)
			return db.Trip{}, fmt.Errorf("%w: redis: %v", ErrUnavailable, rerr)
		}
		if !ok {
			mDispatchRetries.WithLabelValues("redis").Inc()
			s.Matcher.Release(a.VehicleID) // let local view re-evaluate later
			req.Exclude[a.VehicleID] = true
			// Releasing makes the vehicle matchable again locally; the exclude
			// list keeps *this* request from picking it twice.
			continue
		}

		// Layer 3: durable record guarded by the unique index.
		eta, score := float32(a.ETASeconds), float32(a.Score)
		vid, at := a.VehicleID, now
		trip := db.Trip{ID: tripID, VehicleID: &vid, Status: "assigned", PickupLat: rr.PickupLat, PickupLon: rr.PickupLon,
			DropLat: rr.DropLat, DropLon: rr.DropLon, ETAPickupS: &eta, Score: &score, RequestedAt: now, AssignedAt: &at}
		if err := db.InsertTrip(ctx, s.PG, trip, rr.IdempotencyKey); err != nil {
			s.release(ctx, a.VehicleID, tripID)
			switch {
			case errors.Is(err, db.ErrActiveTripConflict):
				mDispatchRetries.WithLabelValues("postgres").Inc()
				req.Exclude[a.VehicleID] = true
				continue
			case errors.Is(err, db.ErrDuplicateKey): // concurrent retry with the same key won
				if t, gerr := db.TripByIdempotencyKey(ctx, s.PG, rr.IdempotencyKey); gerr == nil {
					outcome = "idempotent_replay"
					return t, nil
				}
				return db.Trip{}, fmt.Errorf("%w: %v", ErrConflict, err)
			default:
				return db.Trip{}, fmt.Errorf("%w: %v", ErrUnavailable, err)
			}
		}

		cmd := events.Command{ID: newID("cmd"), VehicleID: a.VehicleID, Kind: "assign_trip", TripID: tripID,
			PickupLat: rr.PickupLat, PickupLon: rr.PickupLon, DropLat: rr.DropLat, DropLon: rr.DropLon, IssuedAt: now}
		if err := s.sendCommand(ctx, cmd); err != nil {
			_, _ = db.SetTripStatus(ctx, s.PG, tripID, "assigned", "failed")
			s.release(ctx, a.VehicleID, tripID)
			return db.Trip{}, fmt.Errorf("%w: command publish: %v", ErrUnavailable, err)
		}
		outcome = "assigned"
		return trip, nil
	}
	outcome = "contention"
	return db.Trip{}, ErrNoVehicle
}

func (s *Service) release(ctx context.Context, vehicle, trip string) {
	s.Matcher.Release(vehicle)
	// Only delete the claim if it is still ours.
	_ = releaseScript.Run(ctx, s.RM.C, []string{"claim:veh:" + vehicle}, trip).Err()
}

var releaseScript = redis.NewScript(`if redis.call("get", KEYS[1]) == ARGV[1] then return redis.call("del", KEYS[1]) else return 0 end`)

func (s *Service) sendCommand(ctx context.Context, c events.Command) error {
	b, err := events.EncodeJSON(events.TypeCommand, events.CommandVersion, c)
	if err != nil {
		return err
	}
	rec := &kgo.Record{Topic: events.TopicCommands, Key: []byte(c.VehicleID), Value: b,
		Headers: []kgo.RecordHeader{{Key: "ct", Value: []byte(events.CTJSON)}}}
	obs.InjectTrace(ctx, rec) // lets a consumer continue the dispatch trace
	return s.Prod.ProduceSync(ctx, rec)
}

// CancelTrip cancels a trip that has not yet picked up its passenger.
func (s *Service) CancelTrip(ctx context.Context, id string) (db.Trip, error) {
	t, err := db.GetTrip(ctx, s.PG, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, ErrNotFound
	}
	if err != nil {
		return t, err
	}
	ok, err := db.SetTripStatus(ctx, s.PG, id, "assigned", "cancelled")
	if err != nil {
		return t, err
	}
	if !ok {
		return t, fmt.Errorf("%w: trip is %s and can no longer be cancelled", ErrConflict, t.Status)
	}
	if t.VehicleID != nil {
		_ = s.sendCommand(ctx, events.Command{ID: newID("cmd"), VehicleID: *t.VehicleID, Kind: "cancel_trip",
			TripID: id, IssuedAt: time.Now().UTC()})
		s.release(ctx, *t.VehicleID, id)
	}
	t.Status = "cancelled"
	return t, nil
}

// ---- human-approved actions ---------------------------------------------

var allowedActions = map[string]bool{"force_charge": true, "return_to_depot": true, "resume": true, "cancel_trip": true}

// ProposeAction records a state-changing action as pending. Nothing is sent to
// the vehicle until a human approves it.
func (s *Service) ProposeAction(ctx context.Context, actor, vehicle, action, reason string, params map[string]any) (db.Action, error) {
	if !allowedActions[action] {
		return db.Action{}, fmt.Errorf("%w: unknown action %q", ErrBadRequest, action)
	}
	reason = strings.TrimSpace(reason)
	if len(reason) < 10 || len(reason) > 1000 {
		return db.Action{}, fmt.Errorf("%w: reason must be 10-1000 characters", ErrBadRequest)
	}
	st, ok := s.View.Get(vehicle)
	if !ok {
		return db.Action{}, fmt.Errorf("%w: vehicle %q", ErrNotFound, vehicle)
	}
	switch action {
	case "cancel_trip":
		if tid, _ := params["trip_id"].(string); tid == "" || tid != st.TripID {
			return db.Action{}, fmt.Errorf("%w: cancel_trip needs params.trip_id matching the vehicle's current trip", ErrBadRequest)
		}
		if st.Status == events.StatusOnTrip {
			return db.Action{}, fmt.Errorf("%w: passenger on board; trips in progress cannot be cancelled", ErrConflict)
		}
	case "resume":
		if st.Status != events.StatusFault && st.Status != events.StatusCharging {
			return db.Action{}, fmt.Errorf("%w: vehicle is %s, resume applies to fault/charging", ErrConflict, st.StatusStr)
		}
	case "force_charge", "return_to_depot":
		if st.Status != events.StatusIdle {
			return db.Action{}, fmt.Errorf("%w: vehicle is %s; only idle vehicles can be pulled from service", ErrConflict, st.StatusStr)
		}
	}
	// Reject duplicates and flooding.
	pending, err := db.ListActions(ctx, s.PG, "pending", 200)
	if err != nil {
		return db.Action{}, err
	}
	n := 0
	for _, p := range pending {
		if p.VehicleID == vehicle {
			n++
			if p.Action == action {
				return p, fmt.Errorf("%w: an identical action (%s) is already pending", ErrConflict, p.ID)
			}
		}
	}
	if n >= 3 {
		return db.Action{}, fmt.Errorf("%w: too many pending actions for %s", ErrConflict, vehicle)
	}
	pj, _ := json.Marshal(params)
	a := db.Action{ID: newID("act"), VehicleID: vehicle, Action: action, Params: pj, Reason: reason, RequestedBy: actor}
	if err := db.InsertAction(ctx, s.PG, a); err != nil {
		return db.Action{}, err
	}
	_ = db.Audit(ctx, s.PG, actor, "action_proposed", a)
	a, _ = db.GetAction(ctx, s.PG, a.ID)
	s.broadcastAction(a)
	return a, nil
}

// DecideAction approves (and executes) or rejects a pending action. Approval
// is atomic: a double click cannot send the command twice.
func (s *Service) DecideAction(ctx context.Context, actor, id string, approve bool) (db.Action, error) {
	a, err := db.GetAction(ctx, s.PG, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, ErrNotFound
	}
	if err != nil {
		return a, err
	}
	if a.RequestedBy == actor && actor != "operator" {
		return a, fmt.Errorf("%w: requester cannot approve their own action", ErrForbidden)
	}
	status := "rejected"
	if approve {
		status = "approved"
	}
	won, err := db.DecideAction(ctx, s.PG, id, status, actor)
	if err != nil {
		return a, err
	}
	if !won {
		return a, fmt.Errorf("%w: action is %s, not pending", ErrConflict, a.Status)
	}
	if approve {
		var params map[string]any
		_ = json.Unmarshal(a.Params, &params)
		tid, _ := params["trip_id"].(string)
		cmd := events.Command{ID: newID("cmd"), VehicleID: a.VehicleID, Kind: a.Action, TripID: tid, IssuedAt: time.Now().UTC()}
		if err := s.sendCommand(ctx, cmd); err != nil {
			_ = db.FinishAction(ctx, s.PG, id, "failed", err.Error())
		} else {
			_ = db.FinishAction(ctx, s.PG, id, "executed", "command "+cmd.ID+" published")
		}
	}
	_ = db.Audit(ctx, s.PG, actor, "action_"+status, map[string]any{"id": id, "vehicle": a.VehicleID, "action": a.Action})
	a, _ = db.GetAction(ctx, s.PG, id)
	s.broadcastAction(a)
	return a, nil
}

func (s *Service) broadcastAction(a db.Action) {
	b, _ := json.Marshal(wsMsg{T: "action", D: a})
	s.Hub.Broadcast(b)
}

// ExpireActions closes pending actions older than ttl.
func (s *Service) ExpireActions(ctx context.Context, ttl time.Duration) {
	_, _ = s.PG.Exec(ctx, `UPDATE pending_actions SET status='expired', decided_at=now()
		WHERE status='pending' AND created_at < now() - $1::interval`, fmt.Sprintf("%d seconds", int(ttl.Seconds())))
}

// SystemStats aggregates pipeline health: processor heartbeats from Redis plus
// this API instance's own gauges. reset clears the windowed dispatch latency.
func (s *Service) SystemStats(ctx context.Context, reset bool) (map[string]any, error) {
	var procs []processor.Heartbeat
	var cursor uint64
	for {
		keys, next, err := s.RM.C.Scan(ctx, cursor, "sys:processor:*", 100).Result()
		if err != nil {
			return nil, err
		}
		for _, k := range keys {
			if v, err := s.RM.C.Get(ctx, k).Result(); err == nil {
				var hb processor.Heartbeat
				if json.Unmarshal([]byte(v), &hb) == nil {
					procs = append(procs, hb)
				}
			}
		}
		if cursor = next; cursor == 0 {
			break
		}
	}
	sort.Slice(procs, func(i, j int) bool { return procs[i].Instance < procs[j].Instance })
	var eps float64
	var lag int64
	var p99 float64
	for _, p := range procs {
		eps += p.EventsPerS
		lag += p.Lag
		if p.Latency.P99Ms > p99 {
			p99 = p.Latency.P99Ms
		}
	}
	dl := s.DispatchLat.Snapshot()
	if reset {
		s.DispatchLat.Reset()
	}
	return map[string]any{
		"processors": procs, "events_per_s": eps, "consumer_lag": lag, "e2e_p99_ms": p99,
		"dispatch": dl, "ws_clients": s.Hub.Count(),
		"api_ingested": s.View.Ingested.Load(),
	}, nil
}
