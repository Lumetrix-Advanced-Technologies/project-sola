# Runbook — Accounts, credentials and secrets (alpha and public launch)

> Status: **Living** · Owner: the founders (Lumetrix) with Platform · Created 2026-12-07 · Inputs: the founders' answers of
> 2026-12-07 to the 101-question questionnaire ("Owletly — decisions before the alpha") · Reviewed 2026-12-08 (stale rows S7, S15, S20, G4, G8; image signatures) · [ADR-0026](../adr/0026-alpha-on-production-and-sovereign-stack.md) (alpha on the production deployment, sovereign stack), [`security.md`](../architecture/security.md) §7,
> [`connect.md`](connect.md) §10-§11, [`payments.md`](payments.md) §4-§6, [`web-hosting.md`](web-hosting.md), the integration research in
> [`../architecture/integrations/`](../architecture/integrations/README.md), `services/core/internal/platform/config/config.go`, `.env.example`,
> `services/brain/.env.example`.

**Never write a secret value in this file, in Git, in a ticket or in chat.** This runbook lists *which* accounts and secrets exist, *who*
holds them, *where* they live and *how* they rotate. Values live only in the places named in §1.2. Update a row's **Status** when it
changes (have / to open / blocked by …) and add the date.

Contents: 0 This week (checklist) · 1 How to read this (custody, conventions, what "alpha" means here) · 2 Accounts to open now for the
alpha · 3 Secrets Owletly generates itself · 4 Public launch, by platform · 5 Rotation calendar · 6 Conflicts and honest flags ·
7 Code gaps that touch secrets · 8 Sources

---

## 0. This week — what Lumetrix opens (one screen)

Do these in order; each is a founder / custodian action, none needs engineering first. Turn on two-step login (an authenticator app or a
hardware key, never SMS) on **every** account the moment it exists, add the second custodian, and record the account in Bitwarden (§1.2).

- [ ] **Name the second custodian (C2)** (A-16) and open the **Bitwarden** organisation "Owletly ops" (free 2-person organisation).
- [ ] **Register "Owletly" as a business name of Lumetrix** with ASIC (≈ A$47 for 1 year / ≈ A$108 for 3 years, online, same day) — NEW-4. Meta
      Business Verification, the legal pages, invoices and the Australian SMS sender ID all need the name tied to Lumetrix's ABN.
- [ ] **owletly.com** is registered at **Spaceship** (D-1127, 2026-12-11): make sure the Spaceship account is **Lumetrix's** (role
      email, two-step login, C2 added), transfer lock and auto-renew on. Its **DNS stays at Spaceship** (`deploy/prod/dns.sh` prints
      every record for its panel, deploy.md §1.5); Cloudflare DNS is an optional later move. The ops and console sign-in gate (A-13)
      is self-hosted by default (ADR-0026 §3, alpha-plan T11); Cloudflare Access is the fallback only if the founders prefer a hosted gate.
- [ ] **Hosting** (NEW-14, Q-3, [ADR-0026](../adr/0026-alpha-on-production-and-sovereign-stack.md) §2; D-1122 cost-friendly): open an
      **OVHcloud** account (Lumetrix card) and order the Singapore **core** VPS **VPS-2** (4 vCores, 8 GB, 75 GB NVMe, ≈ S$11/month ex
      GST; the `small` server profile; VPS-4 with 24 GB, ≈ S$30, is the upgrade path once measured need appears); set its reverse DNS
      (PTR) to `mail.owletly.com`. **No second VPS**: the outside heartbeat is **Healthchecks.io**'s free plan (row A6) and the off-site
      backup copy goes to the bucket (A10). Why OVH for the core: port 25 is not blocked preventively (self-hosted email, P2-12); see §2
      row A5 for the comparison. Then the guided installer: `git clone <repository> /opt/owletly && /opt/owletly/deploy/prod/setup.sh`
      (deploy.md §1.4).
- [ ] **SSH keys**: each custodian creates an ed25519 key (ideally on a hardware key); the installer asks for the **public** halves.
- [x] **GitHub**: the repository is in the organisation `Lumetrix-Advanced-Technologies` (transferred from `SHINO-01/project-sola` on 2026-12-27; still to do: require two-step login for its members)
      into it (NEW-1, P1-16: Lumetrix owns the software). Engineering does not commit or push for this; the owner transfers it in GitHub.
- [ ] **Backups**: open **Backblaze B2** (first 10 GB free, then ≈ US$6.95/TB/month) or **Cloudflare R2** (10 GB free); one private bucket.
- [ ] **Alerts**: create a **Telegram bot** with @BotFather (free) and a private alerts group with both custodians.
- [ ] **Mailboxes** on the core VPS's mail server: `privacy@` (P1-19), `support@`, `postmaster@`, `abuse@`, `alerts@`, `no-reply@` owletly.com.
- [ ] **Meta** (F-2 "start now", NEW-1): a **Business portfolio** in Lumetrix's legal name, start **Business Verification**, create the
      production **Owletly** app (Business type, development mode) **and** a separate test app for the staging set (§1.4).
- [ ] **Shopify Partner** account + one **development store**; a **WooCommerce test shop** (Q-2, F-1, NEW-3).
- [ ] **Stripe** (Lumetrix): confirm the account, take **test-mode** keys only, set up Connect's platform profile in test mode (Q-2).
- [ ] **bKash / Nagad**: send the P1-14 letter (Lumetrix leads, asks for developer support and **sandbox credentials**) — but read §6 C2
      first: bKash and Nagad issue merchant accounts to Bangladeshi registrants only and Lumetrix is the sole holder (D-1675), so the wallets wait for a
      licensed collection agent or for direct onboarding of Lumetrix (D-1694).
- [ ] Engineering then generates the internal secrets of §3 **on the server** (never on a laptop) and the custodians escrow the root keys.

Not this week: Daraz, Amazon, Google, Whop, AliExpress, SMS, telephony, OV certificate, live payment keys (§4).

---

## 1. How to read this

### 1.1 What "alpha" means for accounts (A-01 option 2)

The founders chose to run the alpha **on the future production system and switch to live later** (A-01 option 2). For secrets this means:

- There is **one** internet-facing deployment: `OWLETLY_ENV=prod` with `OWLETLY_INTEGRATIONS_MODE=simulator` on the production addresses
  (`app.`, `api.`, `ops.`, `pay.owletly.com`, NEW-2) — the **simulator epoch** of [ADR-0026](../adr/0026-alpha-on-production-and-sovereign-stack.md).
  The §3 secrets of the alpha are guarded **exactly like production secrets** (same hosts, same custodians, same storage — this answers
  the part of Q-5 that cannot wait), but they are an **alpha set**: graduation to live generates a completely new set on the same hosts
  and destroys the alpha set (ADR-0026 §1, step 4).
- In simulator mode the server never calls a real provider (D-026, ADR-0012), so the alpha server needs **no** platform or payment
  credential. Real **test** credentials are used only on the separate **staging set** (§1.4).
- Column **Alpha** below: **Yes** = needed by the alpha server; **Lab** = open now for sandbox runs on the staging set, never loaded on
  the alpha server; **No** = public launch (or later).
- Graduation (ADR-0026 §1): fresh data plane, every core secret new, live credentials loaded, flags opened per platform after each
  platform's gate. Production mode runs only on the runtime database role of BUG-0015's fix (built 2026-12-07: owletly-core
  refuses to start otherwise, [alpha](alpha.md) §3); the epoch marker of ADR-0026 is still to build, see §7 G8.

### 1.2 Custody (A-16) and where values live

| Code | Who | Holds |
|---|---|---|
| **C1** | The founder (Lumetrix) | every account's owner login and recovery codes; every secret |
| **C2** | The second custodian named under A-16 (**name to be recorded here**) | the same, as backup; second person for the two-person rule (security.md §3.5) |
| ~~BD~~ | — | *Removed 2026-12-22 (D-1675): Lumetrix is Owletly's sole owner, seller of record and invoice issuer in every market; patiHash holds nothing. If a wallet provider ever requires a Bangladesh-registered holder for a bKash / Nagad merchant account, that entity acts only as a licensed collection agent on Lumetrix's behalf (§6 C2) and never appears in the product; its signatory is not a custodian — C1 and C2 hold every credential* |

Where values live (nowhere else):

1. **Bitwarden organisation "Owletly ops"** (both custodians, two-step login on): every account login, recovery code and secret, in
   collections `accounts`, `server-prod`, `platform-apps`, `payments`, `lab`, `recovery`.
2. **The server's environment files**: `/etc/owletly/core.env` and `/etc/owletly/brain.env` (owner root, mode 0600, read by the
   containers through `env_file`; never baked into an image, never in Git).
