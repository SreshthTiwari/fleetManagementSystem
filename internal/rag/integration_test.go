//go:build integration

package rag

import (
	"context"
	"testing"
	"time"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/config"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/db"
	"github.com/SreshthTiwari/fleetManagementSystem/knowledge"
)

func TestIndexAndSearchAgainstPgvector(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pg, err := db.Connect(ctx, config.Str("POSTGRES_URL", config.DefaultPostgres), 4)
	if err != nil {
		t.Skip(err)
	}
	defer pg.Close()
	if err := db.Migrate(ctx, pg); err != nil {
		t.Fatal(err)
	}
	s := NewStore(pg, HashEmbedder{})
	n1, err := s.IndexDir(ctx, knowledge.FS, "docs", "runbook")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.IndexDir(ctx, knowledge.FS, "incidents", "postmortem"); err != nil {
		t.Fatal(err)
	}
	// Re-indexing is idempotent.
	before, _ := s.Count(ctx)
	if _, err := s.IndexDir(ctx, knowledge.FS, "docs", "runbook"); err != nil {
		t.Fatal(err)
	}
	after, _ := s.Count(ctx)
	if before["runbook"] != after["runbook"] || n1 == 0 {
		t.Fatalf("reindex changed count: %v -> %v", before, after)
	}

	hits, err := s.Search(ctx, "motor temperature critical and the vehicle stopped with a passenger", "", 3, ModeHybrid)
	if err != nil || len(hits) == 0 {
		t.Fatalf("%v %v", hits, err)
	}
	found := false
	for _, h := range hits {
		if h.Source == "pm-001-coolant-pump" || h.Source == "runbook-motor-overheat" || h.Source == "runbook-unexpected-stop" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected overheat/stop material in top 3, got %+v", hits)
	}
	// Kind filter.
	hits, _ = s.Search(ctx, "battery drain", "postmortem", 5, ModeHybrid)
	for _, h := range hits {
		if h.Kind != "postmortem" {
			t.Fatalf("kind filter leaked %s", h.Kind)
		}
	}
	// A query with SQL/tsquery metacharacters must not error.
	if _, err := s.Search(ctx, "battery' | & ! ( ) :* \"; DROP TABLE kb_chunks;--", "", 3, ModeHybrid); err != nil {
		t.Fatalf("unsafe query: %v", err)
	}
}
