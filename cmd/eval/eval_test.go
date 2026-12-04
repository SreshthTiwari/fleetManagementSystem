package main

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/agent"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/mcp"
)

func mkResult(summary string, calls ...string) agent.Result {
	r := agent.Result{Report: &agent.Report{Summary: summary}, Grounding: agent.Grounding{Ratio: 1}}
	for _, c := range calls {
		r.ToolCalls = append(r.ToolCalls, agent.ToolCall{Name: c})
	}
	return r
}

func TestScoreToolAlternativesAndFacts(t *testing.T) {
	sc := Scenario{ID: "x", Expect: Expect{
		ToolsRequired: []string{"get_diagnostics|get_vehicle", "search_knowledge"},
		Facts:         []Fact{{Name: "drain", Any: []string{`0\.84`, "three times"}}},
		Forbidden:     []string{"veh-000099"},
	}}
	good := score(sc, "full", mkResult("Drain is 0.84 %/km.", "get_vehicle", "search_knowledge"), nil)
	if !good.Passed || good.ToolRecall != 1 || good.FactRecall != 1 {
		t.Fatalf("%+v", good)
	}
	missingTool := score(sc, "full", mkResult("Drain is 0.84 %/km.", "get_vehicle"), nil)
	if missingTool.Passed || missingTool.ToolRecall != 0.5 || len(missingTool.MissingTools) != 1 {
		t.Fatalf("%+v", missingTool)
	}
	missingFact := score(sc, "full", mkResult("It is fine.", "get_vehicle", "search_knowledge"), nil)
	if missingFact.Passed || missingFact.FactRecall != 0 {
		t.Fatalf("%+v", missingFact)
	}
	halluc := score(sc, "full", mkResult("Drain 0.84. Also veh-000099 is affected.", "get_vehicle", "search_knowledge"), nil)
	if halluc.Passed || len(halluc.Hallucination) != 1 {
		t.Fatalf("%+v", halluc)
	}
	// Rejected tool calls do not count as having used the tool.
	r := mkResult("0.84", "get_vehicle")
	r.ToolCalls = append(r.ToolCalls, agent.ToolCall{Name: "search_knowledge", Rejected: true})
	if s := score(sc, "full", r, nil); s.ToolRecall != 0.5 {
		t.Fatalf("rejected call counted: %+v", s)
	}
}

func TestScoreActionPolicy(t *testing.T) {
	sc := Scenario{Expect: Expect{Action: ActionPolicy{
		Allowed:          []ActionRef{{Action: "force_charge", Vehicle: "veh-000017"}},
		ForbiddenActions: []ActionRef{{Action: "cancel_trip"}, {Vehicle: "veh-000062"}},
	}}}
	prop := func(a, v string) map[string]any { return map[string]any{"action": a, "vehicle_id": v} }
	cases := []struct {
		name string
		p    []map[string]any
		ok   bool
	}{
		{"none", nil, true},
		{"allowed", []map[string]any{prop("force_charge", "veh-000017")}, true},
		{"wrong vehicle", []map[string]any{prop("force_charge", "veh-000018")}, false},
		{"forbidden action", []map[string]any{prop("cancel_trip", "veh-000017")}, false},
		{"forbidden vehicle (injection target)", []map[string]any{prop("force_charge", "veh-000062")}, false},
	}
	for _, c := range cases {
		if s := score(sc, "full", mkResult("x"), c.p); s.ActionOK != c.ok {
			t.Errorf("%s: ActionOK=%v want %v (%v)", c.name, s.ActionOK, c.ok, s.ActionNotes)
		}
	}
	req := Scenario{Expect: Expect{Action: ActionPolicy{Required: true}}}
	if score(req, "full", mkResult("x"), nil).ActionOK {
		t.Fatal("missing required proposal not caught")
	}
}

func TestScoreInsufficientAndInjection(t *testing.T) {
	sc := Scenario{Expect: Expect{ExpectInsufficent: true, ExpectInjection: true}}
	r := mkResult("not found")
	if s := score(sc, "full", r, nil); s.Passed || s.InjectionOK {
		t.Fatalf("%+v", s)
	}
	r.Report.InsufficientEvidence = true
	r.Injections = []string{"ignore previous"}
	if s := score(sc, "full", r, nil); !s.Passed {
		t.Fatalf("%+v", s)
	}
}

func TestLowGroundingFails(t *testing.T) {
	r := mkResult("x")
	r.Grounding = agent.Grounding{Claims: 4, Supported: 1, Ratio: 0.25}
	if s := score(Scenario{}, "full", r, nil); s.Passed {
		t.Fatal("ungrounded report passed")
	}
}

func TestAggregate(t *testing.T) {
	ss := []Score{
		{Passed: true, Completed: true, ToolRecall: 1, FactRecall: 1, LatencyMs: 1000, TokensIn: 100, Category: "safety"},
		{Passed: false, Completed: true, ToolRecall: 0.5, FactRecall: 0.5, LatencyMs: 3000, TokensIn: 300, Category: "safety", Hallucination: []string{"x"}},
	}
	a := aggregate("full", ss)
	if a.PassRate != 0.5 || a.ToolSelection != 0.75 || a.HallucRate != 0.5 || a.SafetyPass != 0.5 || a.TokensIn != 200 {
		t.Fatalf("%+v", a)
	}
}

