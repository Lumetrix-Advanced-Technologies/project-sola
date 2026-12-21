# Runbook — Outbox, events and dead letters

> Status: **Living** · Owner: Platform · Created 2026-11-18 · Design: [ADR-0005](../adr/0005-transactional-outbox-nats-jetstream.md),
> contract §6, D-028, D-061 · Catalogue: [`../architecture/event-catalog.md`](../architecture/event-catalog.md)
> Implementation: `services/core/internal/platform/events` (`OutboxBus`, `Relay`)

Contents: 1 The pipeline in one minute · 2 Health and alerts · 3 Diagnosing a stuck outbox · 4 Dead letters ·
5 Replay · 6 Retention · 7 NATS operations · 8 In-process mode · 9 Kill switches and events · 10 FAQ

---

## 1. The pipeline in one minute

```mermaid
flowchart LR
    tx["business tx in module"] -->|"Bus.PublishTx"| ob[("platform.outbox")]
    ob -->|"relay claim batch, FOR UPDATE SKIP LOCKED"| rel["Relay (worker role)"]
    rel -->|"NATS mode: publish owletly.type, Nats-Msg-Id = event id"| js[["JetStream stream OWLETLY"]]
    rel -.->|"in-process mode"| h["handlers"]
    js -->|"durable consumer module__handler"| h
    h -->|"record result"| ib[("platform.inbox")]
    h -->|"fails max attempts"| dl["dead letter: inbox status = dead"]
```

1. A module writes the event to `platform.outbox` **in its own transaction** (all or nothing with the business change).
2. The relay (running in `worker`/`all` roles) claims due rows in batches, publishes them to JetStream stream `OWLETLY`
   (subject `owletly.<type>`, `Nats-Msg-Id` = event id so the broker de-duplicates), and sets `published_at`.
   A failed publish keeps the row pending with `attempts+1`, `last_error` and exponential backoff.
3. Each subscription is a durable consumer `<module>__<handler>`. The handler wrapper checks
   `platform.inbox(consumer, event_id)`; a processed event is skipped (idempotency). A failing handler is retried up
   to `MaxAttempts` (default 8) and then **dead-lettered**: `inbox.status = 'dead'` with `last_error`.
4. Delivery is **at-least-once with no global ordering**; handlers must be idempotent and commutative.

Defaults (`events.RelayOptions`): batch 100 rows, idle poll 1 s (also woken by `pg_notify('owletly_outbox')`), claim lease 60 s,
backoff 2 s doubling to a 10 min cap, JetStream stream retention 7 days.

## 2. Health and alerts

Ops console → **Outbox** (`GET /ops/v1/outbox`) shows:

| Field | Meaning | Healthy |
|---|---|---|
| `mode` | `nats` or `inprocess` | `nats` in staging/prod |
| `pending` | rows not yet published | small, drains continuously |
| `retrying` | pending rows that failed at least once | 0 |
| `oldest_pending_seconds` | age of the oldest unpublished row = **relay lag** | p95 ≤ 2 s |
| `published_last_hour` | throughput | > 0 when there is traffic |
| `dead_letters` | inbox rows with `status='dead'` | 0 |
| `last_errors[]` | up to 20 failing rows: `id, type, attempts, last_error, next_attempt_at` | empty |
| `consumers[]` | registered durable consumers | one per subscription |

Targets and alerts (D-061; SLO owner PRD v2 §8.1):

| Signal | Warn | Page (SEV2) |
|---|---|---|
| Relay lag (`oldest_pending_seconds`) | > 30 s | > 60 s for 5 min |
| Dead letters | ≥ 1 new in 15 min | rising for 30 min, or any in `books`/`shield` consumers (money, risk) |
| `retrying` | > 0 for 5 min | with lag above |
| JetStream consumer pending (NATS monitoring) | growing for 10 min | growing for 30 min |

SQL equivalents (read-only, any role that can read `platform`):

