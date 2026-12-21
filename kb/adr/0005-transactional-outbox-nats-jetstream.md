---
status: "accepted"
date: 2026-11-17
decision-makers: ["Platform architect"]
consulted: ["Module leads"]
informed: ["All engineers", "Ops"]
supersedes: ["PRD v1 'Core Event Bus (NATS / Redis)'"]
tags: [events, messaging, reliability]
---

# ADR-0005: Transactional outbox + NATS JetStream, idempotent consumers (inbox), in-process fallback

## Context and Problem Statement

Modules communicate asynchronously (contract §6): `sales.order.delivered` must update the ledger
(books), the network reputation ledger (shield), profit (pulse) and contact stats (crm). PRD v1 named
"NATS / Redis" as the bus without specifying delivery guarantees. The classic failure is the
**dual write**: a service commits its DB transaction and then publishes to the broker; if the process
crashes in between, the event is lost (or, publishing first, an event announces a change that was
rolled back). How do we publish domain events reliably, consume them exactly-once *in effect*, and
still run on a laptop without a broker?

## Decision Drivers

* No lost events and no phantom events: publication must be atomic with the business change.
* At-least-once delivery is acceptable if consumers are idempotent.
* Durable, replayable streams for recovery and for new consumers (ops "replay" — contract §11).
* Ordering per aggregate is desirable (order events for one order), global ordering is not required.
* Dev/test must work with zero extra infrastructure (`OWLETLY_NATS_URL` empty).
* Operability: lag, failures and dead letters visible in the ops console.

## Considered Options

* Transactional outbox in Postgres + relay to **NATS JetStream**, inbox table for idempotent consumers, in-process dispatcher fallback
* Publish directly to NATS after commit (no outbox)
* Kafka (or Redpanda) with Debezium CDC on the outbox
* Redis Streams
* Postgres-only (outbox table polled by consumers, LISTEN/NOTIFY)

## Decision Outcome

Chosen option: **Transactional outbox + NATS JetStream with inbox-based idempotent consumers and an
in-process fallback**, because it eliminates dual writes using the database we already have, gives
durable replayable streams with low operational weight, and degrades gracefully to a single-process
mode for dev and tests.

Mechanics (binding names in contract §6):

1. Producers call `Bus.PublishTx(ctx, tx, evt)` inside the business transaction; it inserts the
   envelope into `platform.outbox`. Nothing else may publish.
2. The **relay** (worker role) claims unpublished rows in `occurred_at, id` order using
   `FOR UPDATE SKIP LOCKED`, publishes each to subject `owletly.<type>` on stream `OWLETLY` (subjects `owletly.>`)
   with header `Nats-Msg-Id = <event id>` so JetStream de-duplicates re-sends within its duplicate
   window, then sets `published_at`. Failures increment `attempts`, store `last_error`, back off.
3. Each subscription is a JetStream **durable consumer** named `<module>__<handler>` with explicit ack.
   The handler runs inside a DB transaction that first inserts `(consumer, event_id)` into
   `platform.inbox`; a unique violation means "already processed" → ack and skip. Side effects and the
   inbox row commit together (effectively-once processing for DB effects).
4. Handlers that call external systems must themselves be idempotent (idempotency keys towards
   couriers/wallets) or enqueue a job (ADR-0006) inside the same transaction.
5. **Fallback:** when `OWLETLY_NATS_URL` is empty, the relay dispatches rows in-process to registered
   subscribers (same inbox semantics). Tests use this mode for determinism.
6. Poison messages: after `max_deliver` attempts the consumer stops redelivering, the event is recorded
   as a dead letter (visible in ops `GET outbox` / `GET events/recent`) and an alert fires. Replay is
   `POST /ops/v1/outbox/replay` (re-publishes selected events; inbox makes it safe).

### Consequences

* Good, because a committed business change always has its event; a rolled-back change never does.
* Good, because replay is safe by construction (inbox), enabling recovery runbooks
  (`kb/runbooks/outbox-and-events.md`).
* Good, because JetStream is a single small binary with clustering; far lighter than Kafka.
* Bad, because events are delivered at-least-once and may arrive out of order across aggregates;
  consumers must tolerate both (check aggregate `version`/status before applying).
* Bad, because the outbox table is hot; it needs a retention job (delete published rows older than N
  days after archiving) and an index on `(published_at) where published_at is null`.
* Bad, because end-to-end latency includes relay polling (target < 1 s p95; LISTEN/NOTIFY wake-up may
  be added by the platform team).

### Confirmation

* Platform tests: (a) rollback after `PublishTx` leaves no outbox row; (b) relay crash between publish
  and `published_at` update results in a duplicate publish that the consumer inbox ignores;
  (c) the same event delivered twice produces one side effect.
* Lint/review: no direct `nats.Publish` / `js.Publish` outside `internal/platform/events` and the relay.
* Ops metrics: `owletly_outbox_lag_seconds`, `owletly_outbox_unpublished_total`, consumer redeliveries; alert
  when lag > 60 s for 5 min (runbook: outbox-and-events.md).
* Every published type appears in its module's `Manifest.Publishes` and in
  `kb/architecture/event-catalog.md` (startup check logs a warning for undeclared types; review).

## Pros and Cons of the Options

### Outbox + NATS JetStream + inbox

* Good, because atomic publish, durable streams, replay, light ops footprint.
* Good, because the same code path works without NATS (in-process).
* Bad, because two moving parts (relay + broker) and an extra table write per event.

### Direct publish after commit

* Good, because simplest and lowest latency.
* Bad, because crash between commit and publish loses events — unacceptable for ledger/reputation updates.

### Kafka/Redpanda + Debezium CDC

* Good, because massive throughput, log compaction, mature ecosystem.
* Bad, because heavy to operate (and to run on a laptop), CDC adds another component; our volumes do not need it.

### Redis Streams

* Good, because already in the stack.
* Bad, because Redis is a cache in our design (may be absent: in-memory fallback); persistence and
  consumer-group semantics weaker than JetStream for audit-grade events.

### Postgres-only (poll/LISTEN-NOTIFY)

* Good, because no broker at all.
* Bad, because fan-out, per-consumer cursors and replay must be built by hand; polling load grows with
  consumers. (We keep it as the fallback mode instead.)

## More Information

* Contract §3 (NATS), §6 (envelope, naming, durable names), §11 (ops outbox endpoints).
* Event catalog: `kb/architecture/event-catalog.md`. Runbook: `kb/runbooks/outbox-and-events.md`.
* Decision log: D-006, D-028.
