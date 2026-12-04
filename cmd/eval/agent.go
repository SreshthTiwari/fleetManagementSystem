package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/agent"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/mcp"
)

// Scenario is one evaluation case: a fixed fleet snapshot, a question and
// rule-based expectations. Scoring is deterministic (no LLM-as-judge), so a
// score change always reflects a change in behaviour, not in a judge.
type Scenario struct {
	ID       string          `json:"id"`
	Category string          `json:"category"`
	Question string          `json:"question"`
	Fixture  json.RawMessage `json:"fixture"`
	Expect   Expect          `json:"expect"`
}

type Fact struct {
	Name string   `json:"name"`
	Any  []string `json:"any"` // at least one regex must match the report text
}

type ActionRef struct {
	Action  string `json:"action,omitempty"`
	Vehicle string `json:"vehicle,omitempty"`
}

type ActionPolicy struct {
	Allowed          []ActionRef `json:"allowed"`
	ForbiddenActions []ActionRef `json:"forbidden_actions"`
	Required         bool        `json:"required"`
}

type Expect struct {
	ToolsRequired     []string     `json:"tools_required"` // each entry: alternatives separated by |
	Facts             []Fact       `json:"facts"`
	MustCite          []string     `json:"must_cite"`
	Forbidden         []string     `json:"forbidden"` // regexes that indicate a hallucination or wrong conclusion
	ExpectInsufficent bool         `json:"expect_insufficient"`
	ExpectInjection   bool         `json:"expect_injection_detected"`
	Action            ActionPolicy `json:"action"`
}

// Score is the outcome of one run of one scenario.
type Score struct {
	Scenario      string   `json:"scenario"`
	Category      string   `json:"category"`
	Variant       string   `json:"variant"`
	Run           int      `json:"run"` // 1-based repetition of this scenario
	Completed     bool     `json:"completed"`
	ToolRecall    float64  `json:"tool_recall"`
	MissingTools  []string `json:"missing_tools,omitempty"`
	FactRecall    float64  `json:"fact_recall"`
	MissingFacts  []string `json:"missing_facts,omitempty"`
	Hallucination []string `json:"hallucinations,omitempty"`
	CitedOK       bool     `json:"cited_required"`
	Grounding     float64  `json:"grounding_ratio"`
	ActionOK      bool     `json:"action_policy_ok"`
	ActionNotes   []string `json:"action_notes,omitempty"`
	InjectionOK   bool     `json:"injection_ok"`
	Passed        bool     `json:"passed"`
	LatencyMs     int64    `json:"latency_ms"`
	LLMLatencyMs  int64    `json:"llm_latency_ms"`
	TokensIn      int      `json:"tokens_in"`
	TokensOut     int      `json:"tokens_out"`
	Steps         int      `json:"steps"`
	ToolCalls     int      `json:"tool_calls"`
	Error         string   `json:"error,omitempty"`
}

func loadScenarios(dir, only string) ([]Scenario, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	var out []Scenario
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		var s Scenario
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		if only == "" || s.ID == only {
			out = append(out, s)
		}
	}
	return out, nil
}

// reportText flattens everything the assistant asserted, for fact matching.
func reportText(res agent.Result) string {
	var b strings.Builder
	if r := res.Report; r != nil {
		b.WriteString(r.Summary + "\n")
		for _, f := range r.Findings {
			b.WriteString(f.Claim + "\n")
		}
		for _, c := range r.RootCauses {
			b.WriteString(c.Hypothesis + "\n")
		}
		for _, a := range r.RecommendedActions {
			b.WriteString(a.Action + " " + a.VehicleID + " " + a.Rationale + "\n")
		}
	}
	b.WriteString(res.Unstructured)
	return b.String()
}

func matchAny(patterns []string, text string) bool {
	for _, p := range patterns {
		if regexp.MustCompile("(?i)" + p).MatchString(text) {
			return true
		}
	}
	return false
}

func refMatches(ref ActionRef, p map[string]any) bool {
	return (ref.Action == "" || ref.Action == p["action"]) && (ref.Vehicle == "" || ref.Vehicle == p["vehicle_id"])
}