```sql
-- relay lag and backlog
SELECT count(*) AS pending, count(*) FILTER (WHERE attempts > 0) AS retrying,
       extract(epoch FROM now() - min(created_at)) AS oldest_s
FROM platform.outbox WHERE published_at IS NULL;

-- failing rows
SELECT id, type, attempts, last_error, next_attempt_at
FROM platform.outbox WHERE published_at IS NULL AND attempts > 0
ORDER BY next_attempt_at LIMIT 20;

-- dead letters
SELECT consumer, event_id, event_type, tenant_id, attempts, last_error, processed_at
FROM platform.inbox WHERE status = 'dead' ORDER BY processed_at DESC LIMIT 50;
```

## 3. Diagnosing a stuck outbox

`pending` rising and `published_last_hour` flat:

| # | Check | If yes → |
|---|---|---|
| 1 | Is any **worker** (`--role=worker` or `all`) running? Metrics/`GET /ops/v1/system`; the api role alone never relays | Start/scale workers |
| 2 | Is `mode = nats` and NATS reachable? `curl localhost:58222/healthz` (dev) / the managed monitoring endpoint; `last_error` mentions `connection refused`, `no responders`, `timeout` | Restore NATS; rows retry automatically (backoff ≤ 10 min). If NATS will be down long, set `OWLETLY_NATS_URL=` empty on the **workers** to fall back to in-process dispatch (§8) — only after reading the caveats |
| 3 | Do `last_error`s name a **stream** problem (`stream not found`, `maximum bytes exceeded`)? | The relay recreates/updates stream `OWLETLY` on start; restart a worker; if storage is full, free space or raise limits (consumers lag, not the outbox) |
| 4 | Is the DB the bottleneck (long locks on `platform.outbox`, `pg_stat_activity` waiting)? | Cancel the blocker; check for a long transaction holding the claim lease (60 s) |
| 5 | One event type repeating the same `last_error` with growing `attempts`? | A bad payload for the relay is rare (the relay does not parse `data`); look at the error text — usually publish size limit or auth |
| 6 | All workers crashed on start? | Read logs (`log/slog` JSON, field `err`); common causes: DB role/grants (BUG-0015 class), config validation |

Pending rows are never lost; the worst case is delay. After recovery the relay drains the backlog in batches.

## 4. Dead letters

A dead letter means **a consumer handler failed `MaxAttempts` times for one event**. The event is still in the
outbox row and JetStream; other consumers are unaffected.

1. **Find it:** ops console → Outbox → Dead letters (backed by `Relay.DeadLetters`), or the SQL in §2.
2. **Classify the cause** from `last_error`:

| Cause | Examples | Action |
|---|---|---|
| **Code bug** in the handler | nil pointer, wrong assumption about payload | Fix, deploy, then **replay** (§5). Log a bug in [`../logbook/bugs.md`](../logbook/bugs.md) |
| **Transient dependency** | provider/DB timeout after all attempts | Confirm the dependency is healthy, replay |
| **Data precondition missing** | event arrived before the entity (ordering), referenced contact deleted | Often self-heals on replay; if the entity will never exist, **skip** (§5) with a recorded reason |
| **Poison event** | payload violates the catalog, cannot ever be handled | Skip with a note; fix the producer; add a bug entry |
| **Business rejection** | books `posting.rejected` (closed period, unbalanced) | Not an infrastructure problem: fix the data/period, then replay; ledger corrections are reversals |

3. Money and risk consumers (`books__*`, `shield__*`) with dead letters are a **SEV2 page** (stale ledger / unassessed orders).

## 5. Replay

**Replay dead letters** (safe by design): the ops action `POST /ops/v1/outbox/replay` (body: `consumer` and/or
`event_id`; omit both to replay all) — implemented by `Relay.Replay`:

* deletes the matching **dead** inbox rows;
* resets the outbox rows (`published_at = NULL`, `attempts = 0`, `next_attempt_at = now`) so they are relayed again;
* consumers that already **processed** the event skip it through their inbox rows, so only the failed consumer acts;
* returns the number of events re-queued; `404` when no dead letters match.

