---
status: "accepted"
date: 2026-11-17
decision-makers: ["Platform architect", "Books lead"]
consulted: ["Sales lead", "Shield lead", "Pulse lead"]
informed: ["All engineers", "Finance advisors"]
tags: [books, ledger, data-integrity]
---

# ADR-0008: Immutable double-entry ledger; corrections by reversal; balance enforced in the database by a deferred constraint trigger

## Context and Problem Statement

owletly books is the financial system of record (PRD Module A: multi-company, multi-currency double-entry
ledger, VAT, reconciliation). Other modules post to it through `contracts.Ledger.Post` and
`contracts.Invoicing` (contract §7): invoices at dispatch, COGS, COD collections via couriers, courier
settlements net of fees, refusals (stock return + reversal + return-fee expense), advance fees, ad
spend. Pulse's "net realized profit" is only as trustworthy as these postings. How do we guarantee
that the ledger is always balanced, tamper-evident and auditable — even if a module has a bug?

## Decision Drivers

* Σ debits = Σ credits for every journal entry, per currency — always, not "usually".
* Posted history must never change (audit, tax inspection, trust in Pulse numbers).
* Errors happen; there must be a clean, auditable correction path.
* Postings arrive from several modules concurrently; enforcement must not rely on each caller.
* Performance: balance checks must not require scanning the ledger.

## Considered Options

* Immutable entries + lines; DB-enforced balance via **DEFERRABLE INITIALLY DEFERRED constraint trigger**; corrections only by reversal entries
* Application-level validation only (Go checks balance before insert)
* Mutable entries with an audit trail (edit in place, log diffs)
* Event-sourced ledger (append-only events, balances as projections) or an external ledger service (e.g. TigerBeetle)

## Decision Outcome

Chosen option: **immutable entries, DB-enforced balance by a deferred constraint trigger, corrections by
reversal**, because it makes an unbalanced or edited ledger impossible to commit regardless of which
module (or operator) attempts it, while staying in our single Postgres (ADR-0003).

Mechanics (books module implements; names indicative):

* `books.journal_entries(id, tenant_id, company_id, entry_date, posted_at, source_module, source_ref,
  memo, reverses_entry_id null, reversed_by_entry_id null, …)` and
  `books.journal_lines(id, tenant_id, entry_id, account_id, debit_minor ≥ 0, credit_minor ≥ 0,
  currency, …)` with `CHECK ((debit_minor = 0) <> (credit_minor = 0))` (exactly one side non-zero).
* `CREATE CONSTRAINT TRIGGER journal_balanced AFTER INSERT OR UPDATE OR DELETE ON books.journal_lines
  DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION books.assert_entry_balanced()` — at
  commit, for the affected `entry_id`, asserts `sum(debit_minor) = sum(credit_minor)` grouped by
  currency and at least two lines; otherwise raises and the whole transaction rolls back.
  (Deferred so that lines of one entry can be inserted one by one inside the transaction.)
* Immutability: `BEFORE UPDATE OR DELETE` triggers on entries and lines raise an exception (the only
  permitted update is setting `reversed_by_entry_id` once, enforced by the trigger), and the runtime
  role has no `UPDATE`/`DELETE` grant on lines.
* Correction = new entry with every line's debit/credit swapped, `reverses_entry_id` set, dated in an
  open period; then (optionally) a corrected entry. Reversing twice is rejected.
* Idempotency: `unique (tenant_id, source_module, source_ref)` so a redelivered event (ADR-0005)
  cannot double-post.
* Closed periods: postings with `entry_date` inside a closed period are rejected (trigger/check);
  corrections are posted in the current open period.

Worked postings for quote-to-cash and refusals: `kb/architecture/overview.md` §6.3.

### Consequences

* Good, because the invariant is enforced at commit by the database for every writer — module code,
  migrations, ops scripts.
* Good, because the audit trail is the ledger itself; nothing is ever lost.
* Good, because idempotent posting keys make event-driven posting safe.
* Bad, because a mistaken entry stays visible forever (by design) and corrections double the row count.
* Bad, because the deferred trigger costs one aggregate query per touched entry at commit (indexed by
  `entry_id`, small entries — negligible in practice).
* Neutral, because account balances are computed (`sum` over lines) with a materialised or
  incrementally-maintained balance table owned by books for reporting performance.

### Confirmation

* Books integration tests: (1) an unbalanced entry fails at commit with a clear error; (2) a balanced
  multi-line entry inserted line by line commits; (3) `UPDATE`/`DELETE` of a posted line fails;
  (4) reversal produces a net-zero pair and a second reversal fails; (5) duplicate
  `(source_module, source_ref)` is rejected; (6) per-currency balance (a BDT/USD mix balanced only in
  total is rejected).
* Ops health check (`books` `HealthChecker`): nightly job verifies global trial balance = 0 per tenant
  and currency; any non-zero → SEV1 incident "ledger imbalance" (kb/logbook/incidents/README.md).
* Review checklist: modules post only through `contracts.Ledger`, never by writing `books.*`.

## Pros and Cons of the Options

### Immutable + deferred constraint trigger + reversal

* Good, because enforcement independent of callers; standard accounting practice (reversing entries).
* Bad, because more rows; requires care with period closing.

### Application-level validation only

* Good, because simple to write.
* Bad, because any other writer (bug, script, future module) can commit an unbalanced entry.

### Mutable entries + audit trail

* Good, because "fixing a typo" is easy.
* Bad, because history can be rewritten; auditors and Pulse lose trust; diff logs can drift from data.

### Event-sourced ledger / external ledger service (TigerBeetle)

* Good, because extremely high throughput and strong guarantees (TigerBeetle).
* Bad, because a second system of record, no SQL joins with business data, new infrastructure; our
  volume does not justify it. Revisit for a payments/wallet product.

## More Information

* Contract §1 (books scope), §7 (`contracts.Ledger`, `contracts.Invoicing`).
* Ledger flows: `kb/architecture/overview.md` §6.3. Money: ADR-0007.
* Related bugs: BUG-0006 (no order lines → no COGS) is fixed in design together with this ADR.
* Decision log: D-009.
