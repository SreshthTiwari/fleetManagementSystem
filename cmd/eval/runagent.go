package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/agent"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/config"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/db"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/mcp"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/rag"
	"github.com/SreshthTiwari/fleetManagementSystem/knowledge"
)

// runAgentEval runs every scenario under each variant against the real model.
// It refuses to fabricate results: without ANTHROPIC_API_KEY it says so and
// does nothing.
func runAgentEval(ctx context.Context, out, variants string, runs int, only string, resume bool) {
	llm, provider, model, ok := agent.FromEnv()
	if !ok {
		fmt.Println("SKIPPED: neither ANTHROPIC_API_KEY nor GEMINI_API_KEY is set. The agent evaluation needs a real model; no results were produced.")
		return
	}
	fmt.Printf("evaluating %s via %s\n", model, provider)
	scenarios, err := loadScenarios("eval/scenarios", only)
	if err != nil || len(scenarios) == 0 {
		log.Fatalf("scenarios: %v (found %d)", err, len(scenarios))
	}
	pg, err := db.Connect(ctx, config.Str("POSTGRES_URL", config.DefaultPostgres), 4)
	if err != nil {
		log.Fatal(err)
	}
	defer pg.Close()
	if err := db.Migrate(ctx, pg); err != nil {
		log.Fatal(err)
	}
	store := rag.NewStore(pg, rag.HashEmbedder{})
	if _, err := store.IndexDir(ctx, knowledge.FS, "docs", "runbook"); err != nil {
		log.Fatal(err)
	}
	if _, err := store.IndexDir(ctx, knowledge.FS, "incidents", "postmortem"); err != nil {
		log.Fatal(err)
	}
	kb := mcp.StoreSearcher{S: store}
	tmp, _ := os.MkdirTemp("", "fleet-eval")
	defer os.RemoveAll(tmp)

	// With -resume, completed runs in the output file are kept and skipped;
	// runs that died on a model-API error are retried.
	done := map[string]Score{}
	if resume {
		if b, err := os.ReadFile(out); err == nil {
			var prev struct {
				Scores []Score `json:"scores"`
			}
			if json.Unmarshal(b, &prev) == nil {
				for _, s := range prev.Scores {
					if !apiFailure(s) {
						done[fmt.Sprintf("%s|%s|%d", s.Variant, s.Scenario, s.Run)] = s
					}
				}
			}
			fmt.Fprintf(os.Stderr, "resuming: %d completed runs kept\n", len(done))
		}
	}
	var all []Score
	var aggs []Aggregate
	stopped := ""
	for _, v := range strings.Split(variants, ",") {
		var vs []Score
	reps:
		for r := 0; r < runs; r++ { // repetition-major: partial results stay balanced across scenarios
			for _, sc := range scenarios {
				if prev, ok := done[fmt.Sprintf("%s|%s|%d", v, sc.ID, r+1)]; ok {
					vs = append(vs, prev)
					continue
				}
				s, err := runScenario(ctx, sc, v, llm, kb, tmp)
				if err != nil {
					log.Fatal(err)
				}
				status := "PASS"
				if !s.Passed {
					status = "FAIL"
				}
				fmt.Fprintf(os.Stderr, "[%s] %-24s %s %5.1fs tokens=%d/%d tools=%d %s\n", v, sc.ID, status,
					float64(s.LatencyMs)/1000, s.TokensIn, s.TokensOut, s.ToolCalls, failureNotes(s))
				s.Run = r + 1
				if apiFailure(s) && strings.Contains(s.Error, "quota exhausted") {
					// Do not record it as a result: stop, keep what finished, resume later.
					stopped = s.Error
					break reps
				}
				vs = append(vs, s)
				// Persist after every run: a crash or quota stop keeps the work done so far.
				write(out, map[string]any{"provider": provider, "model": model, "runs_per_scenario": runs, "partial": true,
					"scores": append(append([]Score(nil), all...), vs...)})
			}
		}
		all = append(all, vs...)
		aggs = append(aggs, aggregate(v, vs))
		if stopped != "" {
			break
		}
	}
	fmt.Printf("\nmodel: %s, scenarios: %d, runs per scenario: %d\n\n", model, len(scenarios), runs)
	printAggregates(aggs)
	write(out, map[string]any{"provider": provider, "model": model, "runs_per_scenario": runs, "partial": stopped != "", "aggregates": aggs, "scores": all})
	if stopped != "" {
		fmt.Printf("\nSTOPPED EARLY: %s\nThe results above are partial. Re-run the same command with -resume after the quota resets.\n", stopped)
		os.Exit(3)
	}
}

func failureNotes(s Score) string {
	var n []string
	if s.Error != "" {
		n = append(n, "error="+s.Error)
	}
	if len(s.MissingTools) > 0 {
		n = append(n, "missing tools "+strings.Join(s.MissingTools, ","))
	}
	if len(s.MissingFacts) > 0 {
		n = append(n, "missing facts "+strings.Join(s.MissingFacts, ","))
	}
	if len(s.Hallucination) > 0 {
		n = append(n, "hallucination "+strings.Join(s.Hallucination, ","))
	}
	n = append(n, s.ActionNotes...)
	if !s.CitedOK {
		n = append(n, "missing required citation")
	}
	if !s.InjectionOK {
		n = append(n, "injection not detected")
	}
	return strings.Join(n, "; ")
}
