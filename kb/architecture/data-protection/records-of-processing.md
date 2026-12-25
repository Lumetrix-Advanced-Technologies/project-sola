# Records of processing (per module, as built 2026-12-23)

> Status: **living** · Owner: each module team for its row, Architecture for the shape · Sources: [data-model.md §4](../data-model.md#4-module-schemas-as-built)
> (the tables), the module documents' §4 *Data* and §10 *Security and privacy*, [security.md §6.1](../security.md#61-personal-data-inventory-planned-locations).
> Retention is cited by row of the [retention schedule](retention-schedule.md) (`R01`…); processors by section of
> [processors.md](processors.md). Not legal advice: the *Role* column repeats what security.md §6.5 states and counsel
> has to confirm; no lawful basis is asserted here.

Conventions: **shopper** = a merchant's customer; **merchant user** = a person who signs in to a workspace; **business
data** = a company's name, registration and addresses (listed for completeness, not personal data unless the trader is
a person). Every tenant table is under forced RLS and goes with the workspace on closure (R19) unless a row says
"kept". Raw phone numbers exist only in `crm.contacts`, `sales.orders` and the checkout prefill; every other module
holds the pseudonym `phone_hmac` (ADR-0010).

## 1. Platform (`platform.*`, `internal/platform`)

| Purpose | Data subjects | Data and tables | Retention | Processors |
|---|---|---|---|---|
| run the tenancy, the event spine, the jobs and the audit trail | merchant users, operators; shoppers only through ids in event payloads | `tenants` (business name, slug, country, currency; anonymised on closure); `outbox` / `inbox` / `jobs` (payloads carry ids and amounts, not names: event-catalog convention); `audit_log` (actor id and name, action, resource, before/after jsonb, ip, request id); `idempotency_keys` (request hash and the stored response body for 24 h, which can carry a response's personal data); `incidents` | audit R05; outbox and inbox R08; jobs R09; idempotency R10 | OVH (hosting), Backblaze (encrypted backups) — processors.md §1 |

Role: processor for the shops' rows; controller for the audit log of Owletly's own operators.

## 2. identity

| Purpose | Data subjects | Data and tables | Retention | Processors |
|---|---|---|---|---|
| sign-in, membership, roles, API keys, the connected-assistant OAuth server, the privacy requests | merchant users (owners, staff), people on the waiting list, operators | `users` (email, name, argon2id hash, platform-admin flag; global), `memberships` (roles, disabled_at), `api_keys` (hash and prefix, scopes, who created), `companies` (business data), `recovery_codes`, `access_allowlist` (emails), `oauth_clients` / `oauth_codes` / `oauth_tokens` (hashes), `signup_waitlist` (email, country: D-1691), `email_verifications` / `password_resets` (digests), `workspace_exports` (a whole-workspace archive for 24 h), `workspace_closures` (the members' ids until the purge is done, then cleared; kept) | sessions R25; OAuth R26; verification, reset and waiting list R27; two-step R28; export R18; closure R19, R31 | the own mail server and the SMS routes for codes and links (processors.md §2) |

Role: controller for account data (security.md §6.5 does not say so in words; the draft policy §2 treats Owletly's own
account holders as its own). Erasure: a user who is a member of nothing else is deleted with the last closure; a
standalone deletion is by hand (dsr-runbook.md §5).

## 3. books (owlERP)

| Purpose | Data subjects | Data and tables | Retention | Processors |
|---|---|---|---|---|
| the shop's double-entry ledger, invoices, bank statements, reports | the shop's customers and vendors as counterparties (by `contact_id`; the invoice document carries the name and address the shop printed), the shop's own legal entity | `invoices`, `invoice_lines`, `journal_entries`, `journal_lines` (contact id), `payments`, `bank_statements` and `bank_statement_lines` (counterparty text as the bank gives it), `companies` (business data, tax registration) | R07 (kept, immutable once posted; deleted with the workspace) | none outside the stack |

## 4. stock (owlERP)

| Purpose | Data subjects | Data and tables | Retention | Processors |
|---|---|---|---|---|
| catalogue, pricing, stock ledger, purchasing | the shop's vendors (by `vendor_contact_id`) | `purchase_orders`, `reorder_rules` (vendor contact id); everything else is product data (`product_embeddings` are of product text) | kept with the workspace | the embedding model (self-hosted or e5 locally; product text only) |

## 5. crm (owlKEEPER)

| Purpose | Data subjects | Data and tables | Retention | Processors |
|---|---|---|---|---|
| the shop's customers and B2B deals | shoppers, the shop's wholesale buyers, the shop's staff as owners of deals and activities | `contacts` (name, normalised phone, `phone_hmac`, email, addresses, tags, notes, lifecycle, stats, latest risk; merged duplicates as tombstones), `channel_identities` (PSID / IGSID / wa_id with the last profile), `activities` (calls, notes, tasks, messages), `deals`, `deal_stage_history`, `timeline_events`, `order_facts`, `order_refunds`, `segments` | kept with the workspace; marketplace-only contacts R15 / R16; erased on the shop's request (`POST /v1/crm/contacts/{id}/erase`, `Anonymize`) or an operator's `crm.anonymize_contact` | Meta (the identities come from the channels) — processors.md §3 |

Role: processor for the shop. The erasure also makes closer erase the conversations and shield withdraw the shop's
network contribution (`crm.contact.archived` reason=erasure).

## 6. sales (owlKEEPER)

| Purpose | Data subjects | Data and tables | Retention | Processors |
|---|---|---|---|---|
| orders, returns, payments applied | shoppers (the customer snapshot: name, **raw phone**, address, district), the shop's staff (status history actors) | `orders`, `order_lines`, `order_status_history`, `order_payments`, `returns`, `return_lines`, `online_refunds` | kept with the workspace; the snapshot's buyer data R15 (Amazon), R16 (disconnection), R17 (Shopify redact) | couriers receive the consignee details through shield; payment providers receive the amount and provider ids (processors.md §3) |

## 7. checkout (owlKEEPER)

| Purpose | Data subjects | Data and tables | Retention | Processors |
|---|---|---|---|---|
| public order confirmation, live checkout, advance-fee and order-status links; pay-first online payments; the shop's policies and the shopper's consent | shoppers | `links` (token hash; the prefilled cart and source as jsonb, which may carry the name and phone the shop prefilled), `submissions` (what was shown and accepted: lines and prices, `phone_hmac`; **no name, phone or street**), `online_payments`, `consents` (policy versions agreed, context, ip, user agent), `shop_details` / `shop_policies` (business data) | unused links R24; submissions and consents kept with the order as evidence | the payment providers for pay-first (bKash, Nagad, Stripe, SSLCommerz dormant) |

## 8. payments (Owletly, Flow B)

| Purpose | Data subjects | Data and tables | Retention | Processors |
|---|---|---|---|---|
| collect money for the shop on its own provider accounts; refunds, disputes, settlements | shoppers as payers (held **at the provider**, not here: payer details are sent for prefill and not stored, security.md §6.1); the shop's provider accounts | `attempts`, `refunds`, `disputes` (provider ids, amounts, status), `webhook_events` (a SHA-256 digest of each delivery, never the body), `settlements`, `settlement_lines`, `provider_accounts` (sealed credentials), `provider_overrides`, `ipn_subscriptions` | kept (they back ledger postings); webhook digests R30 (no job yet) | bKash, Nagad, Stripe, SSLCommerz (dormant) — processors.md §3 |

## 9. shield (owlERP)

| Purpose | Data subjects | Data and tables | Retention | Processors |
|---|---|---|---|---|
| COD risk scoring, verification (voice calls, advance fee), courier dispatch and parcels, the cross-tenant network ledger | shoppers (by `phone_hmac`; the courier parcel carries the consignee's name, phone and address to the courier; `voice_calls` holds the DTMF reply, the transcript and a corrected address), the shop's staff (overrides) | tenant tables: `assessments` (inputs snapshot, reasons), `verifications`, `voice_calls`, `advance_payments` and `advance_payment_attempts`, `wallet_payments`, `shipments`, `local_outcomes`, `blacklist_reports`, `courier_history_cache`, `order_origins`, `calibration_snapshots` (aggregates only, beta D6); network tables (no `tenant_id`, no PII): `network_outcomes`, `network_orders`, `network_blacklist`, `network_devices` (device pseudonyms, beta D6, where `shield.device_reuse` is on; with `assessments.device_hmac` and checkout's `consents.device_hmac`); routing: `hook_routes` | network R01, R02 ([dpia-shield-network.md](dpia-shield-network.md)); device pseudonyms R34 (30 days); courier cache R33; voice-call transcript: no retention of its own (R04, bug); the rest kept with the workspace | couriers (Steadfast, Pathao, RedX), the telephony gateway (off), wallets (bKash, Nagad) — processors.md §2, §3 |

Role: processor for the shop's tenant tables; **controller for the network ledger** (security.md §6.5; the DPIA).

## 10. closer (owlKEEPER)

| Purpose | Data subjects | Data and tables | Retention | Processors |
|---|---|---|---|---|
| the shop's chat inbox and AI agent on Messenger, Instagram and WhatsApp; broadcasts; Meta one-click connect; the Conversions API; Meta data deletion | shoppers (message text, attachments' metadata, platform ids), the shop's staff (senders), the Facebook user who connected the Page (name, id, tokens) | `conversations` (agent memory, attribution), `messages` (customer text), `purchases`, `broadcasts` / `broadcast_recipients`, `channel_accounts` (sealed tokens), `meta_sessions` (15-minute state), `meta_logins` (external id, name, sealed token: erased on a Meta deletion request), `meta_assets` (sealed token / PIN), `capi_events` (ids and status: hashed customer data is computed at send time, never stored), `meta_data_deletions` (global: an HMAC of the user id, counts, status; kept as R31), `quick_replies`, `agent_state` | messages R03; Meta states R29; Meta deletion R17 | Meta (processors.md §3); the LLM chain through the brain with personal data masked (processors.md §4) |

## 11. live (owlLIVE)

| Purpose | Data subjects | Data and tables | Retention | Processors |
|---|---|---|---|---|
| live-selling sessions: comments parsed into claims and checkout links | viewers who comment (platform id, display name, comment text), shoppers who claim | `sessions`, `comments`, `claims` (the checkout URL as a bearer, cleared when the claim leaves `locked`), `code_mappings`; routing `video_routes` | comments kept with the session (purge job open: live.md §12, data-model §6); the rest kept with the workspace | Meta |

## 12. pulse (owlERP)

| Purpose | Data subjects | Data and tables | Retention | Processors |
|---|---|---|---|---|
| ads spend, attribution, order economics, KPIs | shoppers only by `contact_id`, `conversation_id` and `order_id` (no names, phones or addresses in pulse) | `ad_accounts`, `campaigns`, `adsets`, `ads`, `ad_spend_daily`, `attributions`, `conversations`, `carts`, `touches`, `order_costs`, `order_economics`, `daily_kpis`, `sync_runs`, `alerts` | kept with the workspace | Meta Marketing API (insights in; nothing personal out) |

## 13. try (owlXR)

| Purpose | Data subjects | Data and tables | Retention | Processors |
|---|---|---|---|---|
| 3D / AR product viewers and share links | shoppers who open a viewer (visit analytics: duration, AR launches, clicks — no identifiers; a share link may reference a `contact_id`) | `assets` (product files), `sessions`, `share_links` (token hash, contact id) | kept with the workspace; share links expire by their own `expires_at` | none (camera overlays run in the shopper's browser; no image leaves the device) |

## 14. play (owlKEEPER)

| Purpose | Data subjects | Data and tables | Retention | Processors |
|---|---|---|---|---|
| spin / scratch campaigns, prizes, vouchers | shoppers (by `contact_id`; the voucher code is a bearer) | `campaigns`, `prizes`, `play_links` (token hash, contact id), `plays` (the draw's audit JSON), `vouchers` (code, value, redemption order) | kept with the workspace; links and vouchers expire by their own dates | none |

## 15. edu (owlEDU)

| Purpose | Data subjects | Data and tables | Retention | Processors |
|---|---|---|---|---|
| the starter academy: lessons, quizzes, progress and streaks | merchant users as learners (their progress is employee data of the shop) | global content (`courses`, `lessons`, `content_state`: no personal data); per person: `progress`, `quiz_attempts` (the answers given), `course_completions`, `activity_days`, `tip_dismissals` | kept with the workspace | none |

## 16. payments and billing (Owletly, Flow A: `billing`)

| Purpose | Data subjects | Data and tables | Retention | Processors |
|---|---|---|---|---|
| Owletly's own subscriptions, invoices, dunning, credit notes, tax evidence and revenue reporting | the merchant as Owletly's customer (the owner's email for notices; the business's legal name, address and tax id as tax evidence) | `subscriptions`, `invoices`, `credit_notes`, `payment_refunds`, `invoice_sequences`, `revenue_months`, `tax_profiles` (buyer details and declarations), `dunning_events`, `notifications` (owner user ids), `webhook_events` (global, ids), `fx_rates` / `provider_tax_rates` (no personal data) | **kept after closure** for the statutory period: R06 (invoices, credit notes, refunds, sequences, revenue months and the subscriptions they reference); `tax_profiles`, `dunning_events` and `notifications` go with the workspace | Stripe (outside Bangladesh), bKash and Nagad (Bangladesh) for Owletly's own invoices — processors.md §3 |

Role: controller (Owletly is the seller of record, D-1675).

## 17. ops (Owletly ops)

| Purpose | Data subjects | Data and tables | Retention | Processors |
|---|---|---|---|---|
| the operators' control plane: tenants, modules, settings, kill switches, incidents, the audit retention job, the Privacy page | operators (actors in the audit log), merchant users as the subjects of privacy requests (ids only on the Privacy page) | `incident_meta`; reads `platform.incidents`, the audit log, identity's closure and export views (`contracts.PrivacyOps`: never an export link) | audit R05 (`ops.audit_retention`) | Telegram and Healthchecks.io carry alerts and heartbeats, not personal data (processors.md §1) |

## 18. connect (Owletly connect)

| Purpose | Data subjects | Data and tables | Retention | Processors |
|---|---|---|---|---|
| commerce platforms as channels: orders in, stock and listings out, payouts, privacy requests, the open platform (outbound webhooks, MCP, the AI listing writer) | the shop's buyers on the platforms (their data lands in `sales.orders` and `crm.contacts`; `webhook_inbox` holds the raw body until processed), the shop's staff (assist requests, corrections), the merchant's webhook consumers and MCP clients | `connections`, `credentials` (sealed tokens; deleted on disconnect), `oauth_states` (15 minutes), `order_links` (external order ids), `webhook_inbox`, `sync_runs`, `payouts` / `payout_lines`, `privacy_requests` (platform request id, platform customer id, external order ids, counts; kept as R31), `assist_requests` (a free-text message), `webhook_endpoints` (sealed signing secret) / `webhook_deliveries` (allow-listed payload fields), `listing_drafts`, `mcp_usage` (counters only, never a tool's inputs or outputs), `landing_links`, the P2 tables (last-unit decisions, buffers, settlements, reconciliation, corrections) | Amazon buyer data R15; disconnection R16; platform requests R17; consent states R29; the rest kept with the workspace | Shopify, WooCommerce, Daraz, Amazon, Google, Whop, AliExpress, the Meta catalog; the merchant's own endpoints and assistants; the LLM chain for listings (product data only, D-746) — processors.md §3, §4 |

## 19. notify (Owletly)

| Purpose | Data subjects | Data and tables | Retention | Processors |
|---|---|---|---|---|
| Owletly's own email and SMS (sign-in codes, links, owners' alerts), bounce and opt-out handling, in-app feedback and its triage | merchant users (addresses, phone numbers, message bodies), feedback reporters (text, screenshots that may show personal data on screen) | `messages` (recipient, body, status: **never exported**, the bodies carry capability links), `suppressions`, `preferences`, `feedback`, `feedback_screenshots`, `feedback_clusters` | messages R21; feedback and screenshots R22; suppressions R23 | the own mail server; the SMS routes (SSL Wireless, Alpha SMS, Twilio, the alpha phone) — processors.md §2 |

## 20. owletly-brain (`services/brain`)

| Purpose | Data subjects | Data and tables | Retention | Processors |
|---|---|---|---|---|
| reply drafting, intent and facts for closer; embeddings; the listing writer | shoppers (the message and facts, **masked** before any model: `reply.mask_personal_data`), the shop's products | no database of its own: a budget JSON file (`_STATE_PATH`) and in-memory breakers; embeddings are written to `stock.product_embeddings` by core | nothing personal persisted | the self-hosted model; the API providers of processors.md §4 under D-058 |

## 21. The production stack outside Postgres (`deploy/prod`)

| Component | Personal data | Retention | Notes |
|---|---|---|---|
| Redis | the principal cache (user id, roles) for the session TTL; two-step challenges (5 min); per-ip rate-limit counters; small caches keyed by tenant | R25, R28; counters a minute | `AUTH` + TLS in prod; no PII beyond TTL (security.md §2.9) |
| NATS JetStream | copies of the outbox events (ids and amounts) | 7 days (`StreamMaxAge`, R08) | |
| VictoriaLogs | application and access logs: client ip, request path (card-like numbers masked by `httpx.RedactPath`), phones as last four, never message bodies at `info` (security.md §6.4) | R11 (7 days as built; the statements disagree) | Caddy logs JSON to stdout, shipped by Fluent Bit |
| VictoriaMetrics | none (counters and gauges) | R12 | |
| restic backups, pgBackRest | the whole database and files, encrypted client-side | R13, R14 | off-site at Backblaze B2 (processors.md §1) |
| the mail server | the mailboxes privacy@, support@, postmaster@, abuse@, alerts@ (what people send us) and the sent account mail | the mailboxes have no automatic retention: operators empty privacy@ tickets per dsr-runbook.md §4 | first party |
| Alertmanager → Telegram; the heartbeat → Healthchecks.io | alert text (ids, counts), a ping | at the providers | processors.md §1 |

## 22. Keeping this file true

A migration that adds a table holding personal data (a name, a contact detail, an address, a free-text field a person
writes, an identifier of a person at a platform) updates the module's row here, data-model.md §4 and the module
document's §4 in the same change; a new retention knob adds a row to the retention schedule and a pair to its test.
