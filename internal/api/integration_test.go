//go:build integration

// Integration tests need the native infrastructure (scripts/native-infra.sh
// start) or the docker-compose stack. Run: go test -tags integration ./internal/api
//
// They TRUNCATE the trips/actions tables and delete claim:* keys, so never point
// them at a database you care about.
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/bus"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/config"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/db"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/dispatch"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/events"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/geo"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/readmodel"
)

type env struct {
	pg   *pgxpool.Pool
	rm   *readmodel.Redis
	prod *bus.Producer
}

func setup(t *testing.T) *env {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pg, err := db.Connect(ctx, config.Str("POSTGRES_URL", config.DefaultPostgres), 32)
	if err != nil {
		t.Skipf("postgres unavailable: %v", err)
	}
	t.Cleanup(pg.Close)
	if err := db.Migrate(ctx, pg); err != nil {
		t.Fatal(err)
	}
	rm := readmodel.NewRedis(config.Str("REDIS_ADDR", config.DefaultRedis))
	if err := rm.Ping(ctx); err != nil {
		t.Skipf("redis unavailable: %v", err)
	}
	t.Cleanup(func() { rm.Close() })
	brokers := config.List("KAFKA_BROKERS", config.DefaultBrokers)
	if err := bus.EnsureTopics(ctx, brokers, bus.DefaultTopics(12)); err != nil {
		t.Skipf("kafka unavailable: %v", err)
	}
	prod, err := bus.NewProducer(brokers)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(prod.Close)
	if _, err := pg.Exec(ctx, "TRUNCATE trips, pending_actions"); err != nil {
		t.Fatal(err)
	}
	keys, _ := rm.C.Keys(ctx, "claim:*").Result()
	if len(keys) > 0 {
		rm.C.Del(ctx, keys...)
	}
	return &env{pg, rm, prod}
}

// newInstance simulates one API replica: its own view and dispatch index, but
// shared Redis, Postgres and Kafka.
func (e *env) newInstance(fleet int) *Service {
	m := dispatch.NewGrid(dispatch.DefaultParams(), geo.SanFrancisco)
	v := NewView(m)
	now := time.Now()
	for i := 0; i < fleet; i++ {
		lat := 37.74 + float64(i%20)*0.001
		lon := -122.45 + float64(i/20)*0.001
		v.Apply(events.Telemetry{VehicleID: fmt.Sprintf("veh-%06d", i), Seq: 1, TS: now, Lat: lat, Lon: lon,
			BatteryPct: 90, Status: events.StatusIdle})
	}
	return NewService(e.pg, e.rm, e.prod, m, v, NewHub())
}

func ride(i int) RideRequest {
	return RideRequest{PickupLat: 37.745 + float64(i%10)*0.001, PickupLon: -122.445, DropLat: 37.76, DropLon: -122.43,
		IdempotencyKey: fmt.Sprintf("it-%d-%d", time.Now().UnixNano(), i)}
}

// Two API replicas race for the same 100 vehicles with 400 concurrent
// requests. Each vehicle must end up with at most one active trip, and the
// database must agree with what clients were told.
func TestMultiInstanceDispatchNeverDoubleAssigns(t *testing.T) {
	e := setup(t)
	a, b := e.newInstance(100), e.newInstance(100)
	var assigned, none atomic.Int32
	var mu sync.Mutex
	owner := map[string]string{}
	var wg sync.WaitGroup
	for i := 0; i < 400; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			svc := a
			if i%2 == 1 {
				svc = b
			}
			tr, err := svc.RequestRide(context.Background(), ride(i))
			if err != nil {
				none.Add(1)
				return
			}
			assigned.Add(1)
			mu.Lock()
			if prev, dup := owner[*tr.VehicleID]; dup {
				t.Errorf("vehicle %s given to trips %s and %s", *tr.VehicleID, prev, tr.ID)
			}
			owner[*tr.VehicleID] = tr.ID
			mu.Unlock()
		}(i)
	}
	wg.Wait()
	if assigned.Load() > 100 {
		t.Fatalf("%d assignments for 100 vehicles", assigned.Load())
	}
	if assigned.Load() < 90 {
		t.Fatalf("only %d of 100 vehicles assigned (over-rejection)", assigned.Load())
	}
	var active, distinct int
	if err := e.pg.QueryRow(context.Background(),
		`SELECT count(*), count(DISTINCT vehicle_id) FROM trips WHERE status IN ('assigned','picked_up')`).Scan(&active, &distinct); err != nil {
		t.Fatal(err)
	}
	if active != distinct || active != int(assigned.Load()) {
		t.Fatalf("db active=%d distinct=%d clients told %d", active, distinct, assigned.Load())
	}
	t.Logf("assigned=%d rejected=%d (2 instances, 400 concurrent requests, 100 vehicles)", assigned.Load(), none.Load())
}

