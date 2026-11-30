# ADR 0006: Deterministic hash embeddings with hybrid retrieval

**Status:** accepted, with a known limitation

## Context
The platform has to run from a single command with no external services
required, and tests must be reproducible. A hosted embedding model would add a
network dependency and a key.

## Decision
Use a deterministic embedder: signed feature hashing of stemmed unigrams and
bigrams (sublinear term frequency) into 384 dimensions, L2-normalised. Store vectors in pgvector (`hnsw`,
cosine) beside a `tsvector` column, and fuse both rankings with reciprocal rank
fusion (k=60). The embedder is behind an interface so a model can replace it.

## Consequences
* Retrieval needs no network and gives identical results across runs.
* The embedder is lexical: it matches shared (stemmed) words and word pairs, not meaning.
  A query that shares no vocabulary with a document will not find it.
* On the 30-query retrieval set (`eval/results/retrieval.json`): recall@1 is 0.73
  for text-only, 0.83 for vector-only and 0.90 for hybrid; recall@3 is 1.0 for hybrid.
  **The queries were written by the same author as the corpus, with knowledge of it,
  so these numbers overstate performance on real, unseen questions.**
* Swapping in a real embedding model is a one-file change and the right next step.
