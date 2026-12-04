---
status: "accepted"
date: 2026-11-17
decision-makers: ["Platform architect"]
consulted: ["Shield lead", "Pulse lead"]
informed: ["All engineers", "Ops"]
supersedes: ["PRD v1 §3.B 'task queues (Asynq/Redis)'"]
tags: [jobs, reliability, postgres]
---

# ADR-0006: PostgreSQL `SKIP LOCKED` job queue (`platform.jobs`) instead of Asynq/Redis

## Context and Problem Statement

PRD v1 (§Performance B) specifies Asynq on Redis for asynchronous work: voice-call generation,
courier history queries, ad attribution. Owletly has many such jobs (voice calls, courier bookings,
wallet payment polling, embedding generation, stock-lock expiry, season alerts, ad-spend sync,
reservation TTLs). Most are created as a consequence of a business transaction ("order confirmed →
schedule voice call"). With Redis as the queue, enqueueing is a dual write (DB commit + Redis push)
with the same loss/phantom problem as events (ADR-0005), and Redis becomes a durability-critical
component although the contract treats it as an optional cache. Where do background jobs live?

## Decision Drivers

* Enqueue must be atomic with the business transaction (`EnqueueTx`).
* Jobs must survive restarts and be inspectable/retryable from the ops console (contract §11 `GET jobs`, `POST jobs/{id}/retry`).
* Scheduled jobs (run at T) and recurring jobs (`Every(kind, interval)`) are required.
* Redis must remain optional (in-memory fallback when `OWLETLY_REDIS_URL` is empty).
* Throughput need: hundreds to low thousands of jobs/second at most in the foreseeable future.
* Only pre-approved Go dependencies (contract §3); Asynq is not one.

## Considered Options

* Postgres table `platform.jobs` claimed with `SELECT … FOR UPDATE SKIP LOCKED`
* Asynq (Redis) as in PRD v1
* River (Go, Postgres-backed queue library)
* NATS JetStream work-queue streams
* Temporal (workflow engine)

## Decision Outcome

Chosen option: **Postgres `SKIP LOCKED` queue in `platform.jobs`**, because it gives transactional
enqueue, durability and SQL-level visibility with no new dependency or infrastructure, at throughput
far above our needs.

Mechanics:

* `Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind, TenantID, Payload, RunAt, MaxAttempts, UniqueKey?, Priority?})`
  inserts a row in the caller's transaction. `Register(kind, handler)` binds handlers;
  `Every(kind, interval)` registers recurring jobs (one scheduler leader via advisory lock).
* Workers claim with (illustrative; the platform implementation is authoritative)
  `UPDATE platform.jobs SET status='running', locked_by=$w, locked_at=now(), attempts=attempts+1
   WHERE id IN (SELECT id FROM platform.jobs WHERE status IN ('pending','failed') AND run_at <= now()
                AND kind = ANY($kinds) ORDER BY run_at FOR UPDATE SKIP LOCKED LIMIT $n) RETURNING …`
  — concurrent workers never block each other or double-claim. Status vocabulary (as implemented in
  `platform.jobs`): `pending → running → done | failed (retry scheduled) | dead (exhausted or permanent)`.
* Handlers run with the tenant context (`InTenantTx(job.TenantID)`) when `TenantID` is set.
* Failure → status `failed` with exponential backoff (`run_at = now() + base·2^(attempt−1)`, capped),
  `last_error` recorded; after `max_attempts` (or a handler-declared permanent error) → status `dead`
  (visible in ops, alert on growth). Stale `running` rows whose lease (`locked_at` + timeout) has expired
  are returned to `failed` by a reaper and retried.
* Optional `unique_key` (partial unique index on `pending`/`running`/`failed` jobs) de-duplicates logical jobs
  (e.g. one voice call per order attempt).

### Consequences

* Good, because "order confirmed" and "schedule voice call" commit or roll back together.
* Good, because jobs are queryable with SQL; ops can list, retry, and see dead jobs without extra tools.
* Good, because Redis outage cannot lose work.
* Bad, because polling adds DB load; mitigated by short claim batches, an index on
  `(run_at) where status in ('pending','failed')`, and optional `LISTEN/NOTIFY` wake-ups.
* Bad, because table bloat from high churn needs a retention job (archive/delete `done` rows after N days) and autovacuum tuning.
* Neutral, because if throughput ever exceeds Postgres comfortably (> ~5k jobs/s sustained), a new ADR
  can move specific kinds to JetStream work queues behind the same `jobs.Queue` API.

### Confirmation

* Platform tests: enqueue in a rolled-back tx leaves no job; two workers never run the same job
  (concurrency test with N goroutines); retry/backoff/dead transitions; reaper re-queues stale jobs.
* Dependency check: `go.mod` must not contain `github.com/hibiken/asynq` (review + CI grep).
* Metrics: `owletly_jobs_pending`, `owletly_jobs_running`, `owletly_jobs_dead_total`, job latency histogram per
  kind; alert on dead jobs > 0 for critical kinds (`shield.*`, `books.*`). Runbook: `kb/runbooks/jobs.md`.

## Pros and Cons of the Options

### Postgres SKIP LOCKED

* Good, because transactional enqueue, durability, SQL visibility, zero new infrastructure.
* Bad, because DB load and vacuum care; not suited to very high throughput.

### Asynq (Redis)

* Good, because mature, fast, has a web UI.
* Bad, because dual write with the DB, Redis becomes durability-critical, and it is not a pre-approved dependency.

### River

* Good, because a well-designed Postgres-backed Go queue with transactional enqueue.
* Bad, because a new dependency outside the approved list and its own schema/migrations to integrate
  with our module/tenancy model; our needs are covered by ~400 lines of platform code. Reconsider if
  the in-house queue grows features (workflows, batch unique, etc.).

### NATS JetStream work queues

* Good, because already deployed, high throughput.
* Bad, because enqueue is a dual write again unless routed through the outbox; scheduled jobs and
  SQL inspection are awkward.

### Temporal

* Good, because durable workflows with timers fit voice-call/advance-fee sagas well.
* Bad, because a large new platform to operate; overkill now. Candidate for a future ADR if
  multi-step workflows multiply.

## More Information

* Contract §3 (Jobs row), §11 (ops endpoints). Runbook: `kb/runbooks/jobs.md`.
* Decision log: D-007.