// The Postgres unique index must catch a double assignment even if the
// in-memory and Redis layers were both bypassed.
func TestDatabaseGuardRejectsSecondActiveTrip(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	v := "veh-guard"
	mk := func(id string) db.Trip {
		return db.Trip{ID: id, VehicleID: &v, Status: "assigned", PickupLat: 1, PickupLon: 1, DropLat: 2, DropLon: 2, RequestedAt: time.Now()}
	}
	if err := db.InsertTrip(ctx, e.pg, mk("t1"), ""); err != nil {
		t.Fatal(err)
	}
	if err := db.InsertTrip(ctx, e.pg, mk("t2"), ""); err != db.ErrActiveTripConflict {
		t.Fatalf("got %v", err)
	}
	if _, err := e.pg.Exec(ctx, "UPDATE trips SET status='completed' WHERE id='t1'"); err != nil {
		t.Fatal(err)
	}
	if err := db.InsertTrip(ctx, e.pg, mk("t3"), ""); err != nil {
		t.Fatalf("vehicle should be assignable after completion: %v", err)
	}
}

func TestIdempotentRideRequest(t *testing.T) {
	e := setup(t)
	svc := e.newInstance(50)
	rr := ride(1)
	var wg sync.WaitGroup
	ids := make(chan string, 10)
	for i := 0; i < 10; i++ { // ten concurrent retries of the same request
		wg.Add(1)
		go func() {
			defer wg.Done()
			if tr, err := svc.RequestRide(context.Background(), rr); err == nil {
				ids <- tr.ID
			}
		}()
	}
	wg.Wait()
	close(ids)
	seen := map[string]bool{}
	for id := range ids {
		seen[id] = true
	}
	if len(seen) != 1 {
		t.Fatalf("idempotency broken: %d distinct trips", len(seen))
	}
	var n int
	e.pg.QueryRow(context.Background(), "SELECT count(*) FROM trips").Scan(&n)
	if n != 1 {
		t.Fatalf("%d trip rows", n)
	}
}

func TestNoVehicleRecordsFailedTrip(t *testing.T) {
	e := setup(t)
	svc := e.newInstance(0)
	_, err := svc.RequestRide(context.Background(), ride(1))
	if err != ErrNoVehicle {
		t.Fatalf("got %v", err)
	}
	var n int
	e.pg.QueryRow(context.Background(), "SELECT count(*) FROM trips WHERE status='failed'").Scan(&n)
	if n != 1 {
		t.Fatal("failed demand was not recorded")
	}
}

func TestCancelBeforePickup(t *testing.T) {
	e := setup(t)
	svc := e.newInstance(10)
	tr, err := svc.RequestRide(context.Background(), ride(1))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CancelTrip(context.Background(), tr.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CancelTrip(context.Background(), tr.ID); err == nil {
		t.Fatal("double cancel should conflict")
	}
	// Vehicle must be dispatchable again.
	if _, err := svc.RequestRide(context.Background(), ride(2)); err != nil {
		t.Fatal(err)
	}
}

// Human-in-the-loop: an agent may propose but only an operator can approve, and
// approval is single-shot.
func TestActionApprovalWorkflowOverHTTP(t *testing.T) {
	e := setup(t)
	svc := e.newInstance(5)
	auth := ParseTokens("operator:op,agent:ag,viewer:vw")
	srv := httptest.NewServer(svc.Handler(auth, ""))
	defer srv.Close()

	call := func(method, path, token, body string) (int, map[string]any) {
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}
	body := `{"vehicle_id":"veh-000001","action":"force_charge","reason":"battery degradation 3x model, pull for inspection"}`

	if code, _ := call("POST", "/api/v1/actions", "vw", body); code != 403 {
		t.Fatalf("viewer proposed: %d", code)
	}
	code, a := call("POST", "/api/v1/actions", "ag", body)
	if code != 201 || a["status"] != "pending" {
		t.Fatalf("propose: %d %v", code, a)
	}
	id := a["id"].(string)
	if code, _ := call("POST", "/api/v1/actions", "ag", body); code != 409 {
		t.Fatalf("duplicate proposal accepted: %d", code)
	}
	if code, _ := call("POST", "/api/v1/actions/"+id+"/approve", "ag", ""); code != 403 {
		t.Fatalf("agent approved its own action: %d", code)
	}
	if code, _ := call("POST", "/api/v1/actions", "ag", `{"vehicle_id":"nope","action":"force_charge","reason":"long enough reason text"}`); code != 404 {
		t.Fatalf("unknown vehicle accepted: %d", code)
	}
	if code, _ := call("POST", "/api/v1/actions", "ag", `{"vehicle_id":"veh-000002","action":"self_destruct","reason":"long enough reason text"}`); code != 400 {
		t.Fatalf("unknown action accepted: %d", code)
	}
	code, a = call("POST", "/api/v1/actions/"+id+"/approve", "op", "")
	if code != 200 || a["status"] != "executed" {
		t.Fatalf("approve: %d %v", code, a)
	}
	if code, _ := call("POST", "/api/v1/actions/"+id+"/approve", "op", ""); code != 409 {
		t.Fatalf("double approval accepted: %d", code)
	}
	var audits int
	e.pg.QueryRow(context.Background(), "SELECT count(*) FROM audit_log WHERE detail->>'id' = $1", id).Scan(&audits)
	if audits < 2 {
		t.Fatalf("audit trail too short: %d", audits)
	}
}
