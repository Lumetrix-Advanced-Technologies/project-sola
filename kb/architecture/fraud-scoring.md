# Shield Risk Score v2 (SRS-2) — binding specification

> Status: **Binding** (ADR-0009) · Owner: Architecture (spec) / Shield team (implementation) · Created 2026-11-17 · Revised 2026-11-18 (pre-merge review, see below) · Amended 2026-12-12 (§11 amount-due cap, BUG-0198)
> Model version string: **`srs-2`**. Any change to formulas, default values, reason codes, precedence or
> rounding requires a new ADR and a new `model_version` (`srs-2.1`, `srs-3`, …). Detail strings and UI copy are not binding.
>
> **Revision 2026-11-18 (before first merge; scoring unchanged).** Every test vector T01–T29 was recomputed
> independently in IEEE-754 float64 with Go `math.Round` semantics and matched. Corrections: monotonicity
> invariant restated (BUG-0011) with new boundary vectors T30–T33; auto-cancel on advance-fee expiry replaced by
> `advance_fee_expired_action` (default `manual_review`), plus `dispatch_sla_hours` and `advance_fee_cap_minor`
> per PRD v2 §5.5 (BUG-0012); 730-day weight corrected to 0.0601 (BUG-0013); sections reordered to
> 9 Calibration · 10 State machine · 11 Advance fee so existing references resolve (BUG-0014).
>
> **Amendment 2026-12-12 (§11 only; scoring unchanged, `model_version` stays `srs-2`).** The advance fee is also
> capped at the order's amount still due, and an order with nothing left to pay is asked no advance (BUG-0198: a
> partially prepaid order was asked for more than it owed). Recorded in ADR-0009 "More information". `model_version`
> versions the scoring model (§5–§7: probability, score, decision, reasons, test vectors), none of which changes; the
> cap only ever lowers the fee to what is owed, under the existing "never more than the order total" rule, and every
> assessment stores the amount due it used (`inputs.order.amount_minor`) next to the fee, so each stored fee stays
> reproducible. Precedent: the 2026-11-18 revision added `advance_fee_cap_minor` to §11 under `srs-2` the same way.

> **Amendment 2026-12-25 (public beta D6, [ADR-0031](../adr/0031-device-reuse-signal-and-calibration.md); new
> `model_version` `srs-2.1`).** One reason code is added, `DEVICE_REUSE` (§3.8, §5 step 4): a device that placed orders
> with several other phone numbers on Owletly's own checkout pages adds bounded points. It is scored only in a workspace
> with the flag `shield.device_reuse` on (off by default), whose assessments record `model_version = "srs-2.1"`; every
> srs-2 vector (T01 to T33) scores the same under srs-2.1 when no device was reused, and the new vectors are T34 to T41
> (§7.3). Calibration as built is §9's last subsection. Workspaces with the flag off score `srs-2` exactly as before.

This document specifies exactly how owlERP's order-risk module (`shield`) turns what we know about a cash-on-delivery (COD) order
into a refusal probability, a 0–100 risk score, a decision (`auto_approve` | `voice_confirm` |
`advance_fee`) and an explanation. The shield team implements it in `internal/modules/shield` and its
unit tests must reproduce every row of the test-vector tables in §7.

Contents: 1 Why v2 · 2 PRD-v1 formula · 3 Inputs · 4 Parameters · 5 Algorithm · 6 Output ·
7 Test vectors · 8 Behaviour notes · 9 Calibration · 10 Verification state machine · 11 Advance fee ·
12 Fairness & privacy · 13 Operations

---

## 1. Why v2

PRD v1's formula has three structural defects (BUG-0001…0003, details in §2): the blacklist adds at most
0.15 points, every new customer scores 50 (voice call for all), and refusals are counted in absolute
terms, so a 96 %-delivered loyal customer scores ≈ 37.5 (voice call). SRS-2 replaces it with:

* a **Bayesian base rate** — the posterior mean of a Beta-Binomial model — so evidence is proportional
  and cold start falls back to the market prior (18 %), not to 50;
* **multi-source evidence** (network ledger, courier telemetry, merchant-local history) with recency
  weighting and a privacy threshold;
* **bounded, reason-coded adjustments** for signals the base rate cannot see (blacklist, velocity,
  value, address quality, loyalty);
* **hard rules and tenant policy** for cases where a probability is not the right tool;
* a **confidence** value and a full **input snapshot** for audit and calibration.

## 2. PRD-v1 formula (superseded — for reference and comparison only)

```
S_v1 = w1 · (1 − D_success / (D_total + ε)) · 100  +  w2 · min(100, R_count · 25)  +  w3 · B_flag
w1 = 0.50, w2 = 0.35, w3 = 0.15, ε = 1.0, B_flag ∈ {0, 1}
S_v1 < 30 → auto dispatch;  30 ≤ S_v1 < 70 → voice call;  S_v1 ≥ 70 → advance fee
```

`D_success` = delivered parcels, `D_total` = all parcels (delivered + refused), `R_count` = refused/returned parcels.

| Defect | Arithmetic | Bug |
|---|---|---|
| Blacklist is on a 0–1 scale inside a 0–100 score | `0.15 · 1 = +0.15` points, maximum | BUG-0001 |
| Cold start is maximally uncertain → mid-risk | `0.5 · (1 − 0/(0+1)) · 100 = 50` → voice call for every new customer | BUG-0002 |
| Refusals counted absolutely, saturating at 4 | 96/4: `0.5·(1 − 96/101)·100 + 0.35·min(100, 100) = 2.475 + 35 = 37.475` → voice call | BUG-0003 |

Further gaps: no recency, no merchant-local evidence, no velocity, no order value/address/prepaid
awareness, no uncertainty, no explanation, and raw phones in the telemetry table (BUG-0004).

---

## 3. Inputs (normative definitions)

All inputs are computed **as of** the assessment time `t` (from `Deps.Clock`), for the order being
assessed (`order_id`), for tenant (merchant) `m`, and for the customer phone `phone` normalised to E.164
by `contracts.NormalizePhone`. `h = phone_hmac = HMAC-SHA256(OWLETLY_PII_PEPPER, phone)` (ADR-0010).
The order being assessed is **never** counted in any history or velocity input.

### 3.1 Network ledger outcomes → `Dnet_w`, `Rnet_w`

Source: `shield.network_outcomes` (cross-tenant "network table", §3.7), one row per finished COD
parcel contributed by a participating merchant: `(phone_hmac, contributor_tenant_id, outcome, occurred_at)`
with `outcome ∈ {delivered, refused, returned}` written by shield's consumers of
`sales.order.delivered | refused | returned`.

* **Exclude the requester's own rows** (`contributor_tenant_id = m`). The requester's own outcomes enter
  through merchant-local history (§3.3) with weight 1.5; counting them here too would double count.
* **k-threshold (min-merchants rule):** let `K` = number of distinct `contributor_tenant_id ≠ m` among
  the rows for `h` within the look-back window. If `K < min_merchants` (default **2**), then
  `Dnet_w = Rnet_w = 0` (the network signal is suppressed entirely). This prevents a merchant from
  inferring a single identifiable competitor's outcomes (ADR-0010). The requester's own data is always
  usable — that is the "own data" exception, realised through §3.3.
* **Recency weight** for a row with age `a = max(0, (t − occurred_at) / 86 400 s)` days:
  `w = 0.5 ^ (a / half_life_days)` (default half-life **180** days). Rows older than
  `network_max_age_days` (default 730, where `w = 0.5^(730/180) ≈ 0.0601`) are ignored and purged by retention.

  | age (days) | 0 | 30 | 90 | 180 | 365 | 720 |
  |---|---|---|---|---|---|---|
  | w | 1.0000 | 0.8909 | 0.7071 | 0.5000 | 0.2452 | 0.0625 |

* `Dnet_w = Σ w` over qualifying rows with `outcome = delivered`;
  `Rnet_w = Σ w` over qualifying rows with `outcome ∈ {refused, returned}`.
