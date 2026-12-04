---
status: "accepted"
date: 2026-11-17
decision-makers: ["Platform architect", "AI lead"]
consulted: ["Stock lead", "Closer lead"]
informed: ["All engineers"]
supersedes: ["PRD v1 §System Architecture C (separate Vector DB)"]
tags: [data, ai, postgres]
---

# ADR-0004: Store embeddings in PostgreSQL with pgvector instead of a separate vector database

## Context and Problem Statement

PRD v1 lists a separate "Vector DB (Embeddings)" for the RAG catalog engine (SKU text and image
similarity). Owletly's retrieval needs are tenant-scoped (a merchant's catalog, policies, FAQs and
conversation snippets), modest in size (typically 10²–10⁵ vectors per tenant), and must respect the
same tenant isolation and transactional updates as the catalog rows they describe. Where do we store
and query embeddings?

## Decision Drivers

* Tenant isolation for vectors must equal isolation for rows (RLS — ADR-0003).
* Embedding updates should be consistent with product updates (no dual-write drift).
* Minimise moving parts on a 5 GB-RAM dev laptop and in early production.
* Query latency good enough for chat (< 50 ms p95 for top-k over a tenant's catalog).
* Ability to switch embedding models (re-embed) without data loss.

## Considered Options

* pgvector inside the existing PostgreSQL 17 (`pgvector/pgvector:pg17` image)
* Dedicated vector DB (Qdrant / Weaviate / Milvus)
* Managed vector service (Pinecone etc.)
* Redis vector search

## Decision Outcome

Chosen option: **pgvector**, because vectors then live in module-owned, RLS-protected tables next to
their source rows, are updated in the same transaction (or by a job enqueued in it — ADR-0006), and
add no new infrastructure.

Conventions:

* Embedding tables are owned by the module that owns the source data (e.g. `stock.product_embeddings`,
  `closer.knowledge_chunks`) and are tenant tables enrolled in RLS.
* Columns: `embedding vector(384)` (owletly-brain `/v1/embed` returns `dim: 384`), plus
  `embedding_model text not null` and `content_hash text` so stale or cross-model vectors are detectable.
  Vectors from different models are never compared; a model change triggers a re-embed job.
* Index: HNSW with cosine distance (`vector_cosine_ops`) once a table exceeds ~10k rows; exact scan below.
  Queries always filter by tenant (RLS) — for large multi-tenant tables, prefer partial or partitioned
  indexes or post-filter with an increased `ef_search`; measured before GA.
* Embedding generation is asynchronous (job `stock.embed_product`, etc.) calling owletly-brain; the
  deterministic offline fallback embedder (ADR-0011) keeps dev/test working without network.

### Consequences

* Good, because zero extra services; backup, PITR, RLS and migrations cover vectors automatically.
* Good, because hybrid queries (vector similarity + SQL filters on price, stock, season) are one SQL statement.
* Bad, because ANN index + RLS filtering can reduce recall for small tenants inside a huge shared index;
  needs measurement and possibly per-tenant partitioning later.
* Bad, because vector workloads share CPU/IO with OLTP; heavy re-embeds must be rate-limited (job queue).
* Neutral, because a later move to a dedicated vector DB is possible behind a module-owned repository
  interface; vectors are derived data and can be regenerated.

### Confirmation

* RLS coverage test (ADR-0003) includes embedding tables.
* Integration test in stock/closer: tenant B's similarity search never returns tenant A's products.
* Benchmark job (pre-GA): top-10 search over 100k vectors (mixed tenants) p95 < 50 ms on target instance.
* Schema review: every `vector(...)` column has a sibling `embedding_model` column.

## Pros and Cons of the Options

### pgvector

* Good, because transactional consistency, RLS, one engine, SQL filtering.
* Good, because HNSW and IVFFlat indexes, cosine/L2/inner-product operators.
* Bad, because tuning ANN + filters is our job; not built for billions of vectors.

### Dedicated vector DB (Qdrant/Weaviate/Milvus)

* Good, because purpose-built ANN, payload filtering, horizontal scale.
* Bad, because a second source of truth with its own tenancy model to secure and keep in sync.
* Bad, because more RAM on dev machines and another production component to operate.

### Managed vector service

* Good, because no operations.
* Bad, because tenant PII/catalog data leaves our boundary; per-query cost; network latency from Dhaka region.

### Redis vector search

* Good, because very low latency.
* Bad, because memory-bound, persistence semantics weaker than Postgres; Redis is a cache in our design (contract §3).

## More Information

* Contract §3 (pgvector image, `github.com/pgvector/pgvector-go` pre-approved), §9 (`/v1/embed` dim 384).
* AI design: `kb/architecture/ai.md` §5 (retrieval). Decision log: D-005, D-038.
* Revisit when: any tenant exceeds 5M vectors, or p95 similarity latency > 100 ms after index tuning.
