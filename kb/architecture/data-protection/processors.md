# Processors and other recipients (as reachable from the code, 2026-12-23)

> Status: **living** · Owner: Owletly team · Not legal advice: whether a recipient is a "processor", a "sub-processor",
> an independent controller or a disclosure the APPs or the Bangladesh ordinance regulate is for counsel. This list
> records **who can receive personal data from Owletly, what, from where in the code, and whether it is switched on in
> the public beta**. Countries are as the providers publish them (access 2026-12-23, confidence `S` in the
> [legal folder's](../../legal/README.md) scale unless marked); re-check each before the
> [privacy policy draft](../../legal/drafts/privacy-policy.md) §5 and §7 are filled in. Accounts, custody and rotation:
> [accounts-and-secrets.md](../../runbooks/accounts-and-secrets.md).

Legend for *Beta*: **on** = part of the beta stack or on for every workspace; **per workspace** = only when a shop
connects it; **optional** = an operator adds a key; **off** = researched or adapted, no live credentials
([connect.md](../modules/connect.md) gates F-1 to F-6); **research** = never sees production data.

## 1. Infrastructure Lumetrix runs Owletly on

| Recipient | Role | Personal data it receives | Where (as published) | Reached from | Beta | Terms on record |
|---|---|---|---|---|---|---|
| **OVHcloud** (VPS, Singapore) | hosting: the one-server production stack of ADR-0026 (Caddy, core, brain, Postgres, Redis, NATS, the mail server, monitoring, backups) | everything Owletly stores, encrypted at rest only where the application encrypts it (sealed credentials, backups); OVH as the host has physical access to the disks | Singapore datacentre (SGP); OVH SAS, France (D-1688) | `deploy/prod/compose.yml`; [deploy.md](../../runbooks/deploy.md) | on | OVH's terms of service and data processing agreement (to be filed by the founders: accounts runbook A5) |
| **Backblaze B2** (or Cloudflare R2) | off-site copy of the encrypted restic backups and the pgBackRest point-in-time repository | the whole database and the files, **encrypted client-side** (`RESTIC_PASSWORD`, pgBackRest cipher): the provider holds ciphertext only | United States (the example endpoint `s3.us-west-004.backblazeb2.com`); R2: Cloudflare, region `auto` | `deploy/prod/backup/backup.sh`, `pitr.sh`; `OWLETLY_BACKUP_REMOTE_REPO`, `OWLETLY_PITR_S3_*` | on | Backblaze terms + DPA (A10) |
| **Healthchecks.io** | outside dead-man's switch: receives a ping a minute from the server | none (a ping URL and the server's public address) | SIA Monkey See Monkey Do, Latvia (EU) | `deploy/prod/monitoring/heartbeat.sh`, `OWLETLY_HEARTBEAT_URL` | on | free plan terms (A6) |
| **Telegram** (bot API) | alert delivery from Alertmanager and Healthchecks.io to the custodians' private group | alert text: metric names, module and workspace ids, counts, hostnames; **no names, phones or addresses** by design of the rules (`deploy/prod/monitoring/vmalert/rules/owletly.yml`) | Telegram FZ-LLC, Dubai; servers distributed | `compose.yml` `alertmanager` `OWLETLY_ALERT_TELEGRAM_*` | on | Telegram bot terms (A11) |
| **Spaceship** (registrar and DNS host of owletly.com, D-1127; `dns.sh` can also emit a zone file for Cloudflare or another host) | the domain and its records | none (DNS records; the resolver sees visitors' queries under the host's own policy) | United States | `deploy/prod/dns.sh` | on | — |
| **Vercel** | hosts the static owletly.com site and the shareable demo (recorded answers, no server) | no Owletly customer data: static builds only; Vercel collects its own visitor logs (ip, user agent) under its policy | United States | [web-hosting.md §3.2](../../runbooks/web-hosting.md), [demo.md](../../runbooks/demo.md) | on (site, demo) | Vercel terms (A25) |
| **Hugging Face** | open-weight model files for the self-hosted model; a private organisation for Owletly's own weights later | none (downloads) | United States | `deploy/ai/`, [ai-models.md](../../runbooks/ai-models.md) | research | — |

## 2. Owletly's own communications

| Recipient | Role | Personal data it receives | Where | Reached from | Beta | Terms |
|---|---|---|---|---|---|---|
| Owletly's **own mail server** (on the core VPS) | sends the account mail (invitations, verification, password reset, closure confirmations, export-ready notices, alerts) and receives privacy@, support@, bounces | merchant users' email addresses and the message bodies | Singapore (the VPS) | notify (`internal/integrations/messaging/smtp.go`, `OWLETLY_SMTP_URL`); the bounce mailbox (`pop3.go`) | on | — (first party) |
| **SMS aggregators**: SSL Wireless, Alpha SMS (Bangladesh, BTRC-listed A2P); **Twilio** (Australia and default); the alpha's **Android phone** route | one-time codes and account SMS to merchant users | the recipient phone number and the message text | Bangladesh (SSL Wireless, Alpha SMS); United States (Twilio); the team's own device (Android) | notify setting `sms_routes` (`internal/modules/notify/settings.go`: `BD: sslwireless, alphasms, android`; `AU, default: twilio`); adapters `internal/integrations/messaging/sms_providers.go` | Android: alpha only (D-1126, the team's and testers' own numbers); aggregators: **off** until the contract and the masking sender id are in place (accounts runbook §4.12); Twilio: off until the ACMA sender id | the aggregator's contract and LOA; Twilio terms |
| **Telephony gateway** (SIP / HTTP, a licensed Bangladeshi provider) | shield's voice confirmation calls | the shopper's phone number, the call script (order, amount), DTMF and transcript back | Bangladesh | `internal/integrations/telephony/gateway.go`; shield `voice_calls` | off (simulator only) | — |

## 3. Platforms and providers a shop connects (at the shop's direction)

| Recipient | Role | Personal data exchanged | Where (as published) | Reached from | Beta | Terms |
|---|---|---|---|---|---|---|
| **Meta** (Facebook Pages, Instagram, WhatsApp Business, Meta catalog, Marketing API, Conversions API) | the shop's chat channels (closer), live sessions (live), ads insights (pulse), catalog (connect) | inbound: the shopper's platform id (PSID / IGSID / wa_id), name, message text, comments; the connecting person's Facebook id, name and tokens; outbound: the shop's replies, catalog items, **Conversions API events with the shopper's contact details hashed (SHA-256) at send time, only when the shop switches CAPI on and only for orders from Meta** | United States; Meta Platforms Ireland for European operations | `internal/integrations/channel/`, `ads/`, `commerce/meta_catalog.go`; closer, live, pulse, connect | per workspace (gate F-2: the Meta app review) | Meta Platform Terms, Developer Policies; data deletion callback ([meta.md §12.1](../integrations/meta.md)) |
| **Stripe** | Flow A: Owletly's own subscriptions for merchants outside Bangladesh (billing); Flow B: a merchant's own Stripe account for online payments (payments, Stripe Connect) | the payer's card data goes to Stripe-hosted pages only (PCI SAQ A, ADR-0021); Owletly sends the shop's legal name, address and tax id for the invoice, the payer's prefill (name, email) at payment time and receives provider ids, brand, last four and expiry | United States (Stripe, Inc.); Stripe Payments Australia for AU merchants | `internal/integrations/payment/stripe*.go`; billing, payments | per workspace / Lumetrix's account (Stripe is not available to Bangladeshi entities: D-1675, the sole owner is Lumetrix) | Stripe Services Agreement, DPA |
| **bKash** | wallet payments (shoppers to the shop, Flow B; Owletly's own invoices in Bangladesh) | the payer's wallet number as bKash returns it (`trxID`, payer reference); the amount | Bangladesh | `internal/integrations/wallet/bkash*.go`, `payment/bkash.go`, `sns.go` (IPN) | per workspace, when the merchant account exists; **live keys gated** (sandbox-run gate, payments.md) | bKash merchant agreement |
| **Nagad** | wallet payments (Flow B; Owletly's own invoices) | as bKash | Bangladesh | `wallet/nagad.go`, `payment/nagad.go` | per workspace; gated | Nagad merchant agreement |
| **SSLCommerz** | card gateway on the merchant's own store (the Bangladesh card contingency, dormant) | payer details for the hosted page (name, email, phone, address: the gateway requires them); provider ids back | Bangladesh | `payment/sslcommerz.go` | off (contingency) | — |
| **Couriers**: Steadfast, Pathao, RedX | delivery of the shop's parcels (shield's dispatch) | the consignee's name, phone, address, COD amount; delivery events and the courier's customer history per phone back | Bangladesh | `internal/integrations/courier/` | per workspace (the merchant's own courier account) | the merchant's courier agreement |
| **Shopify** | a connected shop (orders, products, payouts) | buyer names, contacts, addresses on imported orders; Owletly answers Shopify's `customers/redact`, `shop/redact`, `customers/data_request` ([connect.md §8](../modules/connect.md)) | Canada | `commerce/shopify*.go` | off (gate F-1) | Shopify API terms, Partner agreement |
| **WooCommerce** (the shop's own site) | a connected shop | buyer data on imported orders; outbound stock and listings | wherever the shop is hosted | `commerce/woocommerce.go` (SSRF guard) | per workspace | the shop's own |
| **Daraz** | marketplace (BD, PK, LK, NP) | buyer data on imported orders (COD collected by Daraz) | Singapore (regional operator) and Bangladesh | `commerce/daraz.go` | off (gate F-4) | Daraz Open Platform terms |
| **Amazon** (SP-API) | marketplace | buyer PII only with the PII role **and only while the 30-day retention is in force** (R15; `commerce.AmazonPIIRetentionDays`) | United States | `commerce/amazon*.go`, connect `retention.go` | off (gate F-3) | SP-API Data Protection Policy |
| **Google Merchant Center** | listings and local inventory | product data only | United States | `commerce/google.go` | off (gate F-5) | — |
| **Whop** | memberships and payments as orders | buyer identity on memberships | United States | `commerce/whop.go` | off (gate F-6) | — |
| **AliExpress** | dropshipping supplier orders (Owletly never pays) | the consignee's name, phone and address to the supplier | China; Singapore | `commerce/aliexpress.go` | off | — |
| A merchant's **outbound webhook endpoints** and **MCP clients** (the open platform) | the merchant's own systems and AI assistants | the allow-listed event fields the merchant subscribes to; MCP tool results scoped by API-key scopes | the merchant's choice | connect `webhook_endpoints`, `/mcp` ([open-platform.md](../open-platform.md)) | per workspace | the merchant is the controller of what it pulls |

## 4. AI providers (D-058: masked text only; training-tier backends never see live data)

| Recipient | Role | Personal data it receives | Where | Reached from | Beta | Data terms (ai-models.md §7) |
|---|---|---|---|---|---|---|
| The **self-hosted model** (llama.cpp / Ollama / vLLM beside the brain) | the first link of the chain | the masked facts and message (`reply.mask_personal_data`: `[CUSTOMER_NAME]`, `[PHONE_A]`, `[ADDRESS_A]`) | the core VPS | `deploy/ai/`, `OWLETLY_BRAIN_SELFHOSTED_*` | on (CPU, small model) | first party |
| **Groq** | API fallback | masked text only | United States | `OWLETLY_BRAIN_GROQ_API_KEY` | optional | no training on inputs; zero-retention option → `no_training` |
| **Google Gemini** | API fallback | masked text only | United States | `OWLETLY_BRAIN_GEMINI_API_KEY` | optional (paid tier only) | free tier trains → `may_train` (refused for live data); paid tier `no_training` |
| **OpenRouter** | API fallback (free models: synthetic only) | masked text only | United States (routes to others) | `OWLETLY_BRAIN_OPENROUTER_API_KEY` | optional | default routing `may_train`; with the no-training provider filter `no_training` |
| **DeepSeek** | API fallback | **no personal data** (`may_train`, stored in the PRC: never for platform data) | China | `OWLETLY_BRAIN_DEEPSEEK_API_KEY` | optional, synthetic only | inputs may train |
| **Anthropic** (Claude) | the last link of the default chain | masked text only | United States | `OWLETLY_BRAIN_LLM_*` | optional (paid, spend cap) | commercial terms: no training → `no_training` |

The brain refuses to start in `OWLETLY_ENV=prod` with a `may_train` backend unless `OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN=true`
is set, and even then such a backend never receives a request marked live (`X-Owletly-Data: live`) or the listing
writer's platform data (purpose `listing`, D-746): [security.md §8.3](../security.md#83-data-sent-to-the-llm-provider-d-058),
[alpha.md §10](../../runbooks/alpha.md) live gate `brain.no_training_backends`.

## 5. People

| Recipient | Role | What they see | Control |
|---|---|---|---|
| Owletly operators (the ops console) | support, billing, incidents, privacy requests | workspace and user ids, module health, the privacy requests' rows (never an export link); a workspace's data only with a recorded reason, audited (security.md §3.5, two-person rule for dangerous actions) | RBAC, audit, two-step sign-in |
| A Bangladeshi **operations partner or collection agent**, if ever engaged | support, onboarding, collection on Lumetrix's behalf (D-1675: never the owner, never in the product) | what the work needs, through the same ops console and audit | the same; a contract before any access |

## 6. Keeping this file true

Add a row when an adapter, a compose service or an environment variable that reaches a third party is added; move a
row's *Beta* column when a gate opens (connect.md F-1..F-6, payments' sandbox-run gate, the Meta app review); record
the terms the founders file in the accounts runbook. The policy draft's §5.2 and §7.2 are filled from this table.
