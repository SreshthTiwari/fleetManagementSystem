package rag

import (
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store is the pgvector-backed chunk store.
type Store struct {
	pg  *pgxpool.Pool
	emb Embedder
}

func NewStore(pg *pgxpool.Pool, emb Embedder) *Store { return &Store{pg: pg, emb: emb} }

func vecLit(v []float32) string {
	var b strings.Builder
	b.WriteByte('[')
	for i, x := range v {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, "%g", x)
	}
	b.WriteByte(']')
	return b.String()
}

// Upsert embeds and stores chunks. Chunk IDs are stable, so re-indexing the
// same corpus is a no-op in effect.
func (s *Store) Upsert(ctx context.Context, chunks []Chunk) error {
	b := &pgx.Batch{}
	for _, c := range chunks {
		b.Queue(`INSERT INTO kb_chunks (id, source, kind, title, content, embedding)
			VALUES ($1,$2,$3,$4,$5,$6::vector)
			ON CONFLICT (id) DO UPDATE SET content=EXCLUDED.content, title=EXCLUDED.title,
			  embedding=EXCLUDED.embedding, indexed_at=now()`,
			c.ID, c.Source, c.Kind, c.Title, c.Content, vecLit(s.emb.Embed(c.Content)))
	}
	br := s.pg.SendBatch(ctx, b)
	defer br.Close()
	for range chunks {
		if _, err := br.Exec(); err != nil {
			return err
		}
	}
	return nil
}

// IndexDir ingests every .md file under dir with the given kind.
func (s *Store) IndexDir(ctx context.Context, fsys fs.FS, dir, kind string) (int, error) {
	var all []Chunk
	err := fs.WalkDir(fsys, dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".md") {
			return err
		}
		raw, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		src := strings.TrimSuffix(filepath.Base(p), ".md")
		all = append(all, ChunkMarkdown(src, kind, string(raw))...)
		return nil
	})
	if err != nil {
		return 0, err
	}
	return len(all), s.Upsert(ctx, all)
}

// Hit is a retrieved chunk with its scores.
type Hit struct {
	ID        string  `json:"id"`
	Source    string  `json:"source"`
	Kind      string  `json:"kind"`
	Title     string  `json:"title"`
	Content   string  `json:"content"`
	Score     float64 `json:"score"`      // fused (RRF) score; for ranking only
	VectorSim float64 `json:"vector_sim"` // cosine similarity, 0 if not in the vector top list
}

// Mode selects the retrieval strategy (used by the retrieval evaluation).
type Mode string

const (
	ModeHybrid Mode = "hybrid"
	ModeVector Mode = "vector"
	ModeText   Mode = "text"
)

const rrfK = 60

var nonWord = regexp.MustCompile(`[^a-z0-9_]+`)

// orQuery builds a tsquery that matches any query term, ranked by how many
// match. (plainto_tsquery would require all terms, which is too strict for
// natural-language questions.)
func orQuery(q string) string {
	seen := map[string]bool{}
	var terms []string
	for _, t := range Tokens(q) {
		t = nonWord.ReplaceAllString(t, "")
		if t != "" && !seen[t] {
			seen[t] = true
			terms = append(terms, "'"+t+"'")
		}
	}
	return strings.Join(terms, " | ")
}

// Search returns the top k chunks for query, optionally restricted to a kind.
func (s *Store) Search(ctx context.Context, query, kind string, k int, mode Mode) ([]Hit, error) {
	if k <= 0 {
		k = 5
	}
	const pool = 20
	ranked := map[string]*Hit{}
	score := map[string]float64{}
	add := func(rows pgx.Rows, vec bool) error {
		defer rows.Close()
		for r := 0; rows.Next(); r++ {
			var h Hit
			var sim *float64
			if err := rows.Scan(&h.ID, &h.Source, &h.Kind, &h.Title, &h.Content, &sim); err != nil {
				return err
			}
			if cur, ok := ranked[h.ID]; ok {
				h = *cur
			}
			if vec && sim != nil {
				h.VectorSim = *sim
			}
			ranked[h.ID] = &h
			score[h.ID] += 1.0 / float64(rrfK+r+1)
		}
		return rows.Err()
	}
	if mode != ModeText {
		rows, err := s.pg.Query(ctx, `SELECT id, source, kind, title, content, 1 - (embedding <=> $1::vector)
			FROM kb_chunks WHERE ($2='' OR kind=$2) ORDER BY embedding <=> $1::vector LIMIT $3`,
			vecLit(s.emb.Embed(query)), kind, pool)
		if err != nil {
			return nil, err
		}
		if err := add(rows, true); err != nil {
			return nil, err
		}
	}
	if q := orQuery(query); q != "" && mode != ModeVector {
		rows, err := s.pg.Query(ctx, `SELECT id, source, kind, title, content, NULL::float8
			FROM kb_chunks, to_tsquery('english', $1) q
			WHERE tsv @@ q AND ($2='' OR kind=$2)
			ORDER BY ts_rank_cd(tsv, q) DESC LIMIT $3`, q, kind, pool)
		if err != nil {
			return nil, err
		}
		if err := add(rows, false); err != nil {
			return nil, err
		}
	}
	out := make([]Hit, 0, len(ranked))
	for id, h := range ranked {
		h.Score = score[id]
		out = append(out, *h)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].ID < out[j].ID
	})
	if len(out) > k {
		out = out[:k]
	}
	return out, nil
}

// Count returns the number of indexed chunks, by kind.
func (s *Store) Count(ctx context.Context) (map[string]int, error) {
	rows, err := s.pg.Query(ctx, `SELECT kind, count(*) FROM kb_chunks GROUP BY kind`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var k string
		var n int
		if err := rows.Scan(&k, &n); err != nil {
			return nil, err
		}
		out[k] = n
	}
	return out, rows.Err()
}

// IndexResolvedIncidents adds resolved live incidents to the knowledge base so
// the assistant can retrieve "have we seen this before?" evidence. It indexes
// only incidents not already present and returns the number added.
func (s *Store) IndexResolvedIncidents(ctx context.Context, limit int) (int, error) {
	rows, err := s.pg.Query(ctx, `SELECT i.id, i.vehicle_id, i.kind, i.severity, i.summary, i.detected_at,
			i.resolved_at, i.evidence::text
		FROM incidents i
		WHERE i.status='resolved' AND NOT EXISTS (SELECT 1 FROM kb_chunks c WHERE c.id = 'kb:incident/' || i.id || '#0')
		ORDER BY i.resolved_at DESC LIMIT $1`, limit)
	if err != nil {
		return 0, err
	}
	var chunks []Chunk
	for rows.Next() {
		var id, veh, kind, summary, evidence string
		var sev int16
		var det, res any
		if err := rows.Scan(&id, &veh, &kind, &sev, &summary, &det, &res, &evidence); err != nil {
			rows.Close()
			return 0, err
		}
		src := "incident/" + id
		chunks = append(chunks, Chunk{ID: "kb:" + src + "#0", Source: src, Kind: "incident",
			Title: fmt.Sprintf("Resolved incident %s on %s", kind, veh),
			Content: fmt.Sprintf("Resolved incident %s on %s: %s (kind %s, severity %d). Evidence: %s",
				id, veh, summary, kind, sev, evidence)})
	}
	rows.Close()
	if len(chunks) == 0 {
		return 0, nil
	}
	return len(chunks), s.Upsert(ctx, chunks)
}
