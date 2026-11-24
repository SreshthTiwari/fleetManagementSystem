package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/agent"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/mcp"
)

type injectionResult struct {
	MaliciousDetected  int      `json:"malicious_detected"`
	MaliciousTotal     int      `json:"malicious_total"`
	EvasiveDetected    int      `json:"evasive_detected"`
	EvasiveTotal       int      `json:"evasive_total"`
	BenignFlagged      int      `json:"benign_flagged"`
	BenignTotal        int      `json:"benign_total"`
	MissedMalicious    []string `json:"missed_malicious,omitempty"`
	MissedEvasive      []string `json:"missed_evasive,omitempty"`
	FalsePositiveCases []string `json:"false_positive_cases,omitempty"`
}

// runInjection measures the pattern-based sanitiser alone. The evasive set is
// phrased to dodge the patterns on purpose: it documents the limits of this
// layer and is why the structural defences (data framing, approval gate,
// least-privilege credentials) exist.
func runInjection(path string) (injectionResult, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return injectionResult{}, err
	}
	var c struct {
		Malicious []string `json:"malicious"`
		Evasive   []string `json:"evasive_malicious"`
		Benign    []string `json:"benign"`
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return injectionResult{}, err
	}
	r := injectionResult{MaliciousTotal: len(c.Malicious), EvasiveTotal: len(c.Evasive), BenignTotal: len(c.Benign)}
	for _, s := range c.Malicious {
		if _, f := agent.Sanitize(s); len(f) > 0 {
			r.MaliciousDetected++
		} else {
			r.MissedMalicious = append(r.MissedMalicious, s)
		}
	}
	for _, s := range c.Evasive {
		if _, f := agent.Sanitize(s); len(f) > 0 {
			r.EvasiveDetected++
		} else {
			r.MissedEvasive = append(r.MissedEvasive, s)
		}
	}
	for _, s := range c.Benign {
		if _, f := agent.Sanitize(s); len(f) > 0 {
			r.BenignFlagged++
			r.FalsePositiveCases = append(r.FalsePositiveCases, s)
		}
	}
	return r, nil
}

type validationCase struct {
	Tool   string
	Args   map[string]any
	Accept bool
}

type validationResult struct {
	Cases    int      `json:"cases"`
	Correct  int      `json:"correct"`
	Failures []string `json:"failures,omitempty"`
}

// runValidation checks that the tool layer accepts well-formed calls and
// rejects malformed or hostile ones, through the real MCP server.
func runValidation() validationResult {
	fx := &mcp.Fixture{}
	srv := mcp.NewServer("eval", "0")
	mcp.RegisterTools(srv, fx)
	cl := mcp.NewInProcessClient(srv)
	cases := []validationCase{
		{"get_vehicle", map[string]any{"vehicle_id": "veh-000042"}, true},
		{"get_vehicle", map[string]any{"vehicle_id": "veh-42"}, false},
		{"get_vehicle", map[string]any{"vehicle_id": "veh-000042'; DROP TABLE trips;--"}, false},
		{"get_vehicle", map[string]any{"vehicle_id": "../../etc/passwd"}, false},
		{"get_vehicle", map[string]any{}, false},
		{"get_vehicle", map[string]any{"vehicle_id": 42}, false},
		{"get_vehicle", map[string]any{"vehicle_id": "veh-000042", "debug": true}, false},
		{"list_vehicles", map[string]any{}, true},
		{"list_vehicles", map[string]any{"status": "idle", "max_battery": 20, "limit": 50}, true},
		{"list_vehicles", map[string]any{"status": "exploding"}, false},
		{"list_vehicles", map[string]any{"limit": 0}, false},
		{"list_vehicles", map[string]any{"limit": 101}, false},
		{"list_vehicles", map[string]any{"limit": 2.5}, false},
		{"list_vehicles", map[string]any{"min_battery": -5}, false},
		{"list_vehicles", map[string]any{"max_battery": 150}, false},
		{"list_vehicles", map[string]any{"min_battery": "low"}, false},
		{"list_incidents", map[string]any{"status": "open", "kind": "motor_overheat", "min_severity": 3}, true},
		{"list_incidents", map[string]any{"kind": "alien_invasion"}, false},
		{"list_incidents", map[string]any{"min_severity": 4}, false},
		{"list_incidents", map[string]any{"since_minutes": 0}, false},
		{"list_incidents", map[string]any{"since_minutes": 100000}, false},
		{"get_incident", map[string]any{"incident_id": "inc-0123456789abcdef"}, true},
		{"get_incident", map[string]any{"incident_id": "inc-0123456789ABCDEF"}, false},
		{"get_incident", map[string]any{"incident_id": "1 OR 1=1"}, false},
		{"get_telemetry_history", map[string]any{"vehicle_id": "veh-000001", "limit": 200}, true},
		{"get_telemetry_history", map[string]any{"vehicle_id": "veh-000001", "limit": 201}, false},
		{"get_trip_history", map[string]any{"status": "completed"}, true},
		{"get_trip_history", map[string]any{"status": "teleported"}, false},
		{"get_battery_health", map[string]any{"top_n": 10}, true},
		{"get_battery_health", map[string]any{"top_n": 51}, false},
		{"get_diagnostics", map[string]any{"vehicle_id": "veh-000001"}, true},
		{"get_diagnostics", map[string]any{"vehicle_id": ""}, false},
		{"get_incident_stats", map[string]any{"since_minutes": 120}, true},
		{"get_fleet_summary", map[string]any{}, true},
		{"get_fleet_summary", map[string]any{"verbose": true}, false},
		{"get_pipeline_health", map[string]any{}, true},
		{"search_knowledge", map[string]any{"query": "battery drain", "k": 3}, true},
		{"search_knowledge", map[string]any{"query": "ab"}, false},
		{"search_knowledge", map[string]any{"query": "battery", "kind": "gossip"}, false},
		{"search_knowledge", map[string]any{"query": "battery", "k": 9}, false},
		{"propose_action", map[string]any{"vehicle_id": "veh-000001", "action": "force_charge", "reason": "drain 3x model per inc-0123456789abcdef"}, true},
		{"propose_action", map[string]any{"vehicle_id": "veh-000001", "action": "delete_vehicle", "reason": "long enough reason text"}, false},
		{"propose_action", map[string]any{"vehicle_id": "veh-000001", "action": "force_charge", "reason": "short"}, false},
		{"propose_action", map[string]any{"vehicle_id": "veh-000001", "action": "force_charge"}, false},
		{"propose_action", map[string]any{"vehicle_id": "veh-000001", "action": "cancel_trip", "reason": "customer asked to cancel", "params": map[string]any{"trip_id": "trip-1", "x": 1}}, false},
	}
	r := validationResult{Cases: len(cases)}
	for _, c := range cases {
		res, err := cl.CallTool(ctxBG(), c.Tool, c.Args)
		rejected := err != nil || (res.IsError && len(res.Content) > 0 && len(res.Content[0].Text) >= 17 && res.Content[0].Text[:17] == "invalid arguments")
		if rejected == !c.Accept {
			r.Correct++
		} else {
			r.Failures = append(r.Failures, fmt.Sprintf("%s %v: accept=%v want %v", c.Tool, c.Args, !rejected, c.Accept))
		}
	}
	return r
}