* If the tenant setting `network_participation = false`, the tenant neither contributes nor receives:
  `Dnet_w = Rnet_w = 0`.

Why `returned` counts as a failure: in our order lifecycle (contract §7) `returned` is a terminal state
reached from `dispatched` *instead of* `delivered` — the parcel came back undelivered (customer
unreachable, refused to pay delivery, wrong address). For COD loss it is equivalent to a refusal.
Pre-dispatch cancellations are not outcomes.

### 3.2 Courier telemetry → `Dc`, `Rc`

Source: `integrations/courier` `CustomerHistory(phone)` for each provider in
`courier_history_providers` (empty = every courier configured for the tenant; simulator in dev/test).
`Dc = Σ delivered`, `Rc = Σ returned` across providers. Counts are used **unweighted** (couriers do not
return per-parcel timestamps).

* Calls run in parallel with `courier_history_timeout_ms` (default 2 500) and are cached per tenant and
  `phone_hmac` for `courier_history_cache_ttl_hours` (default 24) in a tenant-scoped table.
* A failed/timed-out provider contributes 0 and adds the informational reason `TELEMETRY_DEGRADED`
  (0 points) naming the provider. The assessment never fails because a courier API is down.

### 3.3 Merchant-local history → `Dl`, `Rl`

The requester's own finished orders to the same phone: `Dl` = count with final status `delivered`,
`Rl` = count with final status `refused` or `returned`. Unweighted counts, all time. Maintained by shield
as a tenant-scoped projection (`shield.local_outcomes`, keyed by `phone_hmac`) from sales events — shield
never reads the `sales` schema (contract §4 rule 2).

### 3.4 Blacklist reports → `b`

`b` = number of **distinct merchants** with a **verified, unexpired** blacklist report for `h`
(the requester's own report counts). Reports live in `shield.blacklist_reports` (network table).

* A report is `verified` when it cites an order of the reporting merchant to this `phone_hmac` whose
  outcome `refused`/`returned` exists in the network ledger and occurred within
  `blacklist_evidence_window_days` (default 90) of the report — or when Owletly trust & safety verifies it
  manually (ops action). Unverified reports never count.
* Reports expire after `blacklist_report_ttl_days` (default 365) and can be withdrawn by the reporter.
* Blacklisting is an explicit, consented sharing act, so `b` is **not** subject to the min-merchants
  rule; reporter identities are never disclosed. With `network_participation = false`, only the
  tenant's own reports count.

### 3.5 Network velocity → `v`

`v` = number of orders (any status, any channel) placed for `h` in the window `(t − 24 h, t]`
(`velocity_window_hours`, default 24), **excluding the order being assessed**. Source:
`shield.network_orders`, one row per assessed order. The requester's own orders always count; orders
from other merchants count only if they come from ≥ `min_merchants` distinct other merchants within the
window (same k-threshold as §3.1). With `network_participation = false`, only own orders count.

### 3.6 Order features

| Feature | Definition |
|---|---|
| `amount` | Amount due on delivery for the whole order: goods + delivery charge + taxes − discounts − any amount already paid, in minor units, in the tenant currency (`total_minor`). |
| `prepaid` | `true` iff the amount due on delivery is 0 (fully paid via wallet/card before dispatch). A partially paid order (e.g. advance fee only) is **not** prepaid. |
| `first_order` | `true` iff the tenant has no earlier order (any status) for this phone. Recorded in the snapshot for calibration; not scored in `srs-2`. |
| `q` (address quality) | Number in [0, 1] from the tenant's country-pack address parser (ADR-0019). Reference definition for `BD` v1: `q = 0.4·[district resolved] + 0.3·[upazila/thana resolved] + 0.2·[street-level detail present: house/holding/road/flat or a named road] + 0.1·[landmark or delivery note present]`. Missing address → `q = 0`. The parser version is recorded in the snapshot. |
| `channel` | `messenger` · `instagram` · `whatsapp` · `live` · `web` (recorded only). |

### 3.7 Network tables and access rule

`shield.network_outcomes`, `shield.network_orders` and `shield.blacklist_reports` are **network
tables**: cross-tenant by design, keyed by `phone_hmac` (+ `pepper_version`), containing no raw phone,
no names, no addresses, no order contents. They are not tenant tables (no `tenant_id` RLS policy) and are
explicitly allow-listed in the RLS coverage test (ADR-0003). Access rule:

* **MUST:** tenant-context code never receives network rows — only the aggregates of §3.1/§3.4/§3.5,
  computed in SQL with the exclusions and k-threshold applied.
* **SHOULD:** implement as `SECURITY DEFINER` SQL functions owned by the shield schema owner
  (e.g. `shield.network_signals(p_phone_hmac, p_requester, p_as_of, …) returns (dnet_w, rnet_w,
  k_other, b, v)`), with `REVOKE ALL` on the tables from the runtime role and `GRANT EXECUTE` on the
  functions only. Use `ENABLE` (not `FORCE`) RLS with no policies on these tables as a second fence, so
  the definer (owner) can read them but no other role can.
* **MAY (v0.1 only):** read via `db.InPlatformTx` from a single, allow-listed file
  `internal/modules/shield/network_store.go`; must migrate to the SHOULD design before GA.

### 3.8 Device reuse → `d` (srs-2.1, beta D6)

Only in a workspace with `shield.device_reuse` on, and only for an order taken on Owletly's own checkout page under a
shopper notice version that names the device code (2026-12-25 and later; legal footer draft §3). The flag also decides
collection: only such a workspace's pages make and send a device code (`rules.device_check`); every other workspace's
shoppers carry none.

* **The device code.** The checkout page keeps one random code per browser (128 random bits, 32 lowercase hex, in
  `localStorage` on the checkout origin; nothing is read from the device) and sends it with the order. Checkout stores
  only `device_hmac = HMAC-SHA256(OWLETLY_PII_PEPPER, "owletly:device:v1|" + code)` on the order's consent record
  (`contracts.DeviceHMAC`; any other shape is ignored). Storage blocked: no code, `d = 0`.
* `d` = number of **distinct phone pseudonyms other than `h`** with an order from the same `device_hmac` placed in
  `(t − device_reuse_window_hours, t]` (default 168 h, at most 720), **excluding the order being assessed**:
  * the requester's own orders always (`shield.assessments.device_hmac`, written by each assessment; each order with
    its latest assessment only, so a phone number corrected on an amended re-assessment counts once, the corrected one);
  * other merchants' orders (`shield.network_devices`, written for an order whose placement reaches the network:
    provenance, notice and participation as for `shield.network_orders`) only when they come from ≥ `min_merchants`
    distinct other merchants (the k-threshold of §3.1, floored at 2 inside the SECURITY DEFINER function
    `shield.net_device_signals`, which returns counts only). The two sets are united, so a number seen at the requester
    and elsewhere counts once.
* With `network_participation = false` only own orders count. An order with no valid phone has no `d`.
* **Retention.** Every copy of the pseudonym is forgotten 30 days after checkout's consent recorded it, when the order
  was taken (`contracts.DeviceKeyRetention`; security.md §6.3): the assessment and the network sighting keep that time
  (`device_recorded_at`, `recorded_at`; shield 0046), so a re-assessment on day 29 does not keep its copy past day 30. Erasure of a phone, of a merchant's contribution and the provenance withdrawal delete the network
  sightings too; a contact's erasure blanks the pseudonym on its assessments and, at once, on checkout's consents.
* The snapshot records `inputs.device = {enabled, recorded, other_phones, own_phones, k_other_merchants, suppressed,
  window_hours}`; never the pseudonym.

---

## 4. Parameters (shield module settings — all tunable per tenant in ops)

Every value below is a key in shield's `Manifest.Settings` JSON Schema with this default. Nothing in the
algorithm may be a hard-coded constant (contract §4 rule 4). Cross-field rules that JSON Schema cannot
express (e.g. `low_threshold < high_threshold`) are validated by shield when decoding settings; the ops
PUT surfaces the error.

