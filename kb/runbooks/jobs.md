# Runbook — Background jobs

> Status: **Living** · Owner: Platform · Created 2026-11-18 · Design: [ADR-0006](../adr/0006-postgres-skip-locked-job-queue.md), D-007
> Implementation: `services/core/internal/platform/jobs` · table `platform.jobs`

Contents: 1 Model · 2 Health and alerts · 3 Operating on jobs · 4 Failure patterns · 5 Scaling · 6 Retention ·
7 Writing a job · 8 FAQ

---

## 1. Model

Jobs are rows in `platform.jobs` claimed by workers with `SELECT … FOR UPDATE SKIP LOCKED`. A module enqueues
**inside its business transaction** (`Jobs.EnqueueTx`), so the job exists if and only if the change committed.

| Aspect | Behaviour |
|---|---|
| Statuses | `pending` → `running` → `done` \| `failed` (will retry) \| `dead` (exhausted or permanent) |
| Kinds | `<module>.<verb_noun>`, registered by the module in `Init` with `Jobs.Register(kind, handler, opts…)`. A worker only claims kinds registered in **its** process |
| Delivery | **At-least-once.** Handlers must be idempotent; use provider idempotency keys for every external call |
| Retries | Exponential backoff `base·2^(attempt−1)`, default 2 s … 1 h cap; `jobs.RetryAfter(err, d)` chooses the delay; `jobs.Permanent(err)` dead-letters immediately |
| Attempts | `max_attempts` default 10 (per kind via `WithMaxAttempts`); after the last failure → `dead` |
| Timeout | default 5 min per attempt (`WithTimeout`); the handler context is cancelled at the deadline |
| Lease | A `running` job whose `locked_at` is older than the lease (15 min) is considered orphaned (crashed worker) and returned to `failed` by `ReapStale` |
| Uniqueness | `unique_key` dedupes while a job with that key is `pending`/`running`/`failed`; enqueue returns the existing id and **drops the request**, also while that job is `running` (it may already have read its input). With `Coalesce: true` the request is merged instead: a pending/failed job takes the new payload (`MergePayload`: key by key) and the earlier `run_at`; a running job runs exactly once more after it ends (BUG-0120) |
| Periodic | `Jobs.Every(kind, interval)`: exactly **one** active occurrence per kind across all workers; the next is scheduled when one finishes — even if it died. `EnsureSchedules` (re)creates missing ones at start |
| Scheduling | `run_at` in the future = delayed job (e.g. `live.lock_expiry` at the lock's expiry) |
| Concurrency | `OWLETLY_WORKER_CONCURRENCY` (default 8, range 1–256) per worker process |

## 2. Health and alerts

Ops console → **Jobs** (`GET /ops/v1/jobs`: per-kind counts, oldest pending, recent failures).

| Signal | Target | Warn | Page |
|---|---|---|---|
| Job pickup latency (`now − run_at` for pending) p95 | ≤ 5 s (SLO, overview.md §9) | > 30 s for 10 min | > 5 min for 10 min (SEV2) |
| `dead` jobs | 0 new | ≥ 1 new in a money/risk kind (`books.*`, `shield.*`) | rising |
| `failed` (retrying) count | low | > 50 for 15 min | outage of a provider (see incident matrix) |
| `running` older than timeout + lease | 0 | any | – |
| Periodic job missing | each registered `Every` kind has a pending/running row | missing > 2 intervals | – |

SQL (read-only):

```sql
-- queue depth by kind and status
SELECT kind, status, count(*), min(run_at) AS oldest_run_at
FROM platform.jobs WHERE status IN ('pending','running','failed')
GROUP BY kind, status ORDER BY kind, status;

-- pickup lag: pending jobs that are already due
SELECT kind, count(*) AS due, extract(epoch FROM now() - min(run_at)) AS oldest_due_s
FROM platform.jobs WHERE status = 'pending' AND run_at <= now() GROUP BY kind ORDER BY oldest_due_s DESC;

-- dead jobs
SELECT id, kind, tenant_id, attempts, last_error, finished_at
FROM platform.jobs WHERE status = 'dead' ORDER BY finished_at DESC LIMIT 50;

-- stuck running jobs (crashed worker / hung handler)
SELECT id, kind, locked_by, locked_at, attempts FROM platform.jobs
WHERE status = 'running' AND locked_at < now() - interval '15 minutes';
```

## 3. Operating on jobs

| Action | Console / API | Semantics |
|---|---|---|
| Inspect | `GET /ops/v1/jobs`, row detail | payload is shown to platform admins only; payloads carry ids, not PII |
| **Retry** | `POST /ops/v1/jobs/{id}/retry` | only `failed`/`dead` → `pending`, `attempts = 0`, runs now. `409 job_not_retryable` otherwise; `409 job_duplicate_active` if another job with the same `unique_key` is active |
| **Cancel** | ops action | only `pending`/`failed` → `dead` with `last_error = "cancelled: <reason>"` |
| Reap stale | automatic (`ReapStale`); can be run from the CLI (`owletly jobs …`; confirm with `--help`) | `running` older than the lease → `failed`, retried with backoff |
| Pause a module's jobs | kill switch ([`kill-switch.md`](kill-switch.md)) | workers skip that module's kinds; jobs wait as `pending` |

Always note retries and cancellations on the incident; ops actions are audited (`platform.audit_log`).

## 4. Failure patterns

| Symptom | Likely cause | Fix |
|---|---|---|
| Many `failed` jobs of one kind with the same error | provider outage or credential expiry (courier, wallet, telephony, Meta) | check the provider; jobs retry automatically; fix credentials in tenant settings; if the outage is long, communicate (incident matrix) |
| `dead` jobs after a deploy | handler bug, payload shape changed (job payloads outlive deploys) | fix forward; handlers must read old payload shapes; retry the dead jobs |
| Jobs run twice | at-least-once (retry after timeout, lease reaped a slow worker) | handlers idempotent; call providers with idempotency keys; shorten work or raise `WithTimeout` |
| Pending jobs pile up while workers are idle | workers do not have the kind registered (module not in that binary), kill switch engaged, DB connection exhaustion | check `owletly modules`, kill switches, pool size |
| Pickup slow while DB is healthy | too few workers / `OWLETLY_WORKER_CONCURRENCY` low, one slow kind occupying slots | scale workers; give heavy kinds their own pool (§5) |
| Thundering herd after provider recovery | thousands of retries due at once | backoff jitter is not guaranteed; throttle in the handler or temporarily lower concurrency |
| Duplicate periodic occurrences | should not happen (one active per kind) | report as a bug with the rows |
| `live.lock_expiry` late | worker down at the expiry time; stock stays reserved | restart workers; the job fires when due and releases the reservation; check checkout link `expires_at` (links expire independently) |
| `pulse.rezone` pending or failed for a workspace | the workspace's zone differs from the one its stored pulse days are counted in (migration 0005 queued it for every workspace outside Asia/Dhaka; ops corrected a zone); a failure is a DB problem or a deadlock with a concurrent order event (retried) | let it retry; it is idempotent (every day is recomputed from the stored timestamps) and runs once more 11 min later as `pulse.rezone:<tenant>:sweep`. Until it finishes that workspace's profit figures mix the old and the new days ([pulse.md](../architecture/modules/pulse.md) §9, BUG-1043) |

## 5. Scaling

* Horizontal: run more `worker` replicas; `SKIP LOCKED` makes claims contention-free. Each worker uses up to
  `OWLETLY_WORKER_CONCURRENCY` DB connections for claims plus whatever handlers use — size the pgxpool accordingly
  (overview.md §8).
* Split pools by kind if one module dominates (for example `closer.*` during a live sale): run dedicated workers that
  register only some modules, or lower the dominant kind's concurrency.
* The partial index `jobs_due_idx` on `run_at` (pending/failed rows only) keeps claims cheap; retention keeps the table small (§6).

## 6. Retention

| Rows | Keep | Mechanism |
|---|---|---|
| `done` | 7 days | retention job |
| `dead` | 30 days **after review** | alert on dead jobs older than 7 days (someone must triage) |
| `pending`/`failed`/`running` | until finished | – |

## 7. Writing a job

```go
// in Init:
d.Jobs.Register("shield.place_voice_call", m.placeCall,
    jobs.WithTimeout(30*time.Second), jobs.WithMaxAttempts(5))
d.Jobs.Every("stock.expire_reservations", time.Minute)

// in the business transaction (atomic with the change):
_, err := d.Jobs.EnqueueTx(ctx, tx, jobs.Job{
    Kind: "shield.place_voice_call", TenantID: &tid,
    Payload:   jobs.MustJSON(callInput{VerificationID: vid, Attempt: 1}),
    UniqueKey: "voice:" + vid.String() + ":1",
    RunAt:     nextAllowedCallTime,                 // quiet hours handled by the caller
})
```

Rules: payload = ids and parameters, **no PII and no secrets**; `UniqueKey` whenever the same work could be
enqueued twice, plus `Coalesce: true` when the job reads an entity's current state and is re-enqueued because that
entity changed (`stock.embed_product`, connect's sync): otherwise a change made while the job runs is lost; return
`jobs.Permanent(err)` for errors retrying cannot fix (validation, 4xx from a provider);
return `jobs.RetryAfter(err, d)` for provider rate limits; log with `tenant_id` and `job_id`; test with the
`RunDue` helper and a duplicate execution.

## 8. FAQ

| Question | Answer |
|---|---|
| Job or event? | A job is a *command* with a retry policy ("book this parcel"); an event is a *fact* ("order dispatched"). Consumers of events often enqueue jobs for their side effects |
| Can a job be enqueued outside a transaction? | `Enqueue` exists for non-transactional cases (CLI, schedulers); business code uses `EnqueueTx` |
| Order of execution? | By `run_at`, then claim order; no strict FIFO across workers — design for any order |
| Where are failures logged? | `last_error` on the row and a structured log line with `job_id`, `kind`, `attempt` |