3. **Owletly's own credentials at external providers live in the server's `core.env` too** (D-1676, 2026-12-22): every
   platform-level credential — Meta app, Stripe, Owletly's own bKash / Nagad, SSLCommerz contingency store, Owletly's app at each
   commerce platform, SMS aggregators, SIP trunk — as `OWLETLY_<PROVIDER>_<FIELD>` (the full list with comments:
   `deploy/prod/.env.example` §5.7, each block with its account row and the lab-vs-live note; `gen-secrets.sh --check` validates it —
   whole blocks, the Stripe prefixes, the Nagad keys parsed as the adapter will parse them (the base64 of each key's DER on one line, §4.9) — and in live mode warns per provider left unset, which
   simply stays off). owletly-core reads them once at start and never stores
   them; ops shows presence only (`GET /ops/v1/credentials`, System page). Nothing platform-level is typed into the ops
   console or stored in the database any more (CRED-2, 2026-12-22): the pre-D-1676 paths (`connect.set_app_credentials` with
   `OWLETLY_CONNECT_*` names, the sealed global `stripe.*` of payments, closer / live / pulse `meta_*` settings) were removed, their
   stored values cleared by forward-only migrations, and the schemas refuse the old keys. **Only merchants' own credentials** (store tokens, their bKash / Nagad / SSLCommerz, Stripe Connect accounts) stay in the vault,
   per workspace (D-745).
4. **Offline escrow** for the root keys only (`OWLETLY_VAULT_KEY`, `OWLETLY_PII_PEPPER`, the backup encryption key, the Bitwarden and
   registrar recovery codes): two sealed paper or encrypted-USB copies, one with each custodian. Losing the vault key or the pepper makes
   saved platform logins and the fraud network unrecoverable, **even from backups** (A-16 recommendation); losing the backup key makes
   the backups useless. Never store these keys in the same place as the backups.

### 1.3 Columns

Name · Type (account / client id / API key / secret / certificate / internal secret) · Alpha (Yes / Lab / No) · Holder (always Lumetrix, D-1675; a row
says where a provider insists on a Bangladeshi registrant, which a licensed collection agent on Lumetrix's behalf would satisfy) · Get it at · Lives in Owletly · Custodians · Rotation · Cost (December 2026, estimates, check at purchase) ·
Lead time · Status.

### 1.4 The staging set (sandbox runs)

The live gate of [`payments.md`](payments.md) §9 and each platform's go-live checklist need runs with **real test credentials**
(`OWLETLY_INTEGRATIONS_MODE=live` with sandbox / test-mode keys). Those must never run on the alpha server. They run on the
**disposable staging set** that ADR-0026 §1 keeps (`app.staging.owletly.com` and siblings, NEW-2): a small hourly-billed VPS created
for a run and destroyed after it, with **its own** database and **its own** §3 secrets, `OWLETLY_ENV=prod` (no dev exceptions, D-954) —
in `live` mode with test credentials for sandbox runs, in `simulator` mode for e2e and demos. If no VPS is wanted for a run, a team
machine behind a Cloudflare named tunnel on the same staging names does the job (free). Every platform gets a separate **test app** for
staging, so production app secrets never leave the production server. "Lab" in the tables below means this staging set. Built
2026-12-22 as `deploy/prod/staging.sh` ([deploy runbook §7.3](deploy.md#73-the-staging-set-deployprodstagingsh)): owletly-core and
`gen-secrets.sh --check` know the set by its staging domain and accept the test credentials there that a live server refuses — and
refuse a live Stripe key there, the one live credential they can recognise.

---

## 2. Accounts to open now for the alpha

| # | Name | Type | Alpha | Holder | Get it at | Lives in Owletly | Custodians | Rotation | Cost | Lead time | Status |
|---|---|---|---|---|---|---|---|---|---|---|---|
| A1 | "Owletly" business name on Lumetrix's ABN (NEW-4) | registration | Yes | Lumetrix | [ASIC business names](https://www.asic.gov.au/for-business-and-companies/business-names/register-a-business-name/how-to-register-a-business-name-with-asic/) | legal pages, invoice footer, Meta verification | C1 | renew 1 or 3 yearly | ≈ A$47 / 1 yr, ≈ A$108 / 3 yrs | same day | to open |
| A2 | Lumetrix ABN / GST registration | registration | Yes | Lumetrix | — | Stripe, Meta, ACMA, invoices | C1 | — | — | — | have (P1-01) |
| A3 | Domain registrar account holding owletly.com: **Spaceship** (D-1127) | account | Yes | Lumetrix | [spaceship.com](https://www.spaceship.com) | DNS (Advanced DNS → Custom records; `deploy/prod/dns.sh` prints every row, deploy.md §1.5); an API key with `dnsrecords:write` only if records are ever pushed by API (not needed) | C1 + C2 | password yearly; lock + auto-renew on | ≈ US$10-15/yr | — | have (registered at Spaceship, 2026-12-11); confirm the account is Lumetrix's and C2 is added |
| A4 | Cloudflare account: **optional later** — owletly.com's DNS stays at Spaceship for the alpha (D-1127; moving it: deploy.md §1.5); named tunnel for the lab; Zero Trust **Access** for `ops.owletly.com` only if the founders choose the hosted gate over the self-hosted default (ADR-0026 §3, C13); R2 if chosen for backups (A10) | account + API token (only if DNS-01 is used) | Lab / later | Lumetrix | [dash.cloudflare.com](https://dash.cloudflare.com) | lab tunnel token; later DNS, ops gate | C1 + C2 | API token 90 days | free (Access free up to 50 users) | 1 day | not needed for the alpha (2026-12-11) |
| A5 | VPS provider account + **core** VPS, Singapore | account | Yes | Lumetrix | [OVHcloud VPS Singapore](https://www.ovhcloud.com/en-sg/vps/vps-singapore/) | runs Caddy, the 3 apps, core, brain, Postgres, Redis, NATS, the mail server, the alpha's SMS tunnel and, when it fits, the local model server (ADR-0026 §2) | C1 + C2 | — | **VPS-2** (4 vCores, 8 GB, 75 GB) ≈ S$10.88/month ex GST, the `small` profile (D-1122, deploy.md §4); VPS-4 (8 vCores, 24 GB, 200 GB) ≈ S$30 as the upgrade path | minutes | to open |
| A6 | **Outside heartbeat**: a **Healthchecks.io** account (free Hobbyist plan: 20 checks, email and Telegram alerts) with one check, period 1 minute, grace 3 minutes; optionally an **UptimeRobot** free keyword monitor on `https://api.owletly.com/healthz`. Replaces the watch VPS (D-1122); the watch VPS at another provider (≈ €5/month, `deploy/watch/compose.yml`) stays an option | account + ping URL (a capability URL: treat as a secret) | Yes | Lumetrix (role address) | [healthchecks.io](https://healthchecks.io), [uptimerobot.com](https://uptimerobot.com) | `OWLETLY_HEARTBEAT_URL` in `deploy/prod/.env` (`deploy/prod/setup.sh watch`; deploy.md §3.6) | C1 + C2 | ping URL on exposure (regenerate it in the check's settings) | free | minutes | to open |
| A7 | SSH keys: one ed25519 per custodian; root login and passwords off | secret (private keys stay with each person) | Yes | each custodian | `ssh-keygen -t ed25519` (or `-t ed25519-sk` on a hardware key) | `~/.ssh/authorized_keys` on both servers | C1, C2 | on device loss; yearly review | free | minutes | to create |
| A8 | Bitwarden organisation "Owletly ops" | account | Yes | Lumetrix | [bitwarden.com](https://bitwarden.com) (free 2-person organisation) | — | C1 + C2 | master passwords never shared | free | minutes | to open |
| A9 | GitHub organisation (Lumetrix) + repository transfer | account | Yes | Lumetrix | [github.com/organizations/new](https://github.com/organizations/new) | source, Actions, container registry | C1 + C2 | — | free tier | minutes | done 2026-12-27: `Lumetrix-Advanced-Technologies/project-sola` (free plan: 2,000 Actions minutes a month for private repositories; branch rules need Team) |
| A10 | Object storage for encrypted off-site backups (one private bucket) | account + S3 key pair | Yes | Lumetrix | [Backblaze B2](https://www.backblaze.com/cloud-storage/pricing) or [Cloudflare R2](https://developers.cloudflare.com/r2/pricing/) | backup job env on the core VPS (`AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `RESTIC_REPOSITORY`) | C1 + C2 | key 180 days | ≤ 10 GB free; B2 ≈ US$6.95/TB/month; R2 US$0.015/GB-month | minutes | to open |
| A11 | Telegram bot + private alerts group | API key (bot token) + chat id | Yes | Lumetrix | [@BotFather](https://core.telegram.org/bots#how-do-i-create-a-bot) | the core's Alertmanager (`OWLETLY_ALERT_TELEGRAM_*`, asked by the installer) and Healthchecks.io's Telegram integration (A6) | C1 + C2 | on exposure | free | minutes | to open |
| A12 | Mailboxes `privacy@` (P1-19), `support@`, `postmaster@`, `abuse@`, `alerts@`, `no-reply@` | account (mailbox passwords) | Yes | Lumetrix | own mail server on the core VPS (§4.11) | — | C1 + C2 | 180 days | in A5 | days (PTR, DNS, warm-up) | to set up |
| A13 | Meta **Business portfolio** (Lumetrix) + **Business Verification** (F-2) | account | Lab (start now: longest lead) | Lumetrix | [business.facebook.com](https://business.facebook.com) | — | C1 + C2 (both admins) | — | free | 2-5 business days, up to 2-4 weeks | to open |
| A14 | Meta developer account; **production Owletly app** (Business type, development mode) + **test app** for the lab; WhatsApp test number | account | Lab | Lumetrix | [developers.facebook.com/apps](https://developers.facebook.com/apps) | §4.1 | C1 + C2 | — | free | minutes (review later) | to open |
| A15 | Shopify **Partner** account + **development store** (F-1) | account | Lab | Lumetrix | [shopify.com/partners](https://www.shopify.com/partners) | §4.2 | C1 + C2 | — | free | minutes | to open |
| A16 | WooCommerce **test shop** (WordPress + WooCommerce over https on the lab) | account | Lab | Lumetrix | [woocommerce.com](https://woocommerce.com) (free plugin) | §4.3 | C1 + C2 | — | free (lab hosting only) | hours | to set up |
| A17 | Stripe account (Lumetrix): **test mode** keys, Connect platform profile "SaaS, Stripe handles pricing" (payments.md §4) | account | Lab | Lumetrix | [dashboard.stripe.com](https://dashboard.stripe.com) | §4.9 | C1 + C2 | — | free; fees per transaction | minutes | have (account) — confirm test keys |
| A18 | bKash **sandbox** credentials for tokenized checkout — v1.2.0-beta **and v2** (v2 also with IPN provisioning and its SNS topic ARN; §4.9.1) | API key + secret | Lab | issued by bKash (sandbox) | bKash developer support (bKash has replied, Q-2) | lab only: payments tenant settings / billing global settings | C1 + C2 | — | free | 1-3 weeks | to request (P1-14 letter); v2 run: §4.9.1 |
| A19 | Nagad **sandbox** credentials | merchant id + key pair | Lab | issued by Nagad | Nagad account manager (sandbox number registration) | lab only | C1 + C2 | — | free | weeks | to request |
| A20 | Courier **sandboxes** for testing merchants' own couriers (Q-1: Owletly needs no courier account of its own) | API key | Lab | test accounts | [Pathao sandbox](https://courier-api-sandbox.pathao.com) (in code), RedX sandbox, Steadfast (no public sandbox known — ask) | lab: shield tenant settings `couriers.*` | C1 + C2 | — | free | days | to request |
| A21 | AI: **none required** for the alpha (owletly-brain runs offline: rules, templates, hash embeddings) | — | Yes (nothing to open) | — | — | — | — | — | free | — | done |
| A22 | Hugging Face account (open-weight models for A-11's self-served model research) | account (+ read token) | No (research) | Lumetrix | [huggingface.co](https://huggingface.co) | research machines only | C1 + C2 | token 180 days | free | minutes | optional |
| A24 | **The alpha's SMS phone** (D-1126): an Android phone the team owns, its own SIM with an SMS bundle, "SMS Gateway for Android" and WireGuard; **alpha only** (CF-10, C5): the team's and testers' own verified numbers, never shoppers | device + SIM + secrets (the gateway's user name, password and webhook signing key; the tunnel's WireGuard keys) | Yes (team phase) | Lumetrix (device and SIM bought by the team) | any phone shop; the apps from Google Play | `OWLETLY_SMS_ANDROID_*` in `deploy/prod/.env`; the WireGuard keys in the `sms_data` volume (`deploy/prod/setup.sh sms-phone`, email-and-sms.md §5) | C1 + C2 | the gateway password and signing key 90 days; removed before graduation (`setup.sh sms-phone --remove`) | a basic phone and a prepaid SIM | a day | to buy when the team wants real SMS |
| A25 | **Vercel** account for the owletly.com site and the demo (static builds only, no secret or customer data; [web-hosting §3.2](web-hosting.md#32-vercel)) | account | No (site and demo) | Lumetrix | [vercel.com](https://vercel.com) | nothing in Owletly; two projects read the GitHub repository (A9: reconnect them after its transfer) and serve `owletly.com`, `www.` and `demo.` | C1 + C2 | — | check the plan: Hobby is for non-commercial use | minutes | to open (2026-12-21) |
| A23 | Bangladeshi registrations of a **licensed collection agent**, if one is ever engaged: trade licence, BIN / VAT registration, e-TIN, a Bangladeshi bank account (not secrets, but bKash, Nagad, the SMS aggregator and the IPTSP need a local registrant; the Mushak-6.3 names Lumetrix as the issuer and carries the agent's BIN) | registration | No (public launch) | the collection agent on Lumetrix's behalf (D-1675; never a holder, issuer or name in the product) | the city corporation (trade licence), NBR (BIN) | billing global settings (the agent's BIN on the Mushak-6.3 line; the issuer line stays Lumetrix's legal name and ABN) | C1 + C2 | renew the trade licence yearly | fees per authority | weeks | blocked by §6 C2 (no agent exists; D-1694) |

**Why OVH for the core VPS (A5).** Self-hosted email (P2-12) needs outbound port 25. Vultr blocks it on every new instance and unblocks
case by case ([Vultr](https://docs.vultr.com/support/products/compute/instances/why-is-smtp-blocked)); DigitalOcean blocks 25/465/587
and considers a request only after 60 days ([DigitalOcean](https://www.digitalocean.com/community/questions/why-is-digitalocean-blocking-outbound-port-25-on-my-droplet));
Hetzner (Singapore since 2024) opens it only after the first paid invoice (~1 month) and a ticket, and charges ≈ €7.40/TB over the
Singapore traffic quota ([findstack](https://findstack.com/resources/port-25-blocked-vps), [Hetzner Singapore](https://www.hetzner.com/cloud-singapore/));
Linode / Akamai blocks mail ports on new accounts ([Akamai](https://www.akamai.com/cloud/community/questions/19082/i-just-created-my-first-linode-and-i-cant-send-emails-why-mailing-ports-25-465-and-587-blocked-by-default));
OVHcloud does not block port 25 preventively but monitors outbound SMTP ([OVHcloud community](https://community.ovhcloud.com/t/smtp-server-on-vps-and-port-25-opening/740.md)).
The outside heartbeat (A6) runs at a **different provider** (Healthchecks.io; or the optional watch VPS) so that a provider-wide
outage or account suspension is still seen and reported (ADR-0026 §2). If mail reputation ever suffers from sharing the core's IP, move the mail server to its own small OVH VPS (VPS-1,
≈ S$5.78/month) with its own PTR.

**Lean budget (A-22, D-1122), alpha, per month:** core VPS-2 ≈ S$10.88 (≈ US$8.5) + outside heartbeat US$0 (Healthchecks.io free) +
backups ≈ US$0 under 10 GB (Backblaze B2) + domain ≈ US$1 + everything else free ≈ **US$9-10/month**; with the upgrade to VPS-4 about
US$24. AI stays US$0 unless a paid key is added (§4.13). The SMS phone's prepaid SIM (A24) is the only other running cost.

---

## 3. Secrets Owletly generates itself (alpha set, then the live set)

Every row is generated **twice**: the alpha set now, and a completely new live set at graduation (ADR-0026 §1 step 4; the alpha set is
then destroyed in Bitwarden and on the server). Generate every value **on the core server**, straight into `/etc/owletly/core.env` (or `brain.env`), then copy to Bitwarden
(`server-prod`). Use `openssl rand -hex 32` for passwords that go inside URLs (no escaping), `openssl rand -base64 48` for the HMAC
secrets, and `echo "v1:$(openssl rand -base64 32)"` for the vault key. owletly-core refuses to start with `OWLETLY_ENV=prod` if a dev
value, a value shorter than 32 characters or a missing / dev vault key is set (`config.Validate`).

| # | Name | Type | Alpha | Lives in | Custodians | Rotation | Notes / status |
|---|---|---|---|---|---|---|---|
| S1 | `OWLETLY_JWT_SECRET` | internal secret (HS256 key, ≥ 32 chars) | Yes | core.env | C1 + C2 | new at graduation, then 90 days | no key id yet (`platform/auth` signs with one key): rotating signs **everyone** out. To generate |
| S2 | `OWLETLY_PII_PEPPER` | internal secret, **root key** (HMAC of phones and Meta user ids) | Yes | core.env + offline escrow | C1 + C2 | new at graduation (the fresh data plane holds no hashes to re-derive); **within an epoch do not rotate** until versioning exists | `pepper_version` is a constant 1 in shield, sales and crm (no second pepper can be configured yet): treat the live pepper as permanent; a leak is a SEV2 incident (security.md §5) |
| S3 | `OWLETLY_LINK_SECRET` | internal secret (signs public checkout, pay and return links) | Yes | core.env | C1 + C2 | new at graduation; then as a planned change, the old one in `OWLETLY_LINK_SECRET_PREVIOUS` for the overlap | outstanding links keep working while the old secret is listed in `OWLETLY_LINK_SECRET_PREVIOUS`: payments' and billing's (BUG-0479), checkout, shield advance, notify unsubscribe and play / try links (BUG-1001, payments.md §6); only the simulators' session tokens die at a change. It also derives the **simulator webhook key** and the staging Meta simulator secret (D-954) — nothing separate to generate |
| S4 | `OWLETLY_VAULT_KEY` | internal secret, **root key** (AES-256-GCM, `v1:<base64 32 bytes>`) | Yes | core.env + offline escrow | C1 + C2 | new at graduation (no `OWLETLY_VAULT_OLD_KEYS`); then yearly or on exposure: old key → `OWLETLY_VAULT_OLD_KEYS`, new key, restart, ops `connect.rewrap_secrets`, drop the old key after a clean run | seals every platform token, app secret and payment credential |
| S5 | `OWLETLY_VAULT_OLD_KEYS` | internal secret | Yes (empty) | core.env | C1 + C2 | only during a rotation | — |
| S6 | Postgres superuser password (`POSTGRES_PASSWORD` of the container) | internal secret | Yes | compose env on the server | C1 + C2 | 90 days | used only for break-glass; never by the app |
| S7 | `owletly_owner` password (migrator, owns schemas, **not** superuser) | internal secret | Yes | `OWLETLY_MIGRATE_DATABASE_URL` (the owner connection migrations run with, `config.go`; without it migrations use `OWLETLY_DATABASE_URL`). On the server: `core-migrate`, `db-grants` and the `cli-owner` tool service (the only CLI with it: whole-workspace purges and `db create-runtime-role`; deploy.md §3.1) | C1 + C2 | 90 days | security.md §3.4 |
| S8 | `owletly_app_login` password (runtime pool, `NOBYPASSRLS`, owns nothing) | internal secret | Yes | `OWLETLY_DATABASE_URL` in core.env (`sslmode` as the topology allows) | C1 + C2 | 90 days | D-055: production logs in as this role, never the owner |
| S9 | Redis password | internal secret | Yes | `OWLETLY_REDIS_URL=redis://:<password>@redis:6379/0` | C1 + C2 | 90 days | Redis bound to the private Docker network only |
| S10 | NATS user and password (or an nkey) | internal secret | Yes | `OWLETLY_NATS_URL=nats://<user>:<password>@nats:4222` | C1 + C2 | 90 days | NATS bound to the private network; monitoring port closed |
| S11 | `OWLETLY_BRAIN_API_KEY` | internal secret (≥ 32 chars) | Yes | core.env **and** brain.env (the same value) | C1 + C2 | 90 days | core sends it as `Authorization: Bearer` (`integrations/brain`); the brain refuses to start in `prod` without one of at least 32 characters (`deploy/prod/gen-secrets.sh` makes it). Keep the brain on the private network anyway |
| S12 | `OWLETLY_META_VERIFY_TOKEN` (was `OWLETLY_CONNECT_META_VERIFY_TOKEN` before D-1676) | internal secret (we choose it; typed into Meta's webhook form) | Lab now, prod at §4.1 | core.env, read directly by closer and live (`.env.example` §5.7) | C1 + C2 | on exposure; re-verify the webhook after a change | generate when the Meta app's webhooks are set |
| S13 | `OWLETLY_WOOCOMMERCE_WEBHOOK_SECRET` (was `OWLETLY_CONNECT_WOOCOMMERCE_WEBHOOK_SECRET`) | internal secret (master for per-shop webhook secrets) | No | core.env, read directly by connect | C1 + C2 | on exposure (re-run `connect.ensure_webhooks`) | woocommerce.md §10 |
| S14 | `OWLETLY_SEED_PASSWORD` | dev-only | **Never in production** | — | — | — | `make seed` refuses `prod`; leave unset |
| S15 | First platform admins (2-3, A-13): passwords + TOTP | account secrets | Yes | Owletly identity (hashed) | each admin | 180 days; TOTP on | created with `owletly admin create` (built 2026-12-07, capped by `OWLETLY_OPS_MAX_ADMINS`; two-step login enforced by `OWLETLY_OPERATOR_MFA=required`, §7 G4) |
| S16 | Backup encryption key (`RESTIC_PASSWORD`, or an `age` key pair) | internal secret, **root key** | Yes | backup job env on the core VPS + offline escrow (the bucket, A10, only ever holds ciphertext) | C1 + C2 | never for an existing repository; a new repository and key at graduation (alpha backups deleted within the tester notice's period, ADR-0026 step 2) | nightly encrypted dumps plus WAL archiving to A10, 14 days kept, one restore test before the friendly shops join (A-22, A-23) |
| S17 | Cloudflare tunnel token (lab) and, if the ops gate uses a tunnel, the ops tunnel token | secret | Yes (ops) / Lab | `cloudflared` env | C1 + C2 | on exposure | — |
| S18 | Telegram bot token + chat id | API key | Yes | the core's `deploy/prod/.env` (`OWLETLY_ALERT_TELEGRAM_*`) and Healthchecks.io's integration | C1 + C2 | on exposure | A11 |
| S19 | Mail: DKIM private key (selector `owl1`), mailbox passwords, SMTP submission login for owletly-core, the bounce mailbox login core reads | secret | Yes | mail server; core.env `OWLETLY_SMTP_URL` + `OWLETLY_SMTP_PASSWORD` (sending) and `OWLETLY_MAIL_BOUNCE_URL` + `OWLETLY_MAIL_BOUNCE_PASSWORD` (the `no-reply@` mailbox over POP3S, bounces matched by Message-ID; email-and-sms.md) | C1 + C2 | DKIM yearly (new selector, then retire the old); passwords 180 days | §4.11 |
| S20 | Container registry pull token (classic PAT, `read:packages` only) **or** a read-only deploy key | secret | Yes | server's docker login / `~/.ssh` (the deploy workflow's `GHCR_READ_USER` / `GHCR_READ_TOKEN`) | C1 + C2 | 90 days | GHCR accepts only classic PATs ([GitHub](https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-container-registry)); CI pushes with `GITHUB_TOKEN` (§7 G5). Image signatures need **no key**: the release workflow signs keylessly (cosign, GitHub OIDC) and `deploy.sh` verifies every image against `OWLETLY_RELEASE_REPOSITORY` (deploy.md §6.1) |
| S21 | Caddy's ACME account key and Let's Encrypt certificates | certificate | Yes | Caddy data volume | — | automatic | free; HTTP-01 for named subdomains, so **no DNS API token** is needed unless a wildcard is wanted |
| S22 | `OWLETLY_E2E_*` | test-only | **Never against production** | — | — | — | the end-to-end suite creates data; run it in the lab |
| S23 | Self-hosted sign-in gate (e.g. Authelia behind Caddy forward-auth): session secret, storage encryption key, its own JWT / reset secret; each admin's and tester's TOTP seed | internal secret | Yes | gate configuration on the core VPS (root-only) | C1 + C2 | new at graduation; tester accounts revoked then | ADR-0026 §3, alpha-plan T11; not needed if the founders choose Cloudflare Access (A4) |
| S24 | `OWLETLY_TRAINING_EXPORT_PEPPER` (empty until the first export, beta D5) | internal secret (HMAC key of the training export's pseudonyms, 48 random bytes base64, ≥ 32 chars) | No (empty) | core.env (`.env.example` §5.6, optional; compose passes it) | C1 + C2 | never while exported sets are in use (it fixes their pseudonyms); a new one starts a new pseudonym space, recorded by its fingerprint in each manifest | its own secret: owletly-core refuses it equal to the JWT secret, PII pepper or link secret, or a dev value, in prod (`config.Validate`; `gen-secrets.sh --check` the same); unset = ops' training export answers 503 `training_export_unconfigured` (ai-models.md §8.6) |
| S25 | `OWLETLY_HUGGINGFACE_TOKEN` (empty until the first release of Owletly's own model, beta D5) | API key (a **read-only**, fine-grained Hugging Face token of the private organisation, §4.16) | No (empty) | `deploy/prod/.env` (`.env.example` §5.6, commented); read only by `deploy/ai/fetch-model.sh` on the server, passed to no container | C1 + C2 | 180 days, and on exposure | fetches a release pinned in `deploy/ai/own-models.catalog` (fetch-model.sh refuses a private release without it and sends it only to huggingface.co); the organisation's **write** token never comes to a server: it stays on the training machine for `training/release.sh --publish` (ai-models.md §8.7) |

Configuration values that are **not secrets** but must be right on day one: `OWLETLY_ENV=prod`, `OWLETLY_INTEGRATIONS_MODE=simulator`
(until graduation), `OWLETLY_PUBLIC_BASE_URL=https://pay.owletly.com`, `OWLETLY_PUBLIC_API_URL=https://api.owletly.com`,
`OWLETLY_CORS_ORIGINS=https://app.owletly.com,https://ops.owletly.com,https://pay.owletly.com`,
`OWLETLY_CORS_CREDENTIAL_ORIGINS=https://app.owletly.com`, and (in `config.go` and `.env.example` since 2026-12-07) `OWLETLY_ALPHA` (the explicit acknowledgement of a prod-mode alpha), `OWLETLY_OPERATOR_MFA=required`, `OWLETLY_OPS_ALLOWED_CIDRS`, `OWLETLY_OPS_MAX_ADMINS`; on the server's `deploy/prod/.env` also `OWLETLY_RELEASE_REPOSITORY=<owner>/<repository>` (whose release workflow signs the images; the deploy workflow passes it when the file leaves it empty) and `OWLETLY_VERIFY_SIGNATURES=on` (deploy.md §6.1); connect's global `callback_base_url=https://api.owletly.com` (D-748: it still
defaults to localhost), `OWLETLY_KB_DIR`, log settings. Keep the production addresses fixed from day one: Daraz, Whop and Meta need manual
updates when they change (NEW-2).

---

## 4. Public launch, by platform

Every platform follows [`connect.md`](connect.md) §10: register the app → put its id and secrets in the `OWLETLY_<PLATFORM>_*`
variables of core.env (`deploy/prod/.env.example` §5.7; D-1676) → `gen-secrets.sh --check` → restart owletly-core → public extras,
where a platform has them, with `connect.set_app_extras {platform, extra?, api_version?}` → redirect URI
`https://api.owletly.com/public/v1/connect/oauth/callback` → flag `connect.<platform>.enabled`. The variable names are **fixed by
the code** (`config.CredentialEnvNames()`; the tables below name each). `GET /ops/v1/connect/app-credentials` shows which variable each
secret comes from (`source: platform_env`), `GET /ops/v1/credentials` the whole environment's presence. The old
`OWLETLY_CONNECT_*` names of the sealing flow are refused by `gen-secrets.sh --check`. Each platform has a **lab test app** (open now,
Lab) and the **production app** (launch).

### 4.1 Meta (Facebook, Instagram, WhatsApp, Conversions API, catalog, ads) — gate F-2

| Name | Type | Alpha | Holder | Get it at | Lives in Owletly | Custodians | Rotation | Cost | Lead time | Status |
|---|---|---|---|---|---|---|---|---|---|---|
| Business portfolio + Business Verification | account | Lab | Lumetrix (legal name and address must match the documents; the website must show "Owletly, a business name of Lumetrix") | [Meta business verification](https://developers.facebook.com/documentation/business-messaging/whatsapp/solution-providers/get-started-for-tech-providers) | — | C1 + C2 | — | free | 2-5 business days, up to 2-4 weeks | to open (§0) |
| App id | client id | Lab (test app) / No (prod) | Lumetrix | App Dashboard → Basic | `OWLETLY_META_APP_ID` (core.env; required together with the secret) | C1 + C2 | — | free | minutes | to create |
| App secret | secret | Lab / No | Lumetrix | App Dashboard → Basic | `OWLETLY_META_APP_SECRET` (core.env; closer, live, pulse and connect's catalog all read the one variable — §7 G2 closed by D-1676) | C1 + C2 | on exposure; before rotating, have catalogs connected before 2026-12-05 reconnect (connect.md §17) | free | — | to create |
| Facebook Login for Business configuration id ("Pages + Instagram", system-user token) | client id | No | Lumetrix | App Dashboard → Facebook Login for Business → Configurations | `connect.set_app_extras {platform: meta_catalog, extra: {config_id}}` (a public extra; the only part of the app ops still keeps) | C1 + C2 | — | free | minutes | to create |
| WhatsApp Embedded Signup v4 configuration id | client id | No | Lumetrix | same, "WhatsApp Embedded Signup" configuration | extra `whatsapp_config_id` | C1 + C2 | — | free | minutes | to create |
| Webhook verify token | internal secret | Lab / No | Lumetrix | we generate it (S12) | `OWLETLY_META_VERIFY_TOKEN` (core.env; closer's and live's handshakes read it) | C1 + C2 | on exposure | free | — | to generate |
| App Review (Advanced Access for the meta.md §12 permission table + Human Agent) | approval | No | Lumetrix | App Dashboard → App Review | — | C1 | per new permission | free | 1-4 weeks with re-submissions | blocked by Business Verification, privacy policy URL (P1-19), data-deletion callback live on `api.owletly.com` |
| **Tech Provider** enrolment + Access Verification (WhatsApp; ≤ 200 new customers per rolling 7 days afterwards) | approval | No | Lumetrix | [Become a Tech Provider](https://developers.facebook.com/documentation/business-messaging/whatsapp/solution-providers/get-started-for-tech-providers) | — | C1 | — | free | ≈ 5 business days after app approval | blocked by App Review |
| System user in Lumetrix's portfolio (Owletly's own Page / WhatsApp number for support, A-19) + its token | secret | No | Lumetrix | Business Settings → System users | closer global `meta_page_access_token` / `whatsapp_access_token` (own workspace only) | C1 + C2 | system-user tokens do not expire: review yearly, revoke on staff change | free; Owletly's **own** WhatsApp conversations billed to Lumetrix's WABA (shops pay their own, D-587) | minutes | to create |
| Marketing API (`ads_read` for pulse; CAPI datasets per shop) | permission | No | Lumetrix | App Review | per-workspace tokens (sealed) | — | Marketing API version moves yearly (NEW-26; first notice ≈ 30 Apr 2027) | free | with App Review | — |

Data deletion and deauthorize callbacks: `https://api.owletly.com/public/v1/closer/meta/data-deletion` and `/deauthorize` (meta.md §12.1).
NEW-15: the Meta JavaScript SDK stays out of the alpha build; the console is rebuilt with it at graduation, once F-2 is approved (ADR-0026).

### 4.2 Shopify — gate F-1 (unlisted, Owletly billing, apply for buyer contact data now)

| Name | Type | Alpha | Holder | Get it at | Lives in Owletly | Custodians | Rotation | Cost | Lead time | Status |
|---|---|---|---|---|---|---|---|---|---|---|
| Partner account + development store | account | Lab | Lumetrix | [Shopify Partners](https://www.shopify.com/partners) | — | C1 + C2 | — | free | minutes | to open (§0) |
| App client id | client id | Lab / No | Lumetrix | Dev Dashboard → app → Settings | `OWLETLY_SHOPIFY_CLIENT_ID` (core.env; with the secret, D-1676) | C1 + C2 | — | free | — | to create |
| App client secret (also signs webhooks) | secret | Lab / No | Lumetrix | same | `OWLETLY_SHOPIFY_CLIENT_SECRET` (core.env; with `OWLETLY_SHOPIFY_CLIENT_ID`) | C1 + C2 | Shopify's rotate-secret flow, on exposure | free | — | to create |
| **Protected customer data** Level 2 (name, address, phone) | approval | No | Lumetrix | [Protected customer data](https://shopify.dev/docs/apps/launch/protected-customer-data) (choose the distribution method first; data-protection details) | — | C1 | annual review | free | days to weeks | to request now (F-1) |
| Compliance webhooks (`shopify.app.toml`, `api_version = "2026-10"`) | configuration | No | — | shopify.md §10 | `https://api.owletly.com/hooks/connect/shopify` | — | — | — | — | engineering |

Shopify's API terms (effective 2026-02-27) forbid using merchant and customer data, including derived or aggregated data, to train AI
models without explicit written consent from Shopify, or from the merchant for that merchant's own data; inference is not restricted
([Shopify FAQ](https://help.shopify.com/en/partners/help-support/faq/ppa)). See §6 C9.

### 4.3 WooCommerce

Nothing to register at WooCommerce (woocommerce.md §10). Owletly needs only: a client id (the app name shown to the owner, e.g.
`Owletly`, not a secret) and S13 (`OWLETLY_WOOCOMMERCE_WEBHOOK_SECRET`). Each shop's consumer key / secret is created by the
shop's own approval and sealed per connection. Lab: the test shop of A16 (https, pretty permalinks, WP-Cron running).

### 4.4 Daraz Open Platform — gate F-4 (apply after an internal security review, submit within 90 days)

| Name | Type | Alpha | Holder | Get it at | Lives in Owletly | Custodians | Rotation | Cost | Lead time | Status |
|---|---|---|---|---|---|---|---|---|---|---|
| Developer account + app (category **ERP System**) | account | No | Lumetrix (confirm Daraz accepts a non-Bangladeshi developer; there is no other holder, D-1675 — a refusal goes to the founders at F-4) | [open.daraz.com](https://open.daraz.com/doc/doc.htm#/?docId=485) | — | C1 + C2 | — | free | app review: weeks | to open at F-4 |
| App Key | client id | No | Lumetrix | App Console | `OWLETLY_DARAZ_APP_KEY` (core.env; the webhook verifier receives it as `WebhookRequest.ClientID`, daraz.md §8) | C1 + C2 | — | free | — | — |
| App Secret | secret | No | Lumetrix | App Console | `OWLETLY_DARAZ_APP_SECRET` (core.env) | C1 + C2 | on exposure | free | — | — |
| Sensitive Data Privilege (unmask) — security review incl. penetration test, **max 3 attempts** | approval | No | Lumetrix | [DataMoat](https://open.daraz.com/doc/doc.htm#/?docId=492) | — | C1 | — | free (Daraz runs it) | weeks | blocked by internal security review |
| **OV (or EV) TLS certificate** on the webhook origin | certificate | No | Lumetrix (the organisation in the certificate) | any public CA (Sectigo, DigiCert, GlobalSign …); [Daraz webhook onboarding](https://open.daraz.com/doc/doc.htm#/?docId=653) | Caddy, manual certificate on a dedicated host `hooks.owletly.com` routing only `/hooks/connect/daraz` (so `api.` keeps its automatic certificate) | C1 + C2 | **≤ 200 days** now, **≤ 100 days from 15 Mar 2027** (CA/B Forum SC-081, [SSL.com](https://www.ssl.com/article/ssl-certificate-validity-changes-what-you-need-to-know/)): budget two to four reissues a year | ≈ US$50-250/yr | 1-5 days (organisation validation) | to buy at F-4 (NEW-2) |

### 4.5 Amazon Selling Partner API — gate F-3 (buyers hidden, 30/90-day erasure)

| Name | Type | Alpha | Holder | Get it at | Lives in Owletly | Custodians | Rotation | Cost | Lead time | Status |
|---|---|---|---|---|---|---|---|---|---|---|
| Solution Provider Portal developer profile (public developer) + data-protection questionnaire; roles **without** the PII role (F-3 option 1) | account | No | Lumetrix | [Register as a public developer](https://developer-docs.amazon.com/sp-api/docs/register-as-a-public-developer) | — | C1 + C2 | annual attestation | free (planned SP-API fees cancelled 2026-05-12, amazon.md A12) | weeks | when a pilot seller needs Amazon (NEW-3) |
| SP-API application id | client id | No | Lumetrix | app (draft) in the portal | `OWLETLY_AMAZON_APP_ID` (core.env, `amzn1.sp.solution.…`; the authorize URL names it) | C1 + C2 | — | free | — | — |
| LWA client id | client id | No | Lumetrix | same | `OWLETLY_AMAZON_CLIENT_ID` (core.env) | C1 + C2 | — | free | — | — |
| LWA client secret | secret | No | Lumetrix | same | `OWLETLY_AMAZON_CLIENT_SECRET` (core.env; with `OWLETLY_AMAZON_APP_ID` and `OWLETLY_AMAZON_CLIENT_ID`) | C1 + C2 | **mandatory every 180 days** ([Amazon](https://developer-docs.amazon.com/sp-api/changelog/important-you-must-rotate-your-login-with-amazon-lwa-credentials-client-secrets-for-all-applications-every-180-days)) | free | — | — |
| AWS IAM user / role, Signature V4 | — | — | — | **not needed**: dropped on 2 Oct 2023 ([Amazon](https://developer-docs.amazon.com/sp-api/changelog/sp-api-will-no-longer-require-aws-iam-or-aws-signature-version-4)) | — | — | — | — | — | not needed |

### 4.6 Whop — F-6 (private first)

| Name | Type | Alpha | Holder | Get it at | Lives in Owletly | Custodians | Rotation | Cost | Lead time | Status |
|---|---|---|---|---|---|---|---|---|---|---|
| Developer account + app (sandbox and production are separate dashboards) | account | No | Lumetrix | [Whop OAuth guide](https://docs.whop.com/developer/guides/oauth) | — | C1 + C2 | — | free | minutes | when a pilot merchant needs it |
| App client id `app_…` | client id | No | Lumetrix | Developer Dashboard | `OWLETLY_WHOP_CLIENT_ID` (core.env) | C1 + C2 | — | free | — | — |
| App client secret | secret | No | Lumetrix | Developer Dashboard (copy from the dashboard; the SDK does not return it) | `OWLETLY_WHOP_CLIENT_SECRET` (core.env; with `OWLETLY_WHOP_CLIENT_ID`) | C1 + C2 | on exposure | free | — | — |
| Webhook secret `ws_…` (shown once; keep the prefix) | secret | No | Lumetrix | [Whop webhooks](https://docs.whop.com/developer/guides/webhooks) | `OWLETLY_WHOP_WEBHOOK_SECRET` (core.env; optional in the `whop` block — the app polls until the webhook exists; connect verifies `webhook-signature` with it, the client secret as the rotation fallback; G9 closed 2026-12-22) | C1 + C2 | on exposure | free | — | — |

Merchants' own pasted Whop API keys are theirs, sealed per connection; Owletly holds none of them.

### 4.7 Google Merchant Center (Merchant API) — gate F-5 (submit after the privacy policy is public)

| Name | Type | Alpha | Holder | Get it at | Lives in Owletly | Custodians | Rotation | Cost | Lead time | Status |
|---|---|---|---|---|---|---|---|---|---|---|
| Google Cloud project (Merchant API enabled), Lumetrix organisation | account | No | Lumetrix | [console.cloud.google.com](https://console.cloud.google.com) | — | C1 + C2 | — | free | minutes | to open when a merchant needs Google |
| OAuth consent screen (external, production) + **sensitive-scope verification** (`auth/content`: homepage and privacy policy on the verified owletly.com domain, demo video) | approval | No | Lumetrix | [Sensitive scope verification](https://developers.google.com/identity/protocols/oauth2/production-readiness/sensitive-scope-verification) | — | C1 | on scope change | free | ≈ 3-5 business days after a complete submission | blocked by P1-19 legal pages |
| OAuth client id (web) | client id | No | Lumetrix | Credentials → OAuth client | `OWLETLY_GOOGLE_CLIENT_ID` (core.env) | C1 + C2 | — | free | — | — |
| OAuth client secret | secret | No | Lumetrix | same | `OWLETLY_GOOGLE_CLIENT_SECRET` (core.env; with `OWLETLY_GOOGLE_CLIENT_ID`) | C1 + C2 | yearly or on exposure | free | — | — |

### 4.8 AliExpress Open Platform (dropshipping) — NEW-5

The founders' answer is conditional ("commercial vendor status if the vertical integration needs it"). It does: a self-developed tool is
authorised only for accounts with a business relationship to the developer, so serving many unrelated merchants needs the commercial
(ISV / service-market) route (aliexpress.md §6 step 3).

| Name | Type | Alpha | Holder | Get it at | Lives in Owletly | Custodians | Rotation | Cost | Lead time | Status |
|---|---|---|---|---|---|---|---|---|---|---|
| Open Platform developer account (Dropshipping developer, corporation) + app; Developer Residency Rules | account | No | Lumetrix | [openservice.aliexpress.com](https://openservice.aliexpress.com) | — | C1 + C2 | — | free | weeks (app approval lifts call limits) | when a pilot merchant needs it |
| App key | client id | No | Lumetrix | app console | `OWLETLY_ALIEXPRESS_APP_KEY` (core.env) | C1 + C2 | — | free | — | — |
| App secret | secret | No | Lumetrix | app console | `OWLETLY_ALIEXPRESS_APP_SECRET` (core.env) | C1 + C2 | on exposure | free | — | — |

NEW-32: Owletly never pays suppliers for merchants; supplier payment stays the owner's, inside AliExpress (D-587).

### 4.9 Payments — Owletly's own revenue (Flow A) and the platform keys for merchants (Flow B)

Merchants' own bKash, Nagad, SSLCommerz and Stripe accounts are **theirs** (Flow B, D-587, Q-1): Owletly opens none of them. What
Owletly holds (payments.md §1, §4, §10):

| Name | Type | Alpha | Holder | Get it at | Lives in Owletly | Custodians | Rotation | Cost | Lead time | Status |
|---|---|---|---|---|---|---|---|---|---|---|
| Stripe secret key (prefer a **restricted** key `rk_…`) — Connect platform (Flow B) | API key | Lab (test) / No (live) | Lumetrix | Stripe Dashboard → Developers → API keys | `OWLETLY_STRIPE_SECRET_KEY` (core.env, D-1676; the one source — payments' `stripe.secret_key` setting was removed by CRED-2) | C1 + C2 | roll yearly or on exposure (payments.md §6) | free | — | test: to take; live: after the §9 sandbox run |
| Stripe publishable key | client id | Lab / No | Lumetrix | same | `OWLETLY_STRIPE_PUBLISHABLE_KEY` (core.env) | — | with the secret | — | — | — |
| Stripe Connect endpoint signing secret `whsec_…` (`/hooks/payments/stripe`) | secret | Lab / No | Lumetrix | Developers → Webhooks | `OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET` (core.env; Connect onboarding stays unavailable without it, payments health `platform_stripe_missing`) | C1 + C2 | roll with overlap (`whsec_new,whsec_old`) | — | — | — |
| Stripe Billing key + endpoint secret (`/hooks/billing/stripe`, incl. `invoice.payment_action_required`) | API key + secret | Lab / No | Lumetrix | same | `OWLETLY_STRIPE_SECRET_KEY` (the same key) and `OWLETLY_STRIPE_WEBHOOK_SECRET` (core.env; billing still reads its sealed global settings until it overlays the hub — BUG reported 2026-12-22) | C1 + C2 | as above | Stripe Billing fee per Stripe's AU price list | — | — |
| Connect settings: platform profile "SaaS, Stripe handles pricing", Standard-equivalent accounts (controller properties, D-620), `platform_fee_bps = 0` | configuration | Lab / No | Lumetrix | Dashboard → Connect | — | C1 | — | free for Standard-equivalent accounts | days (platform review) | to set in test mode |
| bKash merchant account for Owletly's subscriptions (tokenized checkout: **username, password, app key, app secret**; sandbox then production) | account + secrets | Lab (sandbox) / No | Lumetrix (D-1675), through a licensed collection agent if bKash insists on a Bangladeshi registrant (trade licence and NID: [bKash](https://www.bkash.com/en/business)) — see §6 C2 | bKash merchant onboarding (P1-14) | `OWLETLY_BKASH_APP_KEY`, `_APP_SECRET`, `_USERNAME`, `_PASSWORD`, `_API_VERSION` (core.env, D-1676; billing's sealed global `credentials.bkash.*` is the fallback until billing overlays the hub; flag `billing.live_mode`) | C1 + C2 | on exposure; bKash portal | MDR per bKash's offer | 2-8 weeks | sandbox: requested; production: blocked by §6 C2 (D-1694) |
| Nagad merchant account for Owletly's subscriptions (**merchant id, merchant number, merchant private key, Nagad PG public key**; sandbox then production) | account + secrets (RSA key pair: we generate the merchant private key, upload its public key to Nagad) | Lab / No | Lumetrix (D-1675), through a licensed collection agent if Nagad insists on a trade licence — see §6 C2 | Nagad account manager (P1-15 letter) | `OWLETLY_NAGAD_MERCHANT_ID`, `_PRIVATE_KEY`, `_PG_PUBLIC_KEY` (core.env, each key the base64 of its DER on one line — `openssl pkcs8 -topk8 -nocrypt -in key.pem -outform DER \| base64 -w0`, `openssl pkey -pubin -in pg.pem -outform DER \| base64 -w0`, as `.env.example` §5.7 says; never the PEM text; billing's sealed global `credentials.nagad.*` is the fallback until billing overlays the hub) | C1 + C2 | key pair yearly or on exposure | per Nagad's offer | 4-12 weeks | blocked by §6 C2 (D-1694); the account patiHash was recorded as holding on 2 Dec does not serve Owletly (D-1675) |
| SSLCommerz (dormant contingency, C-02: owner = Lumetrix founder; act only on a bKash / Nagad rejection) | — | No | merchants' own stores; Owletly has **no** SSLCommerz secret | [SSLCommerz](https://sslcommerz.com/onboarding-requirements/) | merchants' `store_passwd` (tenant settings) | — | — | Tk 25,500 + 2.5 % per merchant (C-02) | — | dormant |

Live payments open only after: the counsel items of ADR-0021, the recorded sandbox run (payments.md §9, in the lab), the team accounts
with settlement bank accounts, and live webhook secrets (payments.md §5). P1-12: Bangladesh Bank licensing is still the highest legal
risk; bKash is in talks.

### 4.9.1 bKash API v2: what the sandbox run must confirm (BUG-0501)

Owletly speaks bKash tokenized checkout **v1.2.0-beta** (the default) and, since 2026-12-18, **v2** (Auth & Capture, Void,
Refund Status, the signed IPN). **Both were built from bKash's public documentation; the sandbox run is open** — no run of
either version is recorded in [`kb/logbook/sandbox-runs.md`](../logbook/sandbox-runs.md) (beta plan A9; corrected 2026-12-22,
A7: an earlier version of this section said v1.2.0-beta had been run). v2 was written from bKash's **public** documentation only
(developer.bka.sh, pages of 2026-09-29 and the IPN page of 2026-10-06; the capture and void reference pages were not
reachable). v2 is selected by the operator-only payments setting `credentials.bkash.api_version` (global layer or one
workspace; it applies to new payments, each payment keeps the API it was made on) and is a preview until this run has
passed (`payment.BkashV2Validated` in `services/core/internal/integrations/payment/bkash.go`; the console and the settings
view say "not yet validated"). Billing's own bKash account stays on v1.2.0-beta (no setting since 2026-12-19: it does not
record each payment's API).

**Needed from bKash** (via the founders, P1-14 letter and outreach Q6 / Q8; Owletly signs up for nothing itself): v2
sandbox credentials for tokenized checkout (app key, app secret, username, password: secrets, custodians C1 + C2, into
one lab workspace's `credentials.bkash`, never into the repository); IPN provisioning for the sandbox wallet (bKash's
support sets the listener URL `…/hooks/payments/bkash/ipn/<workspace id>`, shown in the settings view as `ipn_url`, and
gives the SNS topic ARN for `ipn_topic_arn`; a subscription confirmation that comes before the topic is saved is held and
confirmed when it is, within two days); the **v1.2.0-beta deprecation date**.

**What the run must confirm** (each is marked UNCONFIRMED in `wallet/bkash_v2.go` or `payment/sns.go`):

1. Endpoints: the sandbox base `https://tokenized.sandbox.bka.sh/v2/tokenized-checkout` (documented) and the production
   base, assumed `https://tokenized.pay.bka.sh/v2/tokenized-checkout` (not on the public pages).
2. Tokens: `Authorization` carries the bare `id_token` (bKash's samples; the field table says "Bearer token"), `expires_in`
   as a number or a string, refresh with the refresh token, and that two grant / refresh calls an hour per app are the limit.
3. Create: the intent value of an authorisation (`authorization` assumed; the guide's prose says "authorize"), the
   answer's `paymentId` / `bkashURL` spellings, the callback's `?paymentID=` (documented; the payer's return and the
   callback hook also read `?paymentId=`), and what the callback's `signature` parameter is for.
4. Execute: a sale answers `Completed` with `trxId`; an authorisation answers `Authorized` (a hold); the codes for an
   execute already done (2062 / 2068 / 2117) and for an unapproved payment (2056).
5. Capture and void (**not on the public pages**): paths `/payment/capture` and `/payment/void`, bodies `{paymentId}`
   plus `amount` for a partial capture, the answer's fields (`capturedAmount` assumed), the code for a hold already
   processed (2119), the statuses of a voided and of a lapsed hold (`Voided` / `Expired` assumed), and how long a hold
   lives before bKash releases it (the simulator uses 7 days). Re-checked 2026-12-19: developer.bka.sh's index
   (`llms.txt`) still lists no capture or void reference page; its Auth & Capture guides only say to retry an unanswered
   capture or void until it answers. An unofficial client (the `bkash-rs` crate) calls `…/payment/confirm/capture` and
   `…/payment/confirm/capture/void` instead: try those if the assumed paths answer 404.
6. Query: `verificationStatus` `Incomplete` until the payer finishes, `Complete` after; `merchantInvoice` (not
   `merchantInvoiceNumber`); what it says after a partial capture (until known, a captured authorisation whose query
   names no `capturedAmount` reports nothing captured, and a partial capture whose own answer was lost is recorded as the
   full hold).
7. Refunds: `refundAmount`, `sku`, `reason`, `trxId`; up to 10 partial refunds within 60 days; the 10-minute refusal of
   a duplicate refund; Refund Status's list and its `completedTime` without a zone (read as Bangladesh time); what Refund
   Status answers for a payment with no refund yet (an empty list is assumed: an error there sends every lost answer of a
   payment's first refund to the merchant); `maxRefundableAmount` as the cap of all refunds together (a coupon payment).
8. Switching an existing workspace: whether v1.2.0-beta paymentIDs can be queried, executed and refunded through v2. Not
   needed for a safe switch any more (each attempt keeps its API, `attempts.provider_api`, since 2026-12-19), but worth
   knowing for the v1.2.0-beta end date: payments still open or refundable on v1 then need v1 to answer, or v2 to know them.
9. IPN: SNS sends `Message` as a **string** (only a string can be verified; bKash's sample shows an object, which is
   refused), `SignatureVersion` 1 or 2, one topic per merchant wallet, the subscription confirmation (held when it comes
   before the topic is saved, confirmed when it is; whether bKash's support can send it again on request), and that a
   tokenized checkout payment's notification carries `merchantInvoiceNumber` (Owletly's attempt id).

**How to run it**: in the lab, a BD workspace with the v2 sandbox credentials and an operator override of
`credentials.bkash.api_version = v2` for that workspace only; a sale end to end (pay, the callback executes it, the
attempt is captured), two partial refunds, a refund whose answer is lost (cut the network after sending; the adapter must
find it in Refund Status), a switch of that workspace back to v1.2.0-beta with a v2 payment still to refund (it is
refunded through v2), an IPN subscription provisioned before the topic is saved (held, then confirmed on save) and a
notification. Auth & Capture has no caller in the product yet (no
owner creates manual-capture payments): exercise authorise → capture in part → capture again (refused, settled by the
query) and authorise → void with the wallet client directly against the sandbox (a short Go program on the lab machine,
not committed with the credentials). Record the answers in the bKash outreach notes, correct the UNCONFIRMED parts and
the contract tests (`wallet/bkash_v2_test.go` pins today's assumptions), set `BkashV2Validated = true`, then decide with
the founders whether v2 becomes the global default.

### 4.10 Couriers (Q-1: merchants keep their own)

Owletly opens **no** courier account. Each merchant enters its own Steadfast (`api_key`, `secret_key`, `webhook_token`), Pathao
(`client_id`, `client_secret`, `username`, `password`, `store_id`, `webhook_secret`) or RedX (`access_token`, `pickup_store_id`,
`webhook_token`) credentials in shield's tenant settings (sealed, masked). Owletly needs only the lab sandboxes of A20. Courier
customer-history data: §6 C10.

### 4.11 Email — self-hosted (P2-12)

| Name | Type | Alpha | Holder | Get it at | Lives in Owletly | Custodians | Rotation | Cost | Lead time | Status |
|---|---|---|---|---|---|---|---|---|---|---|
| Mail server on the core VPS (e.g. Stalwart, or Postfix + Dovecot + Rspamd) | software | Yes | Lumetrix | — | — | C1 + C2 | patch monthly | in A5 | days | to set up |
| PTR (reverse DNS) `mail.owletly.com` ↔ the VPS IP | configuration | Yes | Lumetrix | VPS control panel | — | — | — | free | minutes | to set |
| DNS: MX, SPF `v=spf1 ip4:<mail ip> -all`, DKIM public key, DMARC (`p=none` → `quarantine` after 2-4 clean weeks, `rua=mailto:postmaster@`), MTA-STS + TLS-RPT | configuration | Yes | Lumetrix | Cloudflare DNS | — | — | — | free | minutes | to set |
| DKIM private key (selector `owl1`) | secret | Yes | Lumetrix | generated on the mail server | mail server | C1 + C2 | yearly: publish `owl2`, switch, retire `owl1` | free | — | to generate |
| SMTP submission login for owletly-core (`no-reply@`), also the bounce mailbox core drains | secret | Yes | Lumetrix | mail server (`setup.sh` creates `no-reply@`) | `OWLETLY_SMTP_URL` / `OWLETLY_SMTP_PASSWORD`; `OWLETLY_MAIL_BOUNCE_URL` / `OWLETLY_MAIL_BOUNCE_PASSWORD` (same mailbox) | C1 + C2 | 180 days | free | — | to set (email-and-sms.md) |

Gmail and Yahoo reject unauthenticated bulk mail: SPF, DKIM and DMARC aligned on owletly.com, a PTR, TLS and one-click unsubscribe on
marketing mail ([Google sender guidelines](https://support.google.com/a/answer/81126)). Warm the IP up slowly (logins and alerts first).
Keep a relay contract as a documented fallback only if deliverability fails; the founders want it sovereign.

### 4.12 SMS — sovereign router, licensed route (P2-12)

| Name | Type | Alpha | Holder | Get it at | Lives in Owletly | Custodians | Rotation | Cost | Lead time | Status |
|---|---|---|---|---|---|---|---|---|---|---|
| Self-hosted SMS router (Jasmin or Kannel; SMPP / HTTP to the route below) | software | No | Lumetrix | — | core VPS | C1 + C2 | — | free | days | after G3 |
| Bangladesh: contract with a **BTRC-listed A2P aggregator** + SMPP credentials | account + secret | No | Lumetrix through the aggregator's own local contract and sender registration, or a licensed agent on its behalf (D-1675) | the current BTRC list (BTRC cancelled 41 aggregator licences in Jan 2025 — check the list at signing: [Financial Express](https://today.thefinancialexpress.com.bd/print/btrc-cancels-41-a2p-sms-aggregators-licences-1738173758)) | `OWLETLY_SMS_SSLWIRELESS_API_TOKEN` + `_SID`, or `OWLETLY_SMS_ALPHASMS_API_KEY` + `_SENDER_ID` (core.env, `.env.example` §5.7, D-1676; the routes of email-and-sms.md §4; `gen-secrets.sh --check` refuses a half-set route) | C1 + C2 | 90 days | per-SMS price of the aggregator | 2-6 weeks | to choose |
| Bangladesh masking **sender ID** "Owletly" (Grameenphone, Robi, Teletalk block unregistered IDs since 8 Sep 2025) | registration | No | the aggregator's LOA (or a licensed agent on Lumetrix's behalf, D-1675) | [Twilio BD guidelines](https://www.twilio.com/en-us/guidelines/bd/sms) | — | C1 | per operator rules | aggregator fee | ≈ 3 weeks | to apply |
| Australia / international: a provider registered with ACMA's **SMS Sender ID Register** (mandatory since 1 Jul 2026; unregistered IDs show "Unverified") | account + API key | No (later: P3-03) | Lumetrix (ABN) | [ACMA](https://www.acma.gov.au/sending-text-messages-your-business-or-organisation-name) | `OWLETLY_SMS_TWILIO_ACCOUNT_SID`, `_AUTH_TOKEN`, `_FROM` (core.env, §5.7) | C1 + C2 | 90 days | per-SMS | days | later |

### 4.13 AI (A-11, A-22, NEW-19)

| Name | Type | Alpha | Holder | Get it at | Lives in Owletly | Custodians | Rotation | Cost | Lead time | Status |
|---|---|---|---|---|---|---|---|---|---|---|
| Self-hosted model (open weights served by llama.cpp / Ollama / vLLM next to the brain) | none (no third-party secret) | No (research; CPU-only on the VPS-4 core server for 1-4 B quantised models) | Lumetrix | Hugging Face (A22) | `OWLETLY_BRAIN_SELFHOSTED_BASE_URL` (G6) | — | — | VPS RAM; GPU rental per hour for fine-tuning | weeks | research |
| Groq API key (free tier, no credit card; inputs not used for training; zero data retention available) | API key | Optional | Lumetrix | [console.groq.com](https://console.groq.com/docs/your-data) | brain.env `OWLETLY_BRAIN_<ID>_API_KEY` (G6) | C1 + C2 | 90 days | free tier ≈ 30 req/min, 1,000 req/day | minutes | optional |
| Google AI Studio (Gemini Flash-Lite) API key | API key | Optional, **synthetic data only** | Lumetrix | [AI Studio pricing](https://aistudio.google.com/docs/pricing) | brain.env `OWLETLY_BRAIN_<ID>_API_KEY` (G6) | C1 + C2 | 90 days | free tier (content **used to improve Google's products**); paid Gemini 3.1 Flash-Lite ≈ US$0.25 in / 1.50 out per 1M tokens | minutes | optional |
| OpenRouter API key (set "no training" in the privacy settings; free endpoints may train or publish prompts) | API key | Optional, synthetic only on free models | Lumetrix | [OpenRouter privacy](https://openrouter.ai/docs/guides/features/privacy-and-logging) | brain.env `OWLETLY_BRAIN_<ID>_API_KEY` (G6) | C1 + C2 | 90 days | free models / per token | minutes | optional |
| DeepSeek API key | API key | No personal data | Lumetrix | [DeepSeek pricing](https://api-docs.deepseek.com/quick_start/pricing) | brain.env `OWLETLY_BRAIN_<ID>_API_KEY` (G6) | C1 + C2 | 90 days | flash ≈ US$0.30 in / 1.20 out per 1M tokens (Dec 2026) | minutes | optional; data processed in the PRC (APP 8) |
| Anthropic API key (the last link of the default chain `OWLETLY_BRAIN_LLM_CHAIN`; since G6 the brain also reaches the providers above through `openai_compat`) | API key | Optional (paid, spend cap) | Lumetrix | [console.anthropic.com](https://console.anthropic.com) | `ANTHROPIC_API_KEY` in brain.env | C1 + C2 | 90 days (security.md §7) | per token; commercial API data not used for training, 30-day retention, zero retention on request ([Anthropic](https://platform.claude.com/docs/en/build-with-claude/api-and-data-retention)) | minutes | optional |

Rule (security.md §8.3, D-058): real merchant or shopper text reaches an external model only if that provider's terms exclude training on
it. Free tiers that train (Gemini free tier, OpenRouter free endpoints) take **synthetic data only** — and A-09 lets the friendly shops
enter their **own products and prices**, which is merchant data: use Groq / a paid tier for those, or get the shops' consent in the
tester agreement (A-21).

### 4.14 Telephony — sovereign AI voice calls (Q-8, later)

| Name | Type | Alpha | Holder | Get it at | Lives in Owletly | Custodians | Rotation | Cost | Lead time | Status |
|---|---|---|---|---|---|---|---|---|---|---|
| SIP trunk + numbers from a **BTRC-licensed IPTSP** (only ISP licensees can hold an IPTSP licence) | account + SIP credentials | No | Lumetrix, through a licensed agent on its behalf if the IPTSP requires a local customer (KYC; D-1675) | a licensed IPTSP (BTRC list) | the trunk's login as `OWLETLY_SIP_HOST`, `_USERNAME`, `_PASSWORD` (`deploy/prod/.env` §5.7, empty until G2, D-1676): the voice gateway's Asterisk logs in with it (`deploy/voice/compose.voice.yml`, beta A13; [voice.md](voice.md) §2); owletly-core reads and validates it too. The caller id the IPTSP assigns goes in `OWLETLY_VOICE_GATEWAY_CALLER_ID` | C1 + C2 | 90 days | per minute + number rental | 4-12 weeks | later (gateway built and tested against a softphone, 2026-12-26) |
| Owletly's voice gateway keys (beta A13) | internal secrets (we generate them: `openssl rand -hex 32` each, all different) | No (empty) | Lumetrix | — | `OWLETLY_VOICE_GATEWAY_URL` (`http://voice-gateway:8070`), `_API_KEY`, `_WEBHOOK_SECRET` (`.env.example` §5.7; core's telephony `gateway` adapter uses them for every workspace without a gateway of its own, and the gateway reads the same variables) and `OWLETLY_VOICE_ARI_PASSWORD` (the gateway's login at Asterisk, the voice project only) | C1 + C2 | on exposure; restart the voice project and core together | — | minutes | built, unused until G2 |
| Self-hosted Bangla speech-to-text / text-to-speech (a Bangla voice and a Whisper-class recogniser on speech servers Owletly runs; no speech vendor, D-1685, [ADR-0032](../adr/0032-telephony-gateway-and-bangla-speech.md)) | none (no third-party secret); optionally each server's own bearer key, an internal secret (`openssl rand -hex 32`) | No (empty) | Lumetrix | open models (licences checked on the model card and recorded in the decision log; [voice.md](voice.md) §9.2) | brain.env (`deploy/prod/.env.brain`, template `services/brain/.env.example`): `OWLETLY_BRAIN_TTS_PROVIDER` / `_STT_PROVIDER` (`none` until a committed word-accuracy run passed, voice.md §9.3), `OWLETLY_BRAIN_TTS_URL`, `_MODEL`, `_VOICE`, `_API_KEY` (empty) and `OWLETLY_BRAIN_STT_URL`, `_MODEL`, `_API_KEY` (empty); the brain refuses a vendor's URL, and in prod a non-private one | C1 + C2 (the keys) | on exposure (restart the brain and the server together) | compute (CPU for the voice; a recogniser is slow without a GPU) | weeks | adapters, simulators and the evaluation built (A13 part 2, 2026-12-26); the servers and the run are a server step, pending |

Calls follow the partner's calling rules (disclosure, hours, opt-out) before any real call; the pilot starts on the manual call queue.

### 4.15 Production hardening before launch (Q-5, decided after the alpha)

- Secret storage: the alpha's model (Bitwarden + root-only env files + escrow) is acceptable for launch on one VPS; revisit a secret
  manager (self-hosted, e.g. OpenBao, or the chosen cloud's) when production moves to the self-managed cloud (Q-3).
- Book the external penetration test about 6 weeks before launch (Q-5 recommendation); Daraz's own pen test counts only for Daraz.
- Re-issue full-access development API keys (NEW-18): the checklist step exists — [alpha go-live checklist](alpha-go-live-checklist.md)
  step 10a, `owletly alpha status` check `identity.no_full_access_keys`; repeat it before launch.

### 4.16 Developer extras and the own model (NEW-27, A-11, NEW-19)

The AI-assistant login (Owletly as the OAuth 2.1 authorization server for `/mcp`, alpha-plan P2q) needs **no signing key**:
its access and refresh tokens are opaque random values stored hashed (identity `oauth.go`), not signed tokens.

| Name | Type | Alpha | Holder | Get it at | Lives in Owletly | Custodians | Rotation | Cost | Lead time | Status |
|---|---|---|---|---|---|---|---|---|---|---|
| Zapier developer platform account + the Owletly app | account + client id / secret (Zapier's OAuth client registered with Owletly) | No | Lumetrix | [developer.zapier.com](https://developer.zapier.com) | Owletly's OAuth client registry (P2q) | C1 + C2 | on exposure | free to publish | weeks (Zapier review) | after P2q |
| Make custom app (organisation account) | account + client id / secret | No | Lumetrix | [Make developer hub](https://developers.make.com) | as above | C1 + C2 | on exposure | free | weeks (Make review) | after P2q |
| npm organisation for the n8n community node + an automation publish token | account + API key | No | Lumetrix | [npmjs.com](https://www.npmjs.com) | CI secret `NPM_TOKEN` (proposed) | C1 + C2 | 90 days (granular token, publish-only) | free for public packages | minutes | after P2r |
| Rented GPU account for fine-tuning (hourly, budget cap) | account + API key | No | Lumetrix | any hourly GPU host whose terms leave training data and weights ours | the training pipeline only, never the production server | C1 + C2 | after each training run | per GPU hour | minutes | Phase 5 (alpha-plan §8) |
| Hugging Face private organisation for Owletly's own weights | account + write token | No | Lumetrix | [huggingface.co](https://huggingface.co) | the write token only on the training machine (`training/release.sh --publish`, HF_TOKEN in that shell); the server fetches with the read-only `OWLETLY_HUGGINGFACE_TOKEN` (S25) | C1 + C2 | 180 days | free (private) | minutes | Phase 5 (gate G19); `training/recipe.toml` names it `lumetrix-owletly` until it exists |

---

## 5. Rotation calendar

| When | What |
|---|---|
| Every 90 days | DB, Redis and NATS passwords; Cloudflare / registry / AI tokens; SMS route credentials; **`OWLETLY_JWT_SECRET`** with an overlap: `deploy/prod/secrets/secrets.sh rotate jwt` (the new key first in the ring, `k2:<new>,k1:<old>`; tokens carry the `kid`, every key verifies, sessions survive the restart), restart core-api and core-worker, after 12 h `secrets.sh retire jwt`, restart again; `secrets.sh encrypt` and Bitwarden after each step |
| Every 180 days | **Amazon LWA client secret (mandatory)**; backup bucket key; mailbox passwords; SMTP login; admin passwords |
| ≤ 200 days (≤ 100 days from 15 Mar 2027) | Daraz OV certificate reissue |
| Yearly | vault key (§3 S4 procedure); DKIM selector; Nagad key pair; Stripe keys; Google client secret; Meta Marketing API version (NEW-26) |
| At graduation to live (ADR-0026) | **every** §3 secret: JWT, pepper, link, vault key, database / Redis / NATS passwords, brain key, first admins; a new backup repository and key; the alpha set destroyed after the smoke test |
| Yearly, or on compromise (SEV2) | `OWLETLY_PII_PEPPER` with an overlap (ADR-0010 §4, built 2026-12-23): `secrets.sh rotate pepper` (`2:<new>,1:<old>`: new pseudonyms with version 2, version 1 still readable), restart, crm's rewrap job moves every contact to the new version (hourly, or now with the ops action `crm.rewrap_pepper`, which reports `remaining` and `kept_old_version` — erased contacts have no phone to re-derive from and stay at the old version), then `secrets.sh retire pepper`. **Until shield's network ledger has its own rewrap (reported with beta E10) a rotation forfeits the network history derived before it: on compromise only, not yearly, for now** |
| Monthly (first working day) | the supply-chain bump ([deploy](deploy.md) §8.1): third-party image digests (`deploy/prod/images.sh bump`), the brain's `requirements.lock` (`make lock`), the actions' SHAs, the sops release pin |
| When a custodian or a server changes | the age recipients: `recipients.txt` → `secrets.sh recipe` → `secrets.sh updatekeys <file>` for every `.env.sops`; a leaver's identity is removed from Bitwarden and from the recipients the same day ([deploy](deploy.md) §1.3) |
| Never within an epoch | the backup key of an existing backup repository |
| On exposure, always | revoke at the provider first, then replace here, then audit (incident-response.md) |

---

## 6. Conflicts and honest flags

**C1 — The alpha on the production system (A-01 option 2) vs D-026, D-851 / NEW-21 and payments.md §9.** Technically it works: the
same deployment runs `OWLETLY_ENV=prod` in simulator mode, and the TEST tools answer 404 only in live mode, so during the alpha they **do**
exist on the production system (NEW-21's "never in production" holds only in live mode). Three consequences: (1) simulated orders,
TEST payouts, their books entries and made-up phone hashes would sit in the live database and the shared fraud list if the data carried
over; (2) there is no staging stack left for the recorded sandbox runs and e2e; (3) the alpha's secrets would become live secrets.
Resolved by [ADR-0026](../adr/0026-alpha-on-production-and-sovereign-stack.md): two epochs on the same hosts, an epoch marker that
refuses mixing, graduation with a fresh data plane and **every** secret new (§5), and the disposable staging set of §1.4 for sandbox
runs. For accounts this means: production app registrations (Meta, Shopify, Daraz, Whop, Google) point at the final
`api.owletly.com` addresses from day one and never change at graduation; only their secrets are loaded then.

**C2 — "Lumetrix for all, patiHash nowhere" (NEW-1, B-01, P1-14) vs Bangladeshi entity requirements — resolved 2026-12-22 (D-1675,
D-1694).** A bKash merchant account needs a Bangladeshi trade licence and an NID ([bKash](https://www.bkash.com/en/business)); Nagad issues
merchant accounts against a trade licence; A2P SMS sender IDs and IPTSP SIP trunks need a Bangladeshi registrant. Lumetrix, an Australian
company, cannot hold these directly. The founder's resolution: **Lumetrix is Owletly's sole owner, seller of record and invoice issuer in
every market; patiHash is no longer a holder or issuer** (the Nagad account recorded on 2 December does not serve Owletly). Billing keeps the
two settlement ACCOUNT kinds (bKash / Nagad wallets, Stripe) under the one holder `lumetrix`. If a wallet merchant account ever needs a
Bangladesh-registered holder, that entity acts only as a **licensed collection agent on Lumetrix's behalf** and never appears as a holder,
issuer or name in the product; the Bangladesh rail's Mushak-6.3 names Lumetrix (legal name, ABN) and, once registered, the agent's BIN.
Lumetrix leads the bKash / Nagad talks. Until an agent exists or bKash / Nagad onboard Lumetrix directly, no Bangladesh money rail opens
(D-1694): the alpha stays on the free plan and, if needed, the counsel-gated Stripe card rail (payments.md §10.5). The former "BD"
custody code of §1.2 is gone: C1 and C2 hold every credential.

**C3 — "Invoice prints just Owletly team" (NEW-4) vs tax-invoice law.** An Australian tax invoice must show the seller's identity and ABN;
a registered business name is enough as the identity ([ATO](https://www.ato.gov.au/businesses-and-organisations/gst-excise-and-indirect-taxes/gst/tax-invoices)).
Mushak-6.3 needs the registered supplier's name and BIN. Proposal: "Owletly team" as the brand line, plus a footer "Owletly is a
business name of Lumetrix, ABN …" (Stripe rail) and the Bangladeshi registrant and BIN in small print on Mushak-6.3.

**C4 — P1-15 ("we will not use merchants' credentials as a technology partner") vs Q-1 and the built Flow B.** Flow B *is* merchants
entering their own bKash, Nagad, courier and SSLCommerz credentials into Owletly so payments go straight to them (D-587). Read literally,
P1-15 removes Bangladeshi shopper payments. Proposal: read P1-15 as Flow A (Owletly charges its users through its own account) and keep
Flow B under each merchant's own provider agreement — founders to confirm. **Interim** (same as alpha-plan CF-12 and P2w,
the legal drafts and the Nagad note): Nagad only for Owletly's own billing, the shopper-side Nagad provider off in the
live epoch; bKash Flow B and merchants' own courier credentials (Q-1) continue while bKash is asked in writing.

**C5 — Self-hosted SMS (P2-12) vs Bangladeshi law.** All A2P SMS in Bangladesh must flow through BTRC-listed aggregators
([Telerivet](https://www.telerivet.com/blog/bangladesh-sms-compliance-btrc-masking)); SIM-box / P2P gateways are not a compliant business
route. Proposal (§4.12): our own router and templates, logs and opt-outs (sovereign), a licensed aggregator as the last mile (BD
entity), the ACMA-registered route for Australia.

**C6 — Self-hosted email vs VPS providers.** Most providers block port 25 at first (§2). Proposal: OVH, separate mail VPS, PTR,
SPF/DKIM/DMARC, slow warm-up (§4.11).

**C7 — Free AI APIs (A-11) vs security.md §8.3 / D-058.** Gemini's free tier uses content to improve Google's products; OpenRouter free
endpoints may train; DeepSeek processes data in the PRC. Proposal: synthetic data only on training tiers; Groq or paid tiers (Anthropic,
Gemini paid) for merchant data; the self-served model for sovereignty (G6).

**C8 — P1-18/P1-19 "Australian standards".** Adopting the APPs is sound, but it does not replace Bangladeshi obligations towards
Bangladeshi people's data. Lumetrix may be exempt from the Privacy Act as a small business unless it trades in personal information; it
can opt in for free under s6EA ([OAIC](https://www.oaic.gov.au/privacy/privacy-guidance-for-organisations-and-government-agencies/organisations/opting-in-to-the-privacy-act)) —
recommended, so the published privacy policy is enforceable as written.

**C9 — "Platform data will train our in-house model" (NEW-19) vs D-746 and platform terms.** Shopify forbids training on merchant and
customer data, derived or aggregated, without written consent from Shopify or the merchant ([Shopify](https://help.shopify.com/en/partners/help-support/faq/ppa));
Amazon's Data Protection and Acceptable Use Policies restrict Amazon information to serving that seller ([Amazon policies](https://developer-docs.amazon.com/sp-api/docs/policies-and-agreements));
Daraz's data protection policy and D-746 say buyer data is never used to train models. Proposal: train only on synthetic data, public
Bangla / Banglish corpora and first-party data that merchants explicitly opt in to in writing (per-merchant consent is the route Shopify
names), never channel-imported buyer data; inference on platform data stays allowed.

**C10 — "Harvest courier history any other way" (Q-9).** No scraping, no use of a merchant's courier login beyond that merchant's own
purpose, no undisclosed collection (APP 3: lawful and fair means). Proposal: written data terms with each courier (option 1, as chosen);
each merchant's own delivery history through the official API of its own courier account for its own fraud checks; the pseudonymised
network outcomes of deliveries booked through Owletly with notice in the terms (k-threshold, D-042).

**C11 — Amazon threat profiles (F-3).** Hidden buyers carry no personal data to profile, and cross-seller use of Amazon information is
restricted. Proposal: threat profiles from Owletly's first-party courier and cash-on-delivery outcomes; Amazon signals only inside the
seller's own workspace.

**C12 — P1-04 (adviser checks the first real invoice) vs P1-05 (no advisers until revenue).** Circular: the first BDT revenue needs a
Mushak-6.3. The alpha's free plan issues no tax invoices, so the alpha is not blocked. Proposal: one fixed-fee review of the first
invoice and the BIN set-up by a Bangladeshi VAT consultant, or hold BDT invoicing until revenue elsewhere pays for it.

**C13 — A-13's sign-in gate (Cloudflare Access, the questionnaire's example) vs sovereignty.** ADR-0026 §3 and alpha-plan T11 make a
self-hosted gate with TOTP (S23) the default, plus Owletly's own operator two-step login and `OWLETLY_OPS_ALLOWED_CIDRS`; WireGuard with
`ops.` bound to the tunnel interface is another sovereign option, and Cloudflare Access (free) the hosted fallback. Any of them
satisfies ADR-0018. Whatever gate is used, core must also refuse non-allow-listed sign-ins in the API (alpha-plan CF-21).

---

## 7. Code gaps that touch secrets (engineering)

- **G1** *(fixed 2026-12-07)* owletly-core's brain client sends `OWLETLY_BRAIN_API_KEY` as a bearer key and the brain requires it in
  `prod` (S11).
- **G2** *(closed 2026-12-22, D-1676)* The Meta app is one set of variables, `OWLETLY_META_APP_ID` / `_APP_SECRET` / `_VERIFY_TOKEN`,
  read by closer, live, pulse and connect's catalog alike; a rotation touches the file once. The old per-module settings
  (`meta_app_secret` / `meta_verify_token` in closer, live, pulse; connect's sealed `meta_catalog` row) were removed on
  2026-12-22 (CRED-2): the schemas refuse the keys, migrations cleared the stored values, and the per-workspace "own Meta
  app" exception of live and pulse is gone (one app, D-1676). closer's `meta_app_id` / configuration-id settings remain as
  a public development fallback for the ids only.
- **G9** *(closed 2026-12-22, CRED-2 review)* Whop's webhook signing secret (`ws_…`) is `OWLETLY_WHOP_WEBHOOK_SECRET`, an optional
  variable of the `whop` block (`config.WhopApp`; `.env.example` §5.7, `compose.yml`, `gen-secrets.sh --check` with a `ws_` / `whsec_`
  format check); `applyPlatformApp` hands it to connect's Whop verifier (`TestPlatformEnvWhopWebhookSecret`: refused before the
  environment holds it, verified with it or with the client secret during a rotation, refused with any other key).
- **G3** *(fixed 2026-12-07)* notify sends email (`OWLETLY_SMTP_URL`, `OWLETLY_SMTP_PASSWORD`, bounces through
  `OWLETLY_MAIL_BOUNCE_URL`) and SMS (`OWLETLY_SMS_*`: SSL Wireless, alpha SMS, Twilio, the Android gateway for the alpha only;
  live mode refuses the Android gateway); email-and-sms.md.
- **G4** *(built 2026-12-07)* the first-admin command (`owletly admin create | list | reset-two-step`), operator two-step login and
  the simulator-only demo shop for production mode (`owletly alpha demo-shop`, A-27; [alpha](alpha.md) §6).
- **G5** *(built 2026-12-07)* `services/core/Dockerfile`, `deploy/prod/web.Dockerfile` and the workflows `.github/workflows/ci.yml`, `release.yml`, `deploy-alpha.yml`: the registry token and deploy key (S20) are needed now.
- **G6** *(built 2026-12-07)* owletly-brain's provider chain (`providers/openai_compat.py`, `chain.py`, budgets in `budget.py`):
  each backend reads `OWLETLY_BRAIN_<ID>_API_KEY` and `_BASE_URL` (`<ID>` = `SELFHOSTED`, `GEMINI`, `GROQ`, `OPENROUTER`,
  `DEEPSEEK`), the order is `OWLETLY_BRAIN_LLM_CHAIN`, and in `prod` the brain refuses training-tier backends unless
  `OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN=true`. That switch stays **unset** — never written, not even as `false` — in every
  env template and in the server's `.env.brain` (D-746, D-1685; beta D7: `doctor.sh` fails a `true`, inline comment
  or not, and warns on a written `false`).
- **G7** *(closed 2026-12-23, beta E10)* `OWLETLY_JWT_SECRET` and `OWLETLY_PII_PEPPER` may be rings (`<kid>:<secret>,<old kid>:<old
  secret>` / `<version>:<pepper>,<old version>:<old pepper>`; `internal/platform/keyring`): tokens carry the `kid` and verify with
  any key of the ring, contacts carry the `pepper_version` and crm's rewrap job moves them to the current one; `secrets.sh rotate
  | retire jwt|pepper` writes the rings (§5, [deploy](deploy.md) §1.3). Sales' events and shield's network ledger still label
  version 1 (reported).
- **G8** *(partly built)* BUG-0015's fix: production logs in as `owletly_app_login` (S8) and owletly-core refuses to start
  otherwise (`db.CheckRuntimeRole`; `owletly db create-runtime-role` / `check-role`, [alpha](alpha.md) §3); migrations and
  whole-workspace purges use the owner (S7). The graduation procedure is written ([deploy](deploy.md) §9: a fresh data plane and
  a new secret set, ADR-0026). Still to build: ADR-0026's **epoch marker** (core refusing live mode on a database that ran the
  simulator).

---

## 8. Sources (read 2026-12-07)

Repository: `config.go`, `.env.example`, `services/brain/.env.example`, `connect/ops.go`, `payment/credentials.go`, `wallet/nagad.go`,
`courier/*.go`, `telephony/gateway.go`, module `settings.go` files; [`security.md`](../architecture/security.md) §3.4, §5, §7, §8.3;
[`connect.md`](connect.md) §10-§11, §17; [`payments.md`](payments.md) §1-§6, §9-§10; [`web-hosting.md`](web-hosting.md);
[`meta.md`](../architecture/integrations/meta.md) §5, §12; [`shopify.md`](../architecture/integrations/shopify.md) §10;
[`woocommerce.md`](../architecture/integrations/woocommerce.md) §10; [`daraz.md`](../architecture/integrations/daraz.md) §10;
[`amazon.md`](../architecture/integrations/amazon.md) §9; [`whop.md`](../architecture/integrations/whop.md) §9;
[`google-merchant.md`](../architecture/integrations/google-merchant.md) §8; [`aliexpress.md`](../architecture/integrations/aliexpress.md) §6;
decision log D-026, D-055, D-058, D-587, D-620, D-745, D-746, D-748, D-851, D-954.

Web (linked inline above): Amazon SP-API changelog (IAM removal; LWA 180-day rotation); Meta Tech Provider documentation; Shopify protected
customer data and the 2026 API-terms FAQ; Google sensitive-scope verification; Whop OAuth and webhooks guides; Gemini (AI Studio) pricing;
Groq data controls; OpenRouter privacy; DeepSeek pricing; Anthropic API data retention; Vultr, DigitalOcean, Akamai, OVHcloud and Hetzner
SMTP / Singapore pages; OVHcloud VPS Singapore prices; Backblaze B2 and Cloudflare R2 pricing; GitHub container registry authentication;
CA/B Forum SC-081 summary (SSL.com); bKash online business; Telerivet, Twilio and Financial Express on Bangladeshi A2P SMS; ACMA SMS Sender
ID Register; ASIC business-name fees; ATO tax invoices; OAIC opt-in register.