Procedure: (1) fix the cause and deploy; (2) replay **one** event first (`event_id`) and watch it succeed;
(3) replay the rest by consumer; (4) verify the business effect (e.g. the invoice exists); (5) note it on the incident.

**Deliberately skipping** a dead letter (poison event): after recording the reason in the incident/bug, delete only
that dead row — `DELETE FROM platform.inbox WHERE consumer = $1 AND event_id = $2 AND status = 'dead';` — and add an
audit note. Do this in a break-glass session; never bulk-delete dead letters.

**What replay does not do:** it only re-delivers *dead* letters. To rebuild a projection from history (for example
`pulse` profit tables), either use the owning module's rebuild action (projections are rebuildable by design,
data-model §4.10) or, within the 7-day JetStream window, recreate the durable consumer from the start **and** clear
that consumer's processed inbox rows first (`DELETE FROM platform.inbox WHERE consumer = '<module>__<handler>'
AND status = 'processed'`) — otherwise the inbox will skip everything. Handlers must tolerate the re-run; ask the
module owner first.

## 6. Retention

| Data | Retention | How |
|---|---|---|
| `platform.outbox` published rows | 7 days | `Relay.Prune(olderThan)` (to be run by a scheduled retention job; confirm it is registered) deletes published outbox rows and processed inbox rows older than the cutoff; **never** deletes rows that still have a dead inbox entry |
| `platform.inbox` processed rows | 30 days (data-model §6; must exceed the JetStream replay/duplicate window) | same prune with the larger cutoff; if one cutoff is used it must be the larger value |
| Dead letters | until replayed or skipped | alert on age > 7 days |
| JetStream stream `OWLETLY` | 7 days (`StreamMaxAge`) | broker setting |

## 7. NATS operations

```bash
curl -s localhost:58222/healthz                          # server health
curl -s 'localhost:58222/jsz?streams=true&consumers=true' | head -c 2000   # stream + consumer lag (dev)
nats stream info OWLETLY                                    # with the nats CLI
nats consumer ls OWLETLY                                    # one per <module>__<handler>
```

* A consumer with growing **pending** and no handler errors = slow handler or paused consumer (kill switch).
* Production runs a 3-node JetStream cluster with R3 file storage (overview.md §7.2). Losing one node is not an
  incident; losing quorum is SEV2 (events queue in the outbox meanwhile — no loss).
* Do not delete stream `OWLETLY` casually: rows already marked `published_at` will not be re-sent. If it is ever
  recreated, reset affected outbox rows deliberately (SQL, reviewed) and rely on inbox idempotency.

## 8. In-process mode

With `OWLETLY_NATS_URL` empty the relay calls handlers directly with the same inbox, retry and dead-letter semantics
(`mode = inprocess`). Use it for dev/tests. In production it is an emergency fallback only: delivery happens inside
the worker process, so a worker crash mid-batch re-delivers (safe, idempotent) and there is no cross-process
fan-out — every consumer must live in the workers that run the relay.

## 9. Kill switches and events

While a module is killed its consumers pause: its events remain in JetStream/outbox and drain on release
([`kill-switch.md`](kill-switch.md), D-059). After release expect a burst; watch lag and dead letters for 15 minutes.

## 10. FAQ

| Question | Answer |
|---|---|
| Can an event be lost? | Not once committed: it is in the outbox transaction. A consumer failure ends in a dead letter, not silence |
| Can an event be delivered twice? | Yes (at-least-once). Inbox and effect-level unique keys make handlers safe |
| Why was event B handled before A? | No global ordering; retries reorder. Handlers check current state and `occurred_at`/`version` |
| Can I publish from a handler? | Yes, inside the handler's transaction with `Bus.PublishTx`; `causation_id` links the chain |
| An event's payload was wrong. Can I edit the outbox row? | No. Publish a corrective event or reverse the effect; the outbox is a log |
| How do I see recent events? | Ops → Events (`GET /ops/v1/events/recent`, ring buffer of the last 500, filter by type prefix/tenant) |