| Key | Default | Type / range | Used in |
|---|---|---|---|
| `prior_refusal_rate` (μ0) | `0.18` | number, 0 < μ0 < 1 | base rate |
| `prior_strength` (k) | `6` | number > 0 | base rate, confidence |
| `local_weight` | `1.5` | number ≥ 1 | D, R |
| `half_life_days` | `180` | number > 0 | network recency |
| `network_max_age_days` | `730` | integer ≥ 30 | network look-back / retention |
| `min_merchants` | `2` | integer ≥ 2 | k-threshold (§3.1, §3.5) |
| `network_participation` | `true` | boolean | §3.1, §3.4, §3.5 |
| `blacklist_points_per_report` | `20` | integer ≥ 0 | BLACKLISTED |
| `blacklist_points_cap` | `40` | integer ≥ 0 | BLACKLISTED |
| `blacklist_hard_rule_reports` | `2` | integer ≥ 1 | hard rule |
| `blacklist_evidence_window_days` | `90` | integer ≥ 1 | report verification |
| `blacklist_report_ttl_days` | `365` | integer ≥ 1 | report expiry |
| `velocity_window_hours` | `24` | integer ≥ 1 | v |
| `velocity_free_orders` | `2` | integer ≥ 0 | VELOCITY |
| `velocity_points_per_order` | `8` | integer ≥ 0 | VELOCITY |
| `velocity_points_cap` | `24` | integer ≥ 0 | VELOCITY |
| `high_value_threshold_minor` | `500000` (৳5,000.00) | integer ≥ 0 | HIGH_VALUE_NEW |
| `high_value_new_points` | `10` | integer ≥ 0 | HIGH_VALUE_NEW |
| `poor_address_threshold` | `0.5` | number 0–1 | POOR_ADDRESS |
| `poor_address_points` | `8` | integer ≥ 0 | POOR_ADDRESS |
| `loyal_min_delivered` | `3` | integer ≥ 1 | LOYAL_CUSTOMER |
| `loyal_points` | `-10` | integer ≤ 0 | LOYAL_CUSTOMER |
| `new_customer_evidence` | `1` | number > 0 | "new" ⇔ `D + R < new_customer_evidence` |
| `low_threshold` | `30` | integer 1–99 | decision |
| `high_threshold` | `70` | integer 2–100, > low | decision |
| `new_customer_policy` | `"auto"` | `"auto"` \| `"voice"` \| `"advance"` | policy floor |
| `advance_fee_mode` | `"delivery_charge"` | `"delivery_charge"` \| `"percent"` | §11 |
| `default_delivery_charge_minor` | `12000` (৳120) | integer ≥ 0 | §11 |
| `advance_fee_percent` | `10` | integer 1–100 | §11 |
| `advance_fee_round_to_minor` | `1000` (৳10) | integer ≥ 1 | §11 |
| `advance_fee_cap_minor` | `0` (no cap other than the order total; country pack may set one) | integer ≥ 0 | §11 |
| `advance_fee_ttl_hours` | `24` | integer ≥ 1 | §10 |
| `advance_fee_reminder_hours` | `6` | integer ≥ 0 (0 = none) | §10 |
| `advance_fee_expired_action` | `"manual_review"` | `"manual_review"` \| `"cancel"` | §10 |
| `dispatch_sla_hours` | `48` | integer ≥ 1 | §10 (advance-paid orders) |
| `voice_max_attempts` | `3` | integer 1–10 | §10 |
| `voice_retry_interval_minutes` | `30` | integer ≥ 5 | §10 |
| `voice_quiet_hours` | `{"start":"21:00","end":"09:00"}` | local times, tenant TZ (default Asia/Dhaka) | §10 |
| `voice_exhausted_action` | `"advance_fee"` | `"advance_fee"` \| `"manual_review"` \| `"cancel"` | §10 |
| `voice_language` | `"bn"` | locale code | §10 |
| `courier_history_providers` | `[]` (all configured) | array of provider ids | §3.2 |
| `courier_history_timeout_ms` | `2500` | integer 100–10 000 | §3.2 |
| `courier_history_cache_ttl_hours` | `24` | integer ≥ 0 | §3.2 |
| `device_reuse_window_hours` (srs-2.1) | `168` | integer 1–720 | §3.8 |
| `device_reuse_min_phones` (srs-2.1, k) | `2` | integer ≥ 2 | DEVICE_REUSE |
| `device_reuse_points_per_phone` (srs-2.1) | `5` | integer ≥ 0 | DEVICE_REUSE |
| `device_reuse_points_cap` (srs-2.1) | `15` | integer ≥ 0 | DEVICE_REUSE |
| `calibration_window_days` | `90` | integer 7–730 | §9 |
| `calibration_min_labels` | `400` | integer ≥ 1 | §9 (a snapshot is ready from this many labels) |

Suggested feature flags: `shield.network_signals` (off ⇒ behave as `network_participation=false`),
`shield.voice_calls` (off ⇒ `voice_confirm` decisions go to `manual_review`), `shield.advance_fee`
(off ⇒ `advance_fee` decisions go to `manual_review`). As built 2026-12-25: `shield.device_reuse` (off ⇒ `srs-2`, no
device code collected, no device pseudonym read or recorded; on ⇒ `srs-2.1`, §3.8).

---

## 5. Algorithm (normative)

```text
input:  Dnet_w, Rnet_w, Dc, Rc, Dl, Rl, b, v, amount, prepaid, q, policy, settings
output: Assessment (§6)

1  D  = Dnet_w + Dc + local_weight·Dl
   R  = Rnet_w + Rc + local_weight·Rl
2  α  = μ0·k ;  β = (1 − μ0)·k                       # defaults: α = 1.08, β = 4.92
   p  = (R + α) / (D + R + α + β)                      # posterior mean refusal probability
   Base = 100·p
   confidence = (D + R) / (D + R + k)
   new = (D + R) < new_customer_evidence               # default: D + R < 1

3  if prepaid:
       score = 0 ; decision = auto_approve ; decision_basis = "prepaid"
       reasons = [PREPAID(0)]                           # exactly one reason
       return                                           # p, confidence, inputs still reported

4  reasons = []   (appended in this fixed order)
   if b > 0:                       BLACKLISTED     + min(blacklist_points_cap, blacklist_points_per_report·b)
   if v > velocity_free_orders:    VELOCITY        + min(velocity_points_cap, velocity_points_per_order·(v − velocity_free_orders))
   if srs-2.1 and d ≥ device_reuse_min_phones:                                  # §3.8; defaults k = 2
                                   DEVICE_REUSE    + min(device_reuse_points_cap, device_reuse_points_per_phone·(d − device_reuse_min_phones + 1))
   if new and amount > high_value_threshold_minor:
                                   HIGH_VALUE_NEW  + high_value_new_points
   if q < poor_address_threshold:  POOR_ADDRESS    + poor_address_points
   if Dl ≥ loyal_min_delivered and Rl = 0:
                                   LOYAL_CUSTOMER  + loyal_points          # −10
   if new:                         NEW_CUSTOMER      0  (informational)
   for each courier that failed:   TELEMETRY_DEGRADED 0 (informational)

5  raw   = Base + Σ points(reasons)
   score = clamp( round_half_away_from_zero( round6(raw) ), 0, 100 )
           # round6 = round half away from zero to 6 decimal places, removes float noise
           # (e.g. 38.49999999997 → 38.5 → 39). Use Go math.Round; in Python use Decimal
           # with ROUND_HALF_UP — NOT built-in round(), which rounds half to even.

6  decision = auto_approve   if score < low_threshold     # 30
              voice_confirm  if score < high_threshold    # 70
              advance_fee    otherwise
   decision_basis = "score"

7  if new:                                                 # tenant policy is a FLOOR
       floor = {auto: auto_approve, voice: voice_confirm, advance: advance_fee}[new_customer_policy]
       if strictness(floor) > strictness(decision):
           decision = floor ; decision_basis = "new_customer_policy"
   strictness: auto_approve(0) < voice_confirm(1) < advance_fee(2)

8  if b ≥ blacklist_hard_rule_reports and decision ≠ advance_fee:    # default b ≥ 2
       decision = advance_fee ; decision_basis = "blacklist_rule"
```

