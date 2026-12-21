# closer — owletly closer module (AI sales agent + omnichannel inbox)

> Status: Living · Owner: closer team · Created 2026-11-18 · Last reviewed 2026-11-21
> Manifest: `services/core/internal/modules/closer/module.go` · Version: 0.2.0 · Tier: suite

## 1. Purpose

Bangladeshi social-commerce merchants sell in Messenger, Instagram DMs and WhatsApp, answering the same "dam koto?"
hundreds of times a day. closer answers those chats with an AI sales agent that quotes **only catalog prices**
(`Catalog.QuotePrice`), collects size/colour/quantity, name, phone and address, and closes the sale with a prefilled
checkout link (or an in-chat order), handing the conversation to a human whenever it is unsure, the customer
complains or asks for a person. Human agents work the same threads in one inbox (assign, take over, quick
replies, templates), and marketers send opt-in broadcasts within Meta's 24-hour / template rules.

Out of scope: product data (stock), orders and their state machine (sales), checkout pages (checkout), contact
master data and consent (crm), COD risk (shield), the NLU/LLM itself (owletly-brain; closer calls it through
`integrations/brain`), ad spend (pulse). Image matching is not implemented yet (ai.md §10).

## 2. Manifest summary

| Field | Value |
|---|---|
| ID / Product / Name | `closer` / `closer` / `owletly closer` |
| Colour | `#F26B0F` |
| DependsOn | `crm` (contacts, identities, consent), `stock` (catalog, prices, availability), `sales` (orders), `checkout` (order links). `play` (vouchers) is optional and resolved lazily. |
| Permissions | `closer.read` (every role; viewer), `closer.conversation.manage`, `closer.broadcast.manage`, `closer.settings.manage` (sales holds `closer.*`; admin/owner everything) |
| Settings | see §8 (35 keys; secrets are `writeOnly`) |
| Flags | `closer.autopilot` (on), `closer.voice_notes` (on), `closer.image_match` (off), `closer.broadcasts` (on) |
| Actions | `closer.pause_autopilot_all` (dangerous, tenant), `closer.resume_autopilot_all`, `closer.reprocess_message {message_id}`, `closer.send_broadcast {broadcast_id}`, `closer.test_channel {channel, recipient_id?}` — all tenant-scoped |
| Publishes | `closer.conversation.started`, `closer.conversation.attributed`, `closer.conversation.handed_off`, `closer.conversation.closed`, `closer.quote.sent`, `closer.brain.degraded`, `closer.brain.recovered`, `closer.channel_account.connected` / `.disconnected` / `.needs_attention` |
| Consumes | `sales.order.pending_verification|dispatched|delivered|cancelled|refused|returned` (`closer__on_order`), `stock.season.starting` (`closer__season_reengage`), `crm.contact.merged` (`closer__repoint_contact`), `crm.contact.archived` (`closer__erase_contact`), `play.voucher.issued` (`closer__deliver_voucher`) |
| Integrations | `channel.messenger`, `channel.instagram`, `channel.whatsapp` (live Graph adapters + simulator), `brain.owletly-brain` (HTTP with local heuristic fallback) |
| Metrics | `closer_messages_total{direction,channel,sender}`, `closer_agent_turns_total{intent,outcome}`, `closer_agent_turn_seconds{outcome}`, `closer_handoffs_total{reason}`, `closer_webhooks_total{channel,result}`, `closer_brain_fallback_total{op}`, `closer_guardrail_rejections_total{reason}`, `closer_broadcast_messages_total{result}`, `closer_orders_total{via}` |

## 3. Domain model

**Conversation** = one customer thread on one channel account (`(channel, account_id, external_thread_id)` unique;
PSID / IGSID / WhatsApp `wa_id`). It carries `status` (open | pending | closed), `stage`, `autopilot`, the agent
memory `context` (cart, candidates, focus product, collected name/phone/address, awaiting field, AI-turn and streak
counters, checkout link, order), the first `ad_referral`, `language`, `last_inbound_at` (Meta 24-hour window) and
`unread_count`. **Message** = one in/out message with sender customer | ai | human | system and the understanding
(`intent`, `confidence`, `entities`, `language`) recorded on every inbound the agent processed.

Stage machine (`domain.go stageTransitions`; the model never moves a conversation, closer does — ai.md §3.3):

