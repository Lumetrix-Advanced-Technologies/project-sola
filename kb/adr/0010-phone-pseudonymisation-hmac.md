---
status: "accepted"
date: 2026-11-17
decision-makers: ["Platform architect", "Security reviewer"]
consulted: ["Shield lead", "Legal/privacy advisor"]
informed: ["All engineers", "Ops"]
supersedes: ["PRD v1 §3.A Privacy-Preserving Reputation Ledger (salted SHA-256)"]
tags: [security, privacy, pii, shield]
---

# ADR-0010: Phone pseudonymisation via HMAC-SHA256 with a server-side pepper, plus minimum-merchant thresholds for network signals

## Context and Problem Statement

Shield's network reputation ledger aggregates delivery outcomes across merchants keyed by the
customer's phone number. PRD v1 hashes phones with "SHA-256 with a salt" and — contradicting itself —
keys the `customer_fraud_telemetry` table on the **raw** `phone_number` (BUG-0004).

Hashing does not protect phone numbers: Bangladeshi mobile numbers are `+8801` + one operator digit
(3–9, i.e. 7 prefixes) + 8 digits ⇒ **7 × 10⁸ ≈ 2^29.4** candidates. A single modern GPU computes
billions of SHA-256 hashes per second, so the entire space is enumerated in well under a second, and a
CPU does it in minutes. A per-record random salt would defeat the cross-merchant join the ledger
exists for; a global salt stored next to the data is just a public constant. In addition, aggregated
network data can leak one merchant's specifics to another (if only merchant X has data on a phone,
merchant Y's score reveals X's outcome). How do we key cross-tenant data so that a database leak does
not reveal phone numbers and merchants cannot infer each other's customer histories?

## Decision Drivers

* A leaked database (backup, replica, SQL injection) must not yield phone numbers by enumeration.
* Cross-merchant joins must still work (deterministic key).
* Key rotation must be possible.
* Merchants must not be able to learn another identifiable merchant's customer outcomes.
* Cheap to compute on the hot path (every assessment).

## Considered Options

* `phone_hmac = HMAC-SHA256(OWLETLY_PII_PEPPER, E.164)` with the pepper outside the DB, + min-merchant (k-threshold) rule for network aggregates
* Salted SHA-256 (PRD v1)
* Slow password hashes (argon2id/scrypt) with a global salt
* Format-preserving or deterministic encryption (AES-SIV) of the phone
* Tokenisation vault service

## Decision Outcome

Chosen option: **HMAC-SHA256 keyed with a server-side pepper + minimum-merchant thresholds**, because
without the pepper the hash space cannot be enumerated (the attacker must guess a 256-bit key, not a
29-bit phone), it keeps deterministic joins, it is microseconds to compute, and the threshold rule
closes the inference channel between merchants.

Rules:

1. Phones are normalised to E.164 (`+8801XXXXXXXXX`) by `contracts.NormalizePhone` **before** hashing;
   unparsable numbers are rejected, never hashed raw.
2. `phone_hmac = hex(HMAC-SHA256(key = OWLETLY_PII_PEPPER, msg = E.164 string))`. The pepper is ≥ 32
   random bytes, provided by the secret manager/env, **never stored in the database**, never logged,
   and different per environment.
3. Raw phones exist only in tenant-scoped, RLS-protected tables (crm contacts, sales orders). All
   cross-tenant (network) tables store only `phone_hmac` (+ `pepper_version smallint`).
4. Rotation: new pepper ⇒ new `pepper_version`; a platform job recomputes network keys by re-deriving
   from tenant tables (which hold raw phones), dual-reads both versions during migration, then drops
   the old version. Pepper compromise ⇒ SEV2 incident + rotation.
5. **k-threshold**: other merchants' network outcomes (and velocity counts) are used for a phone only
   when they come from ≥ `min_merchants` (default 2) **distinct merchants other than the requester**;
   the requester's own data is always usable (it is theirs). Network data is exposed only as aggregates
   inside an assessment — never as raw rows, merchant identities or order details.
   Exact semantics: `kb/architecture/fraud-scoring.md` §3.

### Consequences

* Good, because a DB-only leak reveals no phone numbers; enumeration requires the pepper.
* Good, because joins, indexes and uniqueness on `phone_hmac` work as with any key.
* Good, because differencing attacks between two merchants are blocked by the threshold.
* Bad, because pepper compromise + DB leak = enumerable again ⇒ the pepper must be treated like a
  signing key (secret manager, restricted access, rotation runbook).
* Bad, because the threshold suppresses some genuine signal for customers seen by only one other merchant.
* Neutral, because HMAC is pseudonymisation, not anonymisation: under data-protection law the data is
  still personal data and handled as such (retention, purpose limitation — security.md §6).

### Confirmation

* Unit tests in `platform` (or `contracts`): fixed test vector — `HMAC-SHA256("test-pepper-not-secret", "+8801712345678")`
  equals the expected hex (generated once and pinned in the test); normalisation of `01712-345678`,
  `8801712345678`, `+880 1712 345678` → identical HMAC.
* Schema review + RLS coverage test: network tables (`shield.network_*`) contain no column named or
  shaped like a phone; grep lint for `phone` columns outside tenant tables.
* Shield tests: threshold behaviour (1 other merchant → network ignored; 2 → used; requester's own
  outcomes always used) — test vectors T21 (K = 2, used), T22 (K = 1, suppressed) and T23 (decayed
  evidence) in fraud-scoring.md §7.2.
* Startup check: in `prod`, owletly-core refuses to start if `OWLETLY_PII_PEPPER` is empty, shorter than
  32 bytes, or equals the documented dev value.
* *Rotation, built 2026-12-23 (beta E10):* `OWLETLY_PII_PEPPER` may be a ring `<version>:<pepper>,<old version>:<old
  pepper>` (`platform/keyring`; `config.PIIPepper` is the first entry, `PIIPepperVersion` its version, `PepperFor` reads
  a retired one); every secret of the ring is held to the bar above (`TestPIIPepperRing`). crm stamps each contact's
  pseudonym with the version it was derived with and its rewrap job (`crm.pepper_rewrap`, hourly and at every worker
  start; the global action `crm.rewrap_pepper` runs it now) re-derives `phone_hmac` from the tenant table and moves the
  row to the current version, idempotently, across workspaces; erased contacts keep their old pseudonym and are counted
  (`TestPepperRotationRewrapsContacts`). The shield network ledger and sales' events still label every key version 1
  (reported with the same phase): rule 4's dual read for the network tables is not built yet.

## Pros and Cons of the Options

### HMAC-SHA256 + pepper + k-threshold

* Good, because cryptographically keyed, deterministic, fast, standard library only.
* Bad, because security rests on one secret (mitigated by rotation/versioning).

### Salted SHA-256 (PRD v1)

* Bad, because 7×10⁸ space is brute-forced in seconds; salt is either useless (global) or breaks joins (per record).

### argon2id/scrypt with global salt

* Good, because slows enumeration.
* Bad, because a 29-bit space is still feasible to enumerate with enough compute, and slow hashing on
  every assessment and event costs latency/CPU. A keyed construction is strictly better.

### Deterministic encryption (AES-SIV / FPE)

* Good, because reversible for authorised operations.
* Bad, because reversibility is not needed for the network ledger and increases blast radius; extra dependency.

### Tokenisation vault

* Good, because strongest separation.
* Bad, because a new critical service on the hot path; overkill at this stage.

## More Information

* Contract §5 (PII). Fixes BUG-0004. Security: `kb/architecture/security.md` §5–6.
* Decision log: D-011, D-034, D-042.