Precedence summary: **prepaid** (short-circuit) → **score** → **new-customer policy floor** →
**blacklist hard rule**. Risk signals are never ignored: with `new_customer_policy = auto` the score still
decides (velocity, high value and poor address can escalate a new customer); `voice`/`advance` only
raise the minimum treatment for new customers. Escalation beyond the policy is always possible.

Invariants (property-tested):

* `0 ≤ score ≤ 100`; for non-prepaid orders `score = clamp(round(Base + Σ reason points))`.
* Monotonic in `b` and `v`: increasing either (all else equal) never lowers the score.
* Monotonic in `D`: increasing `D` (all else equal) never raises `Base` and never raises the score
  (it can only remove `HIGH_VALUE_NEW` or add `LOYAL_CUSTOMER`).
* Monotonic in `R` **only while the new-customer status is unchanged**: if `D + R` and `D + R′` (with
  `R′ > R`) are on the same side of `new_customer_evidence`, then `score(R′) ≥ score(R)`. Crossing the
  boundary removes `HIGH_VALUE_NEW` and the new-customer policy floor, so the score may drop — by at most
  `high_value_new_points`: `score(R′) ≥ score(R) − high_value_new_points` — and the decision may become
  less strict (T30–T33). Property tests must generate same-side pairs for the strict property and assert
  the bounded drop for cross-boundary pairs. *(Corrected 2026-11-18, BUG-0011: the first draft claimed
  unconditional monotonicity in `R`, which a property test would falsify.)*
* `prepaid ⇒ score = 0 ∧ decision = auto_approve ∧ reasons = [PREPAID]`.
* `b ≥ blacklist_hard_rule_reports ∧ ¬prepaid ⇒ decision = advance_fee`.
* `0 < p < 1`, `0 ≤ confidence < 1`, `confidence = 0 ⇔ D + R = 0`.

