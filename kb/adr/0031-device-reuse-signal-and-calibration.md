---
status: "proposed"
date: 2026-12-25
decision-makers: ["Platform architect", "Shield lead"]
consulted: ["Security reviewer (privacy of the device code)", "Founders (the shopper notice text, B-07)"]
informed: ["All engineers", "Support"]
supersedes: []
superseded-by: ""
tags: [shield, fraud, privacy, calibration, public-beta]
---

# ADR-0031: The device-reuse signal (srs-2.1) and the calibration programme

> **Proposed 2026-12-25** with the public beta's track D, task D6. Built behind the flag `shield.device_reuse` (off by
> default) and the daily job `shield.calibration_snapshot`. The binding spec is
> [fraud-scoring.md](../architecture/fraud-scoring.md) §3.8 (the signal), §4 (its settings), §5 (the reason code), §7.3
> (test vectors T34 to T41) and §9 (calibration as built). It asks for acceptance; nothing changes for a workspace until
> an operator switches the flag on.

## Context and Problem Statement

SRS-2 (ADR-0009) sees a customer through one key, the phone pseudonym. A fraudster who places fake cash-on-delivery
orders with many SIM cards from one phone or laptop looks like many new customers, each scored at the market prior. The
beta plan's task D6 asks for a bounded, explainable signal for that pattern, collected only on Owletly's own checkout
pages, and for the calibration measurement §9 promised, so that the model's skill is known before any weight changes.
fraud-scoring.md's header makes a new reason code a new ADR and a new `model_version`. How is a device recognised
without fingerprinting the shopper, and how is the new term kept from changing what merchants already rely on?

## Decision Drivers

* Privacy first (D-746, D-1686, ADR-0010): no new shopper data without the notice saying so; pseudonyms, never raw
  identifiers; the k-threshold for anything another merchant contributed; a short retention.
* Explainable and bounded like every SRS-2 adjustment: integer points, a cap, plain words in the detail.
* No false positives from shared hardware: many shoppers in Bangladesh use the same inexpensive phone models, so any
  attribute-based fingerprint (model, screen, fonts, time zone) would make strangers look like one device.
* Nothing changes unless an operator decides so; the effect must be measurable before and after (Brier skill per
  model version).

## Considered Options

* A browser fingerprint from device attributes (user agent, screen, fonts, canvas).
* A random per-browser code that Owletly's checkout page keeps in its own storage, sent with the order and kept only as
  a pseudonym.
* No device signal (velocity on the phone only).

## Decision Outcome

Chosen option: **a random per-browser code**, because it identifies one browser without reading anything about the
device (so two shoppers with the same phone model never collide), it is honest to explain in the notice, and it is
only as strong as the shopper lets it be (clearing site data resets it, which bounds what it can do wrongly).

1. **Collection, only where it is used.** apps/checkout keeps 128 random bits (32 lowercase hex) in `localStorage` on
   the checkout origin and sends them as `device_key` with the order, only for a workspace with `shield.device_reuse`
   on (the page payload's `rules.device_check`, from `contracts.FlagShieldDeviceReuse`; for any other workspace the page
   neither makes nor sends a code and checkout drops one sent anyway) and only when the page shows a notice version that
   names the device code (2026-12-25 and later; the legal footer draft §3 was extended for this, which made it a new
   notice version; its sentence is conditional, "if {shop} has turned on the device check of its … page", because the
   check is per shop). Storage blocked: no code is sent.
2. **Pseudonym only.** Checkout stores `DeviceHMAC = HMAC-SHA256(OWLETLY_PII_PEPPER, "owletly:device:v1|" + code)` on
   the order's consent record, never the code; any other shape is ignored, so nobody can make two shoppers share a
   pseudonym by sending an empty or made-up value.
3. **The signal.** Where `shield.device_reuse` is on, an assessment of an Owletly-native order reads the pseudonym
   (`contracts.ShopperNotices.DeviceKey`) and counts the distinct other phone numbers the device placed orders with in
   `device_reuse_window_hours` (168): the merchant's own orders always, other merchants' only from at least
   `min_merchants` of them (the k-threshold, enforced in the SECURITY DEFINER function `shield.net_device_signals`, which
   returns counts only). Each own order counts with its latest assessment only, so a phone number corrected on an
   amended re-assessment is one number. From `device_reuse_min_phones` (2) such numbers on, `DEVICE_REUSE` adds
   `device_reuse_points_per_phone` (5) for the first qualifying number and each further one, capped at
   `device_reuse_points_cap` (15). It follows `VELOCITY` in the fixed reason order.
