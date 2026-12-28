# closer — owlKEEPER · Inbox & AI agent module (AI sales agent + omnichannel inbox)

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
| ID / Product / Name | `closer` / `keeper` / `owlKEEPER · Inbox & AI agent` |
| Colour | `#F26B0F` |
| DependsOn | `crm` (contacts, identities, consent), `stock` (catalog, prices, availability), `sales` (orders), `checkout` (order links). `play` (vouchers) is optional and resolved lazily. |
| Permissions | `closer.read` (every role; viewer), `closer.conversation.manage`, `closer.broadcast.manage`, `closer.settings.manage` (sales holds `closer.*`; admin/owner everything) |
| Settings | see §8 (44 keys; secrets are `writeOnly`; the owner's training-data opt-in is not a setting: `closer.training_consents`, §15) |
| Flags | `closer.autopilot` (on), `closer.voice_notes` (on), `closer.image_match` (off), `closer.broadcasts` (on), `closer.meta_connect` (on), `closer.capi` (on) — §14; `closer.pasted_token_fallback` (**off**, operator-only; 2026-12-22, beta plan A6): in live mode a send for an account without a one-click asset is refused (`pasted_token_refused`; no pasted token at all: `channel_not_connected`) unless this flag allows the developer fallback for the workspace; health lists the workspaces holding a pasted token (`details.meta_pasted_tokens`: tenant ids, channels, active one-click assets, whether the fallback is allowed; degraded in live while any is left); `closer.training_opt_in` (**off**; 2026-12-25, beta D5, D-1693): opens the training-data programme for a workspace, §15; `closer.llm_variant` (**off**, operator-only; beta D5 M4): the workspace's AI replies ask for Owletly's own model, served only while owletly-brain's adapter gate is open (§8) |
| Actions | `closer.pause_autopilot_all` (dangerous, tenant), `closer.resume_autopilot_all`, `closer.reprocess_message {message_id}`, `closer.send_broadcast {broadcast_id}`, `closer.test_channel {channel, recipient_id?}`, `closer.meta_resubscribe {channel_account_id?}`, `closer.meta_refresh_tokens {login_id?}`, `closer.meta_disconnect` (dangerous), `closer.capi_resend {order_id? \| since_hours?, failed_only?}` — all tenant-scoped (§14) |
| Publishes | `closer.conversation.started`, `closer.conversation.attributed`, `closer.conversation.handed_off`, `closer.conversation.closed`, `closer.quote.sent`, `closer.brain.degraded`, `closer.brain.recovered`, `closer.channel_account.connected` / `.disconnected` / `.needs_attention` |
| Consumes | `sales.order.pending_verification\|dispatched\|delivered\|cancelled\|refused\|returned` (`closer__on_order`), `sales.order.pending_verification\|ready_for_dispatch` (`closer__capi_purchase`, §14), `stock.season.starting` (`closer__season_reengage`), `crm.contact.merged` (`closer__repoint_contact`), `crm.contact.archived` (`closer__erase_contact`), `play.voucher.issued` (`closer__deliver_voucher`) |
| Integrations | `channel.messenger`, `channel.instagram`, `channel.whatsapp` (live Graph adapters + simulator), `channel.meta_connect` (Graph onboarding + simulator, §14), `ads.meta` (Conversions API), `brain.owletly-brain` (HTTP with local heuristic fallback) |
| Ports provided | `contracts.Messenger`, `contracts.MetaChannels` (one-click Meta connect; connect mounts `/v1/connect/meta` on it, §14), `contracts.TrainingPolicy` and `contracts.ConversationTrainingSource` (the training-data programme, §15) |
| Metrics | `closer_messages_total{direction,channel,sender}`, `closer_agent_turns_total{intent,outcome}`, `closer_agent_turn_seconds{outcome}`, `closer_handoffs_total{reason}`, `closer_webhooks_total{channel,result}`, `closer_brain_fallback_total{op}`, `closer_guardrail_rejections_total{reason}`, `closer_llm_variant_replies_total{variant,reason}` (replies that asked for Owletly's own model: `own`/`none`, or `base` with `own_model_not_served`, `own_model_gate_closed`, `own_model_failed`, `brain_unavailable`, `core_guardrail`, `unreported`; a reply the brain's routing sent to the template before any model was asked, `template_path`, is not counted), `closer_broadcast_messages_total{result}`, `closer_orders_total{via}` |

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
| `closer.messages` | chat messages (PII); `provider` is who wrote the text (an AI reply's writer, `human`, an inbound message's channel), `delivery_provider` the channel an outbound message was handed to (0014, BUG-1483) | RLS; unique inbound `(tenant_id, channel, provider_message_id)`, unique AI reply per inbound, unique `idempotency_key`; trigram index on `body`; high volume (monthly partitions planned at ~50M rows) |
| `closer.quick_replies` | canned answers | RLS; `UNIQUE (tenant_id, shortcut)` |
| `closer.broadcasts` / `closer.broadcast_recipients` | opt-in campaigns and per-contact outcome | RLS; `source_ref` unique (idempotent automatic drafts); recipients unique per broadcast |
| `closer.channel_accounts` | connected page / IG account / WA phone number id | RLS; mirrored into `closer.channel_routes` |
| `closer.channel_routes` | provider account → tenant (Meta posts without our tenant) | RLS enabled, **no policies**; read/written only through SECURITY DEFINER `closer.route_claim/route_release/route_lookup/verify_token_known/route_stats` |
| `closer.agent_state` | tenant-wide pause + brain degradation latch | RLS; one row per tenant |
| `closer.purchases` | past buyers (from `sales.order.*`) for re-engagement audiences | RLS; `UNIQUE (tenant_id, order_id, product_id)`; status active/void |
| `closer.meta_sessions` / `closer.meta_logins` / `closer.meta_assets` | one-click Meta connect: consent sessions (state hashed), logins and assets with **vault-sealed** tokens, webhook subscription and WhatsApp registration state | forced RLS; SECURITY DEFINER `closer.meta_session_route`, `closer.meta_due_tenants`, `closer.meta_health` (§14) |
| `closer.capi_events` | Conversions API events (one row per `event_id`; no customer data) | forced RLS; `UNIQUE (tenant_id, event_id)` |

Migrations: `0001_schema.sql` (schema), `0002_core.sql` (all tables, routing functions), `0003_route_stats.sql`
(SECURITY DEFINER stats for `Health`), `0004_meta_connect.sql` (one-click Meta connect and CAPI, §14), `0011_channel_health.sql`
(SECURITY DEFINER `closer.channel_health()`: connected channel accounts per workspace and channel, for `Health`). Conventions: [data-model §3](../data-model.md). Retention: messages of
conversations inactive for `message_retention_days` (default 730) are deleted by the per-tenant daily job
`closer.retention_purge` (security.md §6.3).

## 5. API

All under `/v1/closer`, tenant from the credential, `Idempotency-Key` honoured on POST by the platform.

| Method and path | Permission | Purpose |
|---|---|---|
| `GET /meta` | `closer.read` | enums (channels, stages, intents, outcomes, audience kinds, webhook paths) |
| `GET /overview` | `closer.read` | counters, agent switchboard, channel accounts, integration mode, brain |
| `GET /conversations` | `closer.read` | inbox: `status`, `stage`, `channel`, `assignee=me\|none\|<uuid>`, `unread`, `contact_id`, `q`/`search` (name, thread id, message text), `sandbox`; cursor paging (`limit`, `cursor`) newest activity first; each row's `billed_type` (below) |
| `GET /conversations/{id}` | `closer.read` | one conversation (`window_open` computed; `billed_type`: what the thread's latest metered customer conversation is billed as, `auto_reply` or `ai_chat`, absent when none was metered; 2026-12-12) |
| `GET /conversations/{id}/messages` | `closer.read` | messages newest first, cursor paging |
| `GET /messages/{id}/attachments/{n}` | `closer.read` | a message's `n`-th attachment (0-based) as a photo, fetched from the conversation's channel provider (`channel.MediaFetcher`): the inbox shows WhatsApp photos (a media id, no URL) this way (BUG-1044). Only a WhatsApp media id or an https URL on Meta's media CDN (`*.fbcdn.net`, `*.fbsbx.com`, `*.cdninstagram.com`, the console CSP's img-src) is fetched, never another host (no SSRF); served only as a raster image sniffed from the bytes (JPEG, PNG, GIF, WebP, BMP), at most 10 MB, `Cache-Control: private, max-age=300`, `nosniff`, `CSP: sandbox`. 404 `not_found` (another workspace's message, no such attachment), 404 `media_unavailable` (not a photo, another host, gone at the channel), 422 `media_too_large`, 503 `channel_unavailable` |
| `POST /conversations/{id}/messages` | `closer.conversation.manage` | human reply: `text`, `quick_reply_id`, `buttons`, `attachments` (https), `template_name/language/params`, `keep_autopilot`; turns autopilot off unless kept; 422 `outside_messaging_window`; 502 with the stored failed message when the provider refuses |
| `POST /conversations/{id}/read\|assign\|autopilot\|takeover\|status\|close\|reopen` | `closer.conversation.manage` | inbox actions (`assign {user_id\|me}`, `autopilot {enabled}`, `status {open\|pending}`, `close {outcome?}`) |
| `GET /quick-replies`, `POST`, `PATCH /{id}`, `DELETE /{id}` | read / `closer.conversation.manage` | quick replies (409 `shortcut_taken`) |
| `GET /broadcasts`, `POST`, `GET\|PATCH\|DELETE /{id}`, `POST /{id}/send` (202), `POST /{id}/cancel`, `GET /{id}/recipients`, `POST /broadcasts/audience-preview` | read / `closer.broadcast.manage` | broadcasts (403 `broadcasts_disabled`, 409 `broadcast_not_sendable` / `broadcast_not_deletable`; delete only drafts or cancelled broadcasts that reached nobody) |
| `GET /channel-accounts`, `POST`, `DELETE /{id}` | read / `closer.settings.manage` | connect/disconnect Meta accounts (409 `account_taken` when another workspace owns the page) |
| `POST /sandbox/messages` | `closer.conversation.manage` | "Try the agent": `{channel, external_user_id, name?, text, payload?, referral?, attachments?}` → synchronous `TurnResult` (conversation, inbound with understanding, replies, handoff reason, order id, checkout url). Sandbox conversations use a module-local simulator, never a real customer, and are hidden from the inbox unless `?sandbox=true`. |
| `POST /sandbox/reset` | `closer.conversation.manage` | reset a sandbox conversation's memory |
| `GET /training-consent` | `closer.read` | the training-data opt-in (beta D5, §15): `{available, opted_in, effective}` — `available` is the flag `closer.training_opt_in` |
| `PUT /training-consent` | a signed-in **owner** (403 `owner_required` for any other role, an API key or an agent) | `{opted_in}`: the owner's opt-in (409 `training_unavailable` while the flag is off) or opt-out (always); audited `closer.training_consent.updated` with the value before and after |

Hooks (`/hooks/closer`, no auth — closer verifies):

| Route | Verification |
|---|---|
| `GET /meta`, `GET /whatsapp` | `hub.mode=subscribe` + `hub.verify_token` equal to Owletly's `OWLETLY_META_VERIFY_TOKEN` (constant time; the server environment, D-1676) or to a token whose sha256 a tenant stored when connecting an account → echoes `hub.challenge`; else 403 |
| `POST /meta` (page + instagram + whatsapp objects), `POST /whatsapp` (whatsapp only) | accounts in the body → tenant via `closer.route_lookup`; `X-Hub-Signature-256` HMAC-SHA256 of the **raw body** with Owletly's Meta app secret (`OWLETLY_META_APP_SECRET`, the server environment through the integrations hub — no settings layer holds one since CRED-2, 2026-12-22; simulator mode without one: `channel.SimulatorAppSecret` in `OWLETLY_ENV` dev / test only — a simulator-mode staging deployment (`OWLETLY_ENV=prod`) uses a secret derived from its `OWLETLY_LINK_SECRET`, since the simulator secret is public, 2026-12-05), constant time; 401 when no addressed tenant verifies; unknown accounts → 200 `ignored`; parse → dedupe → store → enqueue `closer.agent_turn`. No brain call in the request. |

## 6. Ports and integrations

| Port / integration | Direction | Notes |
|---|---|---|
| `contracts.Messenger` | provides | `SendToContact` (idempotency key → sent once; marketing needs opt-in; window rules; `""` channel = latest thread, else opens a thread from a crm identity or the WhatsApp phone) and `ReplyToComment` (Meta Private Replies) |
| `contracts.UsageCounter` | provides (extension of `Messenger`, 2026-12-11) | `CountUsage(ai_conversations)`: conversations with at least one AI message in the month (counts only) — billing's warn-first limit ([billing.md](billing.md) §3.11.8; `usage.go`) |
| `contracts.Tokens` | consumes (lazy, optional; billing) | **action tokens** ([ADR-0027](../../adr/0027-action-tokens.md), founders' fix of 2026-12-12; `usage.go`): the agent's replies are charged per **customer conversation** (one customer, up to 24 hours or 20 agent replies; action id `msg:<the inbound that opened it>`) as an **auto-reply** (`auto_reply`, 3 tokens: rules and templates, no AI model) or an **AI chat** (`ai_chat`, 15 tokens: an AI model wrote a reply), at the highest type used, never both. Each turn holds under `turn:<inbound>` before the agent runs (an AI chat when `llm_enabled`, else an auto-reply; the upgrade's difference in an open auto-reply conversation) and settles once its reply is stored as the type the reply was (`modelWrote`: the brain names the backend that wrote it; `template`, `closer` and `core-heuristic` are no model). Message flags: `ai_chat` / `auto_reply` on the reply that opens a conversation, `ai_chat_upgrade` on the model's reply that upgrades one, `tokens_exhausted` on the holding reply at zero. At zero (enforce): paid conversations keep answering at their type; a new one the balance cannot pay as an AI chat is answered by templates (brain mode `template`); when even an auto-reply cannot be paid, the fixed holding reply and a person. Also WhatsApp templates (`whatsapp_utility` / `whatsapp_marketing`) and template broadcasts ([billing.md](billing.md) §3.14.4). The sandbox is never metered. |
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
| `llm_enabled` | setting | false | customer text may reach the external LLM via owletly-brain (D-058); off = deterministic templates. Off for every workspace until a committed model review is accepted (`services/brain/scorecards`, beta D3; `TestLLMEnabledStaysOffUntilACommittedModelReview`), then on only by the owner's consent under the merchant terms' AI clause ([ai.md](../ai.md) §6.4-§6.5). The test covers the repository (core, `deploy/`, the web apps and the SDK; not `apps/demo`'s fake-model recorder); a switch-on at run time before a review exists is held by process (the runbook, the audited settings change, ops' System card), not refused in code |
| `reply_languages`, `default_language` | setting | [bn, en, banglish], banglish | reply language selection (detected → conversation → default) |
| `in_chat_order` | setting | false | confirm + create the order in chat instead of sending a checkout link |
| `collect_details_before_link` | setting | true | ask name/phone/address before the link (prefills checkout) |
| `ask_quantity` | setting | false | ask quantity when not given (else 1) |
| `handoff_keywords` | setting | human, agent, manager, manush, মানুষ, অভিযোগ, complain | immediate handoff words |
| `max_ai_turns_before_handoff` | setting | 12 | AI reply budget per conversation (0 = unlimited) |
| `min_confidence`, `low_confidence_handoff_after` | setting | 0.45, 2 | low-confidence handoff |
| `business_hours` | setting | Sat–Thu 10:00–20:00 Asia/Dhaka | handoff replies outside hours are flagged and mention the hours |
| `meta_page_access_token`, `whatsapp_access_token` | secret (writeOnly) | "" | Graph tokens (pasted-token fallback) |
| ~~`meta_app_secret`, `meta_verify_token`~~ | removed 2026-12-22 (CRED-2) | — | Owletly's Meta app secret (webhook HMAC, appsecret_proof) and verify token are `OWLETLY_META_APP_SECRET` / `OWLETLY_META_VERIFY_TOKEN` in the server environment (D-1676, `applyPlatformMeta`); the schema refuses the keys, migration 0012 cleared stored values |
| `whatsapp_phone_number_id`, `whatsapp_template_language` | setting | "", en | WA sender, template language |
| `graph_api_version`, `graph_api_base_url` | setting | v26.0 (the pin, D-793), https://graph.facebook.com (http only for a loopback mock) | Graph API version of messaging and onboarding; an unknown version or one whose Graph API expiry Meta announced is refused (2026-12-05, [meta.md](../integrations/meta.md) §2) |
| `marketing_api_version` | setting | v26.0 (the pin) | **2026-12-05:** Marketing API version of the Conversions API (about 12-month lifetimes, separate from the Graph setting); refused when unknown or retired. The daily job `closer.meta_api_versions` and `Health().details.meta_api_versions` warn 90 / 30 / 7 days before any Meta version in use expires (event `closer.meta_api_version.expiry_warned`; degraded from 30 days) — [meta.md](../integrations/meta.md) §2 |
| `meta_app_id`, `meta_login_config_id`, `whatsapp_signup_config_id`, `meta_public_base_url`, `meta_check_interval_hours` | setting (operator, global) | "", "", "", "", 6 | one-click Meta connect (§14). `meta_public_base_url` empty = connect's `callback_base_url`, else owletly-core's public API origin (`OWLETLY_PUBLIC_API_URL`; since 2026-12-28, EDGE-7: before, the checkout's host for the data deletion status page and a relative path on the console's origin for the TEST consent page) |
| `capi_mode`, `capi_purchase_on`, `capi_dataset_id`, `capi_test_event_code`, `capi_default_country_code` | setting | meta_sources, confirmed, "", "", 880 | Conversions API (§14) |
| `reengage_on_season_start`, `season_broadcast_template` | setting | true, "" | season drafts for past buyers |
| `notify_order_updates`, `order_update_template` | setting | true, "" | order received/dispatched/delivered/cancelled messages |
| `deliver_vouchers`, `comment_private_reply` | setting | true, true | play vouchers in chat; answer comments privately |
| `checkout_link_ttl_hours`, `messaging_window_hours`, `max_inbound_per_minute`, `picks_count`, `delivery_eta`, `broadcast_batch_size`, `message_retention_days` | setting | 0, 24, 20, 3, "", 50, 730 | see schema descriptions. `messaging_window_hours` is **1..24** (2026-12-05 review: up to 168 was accepted, and automated messages went out untagged up to a week after the customer's last message): Meta's 24 hours is a policy ceiling, never configurable upwards; `WindowOpen` and the settings loader ignore anything above 24 and migration `0007_messaging_window_cap.sql` brought stored layers down to 24 |
| `closer.autopilot` / `closer.voice_notes` / `closer.image_match` / `closer.broadcasts` | flag | on / on / off / on | kill-style switches per tenant |
| `closer.pause_autopilot_all` | action (dangerous) | — | tenant-wide AI pause with a reason (inbox keeps working) |
| `closer.resume_autopilot_all` | action | — | lift the pause |
| `closer.reprocess_message` | action | — | re-run the agent on one inbound (old reply flagged `reprocessed`) |
| `closer.send_broadcast` | action | — | start a draft/scheduled broadcast |
| `closer.test_channel` | action | — | validate credentials (`Check`, no message) and optionally send a test to `recipient_id` |
| `closer.training_opt_in` | flag | off | opens the training-data programme per workspace (D-1693): without it nothing is consented or exported, whatever the owner chose. The owner's consent itself (terms of service §9.6) is a row of `closer.training_consents`, not a setting (§15) |
| `closer.llm_variant` | flag | off | Owletly's own model per workspace (beta D5 M4, D-1693; operator-only, an A/B): on, the workspace's AI replies ask owletly-brain for `variant: own` (only on the model path, `llm_enabled`; never in template mode). The brain answers with the own adapter only while its adapter gate is open (a committed, reviewed comparison shows it beats the current path, [ai.md](../ai.md) §7.5); otherwise the base model answers and the reply's `variant_fallback_reason` says why (`own_model_not_served`, `own_model_gate_closed`, `own_model_failed`). Each AI reply of such a workspace carries the message flag `llm_variant_own` (the own model wrote it, provider `selfhosted_own`, Owletly's own writer for provenance) or `llm_variant_fallback` (the base model, the templates, core's heuristic, or core's guardrail replaced it), and `closer_llm_variant_replies_total{variant,reason}` counts them. A reply the brain's routing answered with the template before any model was asked (`template_path`: greeting, phone, address, confirm, cancel, order status) carries neither flag and is not counted, so it never reads as the adapter failing |

## 9. Operations (runbook)

| Question | Answer |
|---|---|
| Healthy? | `Health()`: ports (catalog/orders needed — degraded otherwise), active webhook routes per channel, integration mode, brain reachability (degraded when `OWLETLY_BRAIN_URL` is set but down), `details.channels.workspaces` (per workspace: connected Messenger / Instagram / WhatsApp accounts and how many need attention, from `closer.channel_accounts`: one-click, pasted token, demo seed or simulator alike; ids and counts only, never degrades; the ops tenant page's Meta card and the Connect → Meta workspaces table read it next to the one-click `details.meta_connect`, N-08; when either list is missing or carries `{error}`, or the whole check timed out, ops says it could not be read; "none connected" needs only the inbox-channel list, which holds every one-click asset too (closer `attachChannel`), and an unread one-click list is noted under it, BUG-1029; both lists say `truncated` at their row caps and a workspace past the cap reads as unread, BUG-1028, §14). Metrics: `closer_webhooks_total{result="bad_signature"}`, `closer_agent_turns_total{outcome="send_failed"}`, `closer_guardrail_rejections_total`, `closer_brain_fallback_total`. |
| Failure modes | *401 on webhooks* → the body was not signed with `OWLETLY_META_APP_SECRET` (the one Meta app's secret). *Webhooks "ignored"* → account not connected (`POST /channel-accounts`). *Sends fail with `channel_auth_failed`* → token expired; the account flips to `needs_attention` and `closer.channel_account.needs_attention` fires; fix the token setting, run `closer.test_channel`. *Customers get "send the code" for photos* → no image matcher (flag off by design). *Replies in templates only* → `llm_enabled=false` or brain down (`closer.brain.degraded`). |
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
entities and the agent memory. Sandbox traffic never reaches a live provider. The inbox photo proxy
(`GET /messages/{id}/attachments/{n}`, media.go) reads the message in the tenant's transaction (RLS) and fetches only a
WhatsApp media id or a URL on Meta's media CDN, never a host a sender chose; it serves sniffed raster images only (no
SVG or HTML) with `nosniff` and a sandboxing CSP (BUG-1044).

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
| ~~Credentials are tenant settings (one page token / WA number per tenant)~~ **Resolved 2026-12-04**: one-click Meta connect stores a sealed token per page / Instagram account / number (§14); pasted settings remain the developer fallback | — | closer | §14 |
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
| 2026-12-26 | Phase-5 follow-ups (BUG-1483): a send no longer overwrites `closer.messages.provider` with the delivery channel; the channel goes to the new `delivery_provider` (migration 0014, filled from `provider` for messages sent before it), so a delivered AI reply keeps its writer. Test `TestADeliveredMessageKeepsItsWriter` | BUG-1483 |
| 2026-12-22 | CRED-2 (D-1676): `meta_app_secret` and `meta_verify_token` are no settings: the schema refuses them on any layer (400 `validation_failed`), migration 0012 cleared stored values, `applyPlatformMeta` fills both from the integrations hub (`OWLETLY_META_*`) and `overlayMetaApp` takes only the public configuration ids from connect (`connect.set_app_extras`); `TestApplyPlatformMeta`, `TestMetaSecretsClearedByMigration` (in `internal/modules/all` since the compaction's R1) | §4, §8, [security.md](../security.md) §7 |
| 2026-12-25 | Beta D5 part 2 second review: a reply owletly-brain's routing answered with the template before any model was asked (`variant_fallback_reason: template_path`: template mode, a fast-path intent, a register the model does not phrase) carries no variant flag and is not counted in `closer_llm_variant_replies_total`, so fast-path turns never read as the adapter failing; a reason the brain gave is kept when core's guardrail replaces a non-own text (`core_guardrail` only replaces an own outcome); the metric is in the manifest's declared metrics. Tests `TestTheVariantMetricCountsOnlyRepliesAModelWasAskedFor`, brain `test_a_template_path_reply_is_not_the_own_model_failing` | §8, [ai.md](../ai.md) §7.5 |
| 2026-12-25 | Beta D5 part 2 review: a reply that asked for the own model records which variant phrased it: flag `llm_variant_own` or `llm_variant_fallback` on the message and `closer_llm_variant_replies_total{variant,reason}` (own only when owletly-brain says the own model wrote the text and core's guardrail kept it); `selfhosted_own` is one of Owletly's own writers (`contracts.WriterProvenance`; migration 0013's backfill predates the backend, so no row needs it). Tests `TestRepliesRecordWhichVariantPhrasedThem`, contracts `TestProvenanceRules` | §8, [ai.md](../ai.md) §7.5 |
| 2026-12-25 | Beta D5 part 2 (D-1693): the flag `closer.llm_variant` (off): reply requests of a workspace under it carry `variant: own` on the model path, and owletly-brain's adapter gate decides whether Owletly's own model or the base phrases them (`brain.ReplyRequest.Variant`, `brain.Reply.Variant` / `VariantFallbackReason`); `TestReplyRequestsAskForTheOwnModelOnlyUnderTheFlag` | §8, [ai.md](../ai.md) §7.5 |
| 2026-12-25 | Beta D5a second review: the owner's consent moved out of the settings into `closer.training_consents` (migration 0013), written only by `PUT /training-consent` with its audit row in one transaction, so ops' generic settings writes and the platform-wide layer cannot opt a workspace in (the schema refuses `training_opt_in` on every layer, 422); a sandbox that an API key, an OAuth or MCP client or an agent drives is its own conversation (account `sandbox-api`) and `model:api` throughout (`contracts.ConversationProvenance(channel, sandbox, byPerson)`, CF-06). Tests `TestTrainingConsentIsNotASetting`, `TestTrainingProvenanceFollowsTheWriter` (the API-key sandbox), all `TestTrainingExportOnTheRealModules` (ops' settings writes refused) | §15 |
| 2026-12-25 | Beta D5a review: closer's own fixed replies (provider `closer`) count as Owletly's writer; a "human" message without a signed-in person (an API key, an OAuth or MCP client) is `model:api` and never consented (`contracts.MessageWriterProvenance`); the 0013 backfill mirrors both and labels a delivered AI reply of an unknown writer `model:unknown`; the opt-in's setting and audit row commit together. Tests `TestTrainingProvenanceFollowsTheWriter` (with the API-key refusal of `PUT /training-consent`), contracts `TestProvenanceRules` | §15 |
| 2026-12-25 | Beta D5 part 1 (D-746, D-1685, D-1693): training `provenance` and `training_consent` on conversations and messages (migration 0013, backfill: platform → never), the flag `closer.training_opt_in` and the setting `training_opt_in` (both off), the owner's `GET`/`PUT /training-consent` (audited), ports `TrainingPolicy` and `ConversationTrainingSource` for ops' export; console Settings → Privacy card "Improve Owletly's AI" (shown while the flag is on; sdk `closer.getTrainingConsent` / `setTrainingConsent`); `TestTrainingConsentOnConversationsAndMessages`, console `PrivacyPage.test.tsx` | §15, [ai.md](../ai.md) §6.5 |
| 2026-11-18 | Stub created by Platform | — |
| 2026-11-21 | v0.2.0: full module — agent pipeline, inbox, hooks, broadcasts, Messenger port, live Graph adapters, seed | — |
| 2026-12-01 | UI review: bn default reply language, priced link turn, sandbox links/phones, audience preview as a read, actor names, segment audiences | §12.1 |
| 2026-12-12 | Founders' pricing fixes: customer conversations metered as `auto_reply` (templates, 3 tokens) or `ai_chat` (an AI model replied, 15 tokens), never both (upgrade = the difference); turn holds `turn:<inbound>`; flags `auto_reply`, `ai_chat_upgrade`; `billed_type` on conversations; templates-only replies when the balance cannot pay an AI chat | ADR-0027 §2, §5 |
| 2026-12-04 | One-click Meta connect (Facebook Login for Business, WhatsApp Embedded Signup v4), per-asset sealed tokens, webhook subscription and token health, Conversions API, Private Replies rule enforced, Graph v26.0 | ADR-0025 §4, §14 |
| 2026-12-19 | BUG-1044: `GET /messages/{id}/attachments/{n}` serves a message's photo from the channel provider (WhatsApp media ids, Meta CDN URLs only), so the console inbox shows WhatsApp photos from a blob: URL instead of a "Photo" chip (sdk `closer.attachmentImage`, client `responseType: 'blob'`). Photos on other hosts stay a link chip. Tests: `TestInboxPhotoProxy`, `TestPhotoProxyFetchesOnlyMetaMedia`; console `inbox/photos.test.tsx` | §5, §10 |
| 2026-12-12 | BUG-0424: publish-and-assert tests for `closer.brain.degraded` / `.recovered` and the three `closer.channel_account.*` events (`published_events_integration_test.go`); an account Meta accepts again after `needs_attention` now publishes `closer.channel_account.connected` (`detail: "recovered"`) | event-catalog §3.9 |

## 14. Channel connect — one-click Meta (ADR-0025 §4)

Full design, flows, App Review checklist and sources: [`integrations/meta.md`](../integrations/meta.md). In short:

* **Connect.** The owner clicks *Connect Facebook & Instagram* or *Connect WhatsApp* in Owletly connect → Apps & channels
  (`/v1/connect/meta/*`, mounted by connect on closer's `contracts.MetaChannels` port). Live: the console runs the Facebook
  JS SDK (Facebook Login for Business `config_id`, `response_type=code`; Embedded Signup v4 with `extras.setup`) and posts the
  code; simulator: the TEST consent page `/public/v1/closer/meta/consent?state=` (pick Pages, Instagram accounts, a number).
  closer exchanges the code, checks the grant with `debug_token`, makes a user token long-lived, lists the granted Pages and
  their linked Instagram professional accounts (or verifies the WABA and number of the signup), **seals every token with its
  own vault purpose**, subscribes Owletly's app (`/{page-id}/subscribed_apps` with messages, postbacks, referrals, deliveries,
  reads, feed; `/{waba-id}/subscribed_apps`), registers the WhatsApp number with its PIN within Meta's 14-day window, and
  creates or reconnects the channel accounts (route claim) in the same transaction as the asset.
* **Sending.** `accountProvider` resolves the live adapter of a conversation with the one-click asset's token (the
  conversation's page / IG account / number); pasted settings tokens remain the developer fallback. Simulator and sandbox
  are unchanged.
* **Health.** Hourly sweep `closer.meta_sweep` → per workspace `closer.meta_check` every `meta_check_interval_hours`:
  `debug_token`, expiry, page tokens re-derived and re-sealed (vault rotation), missing subscriptions repaired, pending
  registration retried; an invalid login marks its assets `reauth_required` and the channel accounts `needs_attention`
  (`closer.channel_account.needs_attention`, once per lapse); when Meta accepts them again the accounts are connected
  again and `closer.channel_account.connected` fires with `detail: "recovered"` (2026-12-12, BUG-0424).
  `Health().details.meta_connect` per workspace (one-click assets only; every connected channel is in
  `details.channels`); degraded on invalid tokens, broken subscriptions, overdue registrations. Both lists are capped
  (`closer.meta_health()` 500 workspaces, `closer.channel_health()` 1500 workspace × channel rows) and say
  `"truncated": true` when they reach the cap; the channel list then leaves out its last workspace, whose rows the cap
  may have cut. Ops reads a workspace missing from a truncated list as unread, never as "none connected" (BUG-1028).
* **Disconnect.** Webhooks unsubscribed, sealed tokens and PIN deleted, channel accounts disconnected (routes released);
  a page takes its Instagram account along; history stays. App permissions are not revoked at Meta (the catalog connection
  shares the app).
* **Conversions API** (`capi.go`): Purchase (`capi_purchase_on` placed | confirmed), InitiateCheckout (agent checkout link),
  LeadSubmitted (click-to-message ad) for orders and chats that came from Meta (`capi_mode` meta_sources by default; never
  marketplace imports); `business_messaging` with the documented ids or `system_generated`; customer data normalised and
  SHA-256 hashed at send time (raw values refused); `event_id` dedup; job `closer.capi_send` (8 attempts); the page's /
  WABA's dataset (`POST /{id}/dataset`); `test_event_code` in development.
* **Policy.** Window / template rules, plus **one private reply per comment within 7 days** enforced in delivery
  (`private_reply_used`, `private_reply_window_closed`; the agent job does not retry policy refusals). **Message tags
  (2026-12-04):** outside 24 hours Messenger / Instagram accept only a staff member's reply typed in the inbox
  (`HUMAN_AGENT`, within 7 days of the customer's last message); API keys (automations, AI assistants over MCP), the
  AI agent and other modules' notices are automated and refused with `outside_messaging_window` and what to do
  instead; order updates from order events used `POST_PURCHASE_UPDATE` only before Meta retired the tag (27 April 2026,
  error code 100) and are now refused outside 24 hours without retries. `OutboundRule(channel, purpose, kind, …)` with
  `OutboundHuman | OutboundOrderUpdate | OutboundAutomated`; `outbound.OrderUpdate` marks order notifications;
  `SendHuman` is human only for a user session. Before, every late transactional message was tagged
  `POST_PURCHASE_UPDATE` (a policy risk, and since April an error).
* **One Meta app (2026-12-04).** `settings()` overlays Owletly's Meta app from connect (`contracts.MetaApp`: app id,
  secret, `config_id`, `whatsapp_config_id`, `verify_token`); closer's `meta_*` settings are the development fallback;
  the webhook handshake also accepts the app's verify token; `MetaConnectStatus.app_source`. **Since D-1676
  (2026-12-22)** the server environment's `OWLETLY_META_APP_ID` / `_APP_SECRET` / `_VERIFY_TOKEN` (through the
  integrations hub, `applyPlatformMeta`) wins over both — `app_source: platform_env`; the id is required with the
  secret so the source is never mixed; `verifyTokenKnown` checks the environment's token first; the hub injects the
  app secret into live `channel/*` adapters built without one.
* **Data deletion and deauthorize callbacks (2026-12-04).** `POST /public/v1/closer/meta/data-deletion` and
  `/deauthorize` verify Meta's `signed_request` (HMAC-SHA256 with the app secret, constant time, algorithm checked),
  record the request (`closer.meta_data_deletions`, migration `0005`, global: an HMAC of the user id, ids and counters
  only), answer `{url, confirmation_code}` and erase the user in every workspace with the job
  `closer.meta_data_deletion` (tokens, PINs, the assets connected with them disconnected, the login's name and id
  replaced; conversations and orders stay); `GET /public/v1/closer/meta/data-deletion/{code}` is the status page.
  Login audits never carry the person's Facebook id or name. Details: [meta.md](../integrations/meta.md) §12.1.
* **Vault rotation (2026-12-04).** closer provides `contracts.MetaSealedSecrets`: `connect.rewrap_secrets` re-wraps the
  sealed login / asset tokens and WhatsApp PINs of every workspace.
* **Tests.** `meta_connect_integration_test.go`, `meta_live_capi_integration_test.go` (live mode against a fake Graph),
  `meta_unit_test.go`; connect's `TestConnectMetaRoutes`; 2026-12-04: `TestMetaDataDeletionCallback`,
  `TestMessagingPolicyOutsideTheWindow`, `TestOutboundRule`; connect `TestOneMetaAppConfiguration`,
  `TestRewrapSecretsCoversEveryModule`.

## 15. Training provenance and consent (beta D5, part 1)

The training-data programme (D-746, D-1685, D-1693; [ai.md](../ai.md) §6.5 CF-05) lets a workspace's **first-party**
content improve Owletly's own models, de-identified, only with the owner's consent. Part 1 is the record-level
consent and the ops-only export; part 2 (the synthetic corpus, the LoRA recipe and the own-model adapter behind the
flag `closer.llm_variant`) lives in owletly-brain and `training/` ([ai.md](../ai.md) §7.5).

* **Opted in** means the flag `closer.training_opt_in` is on for the workspace (off by default: the programme opens
  per workspace) **and** the owner consented (off by default; console Settings → Privacy,
  `PUT /v1/closer/training-consent`, owner only, audited `closer.training_consent.updated`). The owner must be a person
  signed in as themselves: an API key, an OAuth or MCP client and an agent are refused (403 `owner_required`) even with
  the owner role. The consent is a row of `closer.training_consents` (tenant, `opted_in`, `updated_by`), written with
  its audit row in one transaction under a row lock. It is deliberately **not a module setting**: ops' generic
  settings writes (`PUT`/`PATCH /ops/v1/modules/closer/settings`) cannot reach it, the schema refuses a
  `training_opt_in` key on every layer, and no platform-wide value exists that could opt every workspace in. An
  operator cannot opt a workspace in; only its owner can. While the flag is off the console hides the opt-in, except from an owner whose row is opted in: they see it marked paused and can withdraw it, so a programme switched back on never opts a workspace in unseen. Opting out stops the export while it lasts; records consented earlier are exported again if the owner opts back in (consent is written once with each record). `contracts.TrainingPolicy.TrainingOptIn` answers it for
  sales and connect (the flag first, then the row); a read error answers false.
* **Provenance** (`provenance`, never `source`, which means how the chat was acquired) comes from the shared rule in
  `internal/contracts/provenance.go`, the same origin logic as shield's network provenance (`contracts.OrderOrigin`):
  a conversation is first-party (`owletly`) **only in the sandbox** ("Try the agent", content the merchant writes in
  Owletly) **driven by a signed-in person**. A sandbox an API key, an OAuth or MCP client or an agent drives types the
  customer's side with text that may well be another model's: it is its own conversation (account `sandbox-api`, so
  it never shares a thread with a person's sandbox chat; `POST /sandbox/reset` finds the caller's own) and `model:api`
  with every message in it, never consented (`contracts.ConversationProvenance(channel, sandbox, byPerson)`). The
  backfill cannot tell who drove an older sandbox chat; those stay `withheld` for good. Every Messenger and Instagram conversation is `meta` and every WhatsApp one `whatsapp`, whoever answered
  it (Meta Platform Terms §3.a.v, WhatsApp Business terms §4.7, privacy policy draft §6.3). A message has its
  conversation's provenance unless `contracts.MessageWriterProvenance` gives its writer's: an AI reply written by a model Owletly does not
  run (`model:<writer>`, CF-06) and a "human" message that no signed-in person sent (no `sender_user_id`: an API key,
  an OAuth or MCP client, which may well be another model; `model:api`). Owletly's own writers are its templates,
  owletly-core's heuristics, closer's own fixed replies (provider `closer`: the image or voice ask, out of stock, an
  order that failed, a changed price), the self-hosted model (`selfhosted`) and people.
* **Orders** (sales, [sales.md](sales.md)) follow `contracts.OrderProvenance`: an order created through the public
  sales API by the workspace's own API key with channel `web` or `manual` counts as first-party, the same rule as
  shield's `OrderOrigin`. The key acts for the merchant (their own site or tool), and the owner's consent covers what
  their own key sends. A connected platform's orders never come in this way: connect imports them with
  `source.marketplace` and they carry the platform's id. A third-party storefront that pushes orders through a key
  is the merchant's integration, and the merchant's consent (ToS §9.6) applies to it.
* **Consent** (`training_consent`): `never` for anything not first-party, `withheld` for a first-party row written
  while the workspace was not opted in, `granted` when it was. A conversation's consent is fixed when it begins; each
  message is consented as it is written, so an opt-in or opt-out takes effect from the next message. The CHECKs of
  migration 0013 hold the rule in the database too: consent only on `owletly` rows, and a conversation outside the
  sandbox is never `owletly`. The column defaults (`unknown`, `never`) fail closed. The backfill marked every
  existing sandbox row `withheld` and every other row `never` (nobody could have opted in before). It mirrors the
  writer rule, with one difference: a message delivered before migration 0014 had its `provider` column overwritten
  with the channel it went out on (`simulator`, `messenger`, ...), so an older AI reply whose provider is not an
  Owletly writer is `model:unknown`. Since 0014 (BUG-1483) a send writes the channel to `delivery_provider` and
  `provider` keeps who wrote the text (`TestADeliveredMessageKeepsItsWriter`). A "human" message without a
  `sender_user_id` is `model:api`.
* **The source** (`contracts.ConversationTrainingSource`): the consented sandbox messages (text and buttons) of an
  opted-in workspace, oldest first, with the conversation's customer name, phone and address removed and every other
  phone-like number, e-mail, link and code replaced (`platform/deid.Text`). Nothing while the workspace is not opted
  in, whatever the rows say. ops' export (`POST /ops/v1/training/exports`, [ops.md](ops.md)) is the only reader.

