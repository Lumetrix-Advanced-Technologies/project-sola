# Data protection artefacts (E16)

> Status: **living** · Owner: Owletly team (Architecture / Security; the founders take the legal questions to counsel) ·
> Opened in beta E7 (2026-12-23), written in beta E16 (2026-12-23) · **No legal conclusions here**: every document
> records what the product does, where the data is and which code enforces each number. Whether that satisfies the
> Australian Privacy Act (APPs), Bangladesh's Personal Data Protection Ordinance 2025 or a platform's policy is for
> counsel, as the [legal folder](../../legal/README.md) says of its own research.

## 1. The documents

| Document | What it is | Read it when |
|---|---|---|
| [`records-of-processing.md`](records-of-processing.md) | The record of processing per module (and for the platform, the brain and the production stack): purposes, data subjects, data categories and the tables that hold them, where the retention is enforced, which processors the module reaches | a module changes what it stores; counsel or a platform asks "what do you hold about X and why" |
| [`retention-schedule.md`](retention-schedule.md) | Every retention period, one row each, with the setting, constant or job that enforces it and the source statement it has to agree with ([security.md §6.3](../security.md#63-retention-defaults-country-pack-may-override-confirm-with-counsel), the [privacy policy draft §9](../../legal/drafts/privacy-policy.md)); the mismatches the 2026-12-23 cross-check found | a number changes anywhere (code, policy, runbook); before the policy is published |
| [`dpia-shield-network.md`](dpia-shield-network.md) | The data-protection impact assessment of the shield network ledger, the one place Owletly acts for itself rather than for a shop: the processing, the pseudonymisation, the controls, the residual risks and the questions for counsel | the ledger's design changes (keys, k-threshold, retention, who joins); a regulator or a shopper asks about it |
| [`dsr-runbook.md`](dsr-runbook.md) | Data-subject requests by right (access, correction, erasure, portability, objection and opt-out, a platform's request) mapped to the E7 flows and the ops actions, with the verification steps and what to record | a request reaches privacy@ that the operators' [privacy runbook](../../runbooks/privacy.md) does not already cover click by click |
| [`processors.md`](processors.md) | The processors and the other recipients: OVH, Backblaze, Healthchecks.io, Telegram, Meta, Stripe, bKash, Nagad, SSLCommerz, the SMS aggregators, Vercel, the couriers, the commerce platforms and the LLM providers, with what each receives, where it is and whether it is switched on in the beta | a provider is added, switched on or dropped; the policy's §5 and §7 are filled in |

## 2. How the documents stay true

* The retention schedule is **checked against the code**: `TestRetentionScheduleMatchesTheCode`
  (`services/core/internal/modules/ops/privacy_retention_test.go`) reads the schedule and asserts, row by row, that
  the number in the *Default* column is the number in the settings default, the constant or the compose default the
  *Enforced by* column names, and `TestDataProtectionFolderIsIndexed` asserts this folder is linked from
  [`kb/README.md`](../../README.md) §2.2 and [security.md §6](../security.md#6-data-protection) and that every
  document here is listed above. Changing a retention number in code without the schedule, or the other way round,
  fails the gate.
* The records of processing follow [data-model.md](../data-model.md) §4 (the tables as built) and the module documents'
  §4 *Data*; a new table with personal data is added here in the same change.
* Processors are listed only when the code can reach them (an adapter, a compose service or an environment variable
  exists); the accounts and secrets themselves are in the
  [accounts and secrets runbook](../../runbooks/accounts-and-secrets.md).

## 3. What is deliberately not here

* Legal bases, lawfulness, "is this a cross-border transfer" and the APP-by-APP mapping: counsel's, recorded in the
  decision log when answered. The drafts in [`kb/legal/drafts/`](../../legal/drafts/README.md) carry the statements
  the public reads; this folder is their evidence.
* Operator click-paths for the privacy requests as built: [`runbooks/privacy.md`](../../runbooks/privacy.md).
* The engineering of the flows: [security.md §6.7](../security.md#67-privacy-requests-as-built-beta-e7-2026-12-23).