4. **Gates reused.** An order adds its own sighting to the network only when its placement may go there:
   provenance (P2v), the recorded notice (D-1686) and the workspace's participation (`networkEligible`). A platform
   import never has a device.
5. **Model version.** A workspace with the flag on scores `srs-2.1`: every srs-2 test vector scores identically when no
   device was reused (a property test asserts it), so the flag changes only orders with a reused device. Off, the
   workspace scores `srs-2`, its checkout pages collect no device code and no device pseudonym is recorded or read.
6. **Retention.** Every copy (the consent's column, the assessment's column, the network sightings) is forgotten 30
   days after checkout's consent recorded it, when the order was taken (`contracts.DeviceKeyRetention`; retention
   schedule R34): `DeviceKey` returns that time and shield's copies keep it, so a re-assessment does not restart the 30
   days; the window is capped at 720
   hours to match. A phone's erasure, a merchant's withdrawn contribution and the provenance withdrawal take the
   sightings with them; a contact's erasure blanks the assessments' column and, through checkout's consumer
   `forget_erased_devices`, the consents' column at once.
7. **Calibration before weights.** The daily job `shield.calibration_snapshot` labels every finished cash-on-delivery
   order of the trailing `calibration_window_days` (90) with its last assessment before the outcome (prepaid and seeded
   orders left out) and stores the sums of the Brier score, log loss, ten reliability bins, the decision bands, the
   model versions and a 100-bin histogram for ROC-AUC per workspace and day; it publishes
   `shield.calibration.snapshot_computed`. A snapshot is *ready* from `calibration_min_labels` (400) labelled orders.
   Merchants see theirs (console, Shield → Calibration); operators see the network added up with the workspaces
   counted by verdict and no workspace named, only from three workspaces with labelled orders
   (`contracts.CalibrationMinWorkspaces`; with one or two the sums would be a workspace's own figures, or one audited
   read away from them), and one workspace's figures only through the audited read (reason required,
   `ops.tenant_data.viewed`).
   The runbook rule: switch `shield.device_reuse` on, or change any SRS-2 weight, only with a ready snapshot as the
   baseline, and compare Brier skill per model version afterwards.

### Consequences

* Good, because the pattern "one device, many SIM cards" gets a bounded, explainable reason (≤ 15 points by default)
  without new identifiers beyond a pseudonym kept 30 days, and the shopper is told.
* Good, because calibration is measured continuously and per model version, so `srs-2.1` can be judged against `srs-2`
  on the same workspaces before it is widened.
* Bad, because the code is easy to reset (private window, cleared data); the signal catches careless fraud only. That
  is the price of not fingerprinting.
* Bad, because the notice text changed (version 2026-12-25): an operator must record the new version as current before
  orders are shared again (shield.md §10.2), and the Bangla sentence needs the founders' approval (B-07).
* Neutral: device data comes only from Owletly's own checkout pages; WooCommerce and every platform import carry none.

## Pros and Cons of the Options

### A browser fingerprint from device attributes

* Good, because it survives cleared storage.
* Bad, because identical inexpensive phones would share fingerprints (false positives on honest shoppers), it reads
  device properties the notice would have to list, and it is the kind of tracking browser vendors actively break.

### A random per-browser code (chosen)

* Good, because it is unique per browser, reads nothing about the device, and is simple to explain and to forget.
* Bad, because it is resettable by the shopper.

### No device signal

* Good, because nothing new is collected.
* Bad, because one-device, many-SIM fraud stays invisible to SRS-2 (each order scores as a new customer).

## More Information

* Spec: fraud-scoring.md §3.8, §4, §5, §7.3, §9; module doc [shield.md](../architecture/modules/shield.md) §10.3; checkout
  [checkout.md](../architecture/modules/checkout.md) §3.7; notice: [shopper-page-footer.md](../legal/drafts/shopper-page-footer.md) §3.
* Related: ADR-0009 (SRS-2), ADR-0010 (pseudonymisation and the k-threshold), D-746, D-1686.
* Tests: `TestSRS2Vectors` (T34 to T41 and every srs-2 row under srs-2.1), `TestSRS2Invariants`, `TestDeviceReuseSignal`,
  `TestDeviceReuseWhatIf`, `TestDeviceKeyOnTheOrdersConsent`, `TestCalibrationMetrics`, `TestCalibrationSnapshot`,
  `TestOpsShieldCalibration`, apps/checkout `deviceKey.test.ts` and `deviceSubmit.dom.test.ts`.