```mermaid
stateDiagram-v2
  [*] --> browsing
  browsing --> quoting: product / price / availability
  quoting --> collecting_details: order intent, missing fields
  collecting_details --> awaiting_confirmation: all known, in_chat_order
  collecting_details --> checkout_sent: all known, link mode
  awaiting_confirmation --> ordered: explicit "yes" → Orders.CreateOrderWith
  checkout_sent --> ordered: sales.order.pending_verification (source.conversation_id)
  ordered --> support: order status questions
  browsing --> handoff
  quoting --> handoff
  collecting_details --> handoff
  awaiting_confirmation --> handoff
  checkout_sent --> handoff
  support --> handoff
  handoff --> browsing: agent re-enables autopilot
  handoff --> ordered: order arrives through checkout
```

Agent turn (`agent.go`, job `closer.agent_turn`): gate (autopilot / tenant pause / flag / per-conversation rate
limit) → media (voice → STT or ask-to-type; image without caption → ask for the code, second time hand off) →
`brain.Understand` with conversation context (quick-reply payloads override: `CONFIRM_ORDER`, `CHANGE_ORDER`,
`CONFIRM_CANCEL`, `KEEP_ORDER`) → capture entities (phone through `contracts.NormalizePhone`, address + district,
name when asked, size/colour/qty onto the focus cart line) → handoff checks → route by intent → facts → `brain.Reply`
→ core guardrail → deliver.

Invariants and the tests that check them:

| Invariant | Test |
|---|---|
| Every price in an AI reply equals a `*_minor` fact taken from `Catalog.QuotePrice` / `Orders.QuoteOrder`; URLs and phones must be facts too, else the deterministic template is sent (`guardrail.go`) | `TestGuardrail`, `TestSandboxCheckoutLinkFlow` |
| One AI reply per inbound (`messages_ai_reply_uidx`); a reprocessed inbound detaches the old reply first | `TestInChatOrderCarriesAdAttribution` (reprocess never creates a second order) |
| In-chat orders only after an explicit confirmation, idempotency key `closer:<inbound message id>` | `TestInChatOrderCarriesAdAttribution` |
| Inbound dedupe by `(tenant, channel, provider_message_id)` | `TestMetaWebhookVerifySignatureDedupeAndAgentJob` |
| Handoff ⇒ `autopilot=false`, stage `handoff`, AI silent until a human re-enables it | `TestHandoffStopsTheAgent` |
| Outbound obeys Meta rules: WhatsApp outside 24 h only templates; Messenger/IG outside 24 h only transactional with a tag (`HUMAN_AGENT` 7 days for humans, else `POST_PURCHASE_UPDATE`); marketing never outside the window and only with opt-in | `TestOutboundRule`, `TestInboxOperations`, `TestBroadcastRespectsConsentAndWindowRules` |
| Order data is disclosed only for the customer's own orders (contact or source conversation) | `TestOrderStatusAndCancel` |
| Cancel only pre-dispatch, after a second confirmation; after dispatch → human | `TestOrderStatusAndCancel` |

Handoff triggers (`handoffCheck`): `handoff_keywords` (whole word; Bengali by substring), intents `human_handoff`
and confident `complaint`, two negative messages in a row, `low_confidence_handoff_after` low-confidence messages in
a row (confidence < `min_confidence`), `unknown` twice, `max_ai_turns_before_handoff`, two guardrail rejections,
plus procedural failures (checkout link / order creation failed, cancel after dispatch, second unmatched image).

## 4. Data

| Table | Purpose | Notes |
|---|---|---|
| `closer.conversations` | threads, stage, agent memory, attribution | RLS; `UNIQUE (tenant_id, channel, account_id, external_thread_id)`; `turn_lease_until` serialises agent turns without holding locks across I/O; trigram index on `customer_name` |
| `closer.messages` | chat messages (PII) | RLS; unique inbound `(tenant_id, channel, provider_message_id)`, unique AI reply per inbound, unique `idempotency_key`; trigram index on `body`; high volume (monthly partitions planned at ~50M rows) |
| `closer.quick_replies` | canned answers | RLS; `UNIQUE (tenant_id, shortcut)` |
| `closer.broadcasts` / `closer.broadcast_recipients` | opt-in campaigns and per-contact outcome | RLS; `source_ref` unique (idempotent automatic drafts); recipients unique per broadcast |
| `closer.channel_accounts` | connected page / IG account / WA phone number id | RLS; mirrored into `closer.channel_routes` |
| `closer.channel_routes` | provider account → tenant (Meta posts without our tenant) | RLS enabled, **no policies**; read/written only through SECURITY DEFINER `closer.route_claim/route_release/route_lookup/verify_token_known/route_stats` |
| `closer.agent_state` | tenant-wide pause + brain degradation latch | RLS; one row per tenant |
| `closer.purchases` | past buyers (from `sales.order.*`) for re-engagement audiences | RLS; `UNIQUE (tenant_id, order_id, product_id)`; status active/void |

