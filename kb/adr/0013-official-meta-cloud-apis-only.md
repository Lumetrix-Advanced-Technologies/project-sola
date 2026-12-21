---
status: "accepted"
date: 2026-11-17
decision-makers: ["Platform architect", "Closer lead"]
consulted: ["Live lead", "Security reviewer", "Founders"]
informed: ["All engineers", "Merchant success"]
tags: [integrations, meta, messaging, security, compliance]
---

# ADR-0013: Use only official Meta Cloud APIs (Messenger Platform, Instagram Messaging, WhatsApp Business Cloud API); verify every webhook with `X-Hub-Signature-256`

## Context and Problem Statement

owletly closer (AI sales agent, omnichannel inbox) and owletly live (comment-code parsing, private replies)
depend on Meta messaging. In Bangladesh many F-commerce tools use unofficial methods — WhatsApp Web
QR-linking, browser automation of Facebook pages, scraped comment feeds — which risk account bans,
break without notice and expose merchants' sessions. PRD v1 already prefers "Meta's official WhatsApp
Business API" to "eliminate account suspension risks". Webhooks are also an attack surface: anyone can
POST forged "messages" or "comments" to a public endpoint. Which Meta integration paths do we allow,
and how do we authenticate inbound traffic?

## Decision Drivers

* Merchant accounts must not be put at risk of suspension (business continuity is the product).
* Compliance with Meta platform terms and messaging policies (24-hour windows, templates, private-reply limits).
* Authenticity of inbound events: forged webhooks could create fake orders or exhaust stock locks.
* Long-term stability and support (versioned Graph API).

## Considered Options

* Official APIs only: Messenger Platform (Pages), Instagram Messaging API, WhatsApp Business **Cloud API**, Graph API comments/private replies; `X-Hub-Signature-256` HMAC verification on every webhook
* Allow unofficial WhatsApp Web / automation libraries as an option for small merchants
* Use a Business Solution Provider (BSP) aggregator exclusively (e.g. a third-party WhatsApp BSP)
* Official APIs but verification only by IP allow-listing / verify token

## Decision Outcome

Chosen option: **official Meta APIs only, with mandatory `X-Hub-Signature-256` verification**, because
it is the only path that protects merchant accounts, is supportable long-term, and lets us
cryptographically authenticate inbound events.

Rules:

1. Channels: `messenger` (Page messaging), `instagram` (Instagram messaging via the linked professional
   account), `whatsapp` (WhatsApp Business Platform **Cloud API**). Live comments via Graph API webhooks
   for the Page/live video; private replies through the Private Replies API.
2. **Every** `/hooks/closer/*` and `/hooks/live/*` POST is verified before parsing: compute
   `HMAC-SHA256(app_secret, raw_request_body)`, hex-encode, compare to the `sha256=` value of
   `X-Hub-Signature-256` with a **constant-time** comparison (`hmac.Equal`). Mismatch → `401`, metric
   `owletly_webhook_signature_failures_total{module,channel}`, nothing parsed. The raw body is read once
   (size-limited) before JSON decoding, because re-serialised JSON will not match.
3. Subscription handshake (`GET` with `hub.mode=subscribe`, `hub.verify_token`, `hub.challenge`) is
   answered only when the verify token matches the configured one (constant-time compare).
4. Webhook handlers acknowledge fast (HTTP 200 after verification and durable enqueue/inbox write);
   processing is asynchronous (outbox/jobs). Meta retries on non-2xx; events are de-duplicated by
   message/comment id.
5. Messaging-policy constraints are modelled explicitly in closer/live (e.g. the 24-hour customer
   service window; WhatsApp template messages outside it; one private reply per comment within Meta's
   time limit). Exact limits are checked against current Meta documentation by the owning team and kept
   as settings where Meta allows variation.
6. Unofficial automation is not supported, not even behind a flag.

### Consequences

* Good, because merchants' Pages/WABA numbers are not exposed to ban-inducing automation.
* Good, because forged webhooks are rejected before any business logic runs.
* Bad, because onboarding requires Meta app review, business verification and per-merchant WABA setup —
  slower than QR-linking; merchant success must guide merchants (documented in closer module doc).
* Bad, because WhatsApp conversation pricing applies to business-initiated messages; Pulse should
  account for it as a cost.
* Neutral, because Graph API versions must be bumped periodically (tracked as a recurring ops task).

### Confirmation

* closer/live tests: valid signature accepted; tampered body, wrong secret, missing header, wrong
  prefix (`sha1=`) rejected; comparison is constant-time (`hmac.Equal`, reviewed).
* Simulator (ADR-0012) signs its webhooks with the dev app secret so the verification path runs in every E2E test.
* Dependency/review rule: no unofficial WhatsApp/Facebook automation libraries in any `go.mod`,
  `pyproject.toml` or `package.json`.
* Ops metric/alert: signature failure rate > 1 % for 10 min → investigate (possible secret rotation or attack).

## Pros and Cons of the Options

### Official APIs only + signature verification

* Good, because safe for merchants, supportable, authenticated.
* Bad, because heavier onboarding and per-conversation costs on WhatsApp.

### Allow unofficial methods

* Good, because instant onboarding for tiny merchants.
* Bad, because bans, ToS violations, session-hijack risk, breaks without notice; reputational risk for Owletly.

### BSP aggregator only

* Good, because a partner handles WABA onboarding.
* Bad, because adds a middleman, cost and latency; Messenger/Instagram still need direct integration.
  (A BSP may later be added as an alternative WhatsApp adapter behind the same interface.)

### IP allow-listing / verify token only

* Bad, because Meta's egress IPs change and verify tokens only protect the subscription handshake,
  not individual deliveries.

## More Information

* Contract §8 (channel kind: `VerifySignature`, `ParseWebhook`, `Send`, `PrivateReply`), §13 (security bar).
* Security: `kb/architecture/security.md` §4. Decision log: D-014.
