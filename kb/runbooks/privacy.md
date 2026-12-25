# Privacy requests (privacy@) — runbook

> Owner: Owletly team (operators) · Built in beta E7 (2026-12-23) · Design: [security.md §6.5–§6.7](../architecture/security.md#65-data-subject-requests-and-legal-basis) · Records of processing, the retention schedule and the requests by right (access, correction, portability, the gaps): [data-protection/](../architecture/data-protection/README.md), [dsr-runbook.md](../architecture/data-protection/dsr-runbook.md) (E16)

Every request that reaches **privacy@owletly.com** is one of five kinds. Answer within the time the policy promises
(the privacy draft says 30 days; aim for a week). Never ask for more than you need to identify the person; never paste
personal data into the ticket beyond what they sent. Everything below is audited by the product itself (actor, action,
ids); do not keep a second copy of personal data in the ticket system.

## 0. Triage

| Who writes | Wants | Go to |
|---|---|---|
| A **workspace owner** | a copy of the workspace's data | §1 (they do it themselves) |
| A **workspace owner** | to close the workspace / delete everything | §2 (they do it themselves; you cancel on request) |
| A **shopper** (a merchant's customer) | their details erased from a shop | §3 (the shop does it; you forward) |
| A **shopper** | out of the fraud-check network | §4 (you do it: `shield.network_erase_phone`) |
| A **Facebook / Instagram / WhatsApp user** who connected a Page | their Meta data deleted | [meta.md §12.1](../architecture/integrations/meta.md) (automatic; the status page) |
| Anyone | access / correction | the shop for shop data; for Owletly account data, the person edits it in the console (name) or writes to privacy@ (we answer from identity, no tool yet) |

Confirm who is writing before acting on anything that deletes: for owners, the email must be the owner's address of
that workspace (ops → Tenants → the workspace → owners); for shoppers, the phone number they give must be the one the
records are about (we hold only its pseudonym, so we can only act on the number they send).

## 1. "Send me my data" (an owner)

Owners export their workspace themselves: **console → Settings → Privacy → Export my workspace**. One export a day,
a ZIP with a CSV per table and module, a manifest; the link works for 24 hours and the owners are emailed when it is
ready. Tell them that, and that API keys and connected assistants cannot do it (a person must sign in). If the owner
cannot sign in, solve the sign-in first (Alpha / identity actions); do not export on their behalf.

The ops Privacy page lists the exports (status, size, when the link expires; never the link). A failed export shows
`failed` with "ask for it again": look at the worker log for `identity: workspace export` and the job
`identity.workspace_export` on the Jobs page; after the fix the owner asks again (a failed export does not count
against the one-a-day rule).

## 2. "Close my workspace" (an owner)

Owners close their workspace themselves: **Settings → Privacy → Close workspace**, typed confirmation, then a link in
their email (24 hours) that they open to confirm. From the confirmation the deletion is scheduled **30 days later**;
every owner is told, the workspace keeps working, and any owner can cancel from the same page until the day.

**On the day** the hourly job `identity.privacy_purge_due` closes access (the workspace is archived: every request
answers 403, sessions end), deletes every row of the workspace in every module and keeps only Owletly's own invoices
to the business, their credits and refunds, the invoice numbering and the monthly revenue figures (the statutory
records of [security.md §6.3](../architecture/security.md#63-retention-defaults-country-pack-may-override-confirm-with-counsel)),
anonymises the tenant row and deletes the people who were members of nothing else. The former owners are emailed
that it is done.

**When an owner writes to privacy@ to cancel** (they cannot sign in any more, or they changed their mind by email):
verify the sender is an owner of that workspace, then ops → Privacy → the row → **Cancel closure**, with the ticket
as the reason. Identity audits you and the reason and tells every owner. Once the row says *Deleting* it cannot be
cancelled any more.

**When the ops Privacy page shows a purge "waiting"**: the row stays *Deleting* and carries the reason.

* `waiting for the owner database connection` — the worker has no `OWLETLY_MIGRATE_DATABASE_URL` (the purge runs as
  the database owner because books' posted ledger is immutable for the runtime role). Give `core-worker` the owner URL
  in `deploy/prod/compose.yml` (the same value the `migrate` and `cli-owner` services use) and restart it; the next
  hourly run finishes the purge. Until then the workspace is already closed to its users (archived).
* `deleting the rows: … blocked by foreign keys` or another table error — a new table references workspace rows in a
  way `devprune` cannot order. Open a bug with the message; the job retries every hour and finishes once the fix
  ships. Nothing is half-deleted: the purge is one transaction.
* `listing the tables to keep` / `recording the purge` — database errors; look at the worker log.

What a closure never deletes: the append-only audit log (ids only), Owletly's billing records above, and the closure
row itself (ops keeps seeing what happened). The slug is freed on the day the purge completes (the tenant row becomes
`closed-<id>`; the old slug stays readable in the tenant row's `metadata.closed_slug_was` and on the closure row, so a
closed workspace can still be found by the name the merchant used). The closure row also remembers who the members
were from the moment access closes until the purge is done (a purge resumed after their rows went still deletes their
accounts and tells the former owners); the list is cleared when the purge completes.

## 3. A shopper asks a shop to erase them

The shop holds the records and acts on it: **console → CRM → the contact → Erase** (POST `/v1/crm/contacts/{id}/erase`,
anyone with `crm.contact.manage`). It anonymises the contact and its merged duplicates, the activities, deals and
timeline, erases the conversations (closer), withdraws that shop's contribution about the phone from the network
(shield) and forgets the device pseudonyms of the contact's orders (checkout and shield, beta D6). It is **refused while an order of the contact is still in flight or an invoice is not settled**, naming
them: the shop finishes or cancels those first. If a shopper writes to us instead of the shop, tell them to ask the
shop and point the shop at this page; if the shop does not answer them, an operator may run `crm.anonymize_contact`
on the module page (the unconditional action) with the request as the reason, after confirming the request with the
shopper.

## 4. A shopper asks to leave the fraud-check network

We are the controller here (security.md §6.5): act ourselves. Confirm the phone number is theirs (reply to the same
address or number with a one-time check), then ops → Modules → shield → actions → **Erase a phone from the network
ledger** (`shield.network_erase_phone`) with the number and the ticket as the reason. It deletes every merchant's
outcomes, placements, blacklist reports and device sightings (beta D6) about that phone and audits the ticket with a
prefix of the pseudonym. Device pseudonyms are forgotten after 30 days anyway (retention schedule R34). If a
request arrives with the pseudonym only (a forwarded record), paste it into `phone_hmac` instead of the number. The
shops' own records about their customer stay with the shops (§3).

Shoppers learn about the network from the fraud-check notice at the foot of every shopper page ("How your information
is used", privacy@owletly.com; D-1686, [shield §10.2](../architecture/modules/shield.md)). Only orders taken on a page
that showed the notice version recorded as current reach the network, so a shopper asking what was shared can be told
it is the orders they placed on such a page with shops that participate.

## 5. Afterwards

Close the ticket with the audit entry's time and the action (`identity.workspace.closed`,
`shield.network.phone_erased`, `crm.contact.erased`, …): that is the record we honoured it. Do not record the
person's details in the ticket. A personal-data breach found while handling a request is at least SEV2
([incident-response.md](incident-response.md)).
