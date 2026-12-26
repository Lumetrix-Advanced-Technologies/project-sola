# Runbook — Integrations: simulators and live mode

> Status: **Living** · Owner: Platform (Hub, `ikit`) with each kind's owning module · Created 2026-11-18
> Design: [ADR-0012](../adr/0012-integration-ports-and-simulators.md), [ADR-0013](../adr/0013-official-meta-cloud-apis-only.md),
> D-013, D-026, D-057 · Code: `services/core/internal/integrations/<kind>` and `integrations.Hub`

Contents: 1 Concepts · 2 Mode rules · 3 Simulator behaviour (deterministic) · 4 Using simulators ·
5 Going live for a tenant · 6 Credentials · 7 Provider notes · 8 Testing failure modes · 9 Troubleshooting

---

## 1. Concepts

Every external system sits behind a **provider interface** (`internal/integrations/<kind>`), with a
deterministic **simulator** and zero or more **live adapters**. `integrations.Hub` hands modules a provider by
kind and name; modules never construct HTTP clients themselves.

| Kind | Interface highlights | Live adapters | Owner | Used by |
|---|---|---|---|---|
| `courier` | `CreateParcel`, `Track`, `CustomerHistory(phone)` | steadfast, pathao, redx | shield | shield |
| `wallet` | `CreatePayment`, `ExecutePayment`/`Verify`, webhook parse | bkash (tokenized checkout), nagad | shield | shield (advance fee) |
| `telephony` | `PlaceCall`, result webhook parse | generic HTTP SIP/PSTN gateway | shield | shield (voice confirmation) |
| `channel` | `VerifySignature`, `ParseWebhook`, `Send`, `PrivateReply(commentID)` | messenger, instagram, whatsapp (Meta Cloud APIs) | closer | closer, live |
| `ads` | `Spend(adAccount, from, to)` per campaign/ad | Meta Marketing API | pulse | pulse |
| `brain` | `Understand`, `Reply`, `Embed`, `VoiceScript` | owletly-brain over HTTP, plus a local heuristic fallback | closer | closer, shield |
| `payment` *(ADR-0021)* | `CreatePayment` (hosted session, next action), `Capture`, `Void`, `Refund`, `Retrieve` (pull-to-verify), `ParseWebhook`, `ListSettlements`; Flow A `CreateCustomer`, `CreateSubscriptionCheckout`, `RetrieveSubscription`, `CancelSubscription`, `CustomerPortal`; capabilities flags | bkash (wraps the wallet client), nagad (wraps the wallet client), **sslcommerz** (the merchant's own store; the dormant Bangladesh card contingency), stripe (raw HTTPS, no SDK) | payments | payments (Flow B), billing (Flow A) |

## 2. Mode rules

| Rule | Detail |
|---|---|
| Switch | `OWLETLY_INTEGRATIONS_MODE=simulator` (**default**) or `live` |
| `simulator` | Every provider name resolves to that kind's simulator (one cached instance per kind+name, inspectable by tests). **Live adapters are never constructed**, so a real call cannot happen — not from dev, CI or a mis-set tenant setting |
| `live` | The registered live adapter for the requested name is built with the tenant's credentials; a missing adapter or missing credentials → `422 integration_not_configured` |
| Where | `live` only in **production**. Staging stays `simulator` unless explicitly overridden for a named test (D-026). Dev/test never `live`. Since 2026-12-07 a deployment with `OWLETLY_ENV=prod` in simulator mode (the internal alpha on the production system, a rehearsal) must set `OWLETLY_ALPHA=1`, and `OWLETLY_ALPHA=1` with `live` is refused: [alpha runbook](alpha.md) |
| Per tenant | Provider choice and credentials are **tenant module settings** (secret fields are masked in ops and encrypted at rest); the global mode is the safety gate in front of them |
| Webhook secret in simulator mode | Simulator webhooks are signed with `WebhookSecret` (defaults to the link secret) — dev only |

Check the current mode: Ops → System (`GET /ops/v1/system`, platform admin) shows versions, uptime and component status; if it does not show the integrations mode in your build, read `OWLETLY_INTEGRATIONS_MODE` from the environment of **every** process (api, worker).

## 3. Simulator behaviour (deterministic)

Simulators are deterministic so tests and demos are repeatable. Most key off the **last digit of the phone number**
(`Dhaka Threads` demo contacts exist for each case).

| Kind | Rule | Outcomes |
|---|---|---|
| **courier** `CustomerHistory` | last digit of the phone | `0–1` no history · `2–6` good (10+ delivered, `d%2` returned) · `7` mixed 6 delivered / 4 returned · `8` poor 3/7 · `9` bad 2/8 |
| **courier** `Track` | time since booking | `< 2 h` pending · `< 12 h` picked_up · `< 36 h` in_transit · then final: last digit `9` → **returned**, otherwise **delivered** |
| **wallet** `ExecutePayment` | last digit of the payer phone | `0–6` completed · `7` failed (`insufficient_balance`) · `8` cancelled · `9` expired |
| **telephony** `PlaceCall` (result via `GetCall` / result webhook) | last digit of the callee | `0–4` completed + confirmed (DTMF 1) · `5` completed + declined (DTMF 2) · `6` completed + address changed (DTMF 3) · `7` no_answer · `8` busy · `9` failed |
| **channel** | recipient id | parses real Meta-format webhooks; records every `Send`/`PrivateReply`; a recipient id ending **`0000`** fails with `recipient_unreachable` (24-hour window / blocked user) |
| **ads** `Spend` | `(account, ad, date)` hash | three campaigns per account, one ad each; daily spend ৳500–৳4,999, identical on every query |
| **brain** | local `Heuristic` | language by script + Banglish lexicon, BD phone extraction, keyword intents, templates grounded only in `facts`, hashed 384-dim embeddings, template Bengali voice script — no I/O |
| **payment** (ADR-0021) | **a person chooses**: the hosted page is the checkout app's TEST page `/pay/sim/<token>` with Approve / Decline / Cancel; one simulator instance per provider name mimics that provider's capabilities (`bkash`: execute-after-approval, unsigned hints; with `credentials.bkash.api_version = v2` its `BkashV2` view behaves like bKash's API v2 — an authorisation is held by the execute and taken by a later capture, in part and once, or voided, a payment never executed cannot be voided, BUG-0501; `sslcommerz`: hosted card page, BDT 10.00 to 500,000.00 only (below that the attempt fails at once), IPN as a hint then validation, refunds that stay pending until the reconcile job; `stripe`: recurring, Connect, payouts) | approve → captured (with a deterministic provider fee); decline → failed; cancel → cancelled; time passing → expired. Signed webhooks go to `POST /hooks/<owner>/simulator`. Stripe's customer portal is the same TEST page (kind `portal`, a signed single-segment token): nothing to choose, only the way back to the console, since plan changes, cancel and resume go through the port in place (BUG-0492, BUG-0440); after an hour the link says expired and still leads back, and an onboarding link expires after 5 minutes and then leads to the console for a new one (BUG-0999). Test-only drivers: `Dispute`, `ResolveDispute` (a lost amount is never counted in `AmountRefunded`, which is refunds only like Stripe's `amount_refunded`, BUG-0442), `Payout`, `Renew`, `CompleteOnboarding`, `FailWith`. Procedures: [`payments.md`](payments.md) §2 |

Overrides available to tests (never in production code): `SetHistory`, `SetStatus`, `SetOutcome`, `SetSpend`,
`FailWith(operation, err)`. Authoritative list: the doc comment on each `Simulator` type.

## 4. Using simulators

**Demo / manual testing (dev):** run core with the defaults ([`local-dev.md`](local-dev.md)). Create an order for a
customer whose phone ends in `9` and watch shield route it (bad courier history → advance fee), the wallet
simulator complete or fail the payment by payer digit, the call simulator confirm or decline by callee digit, and
the courier simulator return the parcel after 36 simulated hours.

**Time:** simulators use the injectable `clock.Clock`. In tests advance a fake clock instead of waiting; in a dev
session use the ops action that advances simulated time (if the module provides one) or wait.

**Inbound webhooks:** the channel simulator builds signed Meta-format payloads (`InboundWebhook`) ready to `POST` to
`/hooks/closer/...` or `/hooks/live/...`. Signature = `X-Hub-Signature-256: sha256=<hex HMAC-SHA256(body, app secret)>`.

```bash
# example: replay a captured/synthetic Meta payload against local core
BODY='{"object":"page","entry":[...]}'
SIG="sha256=$(printf '%s' "$BODY" | openssl dgst -sha256 -hmac "$APP_SECRET" -hex | sed 's/^.* //')"
curl -s -X POST localhost:8080/hooks/closer/messenger -H "X-Hub-Signature-256: $SIG" -d "$BODY"
```

**Unit/integration tests:** `p, _ := hub.Courier("steadfast", nil)`; `sim, _ := courier.AsSimulator(p)`; assert on recorded
calls, override outcomes, inject failures. Never assert against live providers in CI.

## 5. Going live for a tenant

Preconditions: production environment, `OWLETLY_ENV=prod` with real secrets, runtime role verified (BUG-0015), the
module's `live` adapter implemented and reviewed, the merchant's written consent, provider sandbox tests done.

1. **Sandbox first.** Configure the adapter's `BaseURL` to the provider sandbox for one internal tenant; run the
   full flow (booking, tracking, webhook, settlement) with real sandbox responses.
2. **Credentials** (§6) entered in the tenant's module settings by the merchant or a platform admin (audited, masked).
3. **Webhooks registered** at the provider, pointing at `https://<api-host>/hooks/<module>/<provider>`; secrets/verify
   tokens set; signature verification confirmed with a test delivery (`403` on a bad signature, `200` on a good one).
4. **Pilot tenant.** Enable for one tenant; watch metrics, dead letters, provider error rates, cost, for a full
   business day including an evening peak.
5. **Widen** by cohort; keep the rollback below ready.
6. **Document**: provider quirks and limits in `architecture/modules/<id>.md` §6; runbook updates here.

**Payments (kind `payment`) have their own go-live gates** (live flag, credential mode, `live_enabled`, a recorded sandbox run and the ADR-0021 counsel items): follow
[`payments.md`](payments.md) §5 and §9 instead of the generic steps above.

**Rollback:** set the tenant's provider setting back to its simulator or disable the module for that tenant
(`PUT /ops/v1/tenants/{id}/modules/{module}`); for a platform-wide problem use the module kill switch
([`kill-switch.md`](kill-switch.md)). Parcels, payments and calls already made at the provider remain; reconcile them.

## 6. Credentials

| Rule | Detail |
|---|---|
| Where | Tenant module settings, fields marked secret in the manifest's settings schema; the settings store encrypts at rest |
| Display | Always masked (`ikit.Mask`: bullets plus the last four characters). Reading the full value is impossible from ops |
| Logs | Never. `ikit.Config.Credentials` must not be logged; use `Config.Masked()` |
| Events and job payloads | Never contain credentials; they reference the tenant, and the handler loads settings |
| Rotation | Edit the setting (audited). Meta app secrets/tokens: follow the provider's rotation, keep the old secret valid until the new one is verified; JWT/link/pepper secrets rotate through their own procedures ([`../architecture/security.md`](../architecture/security.md) §7) |
| Compromise | Treat as an incident (SEV2): revoke at the provider, rotate, review audit and provider logs, notify the merchant |
| Dev | Use only simulators or provider sandboxes with test credentials; real credentials never go in `.env.example`, Git or the KB |

## 7. Provider notes

| Provider | Notes |
|---|---|
| **Meta (Messenger, Instagram, WhatsApp Cloud API)** | Official APIs only (ADR-0013). Verify every webhook with `X-Hub-Signature-256` (HMAC-SHA256 of the raw body with the app secret) in constant time; handle the `hub.challenge` GET handshake with the verify token; acknowledge fast (persist, ack, process later) — Meta disables endpoints that keep failing. 24-hour messaging window; WhatsApp needs approved templates outside it; **one** private reply per live comment. Page access tokens expire — surface `closer.channel_account.needs_attention` |
| **bKash / Nagad** | Tokenized checkout. Never trust the redirect: after a callback call the provider's execute/query API and accept only when status, amount, currency and merchant reference match; store the `trxID` with a unique constraint (D-057) |
| **SSLCommerz** (the dormant Bangladesh card contingency) | Hosted redirect only (never "Easy Checkout"). An IPN or browser return is a hint (`verify_sign` is an MD5 filter, no nonce): call the transaction query and the **Order Validation API** with the **merchant's own** credentials and accept only an exact `tran_id`, BDT and stored amount with a fresh `val_id` (D-588, D-589). Credentials ride in query strings: never log a URL. Research: [`integrations/sslcommerz.md`](../architecture/integrations/sslcommerz.md); procedure: [`payments.md`](payments.md) §3.2 |
| **Couriers (Steadfast, Pathao, RedX)** | Parcel creation must be idempotent per order (merchant reference). Customer-history endpoint availability and terms vary by courier and are to be confirmed contractually (E-ALG-16); telemetry is cached (`courier_history_cache_ttl_hours`) and lookups time out in about 2–2.5 s. Treat unsigned status webhooks as hints and pull-to-verify |
| **Telephony** | Generic HTTP gateway. Respect quiet hours (21:00–09:00 tenant time); results arrive by signed webhook; recordings (if any) are PII with retention rules |
| **Meta Marketing API** | Read-only spend import; respect rate limits; tokens are per ad account |
| **owletly-brain / LLM** | Not a tenant integration: `OWLETLY_BRAIN_URL`; if unreachable core falls back to the heuristic brain. Customer text reaches an external LLM only when the tenant allows it (D-058) |

**Writing or changing a live adapter** (compaction R2, [`compaction.md`](../architecture/compaction.md) §14): build its
calls with `ikit.NewRequest` (JSON, form or raw body, `Accept`, headers) and send them with `ikit.Do` (the transport
error as the client returns it: pass it through `ikit.RedactURL` when the URL carries a secret); map the answer to the
kind's errors in the adapter (`ikit.Outage` covers 5xx/429 and rejected credentials where a kind treats them alike).
Every live adapter's requests and outcomes are pinned byte for byte by the wire golden files: the hub's scenarios
(`internal/integrations/wire_*_test.go`, `testdata/wire/`) and every request the commerce contract tests send
(`commerce/wire_record_test.go`, `commerce/testdata/wire/`). A change that alters one header or body byte fails them;
regenerate only on purpose, with `-update-wire` on the package's tests.

## 8. Testing failure modes

Rehearse before go-live and in game days (each should leave the system consistent and visible in ops):

| Failure | How to simulate | Expected |
|---|---|---|
| Provider timeout / 5xx | `FailWith(op, ikit.Unavailable(...))` or a phone digit that returns `failed`/`expired` | job retries with backoff; order not stuck silently; alert after N attempts |
| Duplicate webhook | send the same signed payload twice | second is ignored (message id / `trxID` unique) |
| Bad signature | tamper one byte | `403`, nothing persisted, metric incremented |
| Webhook for an unknown tenant/page | send a payload for an unconfigured page id | `200` ack (so Meta does not retry forever), logged, nothing created |
| Out-of-order status | courier `delivered` before `picked_up` | state machine accepts the later state; earlier ones ignored |
| Unreachable recipient | channel recipient ending `0000` | `recipient_unreachable`; conversation flagged; no retry storm |

## 9. Troubleshooting

| Symptom | Cause | Fix |
|---|---|---|
| `422 integration_not_configured` | `live` mode with no adapter or missing credential key | add the credential in tenant settings; verify the adapter name |
| Real provider unexpectedly called from dev | impossible in `simulator` mode; if observed, the mode is `live` | stop; check `OWLETLY_INTEGRATIONS_MODE` in every process; treat as an incident if customers were contacted |
| Webhook returns `403` | wrong app secret / body modified by a proxy | verify against the **raw** body; check the secret for that tenant/app |
| Webhook returns `404` | module disabled for the tenant, or route not mounted | check tenant module enablement and the kill switch |
| Simulator results differ between runs | a test uses real time or random phone digits | use the fake clock and fixed digits |
| Provider disabled our webhook | too many failed deliveries | fix ingestion, re-subscribe in the provider dashboard, replay from persisted payloads |
