package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/rag"
	"github.com/SreshthTiwari/fleetManagementSystem/knowledge"
)

type retrievalCase struct {
	Q        string   `json:"q"`
	Relevant []string `json:"relevant"`
}

type retrievalResult struct {
	Mode      string  `json:"mode"`
	Queries   int     `json:"queries"`
	Recall1   float64 `json:"recall@1"`
	Recall3   float64 `json:"recall@3"`
	Recall5   float64 `json:"recall@5"`
	MRR       float64 `json:"mrr"`
	AvgMillis float64 `json:"avg_latency_ms"`
}

// runRetrieval measures retrieval quality for each strategy. Recall@k is the
// fraction of queries with at least one relevant *document* among the top k
// chunks; MRR uses the rank of the first relevant chunk.
func runRetrieval(ctx context.Context, pg *pgxpool.Pool, path string) ([]retrievalResult, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cases []retrievalCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		return nil, err
	}
	store := rag.NewStore(pg, rag.HashEmbedder{})
	if _, err := store.IndexDir(ctx, knowledge.FS, "docs", "runbook"); err != nil {
		return nil, err
	}
	if _, err := store.IndexDir(ctx, knowledge.FS, "incidents", "postmortem"); err != nil {
		return nil, err
	}
	var out []retrievalResult
	for _, mode := range []rag.Mode{rag.ModeText, rag.ModeVector, rag.ModeHybrid} {
		r := retrievalResult{Mode: string(mode), Queries: len(cases)}
		var total time.Duration
		for _, c := range cases {
			rel := map[string]bool{}
			for _, s := range c.Relevant {
				rel[s] = true
			}
			t := time.Now()
			hits, err := store.Search(ctx, c.Q, "", 5, mode)
			total += time.Since(t)
			if err != nil {
				return nil, err
			}
			first := 0
			for i, h := range hits {
				if rel[h.Source] {
					first = i + 1
					break
				}
			}
			if first == 1 {
				r.Recall1++
			}
			if first >= 1 && first <= 3 {
				r.Recall3++
			}
			if first >= 1 {
				r.Recall5++
				r.MRR += 1 / float64(first)
			}
		}
		n := float64(len(cases))
		r.Recall1, r.Recall3, r.Recall5, r.MRR = r.Recall1/n, r.Recall3/n, r.Recall5/n, r.MRR/n
		r.AvgMillis = float64(total.Microseconds()) / 1000 / n
		out = append(out, r)
	}
	return out, nil
}

func printRetrieval(rs []retrievalResult) {
	fmt.Println("| strategy | recall@1 | recall@3 | recall@5 | MRR | avg latency |")
	fmt.Println("|---|---|---|---|---|---|")
	for _, r := range rs {
		fmt.Printf("| %s | %.2f | %.2f | %.2f | %.3f | %.1f ms |\n", r.Mode,
			r.Recall1, r.Recall3, r.Recall5, r.MRR, r.AvgMillis)
	}
	_ = strings.TrimSpace
}
