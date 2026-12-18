---
status: "accepted"
date: 2026-11-17
decision-makers: ["Platform architect", "Shield lead"]
consulted: ["Founders", "Merchant success"]
informed: ["Sales lead", "Closer lead", "Ops"]
supersedes: ["PRD v1 §System Design 2 (Fraud Detection Scoring Algorithm)"]
tags: [shield, fraud, scoring, ml]
---

# ADR-0009: Shield Risk Score v2 (SRS-2) replaces the PRD-v1 fraud formula

## Context and Problem Statement

Cash-on-delivery refusals are the single largest controllable loss for Bangladeshi social-commerce
merchants: every refused parcel costs a two-way courier fee and ties up stock. owletly shield gates each
COD order into *auto-approve*, *voice confirmation* or *advance delivery fee*. PRD v1 defines

`S = w1·(1 − D_success/(D_total + ε))·100 + w2·min(100, R_count·25) + w3·B_flag`,
with `w1 = 0.50, w2 = 0.35, w3 = 0.15, ε = 1.0`, thresholds 30 / 70.

Evaluating it with concrete inputs exposed three defects:

* **BUG-0001** — `B_flag ∈ {0,1}` is multiplied by 0.15 on a 0–100 scale: a blacklist report adds at most **+0.15 points**.
* **BUG-0002** — a customer with no history scores `0.5·(1 − 0/1)·100 = 50` → *every* new customer gets a voice call (cost, friction, lost impulse orders).
* **BUG-0003** — refusals are counted in absolute terms and saturate at 4: a loyal customer with 96 delivered / 4 refused scores
  `0.5·(5/101)·100 + 35 = 37.475 ≈ 37.5` → voice call for the merchant's best customers.

The formula also ignores recency, merchant-local evidence, velocity (one phone ordering from many
shops in a day), address quality, order value and prepaid orders, and gives no uncertainty or
explanation. What scoring model should Shield use?

## Decision Drivers

* Correct behaviour on the cases that matter (new, loyal, mixed, bad, blacklisted, velocity, prepaid).
* Interpretable and explainable to merchants (reason codes with points) and to customers on appeal.
* Statistically grounded (a refusal **probability**), so it can be calibrated against outcomes.
* Works with sparse data (cold start) without punishing new customers.
* Every constant tunable at runtime per tenant (contract §4 rule 4: settings, not constants).
* Privacy: network signals must not let one merchant learn another merchant's customer specifics (ADR-0010).
* A path to ML later without changing the API (`model_version`).

## Considered Options

* **SRS-2**: Beta-Binomial posterior refusal probability with recency-weighted, multi-source evidence + capped, reason-coded rule adjustments + hard rules + tenant policy
* Keep PRD-v1 formula, fix weights
* Supervised ML model (gradient-boosted trees / logistic regression) from day one
* Pure rules engine (merchant-authored if/then rules)

## Decision Outcome

Chosen option: **SRS-2**, because it fixes all three defects by construction (prior mean for cold
start, proportions instead of absolute counts, blacklist on the same scale as the score), outputs a
calibratable probability plus a confidence, explains itself through reason codes, and needs no
training data on day one — while logging everything an ML successor (`srs-3`) will need.

The **binding specification** — inputs, formula, adjustments, decision rules, advance-fee amount,
state machine, test vectors — is `kb/architecture/fraud-scoring.md`. Summary:

* `D = Dnet_w + Dc + 1.5·Dl`, `R = Rnet_w + Rc + 1.5·Rl` (network outcomes recency-weighted with
  half-life 180 d and counted only above a min-merchants threshold; courier telemetry; merchant-local ×1.5).
* `p = (R + α)/(D + R + α + β)` with `α = μ0·k`, `β = (1−μ0)·k`, `μ0 = 0.18`, `k = 6`; `Base = 100·p`;
  `confidence = (D+R)/(D+R+k)`.
* Adjustments: BLACKLISTED `+min(40, 20·b)`, VELOCITY `+8` per network order beyond 2 in 24 h (cap +24),
  HIGH_VALUE_NEW `+10`, POOR_ADDRESS `+8`, LOYAL_CUSTOMER `−10`, NEW_CUSTOMER (0, informational);
  PREPAID → score 0 / auto-approve.
* `S = clamp(round(Base + Σadj), 0, 100)`; `< 30` auto_approve, `< 70` voice_confirm, else advance_fee;
  hard rule `b ≥ 2` → advance_fee; tenant `new_customer_policy` is a floor for customers with `D+R < 1`.