Migrations: `0001_schema.sql` (schema), `0002_core.sql` (all tables, routing functions), `0003_route_stats.sql`
(SECURITY DEFINER stats for `Health`). Conventions: [data-model §3](../data-model.md). Retention: messages of
conversations inactive for `message_retention_days` (default 730) are deleted by the per-tenant daily job
`closer.retention_purge` (security.md §6.3).

## 5. API

All under `/v1/closer`, tenant from the credential, `Idempotency-Key` honoured on POST by the platform.

| Method and path | Permission | Purpose |
|---|---|---|
| `GET /meta` | `closer.read` | enums (channels, stages, intents, outcomes, audience kinds, webhook paths) |
| `GET /overview` | `closer.read` | counters, agent switchboard, channel accounts, integration mode, brain |
| `GET /conversations` | `closer.read` | inbox: `status`, `stage`, `channel`, `assignee=me|none|<uuid>`, `unread`, `contact_id`, `q`/`search` (name, thread id, message text), `sandbox`; cursor paging (`limit`, `cursor`) newest activity first |
| `GET /conversations/{id}` | `closer.read` | one conversation (`window_open` computed) |
| `GET /conversations/{id}/messages` | `closer.read` | messages newest first, cursor paging |
| `POST /conversations/{id}/messages` | `closer.conversation.manage` | human reply: `text`, `quick_reply_id`, `buttons`, `attachments` (https), `template_name/language/params`, `keep_autopilot`; turns autopilot off unless kept; 422 `outside_messaging_window`; 502 with the stored failed message when the provider refuses |
| `POST /conversations/{id}/read|assign|autopilot|takeover|status|close|reopen` | `closer.conversation.manage` | inbox actions (`assign {user_id|me}`, `autopilot {enabled}`, `status {open|pending}`, `close {outcome?}`) |
| `GET /quick-replies`, `POST`, `PATCH /{id}`, `DELETE /{id}` | read / `closer.conversation.manage` | quick replies (409 `shortcut_taken`) |
| `GET /broadcasts`, `POST`, `GET|PATCH|DELETE /{id}`, `POST /{id}/send` (202), `POST /{id}/cancel`, `GET /{id}/recipients`, `POST /broadcasts/audience-preview` | read / `closer.broadcast.manage` | broadcasts (403 `broadcasts_disabled`, 409 `broadcast_not_sendable` / `broadcast_not_deletable`; delete only drafts or cancelled broadcasts that reached nobody) |
| `GET /channel-accounts`, `POST`, `DELETE /{id}` | read / `closer.settings.manage` | connect/disconnect Meta accounts (409 `account_taken` when another workspace owns the page) |
| `POST /sandbox/messages` | `closer.conversation.manage` | "Try the agent": `{channel, external_user_id, name?, text, payload?, referral?, attachments?}` → synchronous `TurnResult` (conversation, inbound with understanding, replies, handoff reason, order id, checkout url). Sandbox conversations use a module-local simulator, never a real customer, and are hidden from the inbox unless `?sandbox=true`. |
| `POST /sandbox/reset` | `closer.conversation.manage` | reset a sandbox conversation's memory |

Hooks (`/hooks/closer`, no auth — closer verifies):

| Route | Verification |
|---|---|
| `GET /meta`, `GET /whatsapp` | `hub.mode=subscribe` + `hub.verify_token` equal to the platform-wide `meta_verify_token` (constant time) or to a token whose sha256 a tenant stored when connecting an account → echoes `hub.challenge`; else 403 |
| `POST /meta` (page + instagram + whatsapp objects), `POST /whatsapp` (whatsapp only) | accounts in the body → tenant via `closer.route_lookup`; `X-Hub-Signature-256` HMAC-SHA256 of the **raw body** with *that tenant's* `meta_app_secret`, constant time; 401 when no addressed tenant verifies; unknown accounts → 200 `ignored`; parse → dedupe → store → enqueue `closer.agent_turn`. No brain call in the request. |

