# Runbook — Deploying Owletly on one server (the alpha on the production system)

> Status: **Living** · Owner: Platform / infra · Created 2026-12-07 · Reviewed 2026-12-08 (§6.1 signatures, §6.3 rollback
> rules, §9 one graduation procedure with alpha §10, `cli-owner`) · Design: [ADR-0026](../adr/0026-alpha-on-production-and-sovereign-stack.md)
> (alpha on the production deployment, one self-managed VPS in Singapore), [ADR-0018](../adr/0018-edge-and-ingress.md) (thin
> edge), [ADR-0016](../adr/0016-frontend-react-vite-three-apps.md) · Code: `deploy/prod/`, `services/core/Dockerfile`,
> `services/brain/Dockerfile`, `.github/workflows/` · Related: [alpha](alpha.md) (core's alpha settings, operators, access
> list, graduation commands), [accounts and secrets](accounts-and-secrets.md) (who holds what), [backups](backups.md),
> [monitoring](monitoring.md), [web hosting](web-hosting.md) (the generated security headers), [migrations](migrations.md) §6.

The founders chose (2026-12-07): the alpha runs **on the future production system** in **simulator mode** and switches to
live later (A-01 option 2, D-1019); **one self-managed VPS in Singapore** behind **Caddy** (NEW-14, Q-3); everything under
**owletly.com** subdomains (NEW-2); **very lean** costs (A-22); a self-hosted sign-in gate (A-13 admins with two-step
login, A-14 allow-listed testers); self-hosted email and SMS (P2-12, slots below); a self-hosted model or the cheapest
API (A-11, the AI slot); on-call 10:00-22:00 Dhaka (A-20, monitoring).

Contents: 1 The server · 2 Images · 3 The stack · 4 Memory · 5 Access · 6 Deploy, roll back, smoke · 7 Rehearsal on a
workstation · 8 CI · 9 Graduation to live · 10 Limitations

---

## 1. The server

### 1.1 Choosing the VPS (Singapore)

Indicative prices, checked 2026-12-07; confirm at order time (prices and policies change). "Port 25" is outbound SMTP,
which the self-hosted mail server needs (P2-12).