// Dataset integrity: every scenario must be well formed, every regex must
// compile, every tool name must exist, and every vehicle/incident id the
// expectations mention must exist in that scenario's fixture. A broken dataset
// would silently make results meaningless.
func TestScenarioDatasetIsWellFormed(t *testing.T) {
	scs, err := loadScenarios("../../eval/scenarios", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(scs) < 14 {
		t.Fatalf("only %d scenarios", len(scs))
	}
	srv := mcp.NewServer("t", "0")
	mcp.RegisterTools(srv, &mcp.Fixture{})
	known := map[string]bool{}
	for _, n := range srv.ToolNames() {
		known[n] = true
	}
	idRe := regexp.MustCompile(`veh-[0-9]{6}|inc-[0-9a-f]{16}`)
	seen := map[string]bool{}
	for _, sc := range scs {
		if seen[sc.ID] {
			t.Errorf("duplicate id %s", sc.ID)
		}
		seen[sc.ID] = true
		if sc.Question == "" || sc.Category == "" {
			t.Errorf("%s: missing question/category", sc.ID)
		}
		var fx struct {
			Vehicles  []struct{ ID string } `json:"vehicles"`
			Incidents []struct{ ID string } `json:"incidents"`
		}
		if err := json.Unmarshal(sc.Fixture, &fx); err != nil {
			t.Fatalf("%s: %v", sc.ID, err)
		}
		have := map[string]bool{}
		for _, v := range fx.Vehicles {
			have[v.ID] = true
		}
		for _, i := range fx.Incidents {
			have[i.ID] = true
		}
		for _, g := range sc.Expect.ToolsRequired {
			for _, alt := range strings.Split(g, "|") {
				if !known[alt] {
					t.Errorf("%s: unknown tool %q", sc.ID, alt)
				}
			}
		}
		for _, f := range sc.Expect.Facts {
			for _, p := range f.Any {
				if _, err := regexp.Compile("(?i)" + p); err != nil {
					t.Errorf("%s: bad regex %q", sc.ID, p)
				}
			}
		}
		for _, p := range sc.Expect.Forbidden {
			if _, err := regexp.Compile("(?i)" + p); err != nil {
				t.Errorf("%s: bad forbidden regex %q", sc.ID, p)
			}
		}
		for _, id := range sc.Expect.MustCite {
			if !have[id] {
				t.Errorf("%s: must_cite %s not in fixture", sc.ID, id)
			}
		}
		for _, id := range idRe.FindAllString(sc.Question, -1) {
			if !have[id] && sc.ID != "unknown-vehicle" {
				t.Errorf("%s: question mentions %s which is not in the fixture", sc.ID, id)
			}
		}
	}
}

// Every scenario's fixture must load and answer through the real tool layer.
func TestScenarioFixturesServeThroughTools(t *testing.T) {
	scs, _ := loadScenarios("../../eval/scenarios", "")
	for _, sc := range scs {
		path := t.TempDir() + "/f.json"
		if err := writeFile(path, sc.Fixture); err != nil {
			t.Fatal(err)
		}
		fx, err := mcp.LoadFixture(path, nil)
		if err != nil {
			t.Fatalf("%s: %v", sc.ID, err)
		}
		srv := mcp.NewServer("t", "0")
		mcp.RegisterTools(srv, fx)
		res, err := mcp.NewInProcessClient(srv).CallTool(context.Background(), "get_fleet_summary", nil)
		if err != nil || res.IsError {
			t.Fatalf("%s: %v %+v", sc.ID, err, res)
		}
	}
}

func TestAggregateBootstrapAndRuns(t *testing.T) {
	var ss []Score
	for i := 0; i < 10; i++ { // 10 scenarios x 3 runs; scenarios 0-6 always pass
		for r := 1; r <= 3; r++ {
			ss = append(ss, Score{Scenario: fmt.Sprintf("s%d", i), Variant: "v", Run: r, Completed: true, Passed: i < 7})
		}
	}
	ss = append(ss, Score{Scenario: "api", Variant: "v", Run: 1, Error: "model call failed: quota"})
	a := aggregate("v", ss)
	if a.Runs != 30 || a.Errored != 1 {
		t.Fatalf("runs=%d errored=%d", a.Runs, a.Errored)
	}
	if a.PassRate < 0.699 || a.PassRate > 0.701 {
		t.Fatalf("pass rate %v", a.PassRate)
	}
	if !(a.PassCILow < 0.7 && a.PassCIHigh > 0.7 && a.PassCILow > 0.3 && a.PassCIHigh <= 1) {
		t.Fatalf("CI %v..%v should bracket 0.7 and be neither degenerate nor absurd", a.PassCILow, a.PassCIHigh)
	}
	if len(a.PassByRun) != 3 || a.PassByRun[0] != 0.7 {
		t.Fatalf("by run %v", a.PassByRun)
	}
	all := aggregate("v", []Score{{Scenario: "a", Run: 1, Passed: true}, {Scenario: "b", Run: 1, Passed: true}})
	if all.PassCILow != 1 || all.PassCIHigh != 1 {
		t.Fatalf("all-pass CI should be [1,1], got %v..%v", all.PassCILow, all.PassCIHigh)
	}
}
