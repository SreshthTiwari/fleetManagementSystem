package main

import (
	"context"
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
func runAgentEval(ctx context.Context, out, variants string, runs int, only string) {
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

	var all []Score
	var aggs []Aggregate
	for _, v := range strings.Split(variants, ",") {
		var vs []Score
		for r := 0; r < runs; r++ { // repetition-major: partial results stay balanced across scenarios
			for _, sc := range scenarios {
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
				vs = append(vs, s)
				// Persist after every run: a crash or quota stop keeps the work done so far.
				write(out, map[string]any{"provider": provider, "model": model, "runs_per_scenario": runs, "partial": true,
					"scores": append(append([]Score(nil), all...), vs...)})
			}
		}
		all = append(all, vs...)
		aggs = append(aggs, aggregate(v, vs))
	}
	fmt.Printf("\nmodel: %s, scenarios: %d, runs per scenario: %d\n\n", model, len(scenarios), runs)
	printAggregates(aggs)
	write(out, map[string]any{"provider": provider, "model": model, "runs_per_scenario": runs, "aggregates": aggs, "scores": all})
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