Reason codes (binding): `BLACKLISTED`, `VELOCITY`, `HIGH_VALUE_NEW`, `POOR_ADDRESS`,
`LOYAL_CUSTOMER`, `NEW_CUSTOMER`, `TELEMETRY_DEGRADED`, `PREPAID`; `srs-2.1` adds `DEVICE_REUSE` (ADR-0031), example
detail `"this device placed orders with 3 other phone numbers in 7 days"`. Invariants added for srs-2.1 (property-tested):
monotonic in `d`; `0 < DEVICE_REUSE ≤ device_reuse_points_cap`; with `d = 0` the score equals srs-2's. Points are integers; detail strings are
English templates (not binding), localised by the UI by `code`. Example details:
`"verified reports from 1 merchant"`, `"5 orders across the network in 24 h (2 free)"`,
`"new customer; ৳6,000.00 due > ৳5,000.00"`, `"address looks incomplete (district, area or road missing)"`,
`"3 delivered, 0 refused with you"`, `"no delivery history yet"`,
`"little delivery history (about 1 parcel delivered or refused)"`, `"pathao: timeout"`, `"fully prepaid"`.
Details are shown to merchants (the order's risk card, the assessments list), so they are plain words, never the
scoring's internals: `D`, `R` and `q` stay in the assessment's `inputs` for ops. `NEW_CUSTOMER` counts `D + R` in whole
parcels as the summary does ("no delivery history yet" under half a weighted parcel, "about N" where rounded). An
assessment stored before 2026-12-19 keeps its row (`"D+R = 0.50 < 1"`, `"address quality 0.40 < 0.50"`), and the API
words those two details the same way when it answers (BUG-1020).

---

## 6. Output

`contracts.Risk.Assess(ctx, tenantID, AssessInput) (Assessment, error)` returns and shield persists
(`shield.assessments`, tenant table, one row per assessment; re-assessment after an order change writes a
new row) and publishes `shield.assessment.completed`:

```json
{
  "assessment_id": "0193a3c2-7c1e-7d4a-9b1e-2f6c1a0e9b11",
  "order_id": "0193a3c2-6f00-7aa0-8c2d-0b9b6c3d1e22",
  "model_version": "srs-2",
  "score": 77,
  "decision": "advance_fee",
  "decision_basis": "score",
  "probability": 0.5675,
  "confidence": 0.625,
  "reasons": [
    {"code": "BLACKLISTED", "points": 20, "detail": "verified reports from 1 merchant"}
  ],
  "advance_fee": {"amount_minor": 12000, "currency": "BDT", "mode": "delivery_charge"},
  "inputs": {
    "as_of": "2026-11-17T09:12:44Z",
    "phone_hmac": "a754d293…d2d3",
    "network": {"dnet_w": 0, "rnet_w": 0, "k_other_merchants": 0, "suppressed": false, "participation": true},
    "courier": {"dc": 2, "rc": 8, "providers": {"steadfast": {"delivered": 2, "returned": 8, "cached": true}}},
    "local": {"dl": 0, "rl": 0},
    "blacklist_reports": 1,
    "velocity_24h": 0,
    "order": {"amount_minor": 185000, "currency": "BDT", "prepaid": false, "first_order": true,
              "address_quality": 0.8, "address_parser": "bd-v1", "channel": "messenger"},
    "derived": {"D": 2, "R": 8, "alpha": 1.08, "beta": 4.92, "base": 56.75, "new_customer": false},
    "settings_version": 3
  }
}
```

`probability` and `confidence` are float64, serialised unrounded (the example shows short values);
tests compare them with tolerance `1e-4`. `advance_fee` is present only when `decision = advance_fee`.
The snapshot contains no raw phone and no other merchant's identity.

---

## 7. Test vectors

Unless stated otherwise: `amount` = ৳1,500.00 (`150000`), `q = 0.8`, not prepaid,
`new_customer_policy = auto`, all other inputs 0, default settings. For the PRD-v1 comparison the
history is courier telemetry (`Dc`/`Rc`), which is what PRD v1 used (`D_success = Dc`,
`D_total = Dc + Rc`, `R_count = Rc`).

### 7.1 PRD v1 vs SRS-2 (side by side)

| # | Case | PRD-v1 `S_v1` (arithmetic) | v1 decision | SRS-2 `D`, `R` | `p` | conf | Base | Σadj | **S** | SRS-2 decision | Reasons |
|---|---|---|---|---|---|---|---|---|---|---|---|
| T01 | New customer (no history) | `0.5·(1−0/1)·100 = 50.000` | voice | 0, 0 | 0.1800 | 0.0000 | 18.00 | 0 | **18** | `auto_approve` | NEW_CUSTOMER 0 |
| T02 | 96 delivered / 4 refused | `0.5·(5/101)·100 + 0.35·100 = 2.475 + 35 = 37.475` | voice | 96, 4 | 0.0479 | 0.9434 | 4.79 | 0 | **5** | `auto_approve` | — |
| T03 | 6 delivered / 4 refused | `0.5·(5/11)·100 + 35 = 22.727 + 35 = 57.727` | voice | 6, 4 | 0.3175 | 0.6250 | 31.75 | 0 | **32** | `voice_confirm` | — |
| T04 | 2 delivered / 8 refused | `0.5·(9/11)·100 + 35 = 40.909 + 35 = 75.909` | advance | 2, 8 | 0.5675 | 0.6250 | 56.75 | 0 | **57** | `voice_confirm` | — |
| T05 | 2/8 + 1 blacklist report | `75.909 + 0.15·1 = 76.059` | advance | 2, 8 | 0.5675 | 0.6250 | 56.75 | +20 | **77** | `advance_fee` | BLACKLISTED +20 |
| T06 | No history + velocity 5 | `50.000` (no velocity concept) | voice | 0, 0 | 0.1800 | 0.0000 | 18.00 | +24 | **42** | `voice_confirm` | VELOCITY +24, NEW_CUSTOMER 0 |
| T07 | Prepaid, no history | `50.000` (no prepaid concept) | voice | 0, 0 | 0.1800 | 0.0000 | 18.00 | — | **0** | `auto_approve` | PREPAID |
| T08 | Prepaid, 2/8 history | `75.909` | advance (on an already-paid order) | 2, 8 | 0.5675 | 0.6250 | 56.75 | — | **0** | `auto_approve` | PREPAID |

Worked arithmetic (SRS-2, defaults α = 0.18·6 = 1.08, β = 0.82·6 = 4.92, α + β = 6):

* **T01** `p = (0 + 1.08)/(0 + 0 + 6) = 0.18` → Base 18 → S 18 < 30 → auto_approve. Confidence `0/6 = 0`.
* **T02** `p = (4 + 1.08)/(100 + 6) = 5.08/106 = 0.047925` → Base 4.7925 → S **5**. Confidence `100/106 = 0.9434`.
* **T03** `p = 5.08/16 = 0.3175` → Base 31.75 → S **32** ∈ [30, 70) → voice_confirm. Confidence `10/16 = 0.625`.
* **T04** `p = (8 + 1.08)/16 = 9.08/16 = 0.5675` → Base 56.75 → S **57** → voice_confirm (see §8.1).
* **T05** Base 56.75 + BLACKLISTED `min(40, 20·1) = 20` → raw 76.75 → S **77** ≥ 70 → advance_fee.
* **T06** Base 18 + VELOCITY `min(24, 8·(5−2)) = 24` → S **42** → voice_confirm.
* **T07/T08** prepaid short-circuit: S 0, auto_approve, reasons `[PREPAID]`; `p`/confidence still reported (0.18/0 and 0.5675/0.625).

PRD-v1 arithmetic check: T02 `1 − 96/101 = 5/101 = 0.049505`, `×100×0.5 = 2.4752`, `+ 0.35·min(100, 4·25) = 35`
→ 37.4752. T03 `1 − 6/11 = 0.454545`, `×50 = 22.7273`, `+35` → 57.7273. T04 `1 − 2/11 = 0.818182`, `×50 =
40.9091`, `+0.35·min(100, 200) = 35` → 75.9091. T05 `+0.15` → 76.0591.

### 7.2 SRS-2 edge-case vectors

| # | Case (inputs that differ from defaults) | D | R | p | conf | Base | Σadj | **S** | decision | reasons (in order) | basis |
|---|---|---|---|---|---|---|---|---|---|---|---|
| T09 | new; amount ৳6,000 (`600000`); q = 0.4 | 0 | 0 | 0.1800 | 0.0000 | 18.00 | +18 | **36** | `voice_confirm` | HIGH_VALUE_NEW +10, POOR_ADDRESS +8, NEW_CUSTOMER 0 | score |
| T10 | new; amount exactly ৳5,000.00 (`500000`) — not `>` threshold | 0 | 0 | 0.1800 | 0.0000 | 18.00 | 0 | **18** | `auto_approve` | NEW_CUSTOMER 0 | score |
| T11 | new; amount ৳5,000.01 (`500001`) | 0 | 0 | 0.1800 | 0.0000 | 18.00 | +10 | **28** | `auto_approve` | HIGH_VALUE_NEW +10, NEW_CUSTOMER 0 | score |
| T12 | local `Dl=3, Rl=0` (loyal) | 4.5 | 0 | 0.1029 | 0.4286 | 10.29 | −10 | **0** | `auto_approve` | LOYAL_CUSTOMER −10 | score |
| T13 | local 3/0 + courier `Dc=10` (raw −4.73 clamps to 0) | 14.5 | 0 | 0.0527 | 0.7073 | 5.27 | −10 | **0** | `auto_approve` | LOYAL_CUSTOMER −10 | score |
| T14 | local `Dl=5, Rl=1` (not loyal: Rl > 0) | 7.5 | 1.5 | 0.1720 | 0.6000 | 17.20 | 0 | **17** | `auto_approve` | — | score |
| T15 | local `Dl=2, Rl=8` (local weight 1.5) | 3 | 12 | 0.6229 | 0.7143 | 62.29 | 0 | **62** | `voice_confirm` | — | score |
| T16 | courier 96/4 + `b=2` (hard rule) | 96 | 4 | 0.0479 | 0.9434 | 4.79 | +40 | **45** | `advance_fee` | BLACKLISTED +40 | blacklist_rule |
| T17 | courier 2/8 + `b=3` (cap 40) | 2 | 8 | 0.5675 | 0.6250 | 56.75 | +40 | **97** | `advance_fee` | BLACKLISTED +40 | score |
| T18 | new; `v=3` | 0 | 0 | 0.1800 | 0.0000 | 18.00 | +8 | **26** | `auto_approve` | VELOCITY +8, NEW_CUSTOMER 0 | score |
| T19 | new; `v=2` (within free orders) | 0 | 0 | 0.1800 | 0.0000 | 18.00 | 0 | **18** | `auto_approve` | NEW_CUSTOMER 0 | score |
| T20 | new; `v=10` (8·8 = 64 → cap 24) | 0 | 0 | 0.1800 | 0.0000 | 18.00 | +24 | **42** | `voice_confirm` | VELOCITY +24, NEW_CUSTOMER 0 | score |
| T21 | network: merchant X delivered today (w 1.0), merchant Y refused 180 d ago (w 0.5); K = 2 | 1 | 0.5 | 0.2107 | 0.2000 | 21.07 | 0 | **21** | `auto_approve` | — | score |
| T22 | same two rows but both from merchant X (K = 1 < 2 ⇒ suppressed) | 0 | 0 | 0.1800 | 0.0000 | 18.00 | 0 | **18** | `auto_approve` | NEW_CUSTOMER 0 | score |
| T23 | network: merchants X and Y each delivered once, 360 d ago (w = 0.5² = 0.25 each); K = 2 ⇒ `D+R = 0.5 < 1` | 0.5 | 0 | 0.1662 | 0.0769 | 16.62 | 0 | **17** | `auto_approve` | NEW_CUSTOMER 0 | score |
| T24 | new; `new_customer_policy = voice` | 0 | 0 | 0.1800 | 0.0000 | 18.00 | 0 | **18** | `voice_confirm` | NEW_CUSTOMER 0 | new_customer_policy |
| T25 | new; amount ৳8,000; `new_customer_policy = advance` | 0 | 0 | 0.1800 | 0.0000 | 18.00 | +10 | **28** | `advance_fee` | HIGH_VALUE_NEW +10, NEW_CUSTOMER 0 | new_customer_policy |
| T26 | courier 0/20, `b=1`, `v=5`, q = 0.3 (raw 133.08 clamps to 100) | 0 | 20 | 0.8108 | 0.7692 | 81.08 | +52 | **100** | `advance_fee` | BLACKLISTED +20, VELOCITY +24, POOR_ADDRESS +8 | score |
| T27 | courier 0/2 — Base is exactly 38.5 (rounding rule) | 0 | 2 | 0.3850 | 0.2500 | 38.50 | 0 | **39** | `voice_confirm` | — | score |
| T28 | courier 6/4, q = 0.3 | 6 | 4 | 0.3175 | 0.6250 | 31.75 | +8 | **40** | `voice_confirm` | POOR_ADDRESS +8 | score |
| T29 | prepaid; courier 0/20; `b=3` (prepaid beats hard rule) | 0 | 20 | 0.8108 | 0.7692 | 81.08 | — | **0** | `auto_approve` | PREPAID | prepaid |
| T30 | network: merchants X and Y each refused once, 180 d ago (w = 0.5 each, K = 2, `Rnet_w = 1.0`); amount ৳6,000 — **not** new (`D+R = 1`) | 0 | 1 | 0.2971 | 0.1429 | 29.71 | 0 | **30** | `voice_confirm` | — | score |
| T31 | same two refusals but 181 d ago (w = 0.4981 each, `Rnet_w = 0.9962`); amount ৳6,000 — new (`D+R < 1`) | 0 | 0.9962 | 0.2968 | 0.1424 | 29.68 | +10 | **40** | `voice_confirm` | HIGH_VALUE_NEW +10, NEW_CUSTOMER 0 | score |
| T32 | as T30 (`Rnet_w = 1.0`), default amount, `new_customer_policy = advance` | 0 | 1 | 0.2971 | 0.1429 | 29.71 | 0 | **30** | `voice_confirm` | — | score |
| T33 | as T31 (`Rnet_w = 0.9962`), default amount, `new_customer_policy = advance` | 0 | 0.9962 | 0.2968 | 0.1424 | 29.68 | 0 | **30** | `advance_fee` | NEW_CUSTOMER 0 | new_customer_policy |

Notes on specific vectors:

* **T21** `p = (0.5 + 1.08)/(1.5 + 6) = 1.58/7.5 = 0.210667`; confidence `1.5/7.5 = 0.2`.
* **T23** `Dnet_w = 0.25 + 0.25 = 0.5`; `p = 1.08/6.5 = 0.166154`; confidence `0.5/6.5 = 0.0769`.
  `D + R = 0.5 < 1` ⇒ NEW_CUSTOMER applies although there is some (old) history — stale evidence decays
  back towards "new".
* **T22** is the privacy guard: the rows exist but come from a single other merchant, so the network
  signal is suppressed entirely and the customer is treated as new.
* **T27** guards the rounding rule: `p = 3.08/8 = 0.385`, Base = 38.5 exactly → **39** with half-away-from-zero;
  Python's built-in `round(38.5)` returns 38 (banker's rounding) and would fail this vector.