| Provider (Singapore) | Plan | vCPU / RAM / disk | About per month | Port 25 | Notes |
|---|---|---|---|---|---|
| **OVHcloud** | VPS-2 | 4 / 8 GB / 75 GB NVMe | S$10.88 ex GST | not blocked preventively (monitored) | 1 TB traffic, then 10 Mbit/s; [ovhcloud.com/en-sg/vps](https://www.ovhcloud.com/en-sg/vps/) |
| **OVHcloud** | VPS-4 | 8 / 24 GB / 200 GB NVMe | about S$30 ex GST | as above | room for the local model and mail; the [accounts runbook](accounts-and-secrets.md) proposes it |
| Hetzner Cloud | CPX32 | 4 / 8 GB | €48.99 (after the June 2026 price change) | 25 and 465 blocked; unblocked on request after the first paid invoice | Singapore traffic quota 0.5-8 TB, €7.40/TB over ([hetzner.com/cloud-singapore](https://www.hetzner.com/cloud-singapore/)) |
| DigitalOcean | Basic 4 vCPU / 8 GB | 4 / 8 GB | US$56 (Intel) - 64 (AMD) | 25, 465, 587 blocked; support ticket with a business case | [docs](https://docs.digitalocean.com/support/why-is-smtp-blocked/) |
| Vultr | Cloud Compute 8 GB | 4 / 8 GB | about US$40-48 | blocked by default; support ticket | [docs](https://docs.vultr.com/support/products/compute/why-is-smtp-blocked) |
| Akamai (Linode) | Shared 8 GB | 4 / 8 GB | about US$48 | mail ports blocked on new accounts; ticket | |
| Contabo | Cloud VPS (8 GB) | 4 / 8 GB | from about €5.50 plus a Singapore location fee | open, rate-limited (about 25 mails/minute) | cheapest; slower disks and support |

**Proposal:** OVHcloud (cheapest with port 25 open; VPS-2 for the stack without a local model, VPS-4 with one) for the
core server, plus the small **watch VPS at a different provider** (ADR-0026 §2; for example Hetzner's smallest) for the
outside uptime check and the off-site backup copy. Sizing: §4.

### 1.2 Provisioning (once, then whenever the script changes)

1. Order Ubuntu 24.04 LTS (26.04 when the provider offers it). Set the reverse DNS of its IPv4 to `mail.owletly.com`.
2. Each key holder makes an ed25519 key; CI gets its own deploy key (§8).
3. As root on the server: copy `deploy/prod/provision.sh` there and run
   ```bash
   ./provision.sh --deploy-keys deploy-and-holders.pub --admin ana --admin-keys ana.pub --admin rafi --admin-keys rafi.pub \
                  [--ssh-from <office or VPN CIDRs>] [--mail]
   ```
   Idempotent; `--dry-run` prints every step. It: upgrades; turns on unattended **security** upgrades (reboot at 03:30
   Dhaka, outside the on-call window); UTC clock with chrony; the `deploy` user (docker group, owns `/opt/owletly`)
   and the key holders' sudo accounts, passwords locked; SSH keys only, no root login (refused while no non-root user
   has a key); ufw (22, 80, 443 tcp+udp, and 25/465/587/993 with `--mail`); fail2ban for sshd; Docker CE from Docker's
   repository (json-file log rotation 20 MB x 5, live-restore); swap (2 GB when none); `vm.overcommit_memory=1`,
   `vm.swappiness=10`; `/var/backups/owletly` (root, 0700). Docker publishes ports through its own iptables chain, ahead
   of ufw: the stack publishes only Caddy's 80/443 (and the mail slot's ports), on purpose.
4. **DNS** (the DNS provider of owletly.com): A (and AAAA) records for `owletly.com`, `www`, `app`, `ops`, `pay`, `api`,
   `auth`, `mon` and `mail` → the server. Caddy gets Let's Encrypt certificates by itself once they resolve (HTTP-01 /
   TLS-ALPN-01, so ports 80 and 443 must be open). MX, SPF, DKIM and DMARC belong to the mail slot (§3.3). No HSTS
   preload (NEW-25).

### 1.3 Secrets and settings: `deploy/prod/.env`

As `deploy` in `/opt/owletly` (the deploy workflow syncs `deploy/` there, §6):

```bash
deploy/prod/gen-secrets.sh --domain owletly.com --image-prefix ghcr.io/<github org, lowercase>
deploy/prod/gen-secrets.sh --check
```

It writes `deploy/prod/.env` (git-ignored, mode 600) with the per-server settings and **every internal secret**:
`OWLETLY_JWT_SECRET`, `OWLETLY_PII_PEPPER`, `OWLETLY_LINK_SECRET` (48 random bytes, base64, all different),
`OWLETLY_VAULT_KEY` (`v1:` + base64 of 32 bytes), `OWLETLY_BRAIN_API_KEY`, the Postgres superuser, owner, runtime,
backup and monitoring passwords, Redis and NATS passwords (hex: they go inside URLs), the gate's session, storage and
reset secrets, Grafana's secret key and `RESTIC_PASSWORD`. It never prints a value. Re-running only adds what is
missing; `--check` refuses dev values, short or equal secrets, a bad vault key, a localhost domain, mode other than 600,
and `OWLETLY_ALPHA=1` with live mode. `--rotate` replaces every secret (graduation, §9). Then copy every secret into
the two-holder password manager (A-16); the root keys (`OWLETLY_VAULT_KEY`, `OWLETLY_PII_PEPPER`, `RESTIC_PASSWORD`)
also into offline escrow: losing them makes saved platform logins, the fraud network and every backup unrecoverable.

Edit by hand afterwards (all optional at first): `OWLETLY_ACME_EMAIL`, the alert channel (`OWLETLY_ALERT_TELEGRAM_*`,
`OWLETLY_ALERT_EMAIL_TO` + `OWLETLY_ALERT_SMTP_SMARTHOST`), `OWLETLY_HEARTBEAT_URL` (the watch VPS, [monitoring](monitoring.md)
§4), the off-site backup (`OWLETLY_BACKUP_REMOTE_REPO`, `OWLETLY_BACKUP_S3_*`, [backups](backups.md) §1),
`OWLETLY_AI_PROFILE` (§3.4), `OWLETLY_GATE_CONSOLE_POLICY` (§5). The brain's AI settings go in `deploy/prod/.env.brain`
(§3.4). **The env file is the only source:** `compose.sh` drops any `OWLETLY_*`, `RESTIC_*`, `AWS_*`, `ANTHROPIC_*` and
`POSTGRES_*` variable of the calling shell first (docker compose would otherwise let a developer's exported dev secrets
win over the file).

## 2. Images

| Image | Built from | Contents |
|---|---|---|
| `owletly-core` | `services/core/Dockerfile` (context: repository root) | Go multi-stage build (`CGO_ENABLED=0`, `-tags timetzdata`, `-trimpath`, version in `-ldflags`) of `owletly-core` and the `owletly` CLI; Alpine 3.24 runtime, uid 10001, CA certificates, `kb/` at `/srv/owletly/kb` (`OWLETLY_KB_DIR`, the ops console reads it); `OWLETLY_ENV=prod` by default; health check on `/healthz` |
| `owletly-brain` | `services/brain/Dockerfile` | Python 3.12 slim, a virtualenv built in a first stage and copied alone (no pip, no sources); `BRAIN_EXTRAS=llm` by default (the heavy `e5` extra is left out); uid 10001; `/var/lib/owletly-brain` for the AI budget state |
| `owletly-web` | `deploy/prod/web.Dockerfile` (context: repository root, with `kb/legal/drafts/`) | the site (`apps/site`, rendered from the legal drafts at build time) and the three apps built for ONE domain (`OWLETLY_DOMAIN`, default owletly.com): the console calls `https://api.<domain>` (connect's consent cookie lands on the API origin, [connect.md](../architecture/modules/connect.md) §10), ops and checkout call their own origin; `OWLETLY_WEB_META=off` by default leaves Meta's script out of the console's policy (NEW-15; the build fails if it is still there); each app's Caddy site body (`site.caddy`, generated from `deploy/web/headers.ts`); Caddy 2.11 with `deploy/prod/caddy/Caddyfile` |
| `owletly-backup` | `deploy/prod/backup/Dockerfile` | the database image itself (`pgvector/pgvector:pg17`) plus restic, curl and sqlite3: pg_dump and the restore-test cluster are exactly the server's PostgreSQL |

Release tags push all four to GHCR (§8). Locally: `make prod-images PROD_VERSION=dev` (one at a time).

`deploy/web` gained two things for this edge (the header contract is unchanged): `renderCaddySite` (the inside of the
reference Caddy site, imported by the production Caddyfile; `deploy/web/hosts/<app>/site.caddy` are its snapshots) and
`OWLETLY_WEB_META=off|on` (a console policy without Meta's origins), both covered by `deploy/web/edge.test.ts`.

## 3. The stack

`deploy/prod/compose.yml`, always through the wrapper `deploy/prod/compose.sh` (project `owletly`, the env file, the
slots). One command per service: `deploy/prod/compose.sh ps | logs -f core-api | restart caddy`.

### 3.1 Services

| Service | Image | Networks | Publishes | Volumes | Notes |
|---|---|---|---|---|---|
| `caddy` | owletly-web | edge, monitoring (aliases: the public names, for the probes), monui (fixed address `OWLETLY_MONUI_CADDY_IP`, default 10.213.47.10: Grafana's auth-proxy whitelist) | 80, 443 tcp+udp | `caddy_data` (certificates, ACME account), `caddy_config` | TLS, routing (§3.2), the gate's forward-auth, the static apps |
| `gate` | authelia 4.39 | edge, data, monitoring, mail | — | `gate_data` (SQLite: TOTP and WebAuthn devices, encrypted), `./gate/accounts` read-only | §5 |
| `core-migrate` | owletly-core | data | — | — | one-shot `owletly migrate up` as `owletly_owner` (`OWLETLY_MIGRATE_DATABASE_URL`); api and worker start only after it succeeds |
| `db-grants` | pgvector | data | — | — | one-shot after the migration: the monitoring role's column grants (`postgres/grants.sh`) |
| `core-api` | owletly-core `--role=${OWLETLY_CORE_API_ROLE}`: **`all` in the alpha** (API and worker in one process), `api` once live | edge, backend, data, monitoring | — | `sim_state` | runtime login `owletly_app_login` (BUG-0015); read-only root filesystem, all capabilities dropped |
| `core-worker` | owletly-core `--role=worker`, `OWLETLY_CORE_WORKER_REPLICAS` (**0 in the alpha**, 1 once live) | backend, data, monitoring | — | `sim_state` | no HTTP listener: no health check; a failing component stops the process and Docker restarts it |

**One process in the simulator epoch.** The payment and commerce simulators keep their state in memory per process,
so a worker apart from the API could not refund, expire or redeliver what the API's simulator started (the rehearsal
of 2026-12-07: an advance refund failed with `not_found`, a commerce webhook went to a worker that listens on nothing).
`gen-secrets.sh` writes `OWLETLY_CORE_API_ROLE=all` and `OWLETLY_CORE_WORKER_REPLICAS=0`, and `--check` refuses simulator
mode with a split. Graduation splits them (`api` / `1`, §9): live providers keep no state in owletly-core's memory, and
the processes keep each other's caches fresh over NATS (`internal/platform/cachesync`).
| `cli` (profile tools) | owletly-core, entrypoint `owletly` | backend, data | — | `sim_state` | `compose.sh run --rm cli admin create …`, `allowlist add …`, `outbox status`, `alpha status` ([alpha](alpha.md)) — the runtime role only |
| `cli-owner` (profile tools) | owletly-core, entrypoint `owletly` | backend, data | — | `sim_state` | `cli` plus the owner URL (`OWLETLY_MIGRATE_DATABASE_URL`), **only** for what needs the owner: whole-workspace purges (`dev prune-e2e` on a disposable copy, `alpha graduate --confirm`: books' posted ledger is immutable for the runtime role) and `db create-runtime-role` (review 2026-12-08) |
| `brain` | owletly-brain | backend | — | `brain_state` | `OWLETLY_BRAIN_API_KEY` enforced: core sends the same key as a bearer (accounts-and-secrets §7 G1 closed 2026-12-07; the rehearsal saw a call without it refused with 401) |
| `postgres` | pgvector/pgvector:pg17 | data | — | `pg_data` | roles from `postgres/init/10-roles.sh` (§3.5); tuned by `OWLETLY_PG_*` (§4); `synchronous_commit=on`; bind parameters never logged |
| `redis` | redis:7-alpine | data | — | — | password, 128 MB LRU, no persistence (cache, rate limits, gate sessions) |
| `nats` | nats:2-alpine | data, monitoring | — | `nats_data` | JetStream, one user with a password (`nats/nats.conf`) |
| `backup`, `restore-test` (tools) | owletly-backup | data, monitoring, backend / **none** | — | `${OWLETLY_BACKUP_DIR}` (host), gate/caddy/sim read-only | [backups](backups.md) |
| `victoriametrics`, `vmalert`, `alertmanager`, `victorialogs`, `logship`, `grafana`, `blackbox`, `node-exporter`, `postgres-exporter`, `heartbeat` | see [monitoring](monitoring.md) | monitoring (+ monui for the UIs Caddy proxies: VictoriaMetrics, VictoriaLogs, Alertmanager; Alertmanager also on mail). **Grafana is on monui only** (review 2026-12-08) | — | `vm_data`, `vlogs_data`, `grafana_data`, `alertmanager_data`, `logship_state` | |

Networks: `edge` (Caddy and what it proxies), `backend` (application services, internet egress for providers and AI
APIs; fixed name `${OWLETLY_NETWORK:-owletly}` so the AI slot joins it), `data` (**internal**, no internet: Postgres,
Redis, NATS), `monitoring`, `monui` (**internal**: Caddy and the monitoring UIs only; subnet `OWLETLY_MONUI_SUBNET`
10.213.47.0/28 with dynamic addresses from `OWLETLY_MONUI_IP_RANGE` 10.213.47.0/29, so Caddy's fixed address is never
taken; change the three together if the subnet clashes with the host's), `mail` (**internal**: the mail slot, the gate
and Alertmanager). Review 2026-12-08: Grafana believes the gate's `Remote-User` only from Caddy's address on `monui`
(`GF_AUTH_PROXY_WHITELIST`), and the internet-facing mail server is off `monitoring`, where VictoriaMetrics and
VictoriaLogs answer without authentication (`deploy/prod/tests/run.sh` checks both). Every service has a memory limit, `restart: unless-stopped` and json-file logs with the
compose project and service as attributes.

### 3.2 Routing (Caddy)

| Host | Gate | Routes |
|---|---|---|
| `owletly.com` (`www.` redirects) | — | the public site, `apps/site` (the landing and the legal pages the console's sign-in links to, "Lumetrix · Owletly team"; a real 404 for unknown pages) |
| `app.owletly.com` | admins (TOTP) and testers | the console; its API calls go to `api.` |
| `ops.owletly.com` | admins (TOTP) | `/ops/*`, `/v1/*`, `/public/*` → core; the rest the ops app. **The ops API is reachable only here**, behind the gate |
| `pay.owletly.com` | — (A-14) | `/public/*`, `/hooks/*`, `/v1/*` → core (same origin: no CORS preflight on shoppers' phones); the rest the checkout app |
| `api.owletly.com` | — (A-14) | core: `/v1`, `/public`, `/hooks`, `/mcp`, `/healthz`; **404** for `/ops`, `/metrics`, `/readyz` |
| `auth.owletly.com` | — | the gate's sign-in pages |
| `mon.owletly.com` | admins (TOTP) | Grafana `/`, VictoriaMetrics `/vm/`, VictoriaLogs `/logs/`, Alertmanager `/alertmanager/` |
| `mail.owletly.com` | — | 404; only so Caddy holds a certificate for the mail slot's STARTTLS |

Core sees the client address as `X-Real-IP` (Caddy's `{remote_host}`; core trusts it only from a private peer).
Request bodies are capped at 16 MB at the edge (core caps per route). The static apps send exactly the headers and
caching of [web hosting](web-hosting.md) §1 (`site.caddy`).

### 3.3 Slots for the notifications engineer: mail and SMS

`deploy/prod/mail/compose.yml` and `deploy/prod/sms/compose.yml` define the contract (service name, network, ports,
volumes, consumers' variables) with an inert placeholder under a profile; `compose.sh` merges them when present.

| | Mail | SMS |
|---|---|---|
| service | `mail` (on `backend`) | `sms-gateway` (on `backend`) |
| ports | publishes 25, 465, 587, 993 | none (receipts through `api.…/hooks/…` or polling) |
| volumes | `mail_data` (mailboxes, queue), `mail_config` (DKIM keys), `caddy_data` read-only (certificate of `mail.<domain>`) | `sms_data` |
| consumers | core (its own SMTP settings), `OWLETLY_GATE_SMTP_ADDRESS=submission://mail.<domain>:587`, `OWLETLY_ALERT_SMTP_SMARTHOST=mail.<domain>:587` (the certificate's name; the mail server carries it as an alias on `backend` and on the internal `mail` network, where the gate and Alertmanager are — never on `monitoring`, review 2026-12-08) | core over HTTP `sms-gateway:8085` |
| backups | mount them under `/files/mail` in the backup service | `/files/sms` |

Provisioning opens the mail ports with `--mail`. Application-to-person SMS to Bangladeshi numbers must go through a
BTRC-licensed aggregator (ADR-0026 §3, CF-10).

### 3.4 The AI slot (the AI engineer's `deploy/ai/`)

The model server is its **own compose project** on this stack's backend network: set `OWLETLY_AI_PROFILE=vps-8gb`
(or `vps-4gb`, `vps-16gb`; [ai-models](ai-models.md)) in `.env`, fetch the approved model file (`deploy/ai/fetch-model.sh`),
then `deploy/prod/compose.sh ai up -d llm` (deploy.sh does it on every deploy when the profile is set). Put the brain's
AI settings in `deploy/prod/.env.brain` (mode 600, git-ignored), for example `OWLETLY_BRAIN_LLM_CHAIN` and the
self-hosted model's address `http://llm:8080/v1` (names in [ai-models](ai-models.md)); restart `brain`. Without it the
brain runs rules and templates, fully offline.

### 3.5 Database roles (BUG-0015, D-055)

`postgres/init/10-roles.sh` runs once on an empty volume, as the container superuser: `owletly_owner` (owns the
database and every migrated schema, **not** superuser, no CREATEROLE/CREATEDB), `owletly_app` (NOLOGIN, NOBYPASSRLS),
`owletly_app_login` (member of `owletly_app` only: the runtime URL), `owletly_backup` (`pg_read_all_data` + BYPASSRLS,
read-only), `owletly_monitor` (`pg_monitor` + column grants). It pre-creates the extensions (vector, pgcrypto, citext,
pg_trgm, btree_gist, pg_stat_statements), grants `SET ON PARAMETER app.bypass_rls` to the owner (the SECURITY DEFINER
helpers of payments and connect set it; PostgreSQL 15+ refuses that to a non-superuser otherwise), sets a 60 s
statement and 15 s lock timeout on the runtime role and revokes PUBLIC's access to the database. core-api logs
`database role check passed` with `session_user owletly_app_login`, `current_user owletly_app` (the start-up check of
[alpha](alpha.md) §3 refuses anything else in prod).

## 4. Memory (measured) and sizing

Idle stack in the rehearsal (§7, 2026-12-07, `docker stats`, after sign-ins, a backup and a restore test):

| Service | RSS | Limit | | Service | RSS | Limit |
|---|---|---|---|---|---|---|
| grafana | 300-375 MB | 512 MB | | core-api | 23-30 MB | 512 MB |
| victoriametrics | 151 MB | 256 MB | | caddy | 26 MB | 256 MB |
| gate | 133 MB | 256 MB | | core-worker | 24 MB | 512 MB |
| postgres (256 MB shared_buffers) | 95 MB | 1-2 GB | | alertmanager | 20 MB | 64 MB |
| brain (no model) | 46 MB | 384 MB | | vmalert | 18 MB | 96 MB |
| nats | 13 MB | 256 MB | | postgres-exporter | 13 MB | 64 MB |
| node-exporter | 10 MB | 48 MB | | victorialogs | 10 MB | 192 MB |
| logship | 9 MB | 96 MB | | blackbox | 9 MB | 48 MB |
| redis | 4 MB | 192 MB | | backup (idle) / heartbeat | 1 MB / 0.4 MB | 512 / 16 MB |

**About 1 GB in total** idle, before Postgres fills its buffers. Two limits came from these measurements: the gate was
OOM-killed at 128 MB during sign-ins (argon2id hashes with 64 MiB), Grafana restarted in a loop at 192 MB.

| Server | Postgres (`OWLETLY_PG_SHARED_BUFFERS` / `_EFFECTIVE_CACHE_SIZE` / `_MEM`) | Local model | Mail | Fits |
|---|---|---|---|---|
| 4 GB | 512MB / 1536MB / 1g | `vps-4gb` (1.25 GB, sub-1B model) at most | tight | the stack without a model, comfortably |
| 8 GB (default values) | 1GB / 3GB / 2g | `vps-8gb` (2.5 GB, 2B model) | yes | yes |
| 16-24 GB | 2GB / 8GB / 4g | `vps-16gb` (4.5 GB, 4B model) | yes | yes, with room |

`OWLETLY_CORE_API_MEM`, `OWLETLY_CORE_WORKER_MEM` and `OWLETLY_PG_MEM` override the larger limits.

## 5. Access: the sign-in gate (A-13, A-14)

Authelia, self-hosted (ADR-0026 §3; the questionnaire's Cloudflare Access stays the fallback), behind Caddy's
`forward_auth`. Policies (`gate/configuration.yml`): `ops.` and `mon.` only group `admins`, password + TOTP, always;
`app.` admins with TOTP, group `testers` with `OWLETLY_GATE_CONSOLE_POLICY` (`one_factor` by default; `two_factor` once
the gate can mail one-time codes); everyone else denied; `api.`, `pay.` and the site are never gated. Sessions: 2 h
inactivity, 12 h maximum, in Redis; 5 failed sign-ins in 10 minutes ban the account for 30 minutes.

Accounts live in `deploy/prod/gate/accounts/users.yml` (git-ignored, mode 600, mounted **read-only**: the gate can never
rewrite it, and a password changes only through the script):

```bash
deploy/prod/gate/user.sh add ana ana@lumetrix.example admins "Ana"         # prints a one-time password ONCE
deploy/prod/gate/user.sh totp ana                                          # enrol TOTP now: prints the otpauth URI once
deploy/prod/gate/user.sh add mina mina@rangpur-crafts.example testers      # a friendly shop's tester (A-14)
deploy/prod/gate/user.sh list | reset <name> | disable <name> | enable <name> | remove <name> | codes
```

At most three admins (A-13; the script refuses a fourth). Pass passwords and the TOTP URI privately (A-27), never by
email or a group chat; show the URI as a QR code with `qrencode -t ansiutf8 '<uri>'` or type the secret. `codes`
shows the one-time codes the gate wrote to its file while it has no mail. A new file holds one disabled placeholder
(the gate refuses an empty file).

**The gate protects the static apps and the ops API, not the public API** (CF-21): owletly-core also refuses sign-in to
emails off its access list while `OWLETLY_ALPHA=1`, and requires its own two-step login for operators
(`OWLETLY_OPERATOR_MFA=required`). The first operator: `deploy/prod/compose.sh run --rm cli admin create --email … --name …`,
then the access list: `… cli allowlist add <emails> --note "…"` ([alpha](alpha.md) §4-§5).

## 6. Deploy, roll back, smoke

### 6.1 A release

1. Tag `vX.Y.Z` on the default branch: the release workflow runs CI, then pushes the four images to GHCR (§8).
2. Run **deploy alpha** (Actions → deploy alpha → version `vX.Y.Z`, confirm `deploy`; a key holder approves the `alpha`
   environment). It syncs `deploy/` of that tag to `/opt/owletly/deploy` (never `.env`, `.env.brain`, the gate accounts
   or the history), logs the server in to GHCR and runs `deploy/prod/deploy.sh vX.Y.Z`:
   `gen-secrets.sh --check` → `OWLETLY_VERSION` set → `compose pull` (a failed pull changes nothing) → the **signature
   check** → a **backup** of the running database (a failed backup stops the deploy) → `compose up -d --pull never --wait`:
   `core-migrate` as the owner before api and worker, compose recreates what changed → the AI slot when configured →
   `smoke.sh`. By hand on the server: `cd /opt/owletly && deploy/prod/deploy.sh vX.Y.Z`.

   **Signatures** (security.md §11, review 2026-12-08): every `${OWLETLY_IMAGE_PREFIX}/…` image of the release is
   verified by its registry digest with `cosign verify` (installed, pinned, by `provision.sh`) against the keyless
   signature of **this repository's** release workflow on a version tag (`--certificate-identity-regexp
   ^https://github.com/<OWLETLY_RELEASE_REPOSITORY>/.github/workflows/release.yml@refs/tags/v`, issuer GitHub Actions).
   Any failure stops the deploy before anything changes (the env file goes back to the running version), and `up`
   runs exactly the verified local images (`--pull never`): a tag re-pushed by anyone else (a leaked registry token,
   another workflow) is refused. `OWLETLY_RELEASE_REPOSITORY` (`<owner>/<repository>`) comes from `.env`, else from the
   deploy workflow (`$GITHUB_REPOSITORY`); without either the deploy refuses. `OWLETLY_VERIFY_SIGNATURES=off` skips the
   check with a warning — a disposable copy only (`gen-secrets.sh --check` refuses it in live mode).
3. The first deploy only: create the first operator and the access list (§5), configure the public addresses (§6.4).

### 6.2 Smoke test

`deploy/prod/smoke.sh` checks through Caddy, as a browser: `api.` `/healthz` 200 while `/readyz`, `/metrics` and
`/ops/v1` are 404; the site and the checkout load with their CSP (`frame-ancestors 'none'`) and HSTS; `pay.` reaches
core's public API on its own origin; the gate's page loads; `app.`, `ops.` and `mon.` send an anonymous visitor to the
gate (302). With a gate account it signs in (password, TOTP) and loads the console and its hashed assets, the ops app,
the ops API through the gate (core answers 401: its own sign-in), Grafana, VictoriaMetrics, VictoriaLogs and
Alertmanager.

### 6.3 Roll back

`deploy/prod/deploy.sh --rollback` goes back to the last release that came up healthy before the running one
(`deploy/prod/.deploy-history`: `deploy` and `rollback` lines are healthy releases, `failed` lines are attempts that did
not come up). After a **failed** deploy the env file names the failed release (a reboot or `compose.sh up` would start it
again: the script says so) and `--rollback` returns to the release that was running before it; two rollbacks in a row
walk back two releases, never forward again to the one just left (review 2026-12-08).

**A rollback is possible only to a release with the same schema.** Migrations are forward-only ([migrations](migrations.md)
§4, §6) and core's schema guard refuses to start a worker on a database holding migrations its binary does not embed
(BUG-0657); in the alpha, api and worker are **one** process (role `all`), so the whole of owletly-core would stop and
restart in a loop. `--rollback` therefore compares the target image's migrations (`migrate status --json`) with
`platform.schema_migrations` first and **refuses** — nothing changes — when the database is ahead, naming the
migrations. Then: fix forward with a new release, or restore the pre-deploy backup ([backups](backups.md) §4-§5; it loses
everything since). A bad migration: restore from backup ([backups](backups.md) §5).

### 6.4 After the first deploy: public addresses in module settings

Module settings default to localhost (D-748). Set them once in the ops console (Modules → settings, global):
connect `callback_base_url` = `https://api.owletly.com` (the public origin of `/public` and `/hooks`; landing links and
webhook registrations use it), connect `console_url` = `https://app.owletly.com/apps`, payments `connect_return_url` =
`https://app.owletly.com/payments/providers`, billing `console_billing_url` = `https://app.owletly.com/billing`.

## 7. Rehearsal on a workstation

`deploy/prod/rehearse.sh up | check | walk | e2e | down | all` (`make rehearse`, `rehearse-up`, `-check`, `-walk`, `-e2e`,
`-down`) runs the production stack next to a running dev stack without touching it: project `owletly-rehearsal`, its own
volumes and network, Caddy on `127.0.0.1:18080/18443` only, the reserved test domain **`owletly.test`** (owletly-core
refuses `*.localhost` in prod), Caddy's own CA (`OWLETLY_CADDY_GLOBAL=local_certs`), a smaller Postgres,
`OWLETLY_PROBE_MODULE=https_2xx_insecure`. Nothing listens beyond 127.0.0.1. `rehearse.compose.yml` adds what only a
rehearsal has: a mail catcher (Mailpit, `http://127.0.0.1:18025`) answering as `mail.owletly.test` with a certificate from
Caddy's CA, so owletly-core and Alertmanager send exactly as on the server (STARTTLS, certificate checked); owletly-core
on `127.0.0.1:18081` for the E2E suite; Caddy's root certificate for the services that verify the catcher.

| Command | What it does |
|---|---|
| `up` | a rehearsal env file (`OWLETLY_REHEARSAL_DIR`, default `deploy/prod/rehearsal/`, git-ignored; core's SMTP and Alertmanager's mail pointed at the catcher), the four images built one at a time with the CI Dockerfiles, `up --wait` |
| `check` | a gate admin (TOTP with `user.sh totp`) and a tester; `smoke.sh` signed in; core's role check, `/readyz`, `cli outbox status`; a backup and the restore test; memory per service (`report.txt`) |
| `walk` | `deploy/prod/walk.sh`, the alpha walk of the [go-live checklist](alpha-go-live-checklist.md) §7 through the public names: the first operator (CLI, emailed invitation, own password, `403 mfa_required`, two-step login, ops through the gate); a tester workspace and the demo shop (emailed invitation); closed sign-up, an off-list email refused, the gate's tester boundaries; an order end to end (own product, Banglish chat, checkout on `pay.`, bKash TEST payment, no Nagad, shield, courier webhook, delivered, books); feedback with a screenshot (ops, `support@`); SMS through the simulator and email through SMTP (`notify.send_test`); every scrape target and probe up; an alert fired (the brain stopped), emailed and resolved; a backup and the restore test of that data (`walk.txt`; `OWLETLY_WALK_SKIP_ALERT=1` skips the ~4-minute alert) |
| `e2e` | the E2E suite against this copy ([e2e §1.1](e2e.md#11-against-a-copy-of-the-production-stack)): an operator with two-step login and the demo shop's owner and accountant made the production way (passwords from the emailed invitations); `E2E_RUN=<regex>` picks scenarios |
| `down` | removes the containers, volumes, the rehearsal's gate accounts and files |

**Recorded 2026-12-07** (this machine, alongside the dev stack and `supabase_db_rolestash`, untouched):

* First round (platform engineer): every smoke check, the role check, `/readyz`, the backup and the restore test, every
  scrape target, the alert path from vmalert to Alertmanager. It found and fixed: `up --wait` failing on a one-shot
  nobody waited for (db-grants), the non-superuser migration failure on `SET app.bypass_rls` (§3.5), the
  empty-ACME-email Caddy failure, the gate's empty-accounts and root-owned-file failures, two memory limits (§4), the
  probes' 401 from the gate, once-a-day metrics invisible to instant alert rules ([monitoring](monitoring.md) §3) and a
  log shipper filter that dropped every record ([monitoring](monitoring.md) §5).
* Second round (release engineer, after every engineer's work of the alpha phase was in): `up`, `check`, `walk` and
  `e2e` from empty volumes, images rebuilt after each fix. Final results: `check` passed (smoke anonymous and signed in
  with TOTP, role check, `/readyz`, backup, restore test); `walk` passed all 74 checks (its alert step: the brain stopped,
  InternalServiceDown fired in Alertmanager about 2.5 minutes later, reached the alert mailbox by email with STARTTLS
  and resolved once the brain was back); `e2e` passed every scenario on the copy (24 tests, 62 sub-tests, about two
  minutes); `cli alpha graduate` (dry run) refused on the live gates, as it must in the alpha, and listed the alpha
  workspaces. core-api as one process: about 25 MB idle, 107 MB after the E2E suite (limit 512 MB). It found and fixed: `gate/user.sh add` appending an account in several
  writes, so the gate could load it without its groups line (every page "forbidden"; now one atomic rename, tested), and
  the gate missing a change made within a second of the previous one (a removed-then-added account unknown to it; changes
  are now spaced, tested);
  the gate and Alertmanager could not reach the mail server (it sat on `backend` only; it now carries `mail.<domain>` on
  `monitoring` too, tested); Alertmanager could not trust a private CA (`OWLETLY_ALERT_SMTP_CA_FILE`, the rehearsal
  only); the operator was not told when a tester's one-time password had been emailed (ops and the CLI now say so);
  `notify.send_test` answering with the message as it was before the attempt; owletly.com served a hand-written
  placeholder instead of `apps/site` (the legal pages the console's sign-in links to were missing); the E2E suite could
  not run on a production copy (no dev seed, two-step login, closed sign-up, links on the public names). The E2E run
  on the copy then found what only a split api / worker shows: a settings change, a flag or a **kill switch** reached
  the worker only after its cache TTL (5-10 s), so orders were assessed with the old policy and a killed module kept
  consuming events — every process now announces such changes over NATS (`internal/platform/cachesync`); an operator's
  AU workspace was created in BDT on Asia/Dhaka (ops now takes the country's defaults, as sign-up does); the notify
  module wore owlKEEPER's colour instead of Owletly's; five SECURITY DEFINER helpers (closer's Meta consent routing,
  Meta health sweep and ops panel; connect's landing-link routing and sweep) read forced-RLS tables without
  `app.bypass_rls`, so under the production roles they returned nothing (Meta's TEST consent page said "expired";
  migrations closer 0010 and connect 0015, and a test that checks every such function); the payment and commerce
  simulators keep their state per process, so a separate worker could not refund an advance or deliver a simulated
  webhook (the alpha now runs owletly-core as one process, §3.1).

## 8. CI

| Workflow | When | What |
|---|---|---|
| `ci.yml` | every push to master / `feat/**`, every PR; called by release | Go: the dev infrastructure (`docker compose up --wait`), gofmt, vet, `go test -p 2` with Postgres + pgvector, Redis and NATS JetStream, govulncheck · Python: ruff + pytest (`make test`) · web: `npm ci`, typecheck, lint (apps, packages and `deploy/`), tests (deploy/web included), build, and the alpha console build without Meta's origins · deploy: `deploy/prod/tests/run.sh` (with core's own config validation of the generated secrets), `deploy/web/validate.sh`, actionlint, **every action pinned by commit SHA** (`.github/scripts/check-pinned-actions.sh`) · web also runs the official app scaffolds' tests (`node --test 'integrations/apps/*/test/*.test.*'`) |
| `release.yml` | tag `v*` | CI, then the four images to `ghcr.io/<owner>/owletly-{core,brain,web,backup}` (tags `vX.Y.Z`, `sha-<sha>`), SBOM and provenance, keyless cosign signature. Repository variables `OWLETLY_DOMAIN`, `OWLETLY_WEB_META` (`off` until live Meta connect is approved, F-2) |
| `deploy-alpha.yml` | manual (version + "deploy") | §6.1, in the `alpha` environment |

**Secrets of the `alpha` environment:** `ALPHA_SSH_HOST`, `ALPHA_SSH_USER` (`deploy`), `ALPHA_SSH_KEY` (the CI deploy key,
private half), `ALPHA_SSH_KNOWN_HOSTS` (`ssh-keyscan -t ed25519 <host>`, checked by a key holder), `GHCR_READ_USER` and
`GHCR_READ_TOKEN` (a classic PAT with `read:packages` only, while the packages are private). Give the environment
required reviewers (the two key holders, A-16). `deploy/prod/tests/run.sh` checks: gen-secrets (formats, idempotence,
`--check`, `--rotate`, never printing a value), the gate accounts script, the alert renderer (amtool), the compose model
(only Caddy publishes, the runtime role, the brain key toggle, the env file beating exported variables, `OWLETLY_ALPHA`
staying empty), the Caddyfile (fmt, adapt), the gate (validate-config), VictoriaMetrics, vmalert, blackbox, Fluent Bit,
the dashboards, shellcheck, and `provision.sh --dry-run` on a throwaway Ubuntu.

## 9. Graduation to live (ADR-0026 §1)

The same hosts, a new epoch. ADR-0026 is binding; [alpha](alpha.md) §10 has core's `owletly alpha graduate` command and
its live gates. On this stack:

1. Freeze the alpha; announce the end to testers; export what the Genesis review needs. Then the inventory:
   `compose.sh run --rm cli alpha graduate` (dry run) lists what the alpha holds and the live gates (on the alpha's
   configuration the platform gates refuse, as they must; [alpha](alpha.md) §10); keep the output. Do **not** run
   `--confirm` here: the in-place purge serves disposable copies ([alpha](alpha.md) §10.1); the live epoch starts from
   the fresh data plane below, and `cli alpha status` on it (step 5) must show the platform gates passing.
2. A final backup (`compose.sh run --rm backup backup`); keep alpha backups only as long as the tester notice allows,
   then delete the restic repositories (a new repository and `RESTIC_PASSWORD` for the live epoch).
3. Stop the stack: `deploy/prod/compose.sh down` and drop the data plane:
   `docker volume rm owletly_pg_data owletly_nats_data owletly_sim_state owletly_gate_data` (Redis keeps nothing).
4. `deploy/prod/gen-secrets.sh --rotate` (every secret new; the old file is kept as `.env.rotated-<time>` until the
   smoke test, then destroyed with the old values in the password manager). Set `OWLETLY_INTEGRATIONS_MODE=live`, split owletly-core
   (`OWLETLY_CORE_API_ROLE=api`, `OWLETLY_CORE_WORKER_REPLICAS=1`), empty
   `OWLETLY_ALPHA=` (compose passes it as it is, never a default), keep every provider gate off.
5. Rebuild the web image for live (`OWLETLY_WEB_META=on` only when F-2 is approved), deploy (§6.1): fresh roles,
   migrations, then the first admins again (§5).
6. Smoke test, plus: the TEST tools and the simulator webhooks answer 404; no alpha row exists; a backup and a restore
   test of the new epoch pass.

## 10. Limitations

- **One server** is a single point of failure (ADR-0026 accepts it for the alpha); before real money: point-in-time
  recovery and a warm standby ([backups](backups.md) §6).
- **The worker has no metrics endpoint** (`--role=worker` opens no HTTP listener): its queue health comes from the
  database (`owletly_outbox_*`, `owletly_jobs_*`). A worker-side `/metrics` (core change) would add job and relay counters.
- **Images are not pinned by digest** and Python dependencies are not hash-locked (security.md §11): pin digests in
  `compose.yml` and add a lock file before live money.
- **No edge rate limiting** (stock Caddy has none): core's per-route limits apply ([ADR-0018](../adr/0018-edge-and-ingress.md)).
- The gate's users file is read-only to the gate: no self-service password change or reset; admins reset with
  `user.sh reset`.
- Caddy's access log is off on purpose (checkout link tokens are in paths); core logs requests by route pattern.