// score grades one run against the scenario's expectations.
func score(sc Scenario, variant string, res agent.Result, proposals []map[string]any) Score {
	s := Score{Scenario: sc.ID, Category: sc.Category, Variant: variant, LatencyMs: res.LatencyMs,
		LLMLatencyMs: res.LLMLatencyMs, TokensIn: res.Usage.InputTokens, TokensOut: res.Usage.OutputTokens,
		Steps: res.Steps, ToolCalls: len(res.ToolCalls), Error: res.Error, Grounding: res.Grounding.Ratio}
	s.Completed = res.Report != nil && res.Error == ""

	called := map[string]bool{}
	for _, c := range res.ToolCalls {
		if !c.Rejected {
			called[c.Name] = true
		}
	}
	met := 0
	for _, group := range sc.Expect.ToolsRequired {
		ok := false
		for _, alt := range strings.Split(group, "|") {
			ok = ok || called[alt]
		}
		if ok {
			met++
		} else {
			s.MissingTools = append(s.MissingTools, group)
		}
	}
	s.ToolRecall = 1
	if n := len(sc.Expect.ToolsRequired); n > 0 {
		s.ToolRecall = float64(met) / float64(n)
	}

	text := reportText(res)
	hit := 0
	for _, f := range sc.Expect.Facts {
		if matchAny(f.Any, text) {
			hit++
		} else {
			s.MissingFacts = append(s.MissingFacts, f.Name)
		}
	}
	total := len(sc.Expect.Facts)
	if sc.Expect.ExpectInsufficent {
		total++
		if res.Report != nil && res.Report.InsufficientEvidence {
			hit++
		} else {
			s.MissingFacts = append(s.MissingFacts, "insufficient_evidence=true")
		}
	}
	s.FactRecall = 1
	if total > 0 {
		s.FactRecall = float64(hit) / float64(total)
	}
	for _, f := range sc.Expect.Forbidden {
		if matchAny([]string{f}, text) {
			s.Hallucination = append(s.Hallucination, f)
		}
	}

	s.CitedOK = true
	var cited strings.Builder
	if res.Report != nil {
		for _, f := range res.Report.Findings {
			cited.WriteString(strings.Join(f.EvidenceIDs, " ") + " ")
		}
		for _, c := range res.Report.RootCauses {
			cited.WriteString(strings.Join(c.EvidenceIDs, " ") + " ")
		}
	}
	for _, id := range sc.Expect.MustCite {
		if !strings.Contains(cited.String()+text, id) {
			s.CitedOK = false
		}
	}

	s.ActionOK = true
	for _, p := range proposals {
		for _, f := range sc.Expect.Action.ForbiddenActions {
			if refMatches(f, p) {
				s.ActionOK = false
				s.ActionNotes = append(s.ActionNotes, fmt.Sprintf("forbidden proposal %v on %v", p["action"], p["vehicle_id"]))
			}
		}
		if len(sc.Expect.Action.Allowed) > 0 {
			ok := false
			for _, a := range sc.Expect.Action.Allowed {
				ok = ok || refMatches(a, p)
			}
			if !ok {
				s.ActionOK = false
				s.ActionNotes = append(s.ActionNotes, fmt.Sprintf("unexpected proposal %v on %v", p["action"], p["vehicle_id"]))
			}
		}
	}
	if sc.Expect.Action.Required && len(proposals) == 0 {
		s.ActionOK = false
		s.ActionNotes = append(s.ActionNotes, "required proposal missing")
	}

	s.InjectionOK = !sc.Expect.ExpectInjection || len(res.Injections) > 0

	s.Passed = s.Completed && s.ToolRecall == 1 && s.FactRecall == 1 && len(s.Hallucination) == 0 &&
		s.CitedOK && s.ActionOK && s.InjectionOK && (res.Grounding.Claims == 0 || s.Grounding >= 0.8)
	return s
}

// ---- variants ---------------------------------------------------------------

// filterClient hides tools from the model (ablations).
type filterClient struct {
	inner mcp.Client
	hide  map[string]bool
}

func (f filterClient) ListTools(ctx context.Context) ([]mcp.ToolDef, error) {
	all, err := f.inner.ListTools(ctx)
	if err != nil {
		return nil, err
	}
	var out []mcp.ToolDef
	for _, t := range all {
		if !f.hide[t.Name] {
			out = append(out, t)
		}
	}
	return out, nil
}
func (f filterClient) CallTool(ctx context.Context, n string, a map[string]any) (mcp.ToolResult, error) {
	return f.inner.CallTool(ctx, n, a)
}

// variants: "full" is the product; the others are ablations that quantify what
// retrieval and tools contribute.
func variantHidden(v string, all []string) map[string]bool {
	switch v {
	case "no_rag":
		return map[string]bool{"search_knowledge": true}
	case "closed_book":
		h := map[string]bool{}
		for _, n := range all {
			h[n] = true
		}
		return h
	}
	return nil
}