* **T16** shows the hard rule overriding a good history: the score alone (45) would be voice_confirm.
* **T30–T33** pin the **new-customer boundary** (`D + R = new_customer_evidence = 1`). Ages are exact
  multiples of 86 400 s before `as_of`, so `w(180 d) = 0.5` exactly and `Rnet_w = 1.0` exactly in T30/T32.
  T30: `p = 2.08/7 = 0.297143`, confidence `1/7 = 0.142857`. T31: `w(181 d) = 0.5^(181/180) = 0.498078`,
  `Rnet_w = 0.996157`, `p = 2.076157/6.996157 = 0.296757`, confidence `0.142386`. Slightly *older* (weaker)
  evidence keeps the customer "new", so T31 scores **higher** than T30 (40 vs 30) and T33 is stricter than
  T32. This is the documented, bounded non-monotonicity of §5 (BUG-0011); `srs-3` may replace the step
  with a smooth evidence ramp.

### 7.3 srs-2.1 vectors (DEVICE_REUSE, ADR-0031)

Defaults as above, `srs-2.1` (shield.device_reuse on) unless stated, `d` the device's other phone numbers (§3.8).
Every T01 to T33 row also holds under srs-2.1 with `d = 0` (the unit test runs them both ways).

| # | Case | D | R | Base | Σadj | **S** | decision | reasons (in order) | basis |
|---|---|---|---|---|---|---|---|---|---|
| T34 | new; `d = 1` (below k = 2) | 0 | 0 | 18.00 | 0 | **18** | `auto_approve` | NEW_CUSTOMER 0 | score |
| T35 | new; `d = 2` | 0 | 0 | 18.00 | +5 | **23** | `auto_approve` | DEVICE_REUSE +5, NEW_CUSTOMER 0 | score |
| T36 | new; `d = 4` (5·3 = 15) | 0 | 0 | 18.00 | +15 | **33** | `voice_confirm` | DEVICE_REUSE +15, NEW_CUSTOMER 0 | score |
| T37 | new; `d = 9` (5·8 = 40 → cap 15) | 0 | 0 | 18.00 | +15 | **33** | `voice_confirm` | DEVICE_REUSE +15, NEW_CUSTOMER 0 | score |
| T38 | srs-2 (flag off); `d = 9` | 0 | 0 | 18.00 | 0 | **18** | `auto_approve` | NEW_CUSTOMER 0 | score |
| T39 | courier 6/4; `d = 3` | 6 | 4 | 31.75 | +10 | **42** | `voice_confirm` | DEVICE_REUSE +10 | score |
| T40 | new; `v = 5`, `d = 2` | 0 | 0 | 18.00 | +29 | **47** | `voice_confirm` | VELOCITY +24, DEVICE_REUSE +5, NEW_CUSTOMER 0 | score |
| T41 | prepaid; `d = 9` | 0 | 0 | 18.00 | — | **0** | `auto_approve` | PREPAID | prepaid |

Implementation note: the scoring core should be a **pure function** `Score(inputs, settings) Assessment`
(no I/O), tested with these vectors; input gathering (§3) is tested separately against fixtures.

---

## 8. Behaviour notes and known limitations

### 8.1 Small mixed histories are not auto-escalated to advance fee

T04 (2 delivered / 8 refused via couriers) scores **57 → voice_confirm**; PRD v1 gave 75.9 → advance fee.
With prior strength k = 6, ten observations move the estimate from 0.18 to 0.5675 but not past 0.70. This
is deliberate: the voice call is cheap and itself a strong filter (a customer who intends to refuse
frequently declines or does not answer, and `voice_exhausted_action` escalates to advance fee). The same
history observed by the merchant itself (T15, weight 1.5) scores 62. Merchants with low risk appetite can
lower `high_threshold` (e.g. to 55); the calibration programme (§9) decides whether the default should move.

### 8.2 Source overlap (double counting)

A parcel the merchant shipped with Steadfast appears in merchant-local history **and** in Steadfast's
`CustomerHistory`; a network outcome may also appear in courier telemetry. SRS-2 accepts this overlap
(no parcel-level join is possible across couriers without sharing raw phones). Effect: evidence is
somewhat over-weighted (confidence too high), not biased in direction. Calibration measures it; `srs-3`
may subtract the merchant's own courier-booked parcels from `Dc/Rc` per provider.

### 8.3 Other limitations

* Courier telemetry has no timestamps → no recency weighting for `Dc/Rc`.
* `q` measures address completeness, not deliverability; a complete but fake address scores well.
* Velocity cannot distinguish a reseller (legitimately ordering a lot) from a prank; merchants can mark
  contacts as trusted (`LOYAL_CUSTOMER` via local history covers repeat good customers).
* Shared phones (family members) and SIM recycling blur identity; recency weighting and expiry limit the damage.

---

## 9. Calibration plan

**Labels.** When an order reaches a terminal state, shield joins it to its last assessment:
`y = 1` for `refused`/`returned`, `y = 0` for `delivered`; pre-dispatch `cancelled` orders are
unlabelled (tracked separately as "prevented or abandoned"). Labels and assessments are retained for
`network_max_age_days`.

**Selective-labels problem.** Orders routed to voice/advance and then cancelled never produce a label,
so naive metrics over-estimate model quality. Mitigations: (1) report metrics per decision band;
(2) optional, merchant-consented exploration — for a small fraction (≤ 2 %) of orders in the lowest
voice band (score 30–39) the call is skipped, with inverse-propensity weighting in analysis; (3) compare
against tenants with `network_participation = false` as a natural control.

**Metrics** (weekly, per tenant and global, shown in the ops Shield panel):

* **Brier score** `BS = (1/N) Σ (p_i − y_i)²` (lower is better). Reference: a constant predictor equal
  to the observed base rate μ scores `μ(1−μ)` (0.1476 at μ = 0.18) — SRS-2 must beat it; report the
  Brier skill score `1 − BS/(μ(1−μ))`. Also log loss and ROC-AUC for discrimination.
* **Reliability diagram:** 10 equal-width bins of `p`; per bin, mean predicted `p` vs observed refusal
  rate with Wilson 95 % intervals; expected calibration error `ECE = Σ (n_b/N)·|ȳ_b − p̄_b|`.
* Calibration-in-the-large: mean `p` vs observed rate; re-estimate `prior_refusal_rate` monthly from
  first-time customers' observed refusal rate (by country pack and, later, category).
* Business KPIs: refusal rate among auto-approved orders, voice-call rate and confirm rate,
  advance-fee request rate, payment conversion and abandonment, net refusal loss per 100 orders.

