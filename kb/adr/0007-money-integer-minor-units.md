---
status: "accepted"
date: 2026-11-17
decision-makers: ["Platform architect", "Books lead"]
consulted: ["Sales lead", "Pulse lead"]
informed: ["All engineers"]
tags: [data, money, books]
---

# ADR-0007: Money as integer minor units (`bigint`) + ISO-4217 currency code

## Context and Problem Statement

PRD v1 stores every amount as `NUMERIC(10,2)` with no currency (`products.base_price`,
`orders.total_amount`, `advance_fee_amount` …) — BUG-0007. That caps values at 99,999,999.99, makes
"multi-currency ledger" (PRD Module A) impossible to express, and invites float conversions in
application code (JSON numbers → `float64` in Go/JS). Owletly posts money to an immutable ledger
(ADR-0008), computes VAT, splits courier settlements and converts FX. How do we represent money in the
database, in Go, in JSON and in TypeScript?

## Decision Drivers

* Exactness: no binary floating point anywhere money is stored, summed or compared.
* Every amount must carry its currency (multi-currency, country packs — ADR-0019).
* Simple, fast arithmetic and aggregation in SQL and Go.
* JSON-safe across JavaScript clients (`Number.MAX_SAFE_INTEGER` = 2⁵³−1).
* Explicit, testable rounding rules (VAT, percentages, FX).

## Considered Options

* `bigint` minor units + `char(3)` ISO-4217 currency; Go `money.Amount{Minor int64, Currency string}`; API `<name>_minor` + `currency`
* `numeric(p,s)` decimal + currency column; Go decimal library
* `numeric` without currency (PRD v1)
* Floating point (`double precision`, `float64`)

## Decision Outcome

Chosen option: **integer minor units + ISO-4217 code**, because integer arithmetic is exact, fast and
dependency-free in SQL, Go and TypeScript, and pairing every amount with a currency makes
cross-currency mistakes detectable at runtime.

Rules (contract §5):

* DB: `<name>_minor bigint not null` + `currency char(3) not null default 'BDT'` (one currency column
  may serve several amounts on the same row when they must share it, e.g. order totals).
* Go: `money.Amount{Minor int64, Currency string}`; operations on different currencies return an error
  (never silently convert). Multiplication by rates/percentages goes through explicit helpers with a
  named rounding mode (default **half away from zero** at the minor unit; "round up to step" helpers
  for fees, e.g. Shield's advance fee rounds up to ৳10 = 1000 paisa).
* API JSON: `"total_minor": 240000, "currency": "BDT"` (integers). Display formatting
  (`৳2,400.00`, Bengali digits optional) happens only in the UI (`@owletly/ui`).
* Minor-unit exponent comes from ISO-4217 (BDT 2, USD 2, JPY 0, KWD 3) via a table in `platform/money`.
* FX rates `numeric(18,8)`; conversions produce a new `Amount` with explicit rounding and are posted
  with both amounts in the ledger (books).
* Quantities are not money: `numeric(18,4)` in DB, decimal strings in the API.

### Consequences

* Good, because sums and balances are exact; ledger balance checks are integer equality (ADR-0008).
* Good, because ranges are ample: int64 paisa covers ±92 quadrillion taka; JSON-safe up to ±90 trillion taka.
* Good, because currency mismatches fail loudly.
* Bad, because developers must remember `_minor` scaling in UI and imports (helpers in `@owletly/sdk`).
* Bad, because percentage/VAT allocation across lines needs a deterministic remainder rule
  (largest-remainder allocation — books module documents it).

### Confirmation

* Schema lint (review + planned script): no `numeric(…,2)`, `real`, `double precision` or `money`
  columns for monetary values; every `_minor` column has a currency on the row.
* Go vet/review: no `float64` in `money` paths; `money` package unit tests for add/sub/mul-by-rate/
  allocate/round-up-to-step, including negative values and currency mismatch errors.
* API contract tests in `@owletly/sdk`: monetary fields are integers with `_minor` suffix.

## Pros and Cons of the Options

### Integer minor units + currency

* Good, because exact, fast, portable, JSON-safe.
* Bad, because scaling must be handled at the edges (formatting, CSV import).

### `numeric` + currency, decimal library

* Good, because human-readable values in SQL.
* Bad, because needs a non-approved Go dependency (decimal); JSON transport as strings; slower aggregates.

### `numeric` without currency (PRD v1)

* Bad, because currency is implicit and the 10-digit cap is arbitrary (BUG-0007).

### Floating point

* Bad, because 0.1 + 0.2 ≠ 0.3; unacceptable for a ledger.

## More Information

* Contract §5 (Money). Fixes BUG-0007. Related: ADR-0008 (ledger), ADR-0019 (country packs: currency, VAT rules).
* Decision log: D-008, D-035.