## 6. Ports and integrations

| Port / integration | Direction | Notes |
|---|---|---|
| `contracts.Messenger` | provides | `SendToContact` (idempotency key → sent once; marketing needs opt-in; window rules; `""` channel = latest thread, else opens a thread from a crm identity or the WhatsApp phone) and `ReplyToComment` (Meta Private Replies) |
| `contracts.Contacts` | consumes (lazy) | identity → contact on first inbound; `UpsertByPhone` with collected details; prefill for returning customers |
| `contracts.Catalog` | consumes (lazy) | `GetProductByCode`, `SearchProducts`, `ListVariants`, `QuotePrice` (the **only** price source) |
| `contracts.Inventory` | consumes (lazy, optional) | `Available` to state in-stock and offer only stocked sizes/colours |
| `contracts.Orders` | consumes (lazy) | `QuoteOrder` (summary), `CreateOrderWith` (in-chat orders with `Source{conversation_id, ad_id, post_id}` + `CampaignID`), `GetOrder`, `GetOrderByNumber`, `ListOrdersByContact`, `Transition(cancelled)` |
| `contracts.Links` | consumes (lazy) | `IssueOrderLink` (prefilled checkout link carrying `conversation_id` and the cart) |
| `contracts.Vouchers` | consumes (lazy, optional) | voucher details for `play.voucher.issued` |
| `channel.*` | owns | `simulator` (records sends, signs webhooks, serves `SimulatedAudio`), live Graph adapters for Messenger Send API, Instagram Messaging, WhatsApp Cloud API `/messages` (text, reply buttons, templates), Private Replies, media download; base URL + version from settings; tokens never logged (errors are redacted, `appsecret_proof` signed) |
| `brain` | owns | HTTP client to owletly-brain (`/v1/understand`, `/v1/reply`, `/v1/transcribe`), local deterministic heuristic fallback (Banglish/Bengali/English lexicons) |

## 7. Events

Payloads live only in the [event catalog §3.9](../event-catalog.md). Meanings:

* `closer.conversation.started` — first inbound of a thread (`source` organic | ad | comment | live_reply | broadcast; `ad_id`/`campaign_id` when known).
* `closer.conversation.attributed` — the conversation carries an ad referral (Messenger ad referral, WhatsApp CTWA): `{conversation_id, contact_id, channel, ad_id, campaign_id, source, sandbox}`; once per ad per conversation. **Not yet in the catalog** (see report).
* `closer.conversation.handed_off` — reason mapped to the catalog enum (`manual` takeovers publish `policy`; the `detail` field carries the trigger).
* `closer.conversation.closed`, `closer.quote.sent`, `closer.brain.degraded/recovered`, `closer.channel_account.*`.

All published payloads carry `sandbox` so consumers (pulse) can ignore "Try the agent" traffic.

Consumer idempotency: purchases upsert by `(order, product)`; order notifications use the message idempotency key
`notify:<order>:<status>`; voucher messages `voucher:<voucher_id>`; season drafts `source_ref season:<product>:<date>`;
merge/erase are idempotent updates. No ordering assumptions (a late `pending_verification` after `dispatched` only
re-links the conversation).

## 8. Settings, flags and actions