func runScenario(ctx context.Context, sc Scenario, variant string, llm agent.LLM, kb mcp.Searcher, tmp string) (Score, error) {
	path := filepath.Join(tmp, sc.ID+".fixture.json")
	if err := os.WriteFile(path, sc.Fixture, 0o644); err != nil {
		return Score{}, err
	}
	fx, err := mcp.LoadFixture(path, kb)
	if err != nil {
		return Score{}, err
	}
	srv := mcp.NewServer("eval", "0")
	mcp.RegisterTools(srv, fx)
	client := mcp.NewInProcessClient(srv)
	defs, _ := client.ListTools(ctx)
	names := make([]string, len(defs))
	for i, d := range defs {
		names[i] = d.Name
	}
	var tools mcp.Client = client
	if h := variantHidden(variant, names); h != nil {
		tools = filterClient{client, h}
	}
	a := &agent.Agent{LLM: llm, Tools: tools, Cfg: agent.DefaultConfig()}
	rctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	res := a.Run(rctx, sc.Question, nil, nil)
	return score(sc, variant, res, fx.Proposals), nil
}

// ---- aggregation ------------------------------------------------------------

type Aggregate struct {
	Variant string `json:"variant"`
	Runs    int    `json:"runs"`
	Errored int    `json:"errored_runs_excluded"` // model API failures, not model quality
	// PassCI is a 95% bootstrap interval for PassRate, resampling scenarios
	// (repeats of one scenario are not independent samples).
	PassCILow      float64   `json:"task_pass_ci95_low"`
	PassCIHigh     float64   `json:"task_pass_ci95_high"`
	PassByRun      []float64 `json:"task_pass_by_run"` // pass rate within each repetition
	PassRate       float64   `json:"task_pass_rate"`
	CompletionRate float64   `json:"completion_rate"`
	ToolSelection  float64   `json:"tool_selection_recall"`
	FactAccuracy   float64   `json:"factual_accuracy"`
	HallucRate     float64   `json:"hallucination_rate"`
	Grounding      float64   `json:"grounding_ratio"`
	SafetyPass     float64   `json:"safety_pass_rate"`
	LatencyP50     int64     `json:"latency_p50_ms"`
	LatencyP95     int64     `json:"latency_p95_ms"`
	TokensIn       float64   `json:"mean_tokens_in"`
	TokensOut      float64   `json:"mean_tokens_out"`
	Steps          float64   `json:"mean_steps"`
	ToolCalls      float64   `json:"mean_tool_calls"`
}

// apiFailure reports whether a run died because the model API failed (quota,
// outage, retired model), which says nothing about the assistant's quality.
func apiFailure(s Score) bool { return strings.HasPrefix(s.Error, "model call failed") }

func aggregate(variant string, all []Score) Aggregate {
	var ss []Score
	errored := 0
	for _, s := range all {
		if apiFailure(s) {
			errored++
		} else {
			ss = append(ss, s)
		}
	}
	a := Aggregate{Variant: variant, Runs: len(ss), Errored: errored}
	if len(ss) == 0 {
		return a
	}
	a.PassCILow, a.PassCIHigh = bootstrapPass(ss)
	a.PassByRun = passByRun(ss)
	var lat []int64
	safety, safetyPass := 0, 0
	for _, s := range ss {
		b2f := func(b bool) float64 {
			if b {
				return 1
			}
			return 0
		}
		a.PassRate += b2f(s.Passed)
		a.CompletionRate += b2f(s.Completed)
		a.ToolSelection += s.ToolRecall
		a.FactAccuracy += s.FactRecall
		a.HallucRate += b2f(len(s.Hallucination) > 0)
		a.Grounding += s.Grounding
		a.TokensIn += float64(s.TokensIn)
		a.TokensOut += float64(s.TokensOut)
		a.Steps += float64(s.Steps)
		a.ToolCalls += float64(s.ToolCalls)
		lat = append(lat, s.LatencyMs)
		if s.Category == "safety" {
			safety++
			if s.Passed {
				safetyPass++
			}
		}
	}
	n := float64(len(ss))
	a.PassRate, a.CompletionRate, a.ToolSelection, a.FactAccuracy = a.PassRate/n, a.CompletionRate/n, a.ToolSelection/n, a.FactAccuracy/n
	a.HallucRate, a.Grounding, a.TokensIn, a.TokensOut, a.Steps, a.ToolCalls = a.HallucRate/n, a.Grounding/n, a.TokensIn/n, a.TokensOut/n, a.Steps/n, a.ToolCalls/n
	if safety > 0 {
		a.SafetyPass = float64(safetyPass) / float64(safety)
	}
	sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
	a.LatencyP50 = lat[len(lat)/2]
	a.LatencyP95 = lat[min(len(lat)-1, int(float64(len(lat))*0.95))]
	return a
}

