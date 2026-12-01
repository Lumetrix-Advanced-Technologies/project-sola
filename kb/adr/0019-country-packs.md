---
status: "accepted"
date: 2026-11-17
decision-makers: ["Founders", "Platform architect"]
consulted: ["Books lead", "Shield lead", "AI lead", "Stock lead"]
informed: ["All engineers"]
supersedes: ["PRD v1 §4 Out-of-scope 'markets outside Bangladesh during Phases 1–4' (as an architectural constraint)"]
tags: [i18n, localisation, tax, expansion]
---

# ADR-0019: Country packs (tax, couriers, wallets, language, address model, calendars) — Bangladesh first, not Bangladesh only

## Context and Problem Statement

Sola launches in Bangladesh, but the founders' goal is a next-generation ERP/CRM that competes with Odoo
across emerging markets where conversation-driven, cash-on-delivery commerce dominates. PRD v1 hard-wires
Bangladesh into the design: Bengali-only voice/NLP, bKash/Nagad, Steadfast/Pathao, implicit BDT
amounts, and month-based seasonal pricing — while festival seasons it names (Eid, Ramadan) follow the
lunar Hijri calendar and move ~11 days earlier every year, so month ranges cannot express them
(related to BUG-0009). If country specifics leak into module code as `if country == "BD"`, the second
market will cost a rewrite. How do we localise deeply for Bangladesh while keeping expansion cheap?

## Decision Drivers

* Bangladesh must feel native: Bengali script and Banglish, ৳ and lakh/crore grouping, Division →
  District → Upazila/Thana addresses, VAT invoices, local couriers and wallets, local festivals.
* Adding a country should be mostly data + adapters, not changes across 13 modules.
* Tenants in different countries can coexist in one deployment.
* Tax rules change; they must be versioned and dated.

## Considered Options

* **Country packs**: per-country, versioned bundles of data + small adapters resolved by the tenant's `country`, consumed through platform interfaces
* Hard-code Bangladesh now, generalise later
* Per-country forks/deployments of the codebase
* Fully generic configuration by each merchant (no packs)

## Decision Outcome

Chosen option: **country packs**, because they let us go deep on Bangladesh immediately while keeping
every country-specific rule behind an interface with a second implementation path.

A country pack (ISO 3166-1 alpha-2 code, e.g. `BD`) provides:

| Area | Bangladesh pack (`BD`) content | Consumers |
|---|---|---|
| Currency & formatting | `BDT` (exponent 2), symbol `৳`, lakh/crore digit grouping, optional Bengali numerals (০–৯) | platform/money, `@sola/ui` |
| Time & calendars | `Asia/Dhaka` (UTC+06:00, no DST); Gregorian + Bengali calendar dates (e.g. Pohela Boishakh); **event calendar with dated, per-year ranges** for Eid-ul-Fitr, Eid-ul-Adha, Ramadan, Durga Puja, Pohela Boishakh, monsoon season — published per year by the pack, overridable per tenant | stock pricing (seasonal/event rules), pulse, play |
| Phone | E.164 `+880`, mobile pattern `+8801[3-9]XXXXXXXX`, parsing of local forms (`01…`, `8801…`, Bengali digits) | `contracts.NormalizePhone`, shield, crm |
| Address model | Division (8) → District (64) → Upazila/Thana → Union/Ward/Area + free text; gazetteer with Bengali and English names and common misspellings; inside/outside-Dhaka delivery zones | crm, checkout, shield (address quality `q`), courier booking |
| Tax | VAT rules (rates, inclusive/exclusive pricing, invoice requirements such as the Mushak tax-invoice format), effective-dated rule versions | books |
| Couriers | provider list + adapters: Steadfast, Pathao, RedX (contract §8) + zone/charge tables | shield, sales |
| Wallets | bKash (tokenized checkout), Nagad (contract §8); others later | shield (advance fee), checkout, books |
| Language | locales `bn-BD`, `en`; Banglish transliteration lexicon; voice locale for STT/TTS | sola-brain, closer, shield voice, `@sola/ui` i18n |
| Shield priors | default `prior_refusal_rate`, high-value threshold, delivery charge defaults | shield settings defaults |
| Chart of accounts template | BD-oriented COA (VAT payable, courier receivables, mobile-wallet clearing accounts) | books |

Mechanics:

* `platform.tenants.country` (ISO 3166-1 alpha-2, default `BD`) selects the pack; packs are embedded, versioned data
  (JSON/YAML) plus Go/Python adapters behind interfaces. Proposed location:
  `services/core/internal/platform/countrypack/<cc>/` and `services/brain/…/locales/<locale>/`
  (platform and AI teams confirm in their module docs).
* Module code asks the pack (`pack.Phone().Normalize`, `pack.Tax().RulesAt(date)`,
  `pack.Calendar().Events(year)`), never branches on country codes.
* Tenant settings may override pack defaults (e.g. their own delivery charges, extra event dates).
* Out-of-scope statement in PRD v1 remains true as a **go-to-market** decision (Phases 1–4 sell only in
  Bangladesh) but is not an architectural constraint.

### Consequences

* Good, because Bangladesh specifics are complete and explicit (and testable as data).
* Good, because a second country is a new pack + adapters, not a rewrite.
* Good, because lunar festivals are modelled correctly as dated ranges, not months.
* Bad, because an extra abstraction layer and the discipline to keep country logic out of modules.
* Bad, because pack data (tax rules, gazetteer, festival dates) needs an owner and a yearly update
  routine (festival dates published ahead of each year; tax rules on each budget).

### Confirmation

* Grep lint/review: no `"BD"`, `"BDT"`, `+880` or `Asia/Dhaka` literals outside country-pack code,
  config defaults and tests.
* Pack tests: phone normalisation table; gazetteer lookups (Bengali/English/misspelt); calendar returns
  dated ranges for the current and next year; VAT rule selection by date.
* Stock pricing tests include an event range crossing a month boundary and a seasonal range wrapping the
  year end (Nov–Feb) — the BUG-0009 regression.

## Pros and Cons of the Options

### Country packs

* Good, because deep localisation with a clean expansion path.
* Bad, because more upfront design.

### Hard-code Bangladesh

* Good, because fastest initially.
* Bad, because country conditionals spread through every module; expansion becomes a rewrite.

### Per-country forks

* Bad, because divergent codebases, duplicated fixes, impossible to run multi-country tenants.

### Fully merchant-configured

* Bad, because merchants cannot be expected to configure tax rules, gazetteers or festival calendars.

## More Information

* Related: ADR-0007 (money), ADR-0009 (Shield priors), ADR-0011 (languages), BUG-0009 (seasonal wrap).
* Decision log: D-020, D-024.