| Key | Kind | Default | Effect |
|---|---|---|---|
| `autopilot_default` | setting | true | new conversations start with the AI on |
| `persona_name` | setting | Owletly | agent name in replies |
| `llm_model` | setting | "" | model *preference* forwarded to owletly-brain as a hint; core never names a model (D-062) |
| `llm_enabled` | setting | false | customer text may reach the external LLM via owletly-brain (D-058); off = deterministic templates |
| `reply_languages`, `default_language` | setting | [bn, en, banglish], banglish | reply language selection (detected → conversation → default) |
| `in_chat_order` | setting | false | confirm + create the order in chat instead of sending a checkout link |
| `collect_details_before_link` | setting | true | ask name/phone/address before the link (prefills checkout) |
| `ask_quantity` | setting | false | ask quantity when not given (else 1) |
| `handoff_keywords` | setting | human, agent, manager, manush, মানুষ, অভিযোগ, complain | immediate handoff words |
| `max_ai_turns_before_handoff` | setting | 12 | AI reply budget per conversation (0 = unlimited) |
| `min_confidence`, `low_confidence_handoff_after` | setting | 0.45, 2 | low-confidence handoff |
| `business_hours` | setting | Sat–Thu 10:00–20:00 Asia/Dhaka | handoff replies outside hours are flagged and mention the hours |
| `meta_app_secret`, `meta_page_access_token`, `whatsapp_access_token` | secret (writeOnly) | "" | webhook HMAC, Graph tokens |
| `meta_verify_token`, `whatsapp_phone_number_id`, `whatsapp_template_language` | setting | "", "", en | handshake, WA sender, template language |
| `graph_api_version`, `graph_api_base_url` | setting | v21.0, https://graph.facebook.com | live adapters |
| `reengage_on_season_start`, `season_broadcast_template` | setting | true, "" | season drafts for past buyers |
| `notify_order_updates`, `order_update_template` | setting | true, "" | order received/dispatched/delivered/cancelled messages |
| `deliver_vouchers`, `comment_private_reply` | setting | true, true | play vouchers in chat; answer comments privately |
| `checkout_link_ttl_hours`, `messaging_window_hours`, `max_inbound_per_minute`, `picks_count`, `delivery_eta`, `broadcast_batch_size`, `message_retention_days` | setting | 0, 24, 20, 3, "", 50, 730 | see schema descriptions |
| `closer.autopilot` / `closer.voice_notes` / `closer.image_match` / `closer.broadcasts` | flag | on / on / off / on | kill-style switches per tenant |
| `closer.pause_autopilot_all` | action (dangerous) | — | tenant-wide AI pause with a reason (inbox keeps working) |
| `closer.resume_autopilot_all` | action | — | lift the pause |
| `closer.reprocess_message` | action | — | re-run the agent on one inbound (old reply flagged `reprocessed`) |
| `closer.send_broadcast` | action | — | start a draft/scheduled broadcast |
| `closer.test_channel` | action | — | validate credentials (`Check`, no message) and optionally send a test to `recipient_id` |

## 9. Operations (runbook)

| Question | Answer |
|---|---|
| Healthy? | `Health()`: ports (catalog/orders needed — degraded otherwise), active webhook routes per channel, integration mode, brain reachability (degraded when `OWLETLY_BRAIN_URL` is set but down). Metrics: `closer_webhooks_total{result="bad_signature"}`, `closer_agent_turns_total{outcome="send_failed"}`, `closer_guardrail_rejections_total`, `closer_brain_fallback_total`. |
| Failure modes | *401 on webhooks* → wrong `meta_app_secret` for the tenant. *Webhooks "ignored"* → account not connected (`POST /channel-accounts`). *Sends fail with `channel_auth_failed`* → token expired; the account flips to `needs_attention` and `closer.channel_account.needs_attention` fires; fix the token setting, run `closer.test_channel`. *Customers get "send the code" for photos* → no image matcher (flag off by design). *Replies in templates only* → `llm_enabled=false` or brain down (`closer.brain.degraded`). |
| Kill switch | API → 503 `module_killed`; hooks still verify and **persist** (D-059); agent / broadcast / retention jobs re-queue themselves (5 min / 1 h) until release; consumers pause (platform). Nothing is lost. |
| Replay / repair | `closer.reprocess_message` for one message; a stuck queued AI reply is re-sent on the next turn for that inbound; outbound sends are idempotent by key. |
| Jobs | `closer.agent_turn` (6 attempts, 2 min timeout, unique per inbound; `turn_in_progress` → retry in 2 s), `closer.broadcast_send` (batches of `broadcast_batch_size`, re-queues itself), `closer.retention_purge` (per tenant, daily chain started by the first conversation). |
| Paging alerts | sustained `bad_signature` (possible attack or secret rotation), `needs_attention` accounts, brain degraded > 15 min. |

## 10. Security and privacy

PII: customer names, phones, addresses and free text in `closer.messages` / `conversations.context` (RLS-enrolled,
tenant transactions only). Events carry ids, never text or phones (D-063). Webhook authenticity: HMAC with the
tenant's app secret over the raw body before any parsing into tenant data (security.md §4.1); verify-token handshake
compares in constant time and stores only sha256 of tenant tokens. Secrets are `writeOnly` settings, passed to
adapters per call, never logged (Graph errors are redacted). Prompt injection: the brain receives facts, the core
guardrail re-checks every amount/URL/phone (security.md §8.2). Abuse: per-conversation AI rate limit
(`max_inbound_per_minute`), page routes can be claimed by one workspace only, order disclosure limited to the
customer's own orders, erasure (`crm.contact.archived` reason `erasure`) blanks message bodies, attachments,
entities and the agent memory. Sandbox traffic never reaches a live provider.