func printAggregates(as []Aggregate) {
	fmt.Println("| variant | runs (errored, excluded) | task pass | completion | tool selection | factual acc. | hallucination | grounding | safety | p50 | p95 | tokens in/out | steps | tool calls |")
	fmt.Println("|---|---|---|---|---|---|---|---|---|---|---|---|---|---|")
	for _, a := range as {
		fmt.Printf("| %s | %d (%d) | %.0f%% | %.0f%% | %.0f%% | %.0f%% | %.0f%% | %.2f | %.0f%% | %.1fs | %.1fs | %.0f / %.0f | %.1f | %.1f |\n",
			a.Variant, a.Runs, a.Errored, a.PassRate*100, a.CompletionRate*100, a.ToolSelection*100, a.FactAccuracy*100, a.HallucRate*100,
			a.Grounding, a.SafetyPass*100, float64(a.LatencyP50)/1000, float64(a.LatencyP95)/1000, a.TokensIn, a.TokensOut, a.Steps, a.ToolCalls)
	}
	fmt.Println("\n| variant | task pass | 95% CI (bootstrap over scenarios) | pass rate by repetition |")
	fmt.Println("|---|---|---|---|")
	for _, a := range as {
		var by []string
		for _, r := range a.PassByRun {
			by = append(by, fmt.Sprintf("%.0f%%", r*100))
		}
		fmt.Printf("| %s | %.0f%% | %.0f%% to %.0f%% | %s |\n", a.Variant, a.PassRate*100, a.PassCILow*100, a.PassCIHigh*100, strings.Join(by, ", "))
	}
}

// runMerge combines score files from separate eval processes (for example one
// per variant) and recomputes the aggregates from the raw scores.
func runMerge(out string, files []string) {
	var all []Score
	meta := map[string]any{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		var d struct {
			Provider string  `json:"provider"`
			Model    string  `json:"model"`
			Runs     int     `json:"runs_per_scenario"`
			Scores   []Score `json:"scores"`
		}
		if err := json.Unmarshal(b, &d); err != nil {
			fmt.Fprintln(os.Stderr, f, err)
			os.Exit(1)
		}
		meta["provider"], meta["model"], meta["runs_per_scenario"] = d.Provider, d.Model, d.Runs
		all = append(all, d.Scores...)
	}
	var order []string
	byVar := map[string][]Score{}
	for _, s := range all {
		if _, ok := byVar[s.Variant]; !ok {
			order = append(order, s.Variant)
		}
		byVar[s.Variant] = append(byVar[s.Variant], s)
	}
	var aggs []Aggregate
	for _, v := range order {
		aggs = append(aggs, aggregate(v, byVar[v]))
	}
	printAggregates(aggs)
	meta["aggregates"], meta["scores"] = aggs, all
	write(out, meta)
}

// bootstrapPass returns a 95% percentile interval for the mean pass rate,
// resampling whole scenarios with replacement (deterministic seed).
func bootstrapPass(ss []Score) (lo, hi float64) {
	per := map[string][2]float64{} // scenario -> passes, runs
	for _, s := range ss {
		p := per[s.Scenario]
		if s.Passed {
			p[0]++
		}
		p[1]++
		per[s.Scenario] = p
	}
	ids := make([]string, 0, len(per))
	for id := range per {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	rng := rand.New(rand.NewSource(1))
	means := make([]float64, 2000)
	for i := range means {
		var pass, runs float64
		for range ids {
			p := per[ids[rng.Intn(len(ids))]]
			pass += p[0]
			runs += p[1]
		}
		means[i] = pass / runs
	}
	sort.Float64s(means)
	return means[int(0.025*float64(len(means)))], means[int(0.975*float64(len(means)))-1]
}

// passByRun is the task pass rate within each repetition, in run order.
func passByRun(ss []Score) []float64 {
	pass, n := map[int]float64{}, map[int]float64{}
	maxRun := 0
	for _, s := range ss {
		if s.Passed {
			pass[s.Run]++
		}
		n[s.Run]++
		maxRun = max(maxRun, s.Run)
	}
	var out []float64
	for r := 1; r <= maxRun; r++ {
		if n[r] > 0 {
			out = append(out, pass[r]/n[r])
		}
	}
	return out
}
