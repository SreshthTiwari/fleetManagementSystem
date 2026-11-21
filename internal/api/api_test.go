package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/dispatch"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/events"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/geo"
)

func tel(id string, seq uint64, lat, lon float64, ts time.Time) events.Telemetry {
	return events.Telemetry{VehicleID: id, Seq: seq, TS: ts, Lat: lat, Lon: lon, SpeedKph: 30,
		BatteryPct: 80, Status: events.StatusIdle}
}

func newView() (*View, dispatch.Matcher) {
	m := dispatch.NewGrid(dispatch.DefaultParams(), geo.SanFrancisco)
	return NewView(m), m
}

func TestViewDropsStaleAndDuplicateSamples(t *testing.T) {
	v, _ := newView()
	now := time.Now()
	v.Apply(tel("a", 5, 37.75, -122.45, now))
	v.Apply(tel("a", 5, 37.76, -122.45, now.Add(time.Second)))
	v.Apply(tel("a", 4, 37.77, -122.45, now.Add(2*time.Second)))
	st, _ := v.Get("a")
	if st.Lat != 37.75 || st.LastSeq != 5 {
		t.Fatalf("%+v", st)
	}
	if v.Rejected.Load() != 2 {
		t.Fatalf("rejected=%d", v.Rejected.Load())
	}
}

func TestViewIgnoresImpossibleJumps(t *testing.T) {
	v, _ := newView()
	now := time.Now()
	v.Apply(tel("a", 1, 37.75, -122.45, now))
	v.Apply(tel("a", 2, 38.30, -122.45, now.Add(5*time.Second)))
	if st, _ := v.Get("a"); st.Lat != 37.75 {
		t.Fatalf("glitch moved vehicle to %v", st.Lat)
	}
}

func TestViewFeedsDispatchAndOfflineRemovesIt(t *testing.T) {
	v, m := newView()
	clock := time.Now()
	v.now = func() time.Time { return clock }
	v.Apply(tel("a", 1, 37.75, -122.45, clock))
	rq := dispatch.Request{ID: "r", PickupLat: 37.75, PickupLon: -122.45, DropLat: 37.76, DropLon: -122.44}
	a, err := m.Match(rq)
	if err != nil || a.VehicleID != "a" {
		t.Fatalf("%+v %v", a, err)
	}
	m.Release("a")
	clock = clock.Add(20 * time.Second)
	if n := len(v.MarkSilent(8 * time.Second)); n != 1 {
		t.Fatalf("marked %d", n)
	}
	if _, err := m.Match(rq); err != dispatch.ErrNoVehicle {
		t.Fatalf("offline vehicle must not be dispatched: %v", err)
	}
	v.Apply(tel("a", 2, 37.75, -122.45, clock))
	if _, err := m.Match(rq); err != nil {
		t.Fatalf("recovered vehicle should be dispatchable: %v", err)
	}
}

func TestViewListFilterAndPagination(t *testing.T) {
	v, _ := newView()
	now := time.Now()
	for i := 0; i < 25; i++ {
		x := tel("veh-"+string(rune('a'+i)), 1, 37.75, -122.45, now)
		if i%5 == 0 {
			x.Status = events.StatusCharging
		}
		v.Apply(x)
	}
	list, total := v.List("charging", 0, 0)
	if total != 5 || len(list) != 5 {
		t.Fatalf("charging total=%d", total)
	}
	page, total := v.List("", 10, 20)
	if total != 25 || len(page) != 5 {
		t.Fatalf("page=%d total=%d", len(page), total)
	}
	if s := v.Summary(); s.Total != 25 || s.ByStatus["idle"] != 20 {
		t.Fatalf("%+v", s)
	}
}

func TestDirtyDrainCoalesces(t *testing.T) {
	v, _ := newView()
	now := time.Now()
	for seq := uint64(1); seq <= 50; seq++ {
		v.Apply(tel("a", seq, 37.75, -122.45, now.Add(time.Duration(seq)*time.Second)))
	}
	if d := v.DrainDirty(); len(d) != 1 {
		t.Fatalf("expected 1 coalesced update, got %d", len(d))
	}
	if d := v.DrainDirty(); len(d) != 0 {
		t.Fatal("dirty set not cleared")
	}
}

func TestAuthRoles(t *testing.T) {
	a := ParseTokens("operator:op-tok,agent:ag-tok,viewer:vw-tok")
	ok := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) }
	cases := []struct {
		token string
		roles []Role
		want  int
	}{
		{"", anyRole, 401},
		{"bogus", anyRole, 401},
		{"vw-tok", anyRole, 200},
		{"vw-tok", canAsk, 403},
		{"ag-tok", canAsk, 200},
		{"ag-tok", opsOnly, 403}, // the agent can propose but never approve
		{"op-tok", opsOnly, 200},
	}
	for _, c := range cases {
		r := httptest.NewRequest("GET", "/x", nil)
		if c.token != "" {
			r.Header.Set("Authorization", "Bearer "+c.token)
		}
		w := httptest.NewRecorder()
		a.Require(ok, c.roles...)(w, r)
		if w.Code != c.want {
			t.Errorf("token=%q roles=%v: got %d want %d", c.token, c.roles, w.Code, c.want)
		}
	}
	// Query-string token for WebSockets.
	r := httptest.NewRequest("GET", "/ws?token=op-tok", nil)
	w := httptest.NewRecorder()
	a.Require(ok, opsOnly...)(w, r)
	if w.Code != 200 {
		t.Fatalf("query token: %d", w.Code)
	}
}

func TestHubDropsSlowClients(t *testing.T) {
	h := NewHub()
	slow := &client{send: make(chan []byte, 2)}
	fast := &client{send: make(chan []byte, 100)}
	h.clients[slow], h.clients[fast] = struct{}{}, struct{}{}
	for i := 0; i < 10; i++ {
		h.Broadcast([]byte("x"))
	}
	if h.Count() != 1 || h.Slow.Load() != 1 {
		t.Fatalf("clients=%d slow=%d", h.Count(), h.Slow.Load())
	}
	if len(fast.send) != 10 {
		t.Fatalf("fast client got %d msgs", len(fast.send))
	}
}

func TestHubIncidentSubscription(t *testing.T) {
	h := NewHub()
	ch, cancel := h.SubscribeIncidents()
	h.PublishIncident(events.Incident{ID: "i1"})
	if got := <-ch; got.ID != "i1" {
		t.Fatal("not delivered")
	}
	cancel()
	h.PublishIncident(events.Incident{ID: "i2"}) // must not panic or block
}

func TestCompactEncodingRoundsAndMarksOffline(t *testing.T) {
	v, _ := newView()
	v.Apply(tel("a", 1, 37.7512345678, -122.4512345678, time.Now()))
	st, _ := v.Get("a")
	c := compact(st)
	if c[1].(float64) != 37.75123 || c[2].(float64) != -122.45123 {
		t.Fatalf("%v", c)
	}
	st.Online = false
	if compact(st)[3].(int) != int(events.StatusOffline) {
		t.Fatal("offline not encoded")
	}
}

func TestCoordinateValidation(t *testing.T) {
	for _, c := range [][2]float64{{91, 0}, {0, 181}, {0, 0}, {-91, 10}} {
		if validCoord(c[0], c[1]) {
			t.Errorf("%v should be invalid", c)
		}
	}
	if !validCoord(37.7, -122.4) {
		t.Fatal("valid coordinate rejected")
	}
}
