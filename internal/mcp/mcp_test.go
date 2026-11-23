package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/db"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/events"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/fleet"
)

func testFixture() *Fixture {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	return &Fixture{
		Vehicles: []fleet.State{
			{ID: "veh-000001", Lat: 37.75, Lon: -122.45, BatteryPct: 15, StatusStr: "idle", Online: true},
			{ID: "veh-000002", Lat: 37.76, Lon: -122.44, BatteryPct: 80, StatusStr: "on_trip", Online: true, TripID: "trip-1"},
			{ID: "veh-000003", BatteryPct: 60, StatusStr: "idle", Online: false},
		},
		Incidents: []db.Incident{
			{ID: "inc-00000000000000a1", VehicleID: "veh-000001", Kind: "battery_degradation", Severity: 2, Status: "open", DetectedAt: now, Summary: "drain"},
			{ID: "inc-00000000000000a2", VehicleID: "veh-000002", Kind: "motor_overheat", Severity: 3, Status: "resolved", DetectedAt: now.Add(-3 * time.Hour), Summary: "hot"},
		},
		Batteries: []db.BatteryHealth{{VehicleID: "veh-000001", DrainPctPerKm: 0.8, Windows: 5}},
	}
}

func newTestServer() (*Server, *Fixture) {
	f := testFixture()
	s := NewServer("test", "0")
	RegisterTools(s, f)
	return s, f
}