* Output `Assessment{score, decision, probability, confidence, reasons[], model_version: "srs-2", inputs}`.

Clarification of contract §7 (order lifecycle) required by this ADR: the sales state machine must allow
**`voice_confirming → advance_required`** (escalation when voice confirmation is exhausted and the tenant
setting `voice_exhausted_action = advance_fee`). Both `voice_confirming` and `advance_required` already
lead to `ready_for_dispatch` or `cancelled`. Recorded as decision D-044; the contract owner should fold
this into §7 at the next contract revision.

### Consequences

* Good, because new customers default to `Base = 18` → auto-approve (BUG-0002 fixed); 96/4 scores 5 →
  auto-approve (BUG-0003 fixed); one verified blacklist report adds +20, two force advance fee (BUG-0001 fixed).
* Good, because the probability can be scored with Brier score / reliability diagrams and thresholds A/B-tested.
* Good, because every point is explained by a reason code; merchants and support can answer "why?".
* Bad, because it is a hand-designed model: interactions (e.g. district × category × value) are not
  learned; calibration work is ongoing (plan in fraud-scoring.md §9).
* Bad, because courier telemetry and network/local data may overlap (the same parcel counted twice);
  accepted for v2 and documented as a known limitation; calibration absorbs part of the bias.
* Bad, because with default thresholds a small mixed history like 2 delivered / 8 refused (courier data)
  scores 57 → voice confirmation rather than advance fee (PRD v1 said 76). This is intentional
  (10 observations is weak evidence at prior strength 6), surfaced explicitly in fraud-scoring.md §8,
  and tunable per tenant through `high_threshold`.

### Confirmation

* `shield` unit tests implement **every row** of the test-vector table in fraud-scoring.md §7 (exact
  score/decision/reasons; probability and confidence to 1e-4).
* Property tests: score ∈ [0,100]; monotonic in b and v; non-increasing in D; monotonic in R while the
  new-customer status is unchanged, with a drop of at most `high_value_new_points` across the
  `D + R = new_customer_evidence` boundary (fraud-scoring.md §5 invariants, vectors T30–T33; BUG-0011);
  prepaid always 0/auto_approve.
* Every assessment persisted with `model_version` and `inputs` snapshot; calibration dashboard in ops
  (Brier score by week) — fraud-scoring.md §9.
* All parameters appear in shield's `Manifest.Settings` JSON Schema with the defaults in fraud-scoring.md §4;
  review rejects hard-coded constants.

## Pros and Cons of the Options

### SRS-2 (Bayesian base + reason-coded adjustments)

* Good, because principled cold start and proportional evidence; calibratable; explainable; no training data needed.
* Bad, because adjustments are heuristics whose sizes must be validated with outcome data.

### PRD-v1 formula with fixed weights

* Good, because already specified.
* Bad, because structural defects (absolute refusal count, unbounded cold-start penalty, scale mismatch)
  are not weight problems; re-weighting moves the failure cases around.

### Supervised ML from day one

* Good, because learns interactions; potentially best accuracy.
* Bad, because no labelled outcomes exist yet; opaque to merchants; risk of encoding proxies for
  protected attributes without a fairness review. Planned as `srs-3` once ≥ 50k labelled outcomes exist.

### Pure merchant-authored rules

* Good, because full merchant control.
* Bad, because inconsistent, hard to calibrate, no network learning; easy to write discriminatory rules.
  (Merchants keep control through thresholds and `new_customer_policy` instead.)

## More Information

* Binding spec: `kb/architecture/fraud-scoring.md`. Bugs: BUG-0001, BUG-0002, BUG-0003, BUG-0010;
  spec review: BUG-0011 (monotonicity), BUG-0012 (no auto-cancel by default — PRD v2 §5.5).
* Related: ADR-0010 (phone HMAC + min-merchant thresholds), ADR-0012 (courier/telephony/wallet simulators).
* Decision log: D-010, D-041 … D-044.
* Amendment 2026-12-12 (BUG-0198; the spec header records it): fraud-scoring.md §11 also caps the advance fee at the
  order's amount still due, and an order with nothing left to pay is asked no advance (manual review). The
  `model_version` stays `srs-2`: it versions the scoring model (probability, score, decision, reasons, test vectors),
  which is unchanged; the cap only lowers the fee to what is owed, under the existing "never more than the order
  total" rule, and each assessment stores the amount due it used next to the fee, so stored fees stay reproducible.
  Same treatment as `advance_fee_cap_minor` in the 2026-11-18 revision. For the architecture owners to ratify at the
  next spec review; not a founders' decision.
