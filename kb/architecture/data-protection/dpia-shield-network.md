# DPIA — the shield network ledger

> Status: **living** (assessment as built, 2026-12-23) · Owner: Shield team with Architecture / Security · Not a legal
> conclusion: this records the processing, the risks and the controls so that counsel can judge it. Design:
> [fraud-scoring.md](../fraud-scoring.md) (SRS-2, binding), [shield.md §3, §4, §10](../modules/shield.md),
> [security.md §5](../security.md#5-phone-pseudonymisation) and [§6](../security.md#6-data-protection), ADR-0010
> (phone pseudonymisation), D-049 (the network tables), D-746 (platform orders stay merchant-local), D-1687 (pepper
> versioning).

## 1. Why this processing gets an assessment

Everywhere else Owletly holds a shop's data **for the shop**. The network ledger is different: outcomes of
cash-on-delivery orders contributed by many shops are pooled so that a new order's risk can be scored against what
happened to the same phone number at other shops. Owletly decides its purpose, its keys and its retention; the shops
cannot read it and the shoppers never agreed to it with Owletly directly. security.md §6.5 puts it as Owletly acting as
"controller (fiduciary)" for the ledger — the role counsel has to confirm. The processing scores individuals, affects
whether a shop ships their order unconditionally or asks for an advance fee (or refuses), and covers people in
Bangladesh first (PDPO 2025) and later other country packs.

## 2. The processing

| | |
|---|---|
| Purpose | fraud and non-delivery risk on cash-on-delivery orders: the SRS-2 score and its reasons for the shop placing the order (fraud-scoring.md). Purpose limitation: the ledger is read only through the scoring functions; no other module and no operator screen lists it (`security.md` §6.2) |
| Data subjects | shoppers who placed a COD order at a participating shop on Owletly's own surfaces (closer conversations, checkout links, live sessions, POS, manual and web orders) or on the shop's own WooCommerce shop when that shop shows the network notice (`network_share_woocommerce`, and the notice version recorded on the order by Owletly's snippet, D-1686); shoppers a participating shop reported for a fake order |
| Data held | `shield.network_outcomes`: `phone_hmac`, `pepper_version`, `contributor_hmac`, `order_key`, the outcome (`delivered`, `refused` or `returned`) and when it occurred — no amount, no product; `shield.network_orders`: `order_key`, `phone_hmac`, placement time (velocity); `shield.network_blacklist`: `phone_hmac`, `contributor_hmac`, status, `verified`, `shared`, expiry. **No name, address, tenant id, order id or raw phone** (data-model.md §4.7: "no PII, no tenant ids"; shield migration 0001) Since 2026-12-25 (beta D6, [ADR-0031](../../adr/0031-device-reuse-signal-and-calibration.md)), where a shop switches `shield.device_reuse` on: `shield.network_devices`: `device_hmac` (a keyed pseudonym of a random code Owletly's checkout page keeps in the browser, never the code and nothing read from the device), `phone_hmac`, `contributor_hmac`, `order_key`, the placement time |
| Keys | `phone_hmac = HMAC(OWLETLY_PII_PEPPER, E.164 phone)` with `pepper_version` (ADR-0010; `shield/domain.go` `pepperVersion`); `contributor_hmac = HMAC(pepper, 'tenant:' + id)`; `order_key = HMAC(pepper, 'order:' + id)`. The pepper lives in the server environment only (D-1676), never in the database or the KB |
| Source | the shops' sales outcomes (`sales.order.*` events → `onOutcome`) and their blacklist reports, after the provenance check (`provenance.go`): orders imported from Shopify, Daraz, Amazon, the Meta catalog, Whop, Google and other platforms **never** reach the ledger (D-746, the platforms' terms); the hourly job `shield.network_provenance` withdraws rows contributed before that rule |
| Readers | only the scoring path, through `SECURITY DEFINER` SQL functions (`net_signals` and friends) that return **aggregates** with the requesting shop's own rows excluded and a **k-threshold** applied (fraud-scoring.md; `T22` privacy guard); the runtime role has no direct read on the tables (RLS enabled, no policy) |
| Output to a shop | a score and reason codes ("several refused deliveries in the last months"), never the phone number, the other shops or the other orders (policy draft §5.4) |
| Give-to-get | a shop that does not participate (`network_sharing` off → `network_participation = false`) neither contributes nor receives; its own reports count for itself only. A what-if simulation may narrow network access, never widen it (R10 review finding) |
| Retention | outcomes and placements 730 days (`network_max_age_days`, daily `shield.purge_network`); reports expire after 365 days (`blacklist_report_ttl_days`) — [retention-schedule.md](retention-schedule.md) R01, R02; device sightings 30 days (`contracts.DeviceKeyRetention`, the same daily job; R34) |
| Erasure | on a verified data-subject request: `shield.network_erase_phone` deletes every merchant's outcomes, placements and reports for the pseudonym, by number (hashed with the current pepper) or by `phone_hmac` (a forwarded request or a previous pepper version); audited with a prefix of the pseudonym, never the number (`shield.network.phone_erased`). A shop's erasure of a contact withdraws **that shop's** contributions (`crm.contact.archived` reason=erasure) Both take the pseudonym's device sightings too (since 2026-12-25). |
| Residency | one logical region per tenant; pseudonyms never cross a country pack's border without that pack's rules (security.md §6.6); the beta runs in Singapore for Bangladesh and Australia (D-1688) |

## 3. Necessity and proportionality (facts for counsel)

* **Why pooled.** A shop's own history cannot see a shopper's first order at that shop; non-delivery on COD is the
  dominant cost of Bangladeshi social commerce (PRD v2 §2). The ledger gives the base rate per pseudonym across shops.
* **Why pseudonyms and not less.** Scoring needs to join outcomes of the same person across shops; the phone number is
  the only identifier every COD order carries. A keyed HMAC lets the join happen without storing the number; the key
  is outside the database, so a database copy alone yields no numbers.
* **Why aggregates with a k-threshold.** A shop sees only counts over enough distinct contributors, so one shop cannot
  learn another shop's single outcome about a shopper; the requester's own rows are excluded so it cannot read back its
  own contribution dressed as the network's.
* **Why 730 days.** The recency weighting of SRS-2 discounts old outcomes to near zero before two years; older rows add
  cost and risk without signal. Reports (an accusation) live a shorter year and expire unless verified.
* **What the score does not do.** It never blocks a shopper from buying: it tells the shop whether to ship
  unconditionally, ask for an advance fee or confirm by call. The shop decides and can override (audited). There is no
  automated refusal without a human step at the shop (ai.md and shield.md §3: manual review paths).
* **Platform orders excluded.** Data a platform's terms limit to that merchant never reaches the pool (D-746).

## 4. Risks and controls

| # | Risk | Likelihood / impact (engineering view) | Controls as built | Residual |
|---|---|---|---|---|
| 1 | Re-identification of a pseudonym (a dictionary of phone numbers hashed with the pepper) | low / high | the pepper is a server secret (sops+age `.env`, D-1687), never in the database, logs or backups; rotation with `pepper_version` so old rows can be re-keyed or erased; a database dump alone gives no numbers | anyone holding the pepper and a dump can re-identify: the pepper's custody (two custodians, Bitwarden) is the control |
| 2 | A shop learns about a shopper more than the score (another shop's outcome, the other shops) | low / medium | aggregates only, k-threshold, own-row exclusion, `SECURITY DEFINER` functions, no table read for the runtime role, tested in SQL (`T21`/`T22`, `TestReviewRLSCoverageAndIsolation`) | a shop with many outcomes about one phone can infer the rest of a small aggregate: the k-threshold's value is the knob (fraud-scoring.md) |
| 3 | A wrong or malicious outcome or report harms a shopper (a fee demanded, an order refused) | medium / medium | reports count only when verified from the reporter's own outcome; unverified ones expire; the merchant's own rows weigh ×1.5 only for itself; the shop can override with a reason (audited); the shopper can ask the shop (crm erase) or Owletly (network erase) | no shopper-facing appeal path exists yet; the policy draft §10 tells them to write to privacy@ |
| 4 | Data from a platform reaches the pool against that platform's terms | low (after P2v) / high | provenance per order, withdrawal job, merchant-local reports for platform orders, tests `TestNetworkProvenance`, `TestBlacklistReportOnAPlatformOrderStaysLocal` | a report filed by phone with no order cited is shared whatever channel the shopper came from (shield.md §10.1 "not covered"; founders' question) |
| 5 | The pool outlives its usefulness or a shopper's expectation | low / low | 730 / 365-day purges, daily; erasure on request; a shop leaving the network stops contributing (its past rows stay until they age out or the shop erases the contact) | a shop's withdrawal does not delete its past contributions at once: by design (the pool's integrity); counsel to confirm |
| 6 | Cross-border processing of Bangladeshi shoppers' pseudonyms on a Singapore server | — / legal | pseudonymised, encrypted in transit, single region; the Bangladesh ordinance's localisation duties are an open research question (legal/bangladesh-payments-and-bkash.md §4.9, Q15) | counsel |
| 7 | The ledger is read for another purpose (marketing, a shopper lookup screen) | low / high | no API, no ops screen, no export of the network tables (the workspace export covers tenant tables only; the network tables have no `tenant_id`); erasure is the only operator action and it is audited | a future feature must come back to this assessment first |
| 9 | The device code tracks a shopper beyond fraud checks, or makes two honest shoppers look like one device (beta D6) | low / medium | a random per-browser code, not a fingerprint (identical phone models never collide); collected only on Owletly's own checkout page, only for a shop that switched `shield.device_reuse` on (no other shop's page makes or sends a code) and only under the notice version that names it; stored only as a pseudonym, 30 days everywhere; counted only as "other phone numbers in the window" with the k-threshold for other shops, never a list; bounded points (≤ 15 by default); off unless a shop switches `shield.device_reuse` on; tests `TestDeviceReuseSignal`, `TestDeviceKeyOnTheOrdersConsent` | resettable by the shopper (private window): the signal catches careless fraud only, by design |
| 8 | A breach of the database | low / high | the pseudonyms give no numbers without the pepper; a personal-data breach is at least SEV2 (incident runbook); backups encrypted client-side | as risk 1 |

## 5. Transparency as built

* The policy draft §5.4 describes the network, the pseudonym, the expiry (2 years / 1 year) and the shop's opt-out.
* The shopper-page footer (`legal/drafts/shopper-page-footer.md`) and the checkout's consent step name the shop's
  policies; the network notice on a WooCommerce shop is the condition for sharing those orders.
* Since notice version 2026-12-25 (beta D6) the shopper-page notice §3 also names the device code Owletly's checkout
  page keeps in the browser and its 30 days, conditionally ("if {shop} has turned on the device check"), since only a
  shop with `shield.device_reuse` on collects it; an order taken under an earlier version never carries one.
* The shopper's route to erasure is privacy@ (dsr-runbook.md §4); the shops' route for their own contribution is the
  contact erasure.

## 6. Open questions for counsel (recorded, not answered here)

1. Owletly's role for the ledger (controller / fiduciary) and the lawful basis for pooling without the shopper's direct
   consent to Owletly; whether the shop's checkout notice suffices.
2. Whether a keyed pseudonym held with the key on the same server counts as personal data for the APPs and the PDPO
   (it does for Owletly's own handling: treated as personal data throughout).
3. The localisation question for Bangladeshi data on a Singapore server (D-1688 chose Singapore pending this).
4. Whether a shopper needs a formal objection or review path for the score beyond privacy@ (risk 3).
5. Whether a shop's past contributions must be deleted when the shop leaves the network (risk 5).

## 7. Review triggers

Re-run this assessment when: the pepper or its custody changes; the k-threshold or recency weights change
(fraud-scoring.md is binding: an ADR); a new source of outcomes or a new reader is added; a country pack other than
Bangladesh or Australia joins; the retention changes; counsel answers §6.