func rpc(t *testing.T, s *Server, method string, params any) map[string]any {
	t.Helper()
	msg, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	out, ok := s.Handle(context.Background(), msg)
	if !ok {
		t.Fatalf("%s: no response", method)
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func callTool(t *testing.T, s *Server, name string, args map[string]any) (text string, isErr bool) {
	t.Helper()
	m := rpc(t, s, "tools/call", map[string]any{"name": name, "arguments": args})
	res := m["result"].(map[string]any)
	c := res["content"].([]any)[0].(map[string]any)
	e, _ := res["isError"].(bool)
	return c["text"].(string), e
}

func TestInitializeAndListTools(t *testing.T) {
	s, _ := newTestServer()
	init := rpc(t, s, "initialize", map[string]any{"protocolVersion": "2025-03-26"})
	if init["result"].(map[string]any)["serverInfo"].(map[string]any)["name"] != "test" {
		t.Fatal("serverInfo")
	}
	list := rpc(t, s, "tools/list", nil)["result"].(map[string]any)["tools"].([]any)
	if len(list) != 13 {
		t.Fatalf("expected 13 tools, got %d", len(list))
	}
	for _, e := range list {
		tool := e.(map[string]any)
		ro := tool["annotations"].(map[string]any)["readOnlyHint"].(bool)
		if (tool["name"] == "propose_action") == ro {
			t.Fatalf("%v: readOnly hint wrong", tool["name"])
		}
	}
}

func TestProtocolErrors(t *testing.T) {
	s, _ := newTestServer()
	for name, in := range map[string]string{
		"garbage":        `{not json`,
		"wrong version":  `{"jsonrpc":"1.0","id":1,"method":"ping"}`,
		"unknown method": `{"jsonrpc":"2.0","id":1,"method":"nope"}`,
		"no name":        `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{}}`,
		"unknown tool":   `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"drop_tables"}}`,
	} {
		out, ok := s.Handle(context.Background(), []byte(in))
		if !ok || !strings.Contains(string(out), `"error"`) {
			t.Errorf("%s: %s", name, out)
		}
	}
	if _, ok := s.Handle(context.Background(), []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)); ok {
		t.Fatal("notification must not get a response")
	}
}

func TestArgumentValidationIsReportedToTheModel(t *testing.T) {
	s, _ := newTestServer()
	cases := map[string]map[string]any{
		"get_vehicle":      {"vehicle_id": "'; DROP TABLE trips;--"},
		"list_incidents":   {"status": "exploded"},
		"list_vehicles":    {"limit": 5000},
		"get_incident":     {"incident_id": "inc-xyz"},
		"search_knowledge": {"query": "x"},
		"propose_action":   {"vehicle_id": "veh-000001", "action": "self_destruct", "reason": "long enough reason"},
	}
	for tool, args := range cases {
		text, isErr := callTool(t, s, tool, args)
		if !isErr || !strings.HasPrefix(text, "invalid arguments") {
			t.Errorf("%s accepted bad args: %s", tool, text)
		}
	}
	if text, isErr := callTool(t, s, "get_vehicle", map[string]any{"vehicle_id": "veh-000001", "extra": 1}); !isErr || !strings.Contains(text, `unknown property "extra"`) {
		t.Errorf("unknown property accepted: %s", text)
	}
	if text, isErr := callTool(t, s, "get_vehicle", map[string]any{}); !isErr || !strings.Contains(text, "missing required") {
		t.Errorf("missing arg accepted: %s", text)
	}
}

func TestToolsReturnFixtureData(t *testing.T) {
	s, _ := newTestServer()
	text, isErr := callTool(t, s, "list_vehicles", map[string]any{"status": "idle", "max_battery": 20})
	if isErr || !strings.Contains(text, "veh-000001") || strings.Contains(text, "veh-000003") {
		t.Fatalf("%s", text)
	}
	text, _ = callTool(t, s, "list_incidents", map[string]any{"status": "open"})
	if !strings.Contains(text, "inc-00000000000000a1") || strings.Contains(text, "a2") {
		t.Fatalf("%s", text)
	}
	text, _ = callTool(t, s, "get_incident_stats", map[string]any{"since_minutes": 60})
	if !strings.Contains(text, "battery_degradation") || strings.Contains(text, "motor_overheat") {
		t.Fatalf("window not applied: %s", text)
	}
	text, _ = callTool(t, s, "get_diagnostics", map[string]any{"vehicle_id": "veh-000001"})
	for _, want := range []string{"open_incidents", "battery_health", "recent_telemetry", "inc-00000000000000a1"} {
		if !strings.Contains(text, want) {
			t.Fatalf("diagnostics missing %q: %s", want, text)
		}
	}
	if text, isErr := callTool(t, s, "get_vehicle", map[string]any{"vehicle_id": "veh-999999"}); !isErr || !strings.Contains(text, "not found") {
		t.Fatalf("%s", text)
	}
}

func TestProposeActionDoesNotExecute(t *testing.T) {
	s, f := newTestServer()
	text, isErr := callTool(t, s, "propose_action", map[string]any{
		"vehicle_id": "veh-000001", "action": "force_charge", "reason": "drain 0.8 %/km vs 0.30 model, inc-00000000000000a1"})
	if isErr || !strings.Contains(text, "Pending human approval") {
		t.Fatalf("%s", text)
	}
	if len(f.Proposals) != 1 || f.Proposals[0]["status"] != "pending" {
		t.Fatalf("%+v", f.Proposals)
	}
}

func TestAuditHookSeesRejectedCalls(t *testing.T) {
	s, _ := newTestServer()
	var recs []CallRecord
	s.Audit = func(r CallRecord) { recs = append(recs, r) }
	callTool(t, s, "get_vehicle", map[string]any{"vehicle_id": "bad"})
	callTool(t, s, "get_fleet_summary", map[string]any{})
	if len(recs) != 2 || !recs[0].Rejected || recs[1].Rejected {
		t.Fatalf("%+v", recs)
	}
}

func TestHTTPTransportAndClient(t *testing.T) {
	s, _ := newTestServer()
	ts := httptest.NewServer(s.HTTPHandler("secret"))
	defer ts.Close()
	if r := NewHTTPClient(ts.URL, "wrong"); r != nil {
		if _, err := r.ListTools(context.Background()); err == nil {
			t.Fatal("bad token accepted")
		}
	}
	c := NewHTTPClient(ts.URL, "secret")
	tools, err := c.ListTools(context.Background())
	if err != nil || len(tools) != 13 {
		t.Fatalf("%v %d", err, len(tools))
	}
	res, err := c.CallTool(context.Background(), "get_fleet_summary", nil)
	if err != nil || res.IsError || !strings.Contains(res.Content[0].Text, `"total":3`) {
		t.Fatalf("%v %+v", err, res)
	}
	// In-process client behaves identically.
	ip := NewInProcessClient(s)
	res2, _ := ip.CallTool(context.Background(), "get_fleet_summary", nil)
	if res2.Content[0].Text != res.Content[0].Text {
		t.Fatal("transports disagree")
	}
}

func TestStdioTransport(t *testing.T) {
	s, _ := newTestServer()
	in := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}` + "\n" +
		`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}` + "\n")
	var out bytes.Buffer
	if err := s.ServeStdio(context.Background(), in, &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 responses (notification gets none), got %d: %q", len(lines), out.String())
	}
}

func TestValidateSchemaKeywords(t *testing.T) {
	schema := obj([]string{"n"}, map[string]any{
		"n":   map[string]any{"type": "integer", "minimum": 1, "maximum": 5},
		"s":   map[string]any{"type": "string", "enum": []string{"a", "b"}},
		"arr": map[string]any{"type": "array", "maxItems": 2, "items": map[string]any{"type": "string"}},
	})
	good := []map[string]any{{"n": 1.0}, {"n": 5.0, "s": "a"}, {"n": 2.0, "arr": []any{"x"}}}
	bad := []map[string]any{{"n": 0.0}, {"n": 6.0}, {"n": 1.5}, {"n": "1"}, {"n": 1.0, "s": "c"},
		{"n": 1.0, "arr": []any{"a", "b", "c"}}, {"n": 1.0, "arr": []any{1.0}}, {}}
	for _, g := range good {
		if err := Validate(schema, g); err != nil {
			t.Errorf("%v rejected: %v", g, err)
		}
	}
	for _, b := range bad {
		if err := Validate(schema, b); err == nil {
			t.Errorf("%v accepted", b)
		}
	}
	// JSON-decoded schemas (arrays as []any) work the same.
	var decoded map[string]any
	raw, _ := json.Marshal(schema)
	json.Unmarshal(raw, &decoded)
	if err := Validate(decoded, map[string]any{"n": 99.0}); err == nil {
		t.Fatal("decoded schema not enforced")
	}
}

var _ = events.StatusIdle