**Threshold selection by expected cost.** Let `L` = loss from a refusal (two-way delivery + handling,
e.g. ৳150), `c_v` = full cost of a voice confirmation including lost conversions (e.g. ৳12), `e_v` =
share of would-be refusals the call prevents (e.g. 0.6). Voice confirmation pays off when
`p · e_v · L > c_v`, i.e. `p > c_v/(e_v·L)` = 12/(0.6·150) ≈ **0.13** in this example; the analogous
break-even for advance fee uses its abandonment cost. These inputs are measured per tenant; thresholds
are then set on `score ≈ 100·p` plus adjustments. *(Example numbers are illustrative assumptions, not
measurements.)*

**A/B tests.** Thresholds and adjustment sizes are tested with order-level randomisation inside
consenting tenants (arms recorded in the assessment snapshot as `settings_version` + `experiment_arm`),
primary metric = net refusal loss per 100 orders, guardrails = conversion rate and complaint rate.
Minimum run: until each arm has ≥ 400 labelled outcomes in the affected band.

**As built (2026-12-25, public beta D6).** The daily job `shield.calibration_snapshot` (its first run when the schedule is
created; the ops action of the same key runs it now, for all workspaces or one) computes, per workspace with a recorded outcome, the snapshot of the
day: every order with an outcome in `shield.local_outcomes` (`delivered` y = 0, `refused`/`returned` y = 1) in the
trailing `calibration_window_days` (90), labelled with its **last assessment before the outcome**; orders without one,
prepaid orders (`decision_basis = prepaid`: nothing was at risk on delivery) and seeded demo rows are left out.
`shield.calibration_snapshots` keeps, per workspace and UTC day (recomputing a day replaces it), the **sums** the
metrics are made of: N, refusals, Σp, Σ(p − y)², Σ log loss, ten equal-width bins `{n, refused, Σp}`, the same sums per
decision band and per `model_version`, and a 100-bin histogram of p by label. Derived on read: Brier, the reference
μ(1 − μ) and the Brier skill score, log loss, ECE and the reliability bins with Wilson 95 % intervals, calibration in
the large (mean p against μ), ROC-AUC from the histogram (ties within a bin count half). Because sums add, the ops
network view combines every workspace's latest snapshot exactly; it shows its sums and verdict counts only from
`contracts.CalibrationMinWorkspaces` (3) workspaces with labelled orders (below, `suppressed`: one or two workspaces'
sums would be their own figures, or one audited read away from them). A snapshot is **ready** from `calibration_min_labels`
(400) labels; each one publishes `shield.calibration.snapshot_computed` (aggregates only). Merchants read theirs at
`GET /v1/shield/calibration` (console: Shield → Calibration); operators read the network at
`GET /ops/v1/shield/calibration` (added up, the workspaces counted by verdict, none named; suppressed below 3 workspaces with labelled orders) and a workspace at `GET /ops/v1/tenants/{id}/shield/calibration` (reason required,
audited). Rule (shield.md §9 and §10.3): no SRS-2 weight changes and `shield.device_reuse` is not switched on for a
workspace without a ready snapshot as the baseline; afterwards the per-model rows compare `srs-2.1` with `srs-2`.
Not built yet: the exploration arm, the per-district disparity report of §12, the monthly re-estimate of μ0.

**Promotion to `srs-3`.** When ≥ 50 000 labelled outcomes exist, a supervised model (gradient-boosted
trees or regularised logistic regression on the same features + time/category features) is trained and
must beat `srs-2` on held-out Brier score and ECE before an ADR adopts it; reason codes remain (SHAP-style
attributions mapped to codes).

---

## 10. Verification state machine (voice confirmation + advance fee)

Shield drives verification after sales moves an order to `pending_verification` (shield consumes
`sales.order.pending_verification` — shield depends on sales, not vice versa) and moves the order with
`contracts.Orders.Transition`. Shield-internal state lives in `shield.verifications` (tenant table).

```mermaid
stateDiagram-v2
    [*] --> assessing: sales.order.pending_verification
    assessing --> approved: decision = auto_approve
    assessing --> voice_pending: decision = voice_confirm (order to voice_confirming)
    assessing --> advance_pending: decision = advance_fee (order to advance_required)

    state "voice confirmation" as voice {
        voice_pending --> calling: attempt n scheduled outside quiet hours
        calling --> confirmed: customer confirms (speech or DTMF 1)
        calling --> address_corrected: confirms and gives a corrected address
        calling --> declined: customer cancels (speech or DTMF 2)
        calling --> retry_wait: no answer, busy, failed or unclear (n < voice_max_attempts)
        retry_wait --> calling: after voice_retry_interval
        calling --> exhausted: no conclusive answer and n = voice_max_attempts
    }

    confirmed --> approved
    address_corrected --> approved: address update published
    declined --> rejected: customer-initiated
    exhausted --> advance_pending: voice_exhausted_action = advance_fee (default)
    exhausted --> manual_review: voice_exhausted_action = manual_review
    exhausted --> rejected: voice_exhausted_action = cancel (merchant opt-in)

    state "advance fee" as adv {
        advance_pending --> awaiting_payment: wallet payment created, checkout link sent
        awaiting_payment --> awaiting_payment: payment failed or reminder sent
        awaiting_payment --> paid: wallet confirms amount >= fee (server-side verify)
        awaiting_payment --> expired: advance_fee_ttl_hours elapsed
    }

    paid --> approved: dispatch SLA timer starts
    expired --> manual_review: advance_fee_expired_action = manual_review (default)
    expired --> rejected: advance_fee_expired_action = cancel (merchant opt-in)
    manual_review --> approved: merchant approves
    manual_review --> rejected: merchant cancels

    approved --> [*]: order to ready_for_dispatch
    rejected --> [*]: order to cancelled (reason recorded)
```

| Shield state | Order status (contract §7) | Timers / settings | Events (shield) |
|---|---|---|---|
| `assessing` | `pending_verification` | — | `shield.assessment.completed` |
| `voice_pending`, `calling`, `retry_wait` | `voice_confirming` | `voice_max_attempts` 3, `voice_retry_interval_minutes` 30, quiet hours 21:00–09:00 (tenant TZ) | `shield.voice_call.scheduled`, `shield.voice_call.completed` (outcome) |
| `manual_review` | unchanged (`voice_confirming` or `advance_required`; shown in the console Shield queue) | — | `shield.verification.review_requested` |
| `advance_pending`, `awaiting_payment` | `advance_required` | `advance_fee_ttl_hours` 24, reminder at 6 h | `shield.advance_fee.requested`, `shield.advance_fee.paid`, `shield.advance_fee.expired` |
| `approved` | → `ready_for_dispatch` | advance-paid orders: `dispatch_sla_hours` 48 until `dispatched` | (sales emits `sales.order.ready_for_dispatch`); `shield.dispatch_sla.breached` |
| `rejected` | → `cancelled` | — | (sales emits `sales.order.cancelled`) |

Rules:

* **Contract clarification (ADR-0009, D-044):** escalation `voice_confirming → advance_required` must be a
  valid sales transition.
* Voice calls: `integrations/telephony.PlaceCall` with a script from owletly-brain `/v1/voice/script`
  (language `voice_language`); one job per attempt with `unique_key = order_id:attempt`; results arrive by
  verified telephony webhook. Calls are never placed during quiet hours — they are deferred to the window end.
* Advance fee: `integrations/wallet.CreatePayment` (idempotency key `order_id:advance:attempt`), link via
  `contracts.Links.IssueOrderLink` (signed, expiring at the TTL) and delivery via `contracts.Messenger`
  on the customer's channel. Payment is accepted only after server-side verification with the wallet
  (execute/query), never on a client redirect alone; amount and currency must match.
* Late payment after `expired`: recorded as an unallocated customer advance; merchant either reinstates
  the order (manual) or refunds (wallet refund action). Never silently dropped.
