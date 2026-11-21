CREATE EXTENSION IF NOT EXISTS vector;

-- Knowledge base for retrieval-augmented generation: operational runbooks and
-- historical incident write-ups, chunked and embedded.
CREATE TABLE kb_chunks (
    id         TEXT PRIMARY KEY,             -- stable: "<source>#<chunk>"; re-indexing is idempotent
    source     TEXT NOT NULL,
    kind       TEXT NOT NULL CHECK (kind IN ('runbook','postmortem','incident')),
    title      TEXT NOT NULL,
    content    TEXT NOT NULL,
    embedding  vector(384) NOT NULL,
    tsv        tsvector GENERATED ALWAYS AS (to_tsvector('english', title || ' ' || content)) STORED,
    indexed_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX kb_chunks_embedding_idx ON kb_chunks USING hnsw (embedding vector_cosine_ops);
CREATE INDEX kb_chunks_tsv_idx ON kb_chunks USING gin (tsv);
CREATE INDEX kb_chunks_kind_idx ON kb_chunks (kind);
