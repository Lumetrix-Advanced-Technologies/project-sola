# Data-subject requests — by right, mapped to what is built

> Status: **living** · Owner: Owletly team (operators run it; the founders own the deadlines) · Built flows: beta E7
> ([security.md §6.7](../security.md#67-privacy-requests-as-built-beta-e7-2026-12-23)); the operators' click-paths are in
> [runbooks/privacy.md](../../runbooks/privacy.md) and are not repeated here. Not legal advice: the rights listed are
> the ones the [privacy policy draft](../../legal/drafts/privacy-policy.md) §10 promises and the ones the research
> names (APP 12 and 13; PDPO 2025 access, correction, erasure); counsel confirms which apply to whom.

## 1. Who the request is about decides who acts

| The person is | Owletly's role (as security.md §6.5 states it; counsel to confirm) | Who acts |
|---|---|---|
| a **shopper** (a shop's customer: name, phone, address, chats, orders) | processor for the shop | the **shop**, in its console; Owletly forwards and, if the shop does not answer, an operator may act with the request as the reason |
| a **shopper**, about the **network ledger** (the phone pseudonym and outcomes) | controller | **Owletly**: an operator |
| a **merchant user** (an owner or staff member: email, name, sign-in records) | controller of the account data | **Owletly**: the person edits what the console lets them; an operator for the rest |
| a **Facebook / Instagram / WhatsApp user** who connected a Page (name, id, tokens) | controller (Meta's Platform Terms) | automatic (the Meta callback) or an operator from the status page |
| a **platform** (Shopify, Meta) sending its own privacy webhook | processor acting on the platform's instruction | automatic (connect, closer) |

Verify who is writing before acting on anything that deletes (privacy.md §0): an owner's email must be an owner of
that workspace; a shopper's number must be the one the records are about (we hold only its pseudonym, so we can act
only on the number they send); a staff member's email must be the account's.

## 2. The rights, one by one

| Right | Shopper (about a shop) | Shopper (network ledger) | Merchant user (account) | Built? |
|---|---|---|---|---|
| **Access** ("what do you hold about me") | the shop answers from its console (the contact page, the conversations, the orders); Owletly does not hold a shopper-facing view and does not answer for the shop | an operator can state only that a pseudonym of the number exists or not and the dated outcomes under it — there is **no tool**; the operator answers from the database with a recorded reason (security.md §3.5), never pasting the pseudonym into the ticket | the person sees their profile in the console; the **workspace export** (owner) is the full copy of the workspace, not of one person; an individual access answer is assembled by hand from `identity.users`, memberships and the audit log (ids) | shop: yes; network and account: **by hand** (gap, §5) |
| **Correction** | the shop edits the contact | nothing to correct: the ledger holds outcomes, not statements about the person; a disputed outcome is the shop's (it can withdraw its report) | the person edits their name in the console; email changes go through verification (identity) | yes / n.a. / yes |
| **Erasure** | the shop: *CRM → contact → Erase* (`POST /v1/crm/contacts/{id}/erase`, `crm.contact.manage`): anonymises the contact and its tombstones, activities, deals, timeline; closer erases the conversations; shield withdraws the shop's own network contribution. Refused (409 `contact_in_use`, the blockers named) while an order is in flight or an invoice is unsettled: the shop finishes those first. If the shop does not act, an operator runs `crm.anonymize_contact` (unconditional) with the request as the reason after confirming the request with the shopper | an operator: ops → Modules → shield → **Erase a phone from the network ledger** (`shield.network_erase_phone`), by number or by `phone_hmac`; deletes every shop's outcomes, placements and reports; audited with a pseudonym prefix and the ticket | a member asks the owner to remove them (memberships); a person who is a member of nowhere is deleted with the last workspace's closure; a **standalone account deletion** (a user who left every workspace and wants `identity.users` gone) has **no tool**: an operator deletes the row by hand with a recorded reason | yes / yes / **by hand** for a standalone account (gap, §5) |
| **Portability** (a copy to take away) | the shop exports its workspace (below) and gives the shopper their part; per-shopper export is not built | n.a. (pseudonyms only) | an owner: *Settings → Privacy → Export my workspace*: one ZIP a day, a CSV per table and module with a manifest, link 24 hours, owners emailed; API keys and assistants cannot (403 `owner_required`) | yes (workspace); per person: no |
| **Objection / opt-out** | the shop's marketing: the shopper tells the shop; closer broadcasts are opt-in by audience rules; SMS opt-outs and bounces are suppressed (`notify.suppressions`) | the shop opts the whole workspace out (`network_sharing` off: neither contributes nor receives); the shopper's own opt-out is the erasure above (a new order at a participating shop will contribute again: tell them so) | notification preferences (`notify.preferences`) | yes |
| **Restriction / hold** | not built (no "freeze this contact" flag); the practical equivalent is the shop archiving the contact | no | no | **gap** (record in the decision log if asked for) |
| **Withdraw consent** (checkout consent to the shop's policies) | the consent record (`checkout.consents`: versions agreed, ip, user agent) is evidence of the past consent and is kept with the order; withdrawal is the erasure path | n.a. | n.a. | evidence kept by design |
| **Complaint** | privacy@, then the OAIC (the draft §14); Bangladesh: the authority the PDPO names (research open) | same | same | the draft says so |
| **Breach notification** | a personal-data breach is at least SEV2 ([incident-response.md](../../runbooks/incident-response.md)); who notifies whom (the shop, the OAIC, the PDPO authority) is the incident commander's decision with the founders | | | the runbook |

## 3. Platform-initiated requests (no person writes to us)

| Request | Arrives as | What happens | Record |
|---|---|---|---|
| Meta data deletion / deauthorise (a Facebook user removed Owletly) | `POST /public/v1/closer/meta/data-deletion`, `/deauthorize` (signed request) | tokens, PINs, name and id erased in every workspace; the connected assets disconnected; a connected Meta catalog is disconnected at once and an operator reviews it within `meta_deletion_review_days` (7); the status page per confirmation code says received / completed / needs attention ([meta.md §12.1](../integrations/meta.md)) | `closer.meta_data_deletions` (an HMAC of the user id, counts) |
| Shopify `customers/redact`, `shop/redact`, `customers/data_request` | compliance webhooks (HMAC) | redact: the customer's or the shop's data erased, disconnected connections and every workspace the shop was connected from included; data request: the operator assembles the answer from the shop's export (connect.md §8) | `connect.privacy_requests` |
| Amazon's 30-day buyer-data policy | no request: a schedule | job `connect.pii_retention` (retention-schedule R15) | audit `connect.privacy.retention` |

## 4. Timelines and identity checks

* **Answer within the time the policy promises** (the draft says 30 days; aim for a week: privacy.md). The Meta
  callback finishes within minutes; a workspace export within the hour; a closure 30 days after the owner confirms
  (the owner chose that; it is not our delay).
* **Verify, minimally.** Reply to the address or number the records are about with a one-time check; never ask for an
  id document for a shopper's erasure of a phone pseudonym; for an owner's closure the product verifies (the emailed
  single-use link) and operators only cancel on request.
* **Never widen the data.** Do not paste personal data into the ticket beyond what the person sent; the audit entries
  carry ids and a pseudonym prefix only; close the ticket with the audit entry's time and action (privacy.md §5).
* **Refusals.** A shop's erasure is refused while an order is in flight or an invoice is unsettled: tell the shopper the
  shop must finish the order first (the courier needs the address) and that the record will be anonymised afterwards.
  Owletly's billing records about a **business** (R06) are not personal data of the shopper and are kept for the
  statutory period: say so when an owner asks for "everything" to go.

## 5. Gaps (tooling that does not exist yet; counsel and the founders decide the priority)

1. **Per-person access and export** for a shopper (the shop) and for a merchant user (Owletly): today by hand.
2. **Standalone account deletion** for a user who belongs to no workspace: by hand (`identity.users` row; the audit
   log keeps the id).
3. **Restriction / hold** of a contact: not built.
4. **A shopper's appeal of a risk score**: privacy@ only (dpia-shield-network.md risk 3).
5. **A tool to answer "does the ledger hold this number"** without a database session: not built; the erasure action
   reports counts, which answers the question destructively.

Each of these, when built, lands in security.md §6.7, privacy.md and this file in the same change.