## 11. Testing

`go test -p 2 ./internal/modules/closer/... ./internal/integrations/channel/... ./internal/integrations/brain/...`
(integration tests need `OWLETLY_TEST_DATABASE_URL`).

* Unit (`domain_test.go`): settings schema validates its defaults, manifest completeness, stage machine, Meta
  outbound rules, missing-field order, handoff triggers, language selection, name capture, variants and size
  ordering, rate limit, guardrail, business hours, seed coordination keys.
* Integration (testkit + interface-embedding fakes for Catalog, Inventory, Contacts, Orders, Links): checkout-link
  flow, in-chat order with ad attribution, handoffs, voice (STT on/off) and image fallbacks, order status / cancel,
  ops actions and health, Meta webhook handshake/signature/dedupe/receipts/RLS/route claims, WhatsApp CTWA, inbox
  operations and window rules, quick replies, Messenger port, broadcasts (consent, blocks, window, templates, flag),
  order / season / merge / erasure events, kill switch (D-059), seed idempotency.

## 12. Known limitations and open questions

| Limitation / question | Impact | Owner | Tracking |
|---|---|---|---|
| `closer.conversation.attributed` is not in the event catalog yet | pulse must subscribe by name from this doc | architecture | report to orchestrator |
| No image matcher (`closer.image_match` reserved) | photo-only enquiries ask for a code / hand off | closer + brain | ai.md §10 |
| ~~CRM segment audiences need a crm port for segment members~~ **Resolved 2026-12-01**: crm implements the optional `SegmentMembers` capability | `audience.kind=segment` returns 422 until crm exposes it | crm | platform request |
| Credentials are tenant settings (one page token / WA number per tenant) | multi-page tenants share one token | closer | future `channel_accounts` credential refs |
| Message tags on Messenger outside 24 h are chosen by closer (`POST_PURCHASE_UPDATE`/`HUMAN_AGENT`) | Meta policy review of tag use | closer | — |

### 12.1 Changes from the UI review (2026-12-01)

- **Reply language.** Defaults are `reply_languages: [bn, en]`, `default_language: bn` (brand guidelines §10.2):
  Banglish is answered in Bengali script unless the merchant adds `banglish`; `ReplyLanguage` maps a Banglish
  message (or conversation) to `bn` when Banglish is not allowed.
- **Checkout-link turn.** The turn that sends the link carries the cart priced by `Orders.QuoteOrder`
  (`order.total_minor`, `delivery_charge_minor`) and the reply points to the link ("confirm your order here") instead
  of asking for an in-chat confirmation when `in_chat_order` is off (brain `_next_step`). Messenger quick replies are
  postbacks, so the link itself stays the call to action.
- **Sandbox.** Links issued from the sandbox carry `LinkInput.Sandbox` (checkout keeps them out of stats); sandbox
  conversations never upsert the collected phone into crm (crm upserts by phone, so a test number would create or
  update the real customer who owns it); the details stay in the conversation context.
- **Broadcasts.** `POST /broadcasts/audience-preview` needs `closer.read` (it counts, writes nothing);
  `created_by` (and quick replies / paused-by) use the platform actor format `user:<id> (<name>)`; an empty
  contacts audience explains "pick between 1 and 5000 contacts …".
- **Segment audiences** work: crm's Contacts provider implements the optional `SegmentMembers` capability, so
  `audience.kind = segment` resolves (row below resolved).
- "dam koto?" without a code answers for the conversation's focus product when there is one (the product just
  discussed) — intended; a fresh conversation asks for a code or screenshot.

## 13. Change history

| Date | Change | PR / ADR |
|---|---|---|
| 2026-11-18 | Stub created by Platform | — |
| 2026-11-21 | v0.2.0: full module — agent pipeline, inbox, hooks, broadcasts, Messenger port, live Graph adapters, seed | — |
| 2026-12-01 | UI review: bn default reply language, priced link turn, sandbox links/phones, audience preview as a read, actor names, segment audiences | §12.1 |