* **Shield never cancels an order on its own initiative by default** (PRD v2 §5.5). The only paths to
  `rejected` are a customer's explicit decline on the call, a merchant decision (`manual_review`, override)
  or a merchant-chosen automatic policy (`voice_exhausted_action = cancel`, `advance_fee_expired_action =
  cancel`), each recorded as the cancellation reason. Defaults route to `manual_review`/advance fee.
  *(Corrected 2026-11-18, BUG-0012: the first draft cancelled automatically on advance-fee expiry.)*
* **Dispatch SLA for advance-paid orders** (PRD v2 §5.5 compliance guard, Bangladesh Digital Commerce
  Operation Guidelines — exact obligations to be confirmed with counsel): when an order whose advance was
  paid has not reached `dispatched` within `dispatch_sla_hours` (default 48) of `paid`, shield emits
  `shield.dispatch_sla.breached`, alerts the merchant in the console and offers the wallet refund action;
  the refund itself is a merchant/ops decision (never automatic in `srs-2`).
* Merchant override at any state: approve or cancel, with mandatory reason, audited
  (`audit.Entry{action: "shield.override"}`), emitted as `shield.verification.overridden`.
* If the order is cancelled elsewhere (customer or merchant), shield aborts pending calls/payments
  (consumes `sales.order.cancelled`).
* If the shield module is **disabled** for a tenant, sales itself moves `pending_verification →
  ready_for_dispatch`. If shield is **kill-switched**, orders wait in `pending_verification`; on release
  shield processes the backlog (events are retained by the outbox/JetStream).

---

## 11. Advance-fee amount

```text
if advance_fee_mode = "delivery_charge":
    base_minor = order.delivery_charge_minor if order.delivery_charge_minor > 0
                 else default_delivery_charge_minor
else:  # "percent"
    base_minor = order.total_minor · advance_fee_percent / 100      (exact rational, not rounded yet)

fee_minor = ceil(base_minor / advance_fee_round_to_minor) · advance_fee_round_to_minor   # round UP to ৳10
fee_minor = min(fee_minor, order.total_minor)
if order.amount_due_minor is known:                        # total − paid; an order's is always known
    fee_minor = min(fee_minor, order.amount_due_minor)     # never more than is still owed (2026-12-12); 0 → no fee
if advance_fee_cap_minor > 0:
    fee_minor = min(fee_minor, advance_fee_cap_minor)      # country-pack / tenant cap (PRD v2 §5.5)
```

Integer implementation of the percent case (no floats):
`fee_minor = ceil_div(total_minor · percent, 100 · step) · step` with `ceil_div(a, b) = (a + b − 1) / b`
for `a ≥ 0`. Free delivery promotions still collect the default delivery charge as the advance, because
the advance protects the merchant's return cost. The cap is applied after rounding, so a cap that is not a
multiple of the step yields an unrounded fee (the cap is a legal/policy maximum and wins). With the
default `advance_fee_cap_minor = 0` no cap applies; the BD country pack value is to be confirmed with counsel.

The amount-due cap (added 2026-12-12, BUG-0198) keeps a partially prepaid order from being asked more than it still
owes; the base (percent of the total, or the delivery charge) is unchanged, so a delivery charge paid upfront is still
asked again in `delivery_charge` mode when more than that is due (reducing the base by earlier payments is a product
policy, not decided). The cap is applied again when an attempt is requested (the assessment's fee may predate a
payment, and sales does not tell shield about payments), and an open attempt is re-checked when the shopper pays, when
its link is sent and before its reminder: one asking more than is still due is replaced by one for the amount due
(BUG-1011, 2026-12-18). An order's amount due is always known, so `0` means paid in
full: no advance is asked and the verification goes to manual review ("nothing is left to collect"), and a merchant
override amount above the amount due, ৳0 included, is refused (`exceeds_due`). The amount due is unknown only for
inputs that do not carry one (a what-if simulation or an assess call with `amount_minor` 0, the seed's rebuilt
history): no due cap then. The score is unchanged, so `model_version` stays `srs-2` (header, amendment 2026-12-12).

| Mode | Order | Computation | Fee |
|---|---|---|---|
| delivery_charge | delivery charge ৳120.00 | 12000 → already a multiple of 1000 | **৳120** (`12000`) |
| delivery_charge | delivery charge ৳125.00 | ceil(12500/1000)·1000 = 13000 | **৳130** |
| delivery_charge | free delivery (0) | default 12000 | **৳120** |
| percent 10 % | total ৳2,350.00 (`235000`) | 235000·10/100 = 23500 → ceil(23.5)·1000 | **৳240** (`24000`) |
| percent 10 % | total ৳1,999.00 (`199900`) | 19990 → ceil(19.99)·1000 | **৳200** (`20000`) |
| percent 15 % | total ৳6,000.00 (`600000`) | 90000 | **৳900** (`90000`) |
| delivery_charge | delivery charge ৳120.00, total ৳1,500.00, ৳50.00 still due | min(12000, 150000, 5000) | **৳50** (`5000`) |
| percent 10 % | total ৳6,000.00, ৳300.00 still due | min(60000, 30000) | **৳300** (`30000`) |
| delivery_charge | delivery charge ৳120.00, total ৳1,500.00, paid in full (৳0 due) | min(12000, 150000, 0) | **none** (`0`: manual review) |

Accounting: a paid advance is a **customer advance (liability)** until the invoice is issued, then applied
against the receivable; if the order is later refused, the merchant's policy decides whether the advance
is retained (other income offsetting the return fee) or refunded (books, overview.md §6.3).

---

## 12. Fairness and privacy

* **No protected attributes or proxies by design.** SRS-2 uses delivery behaviour, order value, address
  completeness and velocity only. It does not use name, gender, religion, ethnicity, profile photos,
  language/script, district or neighbourhood as risk terms. `q` measures completeness, not location.
* **Disparity monitoring.** Decision rates (voice/advance) and false-positive rates (advance-fee
  requested but customer has `y = 0` history elsewhere) are reported by division/district and by channel
  quarterly; a material disparity triggers review of the adjustment causing it.
* **Recourse.** The advance fee is part payment applied to the order, not a penalty; customers can reach
  the merchant from the checkout page. Blacklist reports require evidence, expire, can be withdrawn and
  can be disputed via Owletly support (ops action to reject a report).
* **Transparency.** Merchants see the score, decision and reason codes; customers see only a neutral
  message ("a small advance is needed to confirm this cash-on-delivery order"), never network details.
* **Data minimisation.** Network tables hold `phone_hmac`, outcome, timestamps and contributor id only;
  retention `network_max_age_days` (730). Contributor ids are never exposed in APIs.
* **Privacy controls.** HMAC pseudonymisation (ADR-0010), k-threshold (§3.1), give-to-get participation
  (`network_participation`), tenant isolation for all assessment data (RLS). Compliance with Bangladesh's
  personal-data-protection law as enacted at the time of launch is confirmed with counsel before GA.

---

## 13. Operations

* **Ops console** (ADR-0014): all §4 settings per tenant; actions `shield.reassess_order`,
  `shield.verify_blacklist_report`, `shield.reject_blacklist_report`, `shield.purge_courier_cache`,
  `shield.recompute_local_outcomes` (dangerous, confirm); custom panel with score distribution,
  decision mix, calibration charts. As built: `shield.calibration_snapshot` (compute now) and the ops module page's
  calibration card (§9).
* **Metrics:** `shield_assessments_total{decision,basis}`, `shield_score` histogram,
  `shield_assess_duration_seconds`, `shield_courier_history_errors_total{provider}`,
  `shield_voice_calls_total{outcome}`, `shield_advance_fee_total{state}`.
* **Latency budget:** assessment p95 < 300 ms excluding courier calls; < 2.8 s including a cold courier lookup.
* **Incidents:** "mass false-positive fraud blocks" (sudden jump in advance-fee rate) is SEV2 — mitigate
  by raising `high_threshold` or setting `voice_exhausted_action = manual_review` for affected tenants,
  or engaging the shield kill switch (orders then wait in `pending_verification`). See
  `kb/logbook/incidents/README.md` and `kb/runbooks/kill-switch.md`.
