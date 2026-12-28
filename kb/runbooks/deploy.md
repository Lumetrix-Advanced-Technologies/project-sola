# Runbook — Deploying Owletly on one server (the alpha on the production system)

> Status: **Living** · Owner: Platform / infra · Created 2026-12-07 · Reviewed 2026-12-08 (§6.1 signatures, §6.3 rollback
> rules, §9 one graduation procedure with alpha §10, `cli-owner`) · Reviewed 2026-12-11 (D-1122 cost- and user-friendly
> set-up: the guided installer §1.4, DNS at Spaceship §1.5, the doctor §1.6, server profiles §4, the free outside view
> §3.6, SMS by email and the alpha phone §3.3, the installer rehearsed in an 8 GB VM §7.2) · Reviewed 2026-12-28 (the front
> end and the back end hosted apart: the web stack §1.10, the DNS target map §1.5, [ADR-0034](../adr/0034-front-end-and-back-end-hosted-apart.md)) · Design: [ADR-0026](../adr/0026-alpha-on-production-and-sovereign-stack.md)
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

2026-12-11 (D-1121 to D-1127): the set-up is **cost-friendly and user-friendly** (D-1122): the smaller server (8 GB, the
`small` profile) by default, a **guided installer** of a few commands, a **free outside heartbeat** instead of a second
VPS, owletly.com's DNS at **Spaceship** (D-1127), and SMS for the team phase by **email and the alpha-only Android
phone** (D-1126).

> **Start here.** On a fresh Ubuntu 24.04 VPS, as root: `git clone <repository> /opt/owletly && /opt/owletly/deploy/prod/setup.sh`
> (§1.4). It asks for the domain, the two key holders' SSH keys and emails, an optional SMTP relay and the alert
> channel, and does the rest. Then `deploy/prod/doctor.sh` (§1.6) says what is still missing, in plain words. The
> [go-live checklist](alpha-go-live-checklist.md) starts with "Alpha in 10 steps".

Contents: 1 The server (1.4 the guided installer, 1.5 DNS at Spaceship, 1.6 the doctor, 1.7 public origins, 1.8 behind a load balancer or a CDN, 1.9 which web apps the edge serves, 1.10 the front end and the back end on separate servers) · 2 Images · 3 The stack (3.6 the
outside view) · 4 Memory and server profiles · 5 Access · 6 Deploy, roll back, smoke · 7 Rehearsal on a workstation (7.2 the
installer in an 8 GB VM) · 8 CI · 9 Graduation to live · 10 Limitations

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

**Decision (D-1122, 2026-12-11):** start on **OVHcloud VPS-2** (4 vCores, 8 GB, 75 GB NVMe, about S$11 a month ex GST:
the cheapest Singapore VPS with port 25 open) with the **`small` server profile** (§4); move to **VPS-4** (8 vCores,
24 GB, 200 GB, about S$30) and the `large` profile only when the measured need appears (§4.2). OVHcloud offers an in-place
upgrade to a bigger model (no downgrade; check at order time). **No second VPS**: the outside view is Healthchecks.io's free plan
(§3.6) and the off-site backup copy goes to a Backblaze B2 bucket (first 10 GB free; [backups](backups.md) §1); the watch
VPS of ADR-0026 §2 stays an option (§3.6). Alpha running cost: about **US$9-10 a month** (VPS-2 about US$8.5, domain
about US$1, backups US$0 under 10 GB) instead of US$30-35.

### 1.2 Provisioning (once, then whenever the script changes)

The guided installer (§1.4) runs this step for you; this is what it does, and how to do it by hand.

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
4. **DNS** at Spaceship (§1.5): `deploy/prod/dns.sh` prints every record. Caddy gets Let's Encrypt certificates by
   itself once the A records resolve (HTTP-01 / TLS-ALPN-01, so ports 80 and 443 must be open). No HSTS preload (NEW-25).

### 1.3 Secrets and settings: `deploy/prod/.env`

**The template is [`deploy/prod/.env.example`](../../deploy/prod/.env.example)**: every setting and secret the stack reads, grouped
(identity of the server, release and mode, generated secrets, operators, each external service, monitoring), with what is
required, what has a default and what stays off until a founder opens the account. Nothing of it is typed by hand except
the external services' values; the rest comes from the installer and `gen-secrets.sh`. Commerce, Meta and payment
credentials are **not** environment variables: they are entered in the ops console and sealed in the vault (§5.7 of the template).

The installer's `secrets` step (§1.4) does this and sets what it asked (domain, image registry, server profile, alert
channel, relay, heartbeat). By hand, as `deploy` in `/opt/owletly` (the deploy workflow syncs `deploy/` there, §6):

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
`OWLETLY_ALPHA=1` with live mode, an unknown `OWLETLY_SERVER_PROFILE` (§4), `OWLETLY_IMAGES=local` (images built or
loaded on the server, §6.1) unless signatures are declared off and never in live mode, and the alpha-only Android SMS
route with live mode (D-1126). `--rotate` replaces every secret (graduation, §9). Then copy every secret into
the two-holder password manager (A-16); the root keys (`OWLETLY_VAULT_KEY`, `OWLETLY_PII_PEPPER`, `RESTIC_PASSWORD`)
also into offline escrow: losing them makes saved platform logins, the fraud network and every backup unrecoverable.

**At rest, the env file is encrypted (beta E10, D-1687; `deploy/prod/secrets/secrets.sh`).** The plaintext `.env` exists on
the server only (mode 600, the deploy user's). Its escrow is a **sops + age** copy, `<server>.env.sops`, in a **private
repository** (the checkout `OWLETLY_SECRETS_DIR`, `/opt/owletly/secrets` on a server): values encrypted, key names and
order readable, so a change reviews as a diff of names. Recipients are the two custodians (A-16) and each server
(`recipients.txt` → `secrets.sh recipe` → `.sops.yaml`); the custodians' age identities are escrowed in Bitwarden
("Owletly ops", items `age identity c1` / `c2`), a server's identity stays on that server (`secrets.sh keygen <server>`
as the deploy user, `/etc/owletly/age/deploy.txt`; a rebuilt server gets a new one and `updatekeys` re-wraps the files).
Install the tools with `sudo deploy/prod/secrets/secrets.sh install` (sops: one pinned release, checksum verified; age:
the distribution's package). After `gen-secrets.sh` or any change to `.env`: `secrets.sh encrypt` (refuses a file that
is not mode 600 and an output in which a value is still readable), commit the `.env.sops`. On a server (a rebuild, the
standby, a restore): `secrets.sh decrypt` writes `.env` (600) after `gen-secrets.sh --check` passes on the decrypted
file and keeps the previous one as `.env.previous`; `secrets.sh check <file>` verifies a committed file (sops metadata,
every value encrypted, recipients as in `.sops.yaml`). **Rotations with an overlap** (accounts-and-secrets.md §5):
`secrets.sh rotate jwt` writes `OWLETLY_JWT_SECRET=k2:<new>,k1:<old>` — tokens are signed with the first key and carry its
`kid`, every key verifies, so sessions survive the restart — and `secrets.sh retire jwt` drops the old key after 12 h;
`secrets.sh rotate pepper` writes `OWLETLY_PII_PEPPER=2:<new>,1:<old>` and crm's rewrap job moves every contact to the new
version (hourly, or now with the ops action `crm.rewrap_pepper`), then `secrets.sh retire pepper`. Nothing in the script
prints a value; `deploy/prod/tests/run.sh` drives every command against fake `sops` and `age-keygen`.

Edit by hand afterwards (all optional at first; the installer and its `watch`, `offsite`, `mail` and `sms-phone`
commands set them): `OWLETLY_ACME_EMAIL`, the alert channel (`OWLETLY_ALERT_TELEGRAM_*`,
`OWLETLY_ALERT_EMAIL_TO` + `OWLETLY_ALERT_SMTP_SMARTHOST`), `OWLETLY_HEARTBEAT_URL` (Healthchecks.io, §3.6), the off-site
backup (`OWLETLY_BACKUP_REMOTE_REPO`, `OWLETLY_BACKUP_S3_*`, [backups](backups.md) §1), `OWLETLY_SERVER_PROFILE` (§4),
`OWLETLY_AI_PROFILE` (§3.4), `OWLETLY_GATE_CONSOLE_POLICY` (§5). The brain's AI settings go in `deploy/prod/.env.brain`
(§3.4). **The env file is the only source:** `compose.sh` drops any `OWLETLY_*`, `RESTIC_*`, `AWS_*`, `ANTHROPIC_*` and
`POSTGRES_*` variable of the calling shell first (docker compose would otherwise let a developer's exported dev secrets
win over the file).

### 1.4 The guided installer: `deploy/prod/setup.sh` (D-1122)

One command on a fresh Ubuntu 24.04 VPS, as root, from a clone of the repository (never `curl … | sh`: you run the
script you can read, from the commit you chose):

```bash
git clone <repository> /opt/owletly        # a read-only deploy key or token while the repository is private
/opt/owletly/deploy/prod/setup.sh           # add --dry-run first to see every step without changing anything
```

**It asks only for** the domain (`owletly.com`), the **two key holders' emails and SSH public keys** (A-16: a `.pub`
file or the pasted key; private keys are refused; the fingerprints are shown before anything changes), an **optional
SMTP relay** (empty = Owletly's own mail server, P2-12), and the **alert channel** (email addresses and/or a Telegram
group chat id and bot token; optionally the Healthchecks.io ping URL, §3.6). Every question has an option, so
`--yes` with options asks nothing (the rehearsal does this, §7.2); secrets come from the environment
(`OWLETLY_SETUP_SMTP_PASSWORD`, `OWLETLY_SETUP_TELEGRAM_TOKEN`), never from the command line.

**What it does, in order** (each step is remembered in `deploy/prod/.setup/done`; a second run skips what is done and
continues where the first stopped; `--from <step>` redoes a step and the ones after it):

| Step | What | How |
|---|---|---|
| `provision` | the server: the `deploy` user (both holders' keys), a sudo account per key holder (named after the email), SSH keys only and no root login, ufw (22, 80, 443; the mail ports with the own mail server), fail2ban, security updates, Docker, cosign, swap, `dig` and `qrencode` | `provision.sh` (§1.2); it warns to check `ssh <holder>@<ip>` in a new terminal before closing the root session |
| `place` | the stack at `/opt/owletly` owned by `deploy` (copies `deploy/` when the clone is elsewhere; never model files) | rsync |
| `secrets` | every internal secret (never printed) and the settings: domain, image registry (from the clone's GitHub origin), server profile, alert channel, relay, `OWLETLY_ACME_EMAIL` (holder 1) | `gen-secrets.sh`, then `--check` |
| `dns` | prints the records for Spaceship (§1.5) and waits until the A records answer with this server's address (Enter to check again, `skip` to go on: Caddy keeps retrying) | `dns.sh --check --web-only` |
| `images` | `registry` (default when the checkout has a `v*` tag or `--version`): checks access, asks for a `read:packages` token only when the packages are private; `build`: builds the four images here (no release yet; 20-30 minutes on 4 vCPU; unsigned, `OWLETLY_IMAGES=local`); `local`: images loaded with `docker load` (a rehearsal) | `docker manifest inspect`, `compose.sh build` |
| `start` | pull, verify signatures, migrate, start, smoke test; a smoke failure while certificates wait for DNS is reported and the step still counts | `deploy.sh <version>` (§6) |
| `admins` | the two key holders as the first admins (A-13): a gate account (one-time password and the TOTP QR code, shown once, with a pause between the two holders) and an Owletly operator (`cli admin create`: emailed when mail works, else shown once) | `gate/user.sh`, `compose.sh run --rm cli` |
| `mail` | Owletly's own mail server when port 25 is open, the reverse DNS is `mail.<domain>` and Caddy holds `mail.<domain>`'s certificate; otherwise it says what to fix and stays **pending** (nothing breaks: one-time passwords are shown instead) | `setup.sh mail` later finishes it (§3.3) |

Then it prints the next steps: `doctor.sh`, `setup.sh watch`, `setup.sh offsite`, the testers, the CI deploy key.

| Later, one command each | What |
|---|---|
| `setup.sh status` | which steps are done; profile, images, mail, heartbeat, off-site, SMS route |
| `setup.sh mail` | the own mail server (port 25, reverse DNS, mailboxes, DKIM, the gate's and Alertmanager's mail), then the DKIM record for Spaceship ([email and SMS](email-and-sms.md) §2) |
| `setup.sh watch` | the outside heartbeat URL (Healthchecks.io) and the drill (§3.6) |
| `setup.sh offsite` | the off-site bucket (Backblaze B2 by default, Cloudflare R2 or any S3), then a first backup that must say "off-site yes" |
| `setup.sh sms-phone` / `--remove` | the alpha-only Android phone SMS route, step by step (D-1126; [email and SMS](email-and-sms.md) §5); `--remove` before graduation |
| `setup.sh profile small\|large` | switch the server profile after resizing the VPS (§4.2) |

Options: `--domain`, `--holder EMAIL=KEYFILE` (twice), `--holder-name`, `--smtp-relay host:port --smtp-user`,
`--own-mail`, `--alert-email`, `--alert-telegram-chat`, `--heartbeat-url`, `--profile small|large`, `--ipv4` (behind
NAT), `--ssh-from CIDRS`, `--images registry|build|local`, `--version`, `--image-prefix`, `--from STEP`, `--yes`,
`--dry-run`; for a rehearsal on a `.test` domain only: `--local-certs` (Caddy's own CA) and `--skip-mail-checks`. The
answers (no secrets) are in `deploy/prod/.setup/answers` (root, mode 600; git-ignored; the deploy workflow never
syncs over it).

### 1.5 DNS at Spaceship (D-1127), and Cloudflare later

owletly.com is registered at **Spaceship** and its DNS stays there (no second account). `deploy/prod/dns.sh` prints
every record as a table for Spaceship's panel (**Advanced DNS → DNS records → Custom records → + Add record**), with
this server's address:

| Records | Host | Value |
|---|---|---|
| A (and AAAA when the server has IPv6) | `@`, `www`, `app`, `ops`, `pay`, `api`, `auth`, `mon`, `mail`, `mta-sts` | the server |
| CAA | `@` | `0 issue "letsencrypt.org"` (only Caddy's CA; `OWLETLY_CAA_ISSUERS` adds a CDN's), `0 issuewild ";"` (no wildcard certificates), `0 iodef "mailto:security@<domain>"` |
| MX | `@` | `mail.<domain>`, priority 10 |
| TXT (SPF) | `@` and `mail` | `v=spf1 mx -all`, `v=spf1 a -all` |
| TXT (DKIM) | `owl1._domainkey` | the mail server's key (after `setup.sh mail`; dns.sh `--from-container`) |
| TXT (DMARC, MTA-STS, TLS-RPT) | `_dmarc`, `_mta-sts`, `_smtp._tls` | as [email and SMS](email-and-sms.md) §3 |
| PTR | — | `mail.<domain>`, set in the **VPS provider's** panel, not at Spaceship |

Spaceship's rules (checked 2026-12-11 against its public API schema at docs.spaceship.dev; its help pages refuse
automated reading): record types A, AAAA, ALIAS, CAA, CNAME, HTTPS, MX, NS, PTR, SRV, SVCB, TLSA, TXT; **Host** is the
name without the domain and `@` the domain itself; TTL 60-3600 seconds (start at 300 while setting up, raise to 3600
after a quiet week); a TXT value is one string up to 65,535 characters, typed **without quotes** (the DKIM key fits in
one record); CAA takes a flag, a tag (`issue`, `issuewild`, `iodef`) and a value; a CNAME at `@` becomes an ALIAS
(flattening). By default every name is an A record to this one server; **`OWLETLY_DNS_<NAME>`** points a name elsewhere
(below). Delete Spaceship's
parking or forwarding records for `@` and `www` first (two answers split the traffic). `dns.sh --check` asks
1.1.1.1 and prints, under each missing record, the exact row to add; `--format json` prints the same records as
Spaceship's API payload (`PUT https://spaceship.dev/api/v1/dns/records/<domain>` with an API key limited to
`dnsrecords:write`) — **not yet used against the live API**, the panel is the tested path.

**With the site and the demo on Vercel** (2026-12-21, [web hosting §3.2](web-hosting.md#32-vercel)) three names leave the server;
every other record above stays as it is:

| Host | Record | Instead of |
|---|---|---|
| `@` | the A record Vercel shows for `owletly.com` | the server's A **and AAAA** (an AAAA left behind sends IPv6 visitors to the server) |
| `www` | the CNAME Vercel shows for `www.owletly.com` | the server's A and AAAA |
| `demo` | the CNAME Vercel shows for `demo.owletly.com` | nothing: a new name |

- Copy the values from Vercel's **Domains** page; they can differ per project.
- The MX, SPF and CAA records at `@` stay. The CAA record allows Let's Encrypt, which Vercel uses too; if Vercel reports a
  CAA problem, add the issuer it names rather than deleting the record.
- The site can go live before the server exists: add only these three rows, and the server's rows when it is ready.
- **Tell `dns.sh` and `doctor.sh`**: `OWLETLY_EDGE_SITE=off`, `OWLETLY_DNS_APEX=A:<Vercel's address>` and
  `OWLETLY_DNS_WWW=CNAME:<Vercel's name>` (the target map above; until 2026-12-28 they could only report `@` and `www`
  as wrong). Moving back is `OWLETLY_EDGE_SITE=on`, the two lines removed and the DNS change.

**Names hosted elsewhere: the target map** (hosting-topology DEP-13, 2026-12-28; `deploy/prod/targets.sh`). One setting per
name in `deploy/prod/.env`, read by `dns.sh` (the records it prints and checks), `doctor.sh` (where it checks each
certificate) and `smoke.sh` (where it checks each app, §6.2):

| `OWLETLY_DNS_<NAME>` | Record | Used for |
|---|---|---|
| unset or `server` | A (and AAAA) to this server | the default; a web app that is off this edge (§1.9) defaults to `external` |
| `A:<ipv4>[,<ipv6>]` | A (and AAAA) to that address | the web stack on another server (§1.10) |
| `CNAME:<target>` | CNAME (at the apex an ALIAS: Spaceship flattens it; the zone file writes a CNAME, which Cloudflare flattens on import) | a static host or a CDN (Vercel, Netlify, Cloudflare Pages, CloudFront) |
| `external` | none: "Not listed", with what to do | a host that gives its own record and is not checked from here |

NAME is `APEX`, `WWW`, `APP`, `OPS`, `PAY`, `API`, `AUTH`, `MON`, `STATUS` or `OPS_API` (`ops-api.`, listed only with
`OWLETLY_EDGE_OPS_API=on`, §1.10); `mail.` and `mta-sts.` always point here (MX, PTR). **`OWLETLY_CAA_ISSUERS`** (space or
comma separated, default `letsencrypt.org`) lists every CA the CAA record allows: Caddy here and on the web stack uses
Let's Encrypt, as Vercel and Netlify do; Cloudflare's proxied certificates come from Google Trust Services or SSL.com
(`pki.goog ssl.com`), CloudFront's from ACM (`amazon.com`). Without its CA in the record a CDN cannot get a certificate.
`gen-secrets.sh --check` refuses a value of another form. With the site on Vercel, for example: `OWLETLY_EDGE_SITE=off`,
`OWLETLY_DNS_APEX=A:<the address Vercel shows for the apex>` and `OWLETLY_DNS_WWW=CNAME:<the name Vercel shows for
www>`; `dns.sh --check` and `doctor.sh` then check those names where they now are instead of failing them.

**Moving DNS to Cloudflare later** (optional; for example with R2 backups or a hosted gate): create the site in a
Lumetrix Cloudflare account (free), import `dns.sh --format zone` (DNS → Records → Import and Export), set **every
record to "DNS only"** (grey cloud: mail and the ACME challenges must reach the server directly), turn DNSSEC off at
Spaceship if it is on, change the nameservers at Spaceship (Domain → Nameservers → Custom) to Cloudflare's two, wait
for propagation, run `doctor.sh`, then turn DNSSEC on at Cloudflare. Lower the TTLs to 300 the day before.

### 1.6 The doctor: `deploy/prod/doctor.sh`

Read-only; as root or `deploy`, any time. It checks the settings (`gen-secrets.sh --check`), every container (state,
health, out-of-memory kills, restart loops), **DNS** as the internet sees it (`dns.sh --check`: web, CAA and, with the
own mail server, the mail records and the PTR), the **certificates** Caddy serves for every host (issuer and days
left; a self-made one on a real domain is a failure), **mail** (the server runs, port 25 out, the mailbox passwords
file still lying around), **ports** (80/443 listening, ufw on with what Owletly needs and warns about anything
else), **memory** (the server's size for its profile, available memory, swap, containers above 90% of their limit),
**disk**, **backups** (the last local and off-site backup and restore test, from the metrics), the **outside
heartbeat** and alert channels, and the **SMS** route (the Android phone is flagged as alpha-only). Every FAIL and WARN
carries a one-line fix in plain English; the exit status is 1 when anything FAILs. `--only dns,tls` runs some checks.

### 1.7 Public origins: the API, the web apps and CORS

owletly-core builds every absolute link from configuration, never from a request's `Host` header. Each origin is one
variable ([`.env.example`](../../deploy/prod/.env.example) §1.1); `compose.yml` passes each as
`${VAR:-<its label of OWLETLY_DOMAIN>}`, so the defaults are exactly the bundled edge's names and a `.env` line overrides
one without editing compose (hosting-topology WEB-5, EDGE-10, DEP-12):

| Variable | Default | What uses it |
|---|---|---|
| `OWLETLY_PUBLIC_API_URL` | `https://api.<domain>` | the OAuth issuer, the MCP endpoint and metadata, payment and billing returns, IPNs and callbacks, connect's OAuth redirect and webhooks (left at its development default), shield's and closer's public pages |
| `OWLETLY_PUBLIC_BASE_URL` | `https://pay.<domain>` | the checkout's public links |
| `OWLETLY_CONSOLE_URL` | `https://app.<domain>` | every link back into the merchant console: password reset and invitations, notify's e-mails, autopilot approvals, stop links and digests, payments and billing returns, connect's landing page (`/apps`), the MCP consent screen |
| `OWLETLY_OPS_URL` | `https://ops.<domain>` | operator links in team mail |
| `OWLETLY_CORS_ORIGINS` | the console, ops and checkout origins above | the web origins allowed to call the API |
| `OWLETLY_CORS_CREDENTIAL_ORIGINS` | the console origin above | the origins that get credentialed CORS (connect's consent-binding cookie) |

Rules owletly-core enforces at start with `OWLETLY_ENV=prod`:

- **The API needs its own origin.** `OWLETLY_PUBLIC_API_URL` is required (EDGE-8) and is an origin with no path (EDGE-13):
  `/v1`, `/public`, `/hooks`, `/ops/v1`, `/oauth`, `/.well-known` and `/mcp` all live at the root of the host, the OAuth
  issuer has no path, and connect's `callback_base_url` cannot carry one. Use a subdomain such as `api.<domain>`;
  hosting it at `https://example.com/api` behind a prefix-stripping proxy is not supported.
- Every origin is https and not local (`OWLETLY_PUBLIC_API_URL`, `OWLETLY_PUBLIC_BASE_URL`, `OWLETLY_CONSOLE_URL` and
  `OWLETLY_OPS_URL`; `localhost`, `*.localhost` and loopback addresses are refused); `OWLETLY_CONSOLE_URL` and
  `OWLETLY_OPS_URL` have no path (the console is served at a host root).
- `OWLETLY_CONSOLE_URL`, when it is not the API's own origin, must be in `OWLETLY_CORS_CREDENTIAL_ORIGINS` (the default
  list follows it). Otherwise every API call from the console would fail CORS, which the console reports as "Could not
  reach the server".
- Without `OWLETLY_CONSOLE_URL` or `OWLETLY_OPS_URL` (a deployment that does not use the bundled compose), core guesses
  and logs a warning at start for each: the console is the first `OWLETLY_CORS_CREDENTIAL_ORIGINS` entry (only the
  console gets credentialed CORS), else `app.` of the checkout's parent domain; the ops console is `ops.` of it.
- Origins compare without case, as browsers send them (lower-case); write them lower-case anyway.

**Hosting a web app elsewhere** (a CDN, a static host, another domain; [web hosting §3.3](web-hosting.md#33-one-build-any-api-the-runtime-configuration-and-the-release-artefacts)):
serve the release's `owletly-web-<app>-<tag>.tar.gz` (or a build of your own), pointed at the API with
`node configure.mjs dist --api-url https://api.<domain>` when it is not the one the build names; set its origin here
(`OWLETLY_CONSOLE_URL` for the console, `OWLETLY_PUBLIC_BASE_URL` for the checkout; the CORS lists follow unless they
are set too), take its host off the bundled edge (§1.9), and `compose.sh up -d core-api core-worker caddy`. Ops stays on
the bundled edge. The edge (Caddy) still answers only the `<label>.<domain>` names: moving the **API** to another host
needs its own proxy in front of core, and the web apps pointed at it with `configure.mjs` (no rebuild since
hosting-topology WEB-2). A Vercel preview URL is not allowed unless it is listed.

**After moving a web app or the API, clear the addresses set by hand.** A module setting an operator set wins over
these variables, so a value left from before the move keeps sending people to the old host. Earlier versions of §6.4
and the go-live checklist had operators set connect `callback_base_url` and `console_url` by hand; any of these may
also have been set: notify `console_url` and `ops_url` (notify's e-mails, and identity's password reset and invitation
links), identity `oauth.consent_url`, payments `connect_return_url` and `return_base_url`, billing `console_billing_url`
and `public_api_base_url`, connect `callback_base_url` and `console_url`, shield `webhook_base_url`. In the ops console
(Modules → settings, global) reset each to its default (empty, or connect's and shield's localhost default, which a
production server resolves from the deployment) unless it is meant to point elsewhere. Health helps for the console:
with `OWLETLY_CONSOLE_URL` (or `OWLETLY_OPS_URL`) set, a module's console setting on another origin degrades that
module's health (`stale_console_urls` in notify, identity, connect, payments and billing names it). API-side settings
are not checked (the checkout's host also proxies `/public` and `/hooks`, so another origin there can be right): check
them by hand when the API moves.

**The voice gateway follows the API.** `deploy/voice/compose.voice.yml` defaults the gateway's callback allow-list
(`OWLETLY_VOICE_CALLBACK_HOSTS`) to `OWLETLY_PUBLIC_API_URL` when it is set (the gateway keeps the origin's host), else
`api.<domain>`, so shield's call results still reach core after the API moved. Recreate the voice slot after the
change (`compose.sh voice up -d`); an explicit `OWLETLY_VOICE_CALLBACK_HOSTS` still wins.

### 1.8 Behind a load balancer or a CDN: client address, probes and draining

With the bundled stack Caddy is the edge: nothing sits in front of it, core is reached only by Caddy over the Docker
network, and every setting below stays unset ([`.env.example`](../../deploy/prod/.env.example) §1.2). They matter when
the API server gets a CDN or a load balancer in front of it, or when something other than the bundled Caddy forwards to
core (hosting-topology EDGE-1, EDGE-5, EDGE-11, DEP-14):

| Variable | Read by | Default | Set it when |
|---|---|---|---|
| `OWLETLY_EDGE_TRUSTED_PROXIES` | Caddy | empty: trust no proxy | a CDN or load balancer sits **in front of Caddy**: its ranges, space separated (`private_ranges` for one on the private network; Cloudflare publishes its list) |
| `OWLETLY_EDGE_CLIENT_IP_HEADER` | Caddy | `X-Forwarded-For` | that proxy puts the client in another header (`CF-Connecting-IP` behind Cloudflare) |
| `OWLETLY_TRUSTED_PROXIES` | core | loopback and the private ranges | something on the private network other than Caddy could reach core (narrow it to the proxies' addresses), or a load balancer forwards to **core itself** (list it); `none` = no proxy at all |
| `OWLETLY_CLIENT_IP_HEADER` | core | `X-Forwarded-For` | that load balancer sets `X-Real-IP`, `CF-Connecting-IP` or `True-Client-IP` instead |
| `OWLETLY_ADMIN_ADDR` | core | empty: `/readyz` and `/metrics` on `:8080` | anything but the bundled Caddy forwards to `core-api:8080`: `:9090` moves the two to their own listener; the scrape job, the internal probe and the heartbeat follow it |
| `OWLETLY_DRAIN_DELAY` | core | `0s` | a load balancer that polls `/readyz` forwards to core itself: on SIGTERM `/readyz` answers 503 `draining` for this long while requests are still served, then the 25 s graceful shutdown runs; at most `5s` in this compose file (30 s stop grace period; `gen-secrets.sh --check` refuses more) |

**The client address.** Rate limits per IP (core's `/public`, `/hooks`, `/oauth` and MCP limits, Caddy's edge limits),
audit rows, the access log and `OWLETLY_OPS_ALLOWED_CIDRS` all use one client address. Caddy resolves it
(`{client_ip}`: the TCP peer, or with `OWLETLY_EDGE_TRUSTED_PROXIES` the trusted proxy's header read strictly from the
right) and sends it to core in both `X-Real-IP` and `X-Forwarded-For`, replacing whatever the client sent. Core believes
a forwarding header only from a trusted peer (`OWLETLY_TRUSTED_PROXIES`) and reads `X-Forwarded-For` from the right,
skipping trusted proxies, so an address a client writes at the left is never taken; `X-Real-IP` counts only when it is
the configured header. Behind a CDN without these settings every shopper would share the CDN's few addresses (and get
429s together); with a load balancer in front of core and the wrong header, a client could pick its own address.

- **CDN or load balancer → Caddy → core** (the usual case): set `OWLETLY_EDGE_TRUSTED_PROXIES` (and the header), then
  `compose.sh up -d caddy`. Core needs nothing: it trusts Caddy on the private network. Caddy also keeps a trusted
  proxy's `X-Forwarded-Host` and `X-Forwarded-Proto` when it forwards, and most CDNs pass a client's own on. So the gate
  check (the Caddyfile's `gate` snippet) always names the visitor's own host and `https`, whatever came in. Without that,
  a client's `X-Forwarded-Host: auth.<domain>` would open every gated host, since everyone may open `auth.` (review of
  batch T5, 2026-12-28; the web stack's edge does the same).
- **Load balancer → core directly** (a deployment of your own without Caddy in front of core): set
  `OWLETLY_TRUSTED_PROXIES` to the load balancer's addresses, `OWLETLY_CLIENT_IP_HEADER` to its header,
  `OWLETLY_ADMIN_ADDR` (otherwise `/readyz` and `/metrics` are public: only the bundled Caddy hides them) and
  `OWLETLY_DRAIN_DELAY` (at least its health-check interval times its unhealthy threshold). Keep `/healthz` on `:8080`
  as its liveness check and `/readyz` on the admin port as readiness if it can probe another port.

The edge limits count per Caddy instance (in memory): with two edges each counts on its own. Core's limits run in Redis
and are the shared ones.

### 1.9 Which web apps the edge serves

The bundled owletly-web image serves the four web apps next to the API (hosting-topology WEB-6, DEP-6). Each app's site
block is optional ([`.env.example`](../../deploy/prod/.env.example) §1.3), so a front-end release does not have to be an
edge deploy, and the same image can run as the API's edge alone:

| Variable | Host | Default |
|---|---|---|
| `OWLETLY_EDGE_SITE` | `<domain>` and `www.<domain>` (apps/site) | `on` |
| (each, also) | `web`: the host stays here (TLS, the gate, the API routes) and its files come from the web stack on this host (§1.10) | |
| `OWLETLY_EDGE_CONSOLE` | `app.<domain>` | `on` |
| `OWLETLY_EDGE_OPS` | `ops.<domain>` (with `/ops`, `/v1`, `/public` to core, behind the gate) | `on` |
| `OWLETLY_EDGE_CHECKOUT` | `pay.<domain>` (with `/public`, `/hooks`, `/v1` to core) | `on` |

`off` leaves that host out of the Caddyfile: its DNS record can point at a static host or a CDN serving the release's
archive for that app ([web hosting §3.3](web-hosting.md#33-one-build-any-api-the-runtime-configuration-and-the-release-artefacts)),
and Caddy no longer asks Let's Encrypt for its certificate. `api.`, `auth.`, `mon.`, `status.`, `mail.` and `mta-sts.`
always stay. `OWLETLY_EDGE_OPS=on` with the others `off` is the **admin edge** of a split deployment (ops behind the
gate, the API, monitoring): the usual API server once the front end is hosted elsewhere. All four `off` is an
**API-only edge** without an ops console (the image adapts without any app body: `web.Dockerfile` checks it). Any
other value names a snippet that does not exist and Caddy refuses to start, like `OWLETLY_GATE_CONSOLE`;
`gen-secrets.sh --check` names it first.

- **Ops is same-origin only** (A-13; hosting-topology WEB-3, EDGE-4, DEP-5). Its API (`/ops/v1`) is routed through
  `ops.<domain>` on this edge, behind the gate, and `api.<domain>` refuses it (404), so a copy of the ops build on a
  static host or a CDN would have no API. The default stays: ops on this edge (the **admin edge**). The one other place
  it can live is the web stack on another server, which gates `ops.<domain>` through this gate and forwards the ops API
  to the gated `ops-api.<domain>` here (`OWLETLY_EDGE_OPS_API=on`, §1.10). `OWLETLY_EDGE_OPS=off` without that means no
  ops console at all; `--check` accepts it with a warning, and admins use the CLI (`compose.sh run --rm cli admin …`).
- **Monitoring, `doctor.sh` and `dns.sh` follow the switches.** An app that is `off` is left out of the blackbox
  probes of job `probe-public` (so `PublicEndpointDown` does not page for a name this Caddy no longer serves, and the
  public status page lists only what this server serves), `compose.sh` gives its name on the monitoring network back
  to public DNS (Caddy's alias for it becomes `<app>.edge-off.invalid`), `doctor.sh` lists it as `skip` instead of
  asking this Caddy for its certificate, and `dns.sh` writes no A record for it (the table and the zone file say "Not
  listed": add the record the static host or CDN gives you). Watch that app where it is hosted (the CDN's own status;
  the watch VPS can probe it from outside). The CAA records at the apex cover those names too: a host whose CA is not
  Let's Encrypt needs its CA added.

- **The console off the edge, with the gate on**, is gated only by the web stack on another server, which asks this
  gate over https (`OWLETLY_GATE_REMOTE=on`, §1.10): `--check` refuses `OWLETLY_EDGE_CONSOLE=off` with
  `OWLETLY_GATE_CONSOLE` on otherwise. A static host or a CDN cannot ask the gate, so a console there needs
  `OWLETLY_GATE_CONSOLE=off` and only core's own access list keeps others out ([alpha §5](alpha.md#5-the-console-access-list-a-14)):
  whether the alpha's console may leave the gate is a founders' decision (hosting-topology DEP-7).
- **The checkout off the edge** takes `pay.<domain>`'s `/public`, `/hooks` and `/v1` with it: payment providers' return
  URLs and webhooks must name the API host (`https://api.<domain>/hooks/…`, the defaults since EDGE-7) before the move,
  and the checkout is pointed at the API (`configure.mjs --api-url https://api.<domain>`), which then sees its origin in
  `OWLETLY_CORS_ORIGINS` (the default list follows `OWLETLY_PUBLIC_BASE_URL`).
- Apply with `compose.sh up -d caddy`. Put the app's host back with `on` (or the line removed) and the same command.
- **The smoke test follows the switches** (§6): `smoke.sh` reads them from the env file and lists an app that is `off`
  as `skip` instead of asking this Caddy for a host it no longer serves, so a deploy of an API-only or admin edge
  passes. Smoke-test that app where it is now hosted (its page loads, its `owletly-config.json` names the API, the
  console shows no unreachable-API banner).


### 1.10 The front end and the back end on separate servers: the web stack

The founder decided on 2026-12-28 to host the front end and the back end apart
([ADR-0034](../adr/0034-front-end-and-back-end-hosted-apart.md)). The web apps (the site, the console and the
checkout; ops when asked) are a deployment of their own, the **web stack** (`deploy/web/stack/`). The API stays the **API
stack** (`deploy/prod/`): core's api and worker, the brain, the data services, the gate, monitoring, the status page and
the voice slot. The web stack serves the owletly-web image's own files: the release's bytes, the same ones its archives
hold ([web hosting §3.3](web-hosting.md#33-one-build-any-api-the-runtime-configuration-and-the-release-artefacts)). It
points them at the API at deploy time with `configure.mjs`, so nothing is rebuilt (`stage` copies them out of the
image, `configure` points them at the API and makes them current in one rename, `edge` serves them; web hosting §3.4).

| Layout | On the API server (`deploy/prod/.env`) | The web apps | For |
|---|---|---|---|
| **Combined** (the default, unchanged) | nothing | the API's edge serves them from its own image | the alpha on one VPS |
| **Two stacks on one host** | `OWLETLY_EDGE_SITE`, `_CONSOLE`, `_CHECKOUT=web` (`_OPS=web` too, if wanted) | the web stack's `local` layout, a second compose project: `compose.sh web up -d` (project `owletly-web`; `deploy.sh` brings it up with each release). The API's edge keeps the names, the certificates, the gate and the API routes (the checkout and ops stay same-origin) and forwards the rest to it over the shared network (`compose.web.yml`, `OWLETLY_WEB_UPSTREAM`) | front-end files apart from the API's edge, still one host |
| **The web stack on another server** | `OWLETLY_EDGE_SITE`, `_CONSOLE`, `_CHECKOUT=off`; `OWLETLY_GATE_REMOTE=on` while the console is gated; `OWLETLY_DNS_APEX`, `_WWW`, `_APP`, `_PAY=A:<web server>` (§1.5); `OWLETLY_PROBE_EXTERNAL_APPS=on` | the web stack's `remote` layout on its own server: Caddy with its own certificates, the console and the checkout cross-origin to `api.` | a second VPS (or a VM) for the front end |
| **A static host or a CDN** | `OWLETLY_EDGE_<APP>=off`, `OWLETLY_DNS_<NAME>=CNAME:…`, `OWLETLY_CAA_ISSUERS` | the release's archive ([web hosting §3.3](web-hosting.md#33-one-build-any-api-the-runtime-configuration-and-the-release-artefacts)) | the site and the demo (Vercel); the console only once the founders decide its gate may go (DEP-7) |

**The web stack on another server, step by step.**

1. The web server: Ubuntu 24.04 with Docker and the compose plugin, cosign (the version `provision.sh` pins), the
   firewall open for 22, 80 and 443 only, a registry login as on the API server. Clone the repository, then
   `install -m 600 deploy/web/stack/.env.example deploy/web/stack/.env` and fill in `OWLETLY_DOMAIN`,
   `OWLETLY_IMAGE_PREFIX`, `OWLETLY_RELEASE_REPOSITORY` and `OWLETLY_ACME_EMAIL` (the file holds no secret). The
   apps it serves are `OWLETLY_WEB_SITE`, `_CONSOLE` and `_CHECKOUT` (on by default) and `OWLETLY_WEB_OPS` (off).
   **Treat this server like the admin edge.** The gate's session cookie is set on `<domain>`, so every visitor's
   browser sends it here, admins' two-factor sessions included ([security](../architecture/security.md), "The web
   server is inside the admin trust boundary"). Whoever controls this server can open `mon.` and pass the gate to
   `ops.`. Keep it patched (unattended upgrades, as `provision.sh` sets them on the API server), with SSH keys only
   for the same named people, no other workloads, and its own provider account access as tight as the API server's. The
   same holds for any static host or CDN that serves a name under `<domain>`.
2. The API server: `OWLETLY_GATE_REMOTE=on` (while `OWLETLY_GATE_CONSOLE` is on) and `OWLETLY_DNS_<NAME>=A:<the web
   server's IPv4>` for the names that move; `gen-secrets.sh --check`, then `compose.sh up -d caddy`. Set
   `OWLETLY_GATE_CONSOLE` to the same value on both servers. The API server's value is the decision, and the web
   server's is what is applied. If it is off on the web server but on here, the console is served to everyone.
   `web.sh check` and `web.sh smoke` print a note when it is off there. `smoke.sh` here checks `app.` where browsers
   reach it, through `OWLETLY_DNS_APP` or, when that is unset, through public DNS.
3. The web server: `deploy/web/stack/web.sh check` (what it will serve, the gate, the API each app is pointed at), then
   `deploy/web/stack/web.sh deploy <the API server's release tag>`: the version written, the image pulled and its
   signature verified (cosign, as `deploy.sh`), staged, configured, made current, Caddy reloaded, then the smoke test.
   Each Caddy load serves one release whole: its `site.caddy` (the headers) and its `root.caddy` (its own files,
   `releases/<id>/srv/<app>`). Between the switch and the reload the previous release is still served, files and
   headers alike. If the reload fails five times, `web.sh` exits 1 and the edge stays a release behind. Find the cause
   (`web.sh logs edge`), then run `web.sh exec -T edge caddy reload --config /etc/caddy/Caddyfile --adapter caddyfile`
   (or `web.sh up -d`) and `web.sh smoke`. On the API's host the commands are `compose.sh web …` and `smoke.sh`. Three
   older releases are kept, so the one still served survives up to three more switches without a reload.
4. DNS: `deploy/prod/dns.sh` on the API server prints the records with the web server's address for those names. Change
   them at Spaceship (TTL 300 the day before). The web server's Caddy gets their certificates as soon as they point at
   it (port 80 open there). `web.sh smoke` then passes through the public names, and so does `deploy/prod/smoke.sh` on
   the API server, which checks each name where `OWLETLY_DNS_<NAME>` points.
5. The API server: `OWLETLY_EDGE_SITE`, `_CONSOLE`, `_CHECKOUT=off` and `OWLETLY_PROBE_EXTERNAL_APPS=on`, then
   `compose.sh up -d caddy victoriametrics`: its edge stops serving and renewing those names, and monitoring probes them
   over the internet where they are now.
6. Each release: `deploy.sh <tag>` on the API server first (migrations and the API, which stays compatible with the
   previous release's web apps), then `web.sh deploy <tag>` on the web server. A rollback of the web apps is
   `web.sh deploy <older tag>`.
7. Back: on the API server `OWLETLY_EDGE_<APP>=on` (or the line removed), the `OWLETLY_DNS_*` lines removed,
   `compose.sh up -d caddy`, the DNS records back.

Moving an app to another server under **the same host name** keeps its origin: sessions, the console's service worker
and the tills' offline queues stay where they are, and the DNS switch is the only change. A new host name is a new
origin: follow [web hosting §8](web-hosting.md#8-change-a-web-apps-origin) first (drain the tills).

**The gate stays the API server's** (A-13, A-14; hosting-topology DEP-7). Its accounts, sessions and TOTP devices live on
the API server (local SQLite and Redis). The web stack's edge asks it over https: `forward_auth` to
`https://auth.<domain>/api/authz/forward-auth` with the visitor's cookie and the visitor's host, scheme, path and method
in `X-Forwarded-*`. The host and scheme it names are always the visitor's own, even behind a CDN or load balancer it
trusts (`OWLETLY_WEB_TRUSTED_PROXIES`): a client's forged `X-Forwarded-Host: auth.<domain>` is replaced. With
`OWLETLY_GATE_REMOTE=on` the API's `auth.` site passes those headers to the gate. Off (the default), `auth.` refuses
every outside check with 403, so a web edge set up to ask it serves nothing behind the gate: it fails closed. `smoke.sh`
checks both answers, and `web.sh smoke` checks the gate's answer to its own edge. Before 2026-12-28 the off setting
answered for `auth.` itself, which lets everyone in. The gate's
session cookie is set on `<domain>`, so it reaches `app.<domain>` wherever that is served, and the gated console must be
exactly `app.<OWLETLY_DOMAIN>` (`web.sh check` refuses another). While `auth.` does not answer, the web edge serves
nothing behind the gate (it fails closed). A static host or a CDN cannot ask the gate (above). One admin edge holds the
gate, so its storage need not move to Postgres; a second admin edge would need that first.

**Ops** stays on the API server's edge by default: same-origin, behind the gate (A-13), the admin edge. To serve it from
the web stack instead: `OWLETLY_WEB_OPS=on` there, and on the API server `OWLETLY_EDGE_OPS=off`,
`OWLETLY_EDGE_OPS_API=on`, `OWLETLY_GATE_REMOTE=on` and `OWLETLY_DNS_OPS=A:<web server>`. The web edge gates
`ops.<domain>` through `auth.` and forwards `/ops`, `/v1` and `/public` to the API server's `ops-api.<domain>` with the
visitor's cookie, where the gate checks it again. Ops stays same-origin in the browser, so it needs no credentialed
CORS, and core's own checks (platform admin, operator MFA, `OWLETLY_OPS_ALLOWED_CIDRS`) still decide. Core then sees the
web server as the client: with `OWLETLY_OPS_ALLOWED_CIDRS` set, trust the web server on the API's edge
(`OWLETLY_EDGE_TRUSTED_PROXIES=<its address>/32`, §1.8) so the admins' own addresses count. That trust does not reach
the gate: `ops-api.`'s check names `ops-api.<domain>` itself, whatever forwarded host the web server sends.

**The roles, and what stays together** (hosting-topology DEP-16; [overview §7.3](../architecture/overview.md#73-hosting-roles-adr-0034)):

| Role | Runs | Constraint |
|---|---|---|
| web stack | Caddy and the apps' files (`deploy/web/stack`) | none: any server, a static host or a CDN for the ungated apps |
| admin edge | the API server's Caddy (`api.`, `auth.`, `mon.`, `status.`, `mta-sts.`, `mail.`; `ops.` by default; `ops-api.` when on), the gate, monitoring | one machine: the gate's sessions and TOTP devices are local, Grafana trusts the gate's user only from Caddy's fixed address, the status page reads the local VictoriaMetrics (DEP-7) |
| api, worker | `owletly-core --role=api` and `--role=worker` (role `all` in the alpha) | one process in simulator mode (DEP-3); one Postgres, Redis and NATS |
| data | Postgres, Redis, NATS | the private Docker network today |
| brain | owletly-brain (and the AI slot) | on core's network (DEP-10) |
| voice | the voice gateway (`deploy/voice`) | its own project; can already run elsewhere |

Ops is same-origin only (DEP-5): on the admin edge or on the web stack through `ops-api.`. The backend's modules stay one
process group on one database ([overview §10.3.1](../architecture/overview.md#1031-transaction-coupled-ports-hosting-topology-mod-1-adr-0034)).
Splitting the backend across hosts (variable upstreams, WireGuard or TLS, per-host monitoring, backups and secrets) was
left out by the founder on 2026-12-28 (hosting-topology §6, batches 8-11).

**Watching a web stack elsewhere** (DEP-8): `OWLETLY_PROBE_EXTERNAL_APPS=on` probes its names from the API server over
the internet (job `probe-public`: `PublicEndpointDown` and the status page), `doctor.sh` checks its certificates and
`smoke.sh` its pages where `OWLETLY_DNS_<NAME>` points. The web server's own CPU, disk and logs are not collected by the
API server's monitoring (no metrics or log ingest from other hosts yet): use the provider's graphs, or the watch VPS.

**Rehearse it** on a workstation: `rehearse.sh split` (§7) runs the two stacks on one host as two compose projects
behind the rehearsal's Caddy and smoke-tests them; `split off` undoes it. The remote layout needs public names for its
certificates, so a workstation cannot rehearse it end to end; `deploy/prod/tests/run.sh` serves its edge against a stub
gate and core ("web stack served for real").

## 2. Images

| Image | Built from | Contents |
|---|---|---|
| `owletly-core` | `services/core/Dockerfile` (context: repository root) | Go multi-stage build (`CGO_ENABLED=0`, `-tags timetzdata`, `-trimpath`, version in `-ldflags`) of `owletly-core` and the `owletly` CLI; Alpine 3.24 runtime, uid 10001, CA certificates, `kb/` at `/srv/owletly/kb` (`OWLETLY_KB_DIR`, the ops console reads it); `OWLETLY_ENV=prod` by default; health check on `/healthz` |
| `owletly-brain` | `services/brain/Dockerfile` | Python 3.12 slim (pinned by digest), a virtualenv built in a first stage and copied alone (no pip, no sources); every package from `requirements.lock` (`pip-compile --generate-hashes`: the runtime dependencies with the `llm` extra plus the build back end; `pip install --require-hashes`, the project itself `--no-deps --no-build-isolation`; the heavy `e5` extra is left out); uid 10001; `/var/lib/owletly-brain` for the AI budget state |
| `owletly-web` | `deploy/prod/web.Dockerfile` (context: repository root, with `kb/legal/drafts/`) | the site (`apps/site`, rendered from the legal drafts at build time) and the three apps built for ONE domain (`OWLETLY_DOMAIN`, default owletly.com): the console calls `https://api.<domain>` (connect's consent cookie lands on the API origin, [connect.md](../architecture/modules/connect.md) §10), ops and checkout call their own origin; each with its `owletly-config.json` and the site's, the console's and the checkout's URLs of the domain (the cross-app links; the release also ships the same builds as archives, [web hosting §3.3](web-hosting.md#33-one-build-any-api-the-runtime-configuration-and-the-release-artefacts)); each app's site block optional at run time (§1.9); `OWLETLY_WEB_META=off` by default leaves Meta's script out of the console's policy (NEW-15; the build fails if it is still there); each app's Caddy site body (`site.caddy`, generated from `deploy/web/headers.ts`); Caddy 2.11 with `deploy/prod/caddy/Caddyfile` |
| `owletly-backup` | `deploy/prod/backup/Dockerfile` | the database image itself (`pgvector/pgvector:1.0.0-pg17`, pinned by digest) plus restic, curl, sqlite3 and one exact pgBackRest build: pg_dump, the archiver and the restore-test cluster are exactly the server's PostgreSQL |

Release tags push all four to GHCR (§8). Locally: `make prod-images PROD_VERSION=dev` (one at a time).

**Every third-party image is pinned by digest** (beta E14, supply chain): in `compose.yml`, the slot files
(`mail/compose.yml`, `sms/compose.yml`, and since beta D4 `deploy/ai/compose.ai.yml`: the llama.cpp server
`ghcr.io/ggml-org/llama.cpp:server-v1.1.1`, written literally so no env file can swap the image that answers shoppers),
`rehearse.compose.yml`, `backup/Dockerfile` and `services/brain/Dockerfile` each
image that this repository does not build itself is written `<name>:<exact tag>@sha256:<digest>` — a tag can be moved
by whoever controls the repository or steals its token, a digest cannot, and docker pulls exactly it. The exact tag
beside the digest says what the digest is, so a bump reads as `2.15.4 → 2.15.5` in the diff. `deploy/prod/images.sh
list | check | bump` is the tooling (§8): `check` resolves every tag at its registry (Docker Hub, GHCR, Quay, anonymously)
and fails when a reference is unpinned or its digest is not what the tag serves today; `bump` rewrites exactly the
digests and pins what is unpinned. Owletly's own images are not pinned here: `deploy.sh` verifies their signatures by
digest at deploy time. The brain's Python packages are pinned the same way by `services/brain/requirements.lock`
(`make lock`, `make lock-check` in CI), resolved at the cutoff the lock records on its first line
(`# uploaded-prior-to:`, pip's `--uploaded-prior-to`): CI's check fails only when `pyproject.toml` changed without a
re-lock, never because a package published a release. The base images of `services/core/Dockerfile` and
`deploy/prod/web.Dockerfile` are pinned by digest and checked by `images.sh` like the rest.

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
mode with a split. Both simulators also write their state to the `sim_state` volume (`OWLETLY_SIM_STATE_DIR`; the payment
simulators since 2026-12-12, BUG-0861), so a restart — every deploy — no longer loses open TEST payment sessions or
the captures a later refund needs; the one-process rule stays for the commerce simulator's webhooks. Graduation splits them (`api` / `1`, §9): live providers keep no state in owletly-core's memory, and
the processes keep each other's caches fresh over NATS (`internal/platform/cachesync`).
| `cli` (profile tools) | owletly-core, entrypoint `owletly` | backend, data | — | `sim_state` | `compose.sh run --rm cli admin create …`, `allowlist add …`, `outbox status`, `alpha status` ([alpha](alpha.md)) — the runtime role only |
| `cli-owner` (profile tools) | owletly-core, entrypoint `owletly` | backend, data | — | `sim_state` | `cli` plus the owner URL (`OWLETLY_MIGRATE_DATABASE_URL`), **only** for what needs the owner: whole-workspace purges (`dev prune-e2e` on a disposable copy, `alpha graduate --confirm`: books' posted ledger is immutable for the runtime role) and `db create-runtime-role` (review 2026-12-08) |
| `brain` | owletly-brain | backend | — | `brain_state` | `OWLETLY_BRAIN_API_KEY` enforced: core sends the same key as a bearer (accounts-and-secrets §7 G1 closed 2026-12-07; the rehearsal saw a call without it refused with 401) |
| `postgres` | **owletly-backup** (`pgvector/pgvector:pg17` + pgBackRest + restic, one signed release image for the database, its archiver and the restore tools; beta E8, 2026-12-23), entrypoint `docker-entrypoint.sh` | data | — | `pg_data`, `pg_socket` (its socket directory, shared with `backup`), `pitr_local` (a rehearsal's archive), tmpfs `/var/spool/pgbackrest` | roles from `postgres/init/10-roles.sh` (§3.5); tuned by `OWLETLY_PG_*` (§4); `synchronous_commit=on`; bind parameters never logged; `archive_mode=on` with `archive_command` = the image's `pgbackrest-archive-push.sh` (a no-op until `OWLETLY_PITR=on`, [backups](backups.md) §6), `archive_timeout` 900 s. It follows releases, so a deploy restarts the database for a few seconds; `OWLETLY_PG_IMAGE_VERSION=<tag>` pins it to one release when that is unwanted (the pinned tag must be a signed release too) — **for one deploy only**: pinned, the archiver and the `backup` service run two pgBackRest builds, so the pin comes out at the next deploy ([backups](backups.md) §6) |
| `redis` | redis:7-alpine | data | — | — | password, 128 MB LRU, no persistence (cache, rate limits, gate sessions) |
| `nats` | nats:2-alpine | data, monitoring | — | `nats_data` | JetStream, one user with a password (`nats/nats.conf`) |
| `backup`, `restore-test` (tools) | owletly-backup | data, monitoring, backend / **none** | — | `${OWLETLY_BACKUP_DIR}` (host), gate/caddy/sim read-only; `backup` also `pg_data` read-only, `pg_socket` and `pitr_local` (pgBackRest's nightly full and the restore test's restore to a second) | [backups](backups.md); `OWLETLY_PITR`, `OWLETLY_STANDBY` (the standby watcher) |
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
| `ops-api.owletly.com` (only with `OWLETLY_EDGE_OPS_API=on`, §1.10) | admins (TOTP) | `/ops/*`, `/v1/*`, `/public/*` → core; 404 otherwise: the API of an ops console the web stack serves |
| `auth.owletly.com` | — | the gate's sign-in pages; with `OWLETLY_GATE_REMOTE=on` also the forward-auth checks of the web stack on another server (§1.10) |
| `mon.owletly.com` | admins (TOTP) | Grafana `/`, VictoriaMetrics `/vm/`, VictoriaLogs `/logs/`, Alertmanager `/alertmanager/` |
| `mail.owletly.com` | — | 404; only so Caddy holds a certificate for the mail slot's STARTTLS |
| `mta-sts.owletly.com` | — | `/.well-known/mta-sts.txt`: the mail server's MTA-STS policy (`OWLETLY_MTA_STS_MODE` testing → enforce; 2026-12-11); 404 otherwise |

An app set to `web` (§1.10) keeps its row: the gate and the API routes as above, its files from the web stack on this
host. Core sees the client address Caddy resolved (`{client_ip}`, the TCP peer while Caddy trusts no proxy), in
`X-Forwarded-For` (and `X-Real-IP`), which it believes only from a private peer; a CDN in front of Caddy is §1.8.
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

Provisioning opens the mail ports with `--mail` (the installer passes it unless a relay was given). The installer's
`mail` step (or `setup.sh mail` later) starts the server once port 25 is open, the reverse DNS is `mail.<domain>` and
Caddy holds its certificate, creates the mailboxes and the DKIM key (`deploy/mail/setup.sh`), points the gate and
Alertmanager at it as `alerts@`, and prints the DKIM record for Spaceship. Caddy serves the MTA-STS policy at
`mta-sts.<domain>` itself (2026-12-11; `OWLETLY_MTA_STS_MODE` testing → enforce).

**SMS for the team phase: both routes (D-1126).** Owners and testers get **email** (the own mail server, or the relay)
**and**, when the team wants real SMS, the **alpha-only Android phone route**: `deploy/prod/setup.sh sms-phone` opens
UDP 51820, builds the tunnel image locally (`owletly-local/owletly-sms-tunnel:1`, never pulled, unaffected by releases),
prints the phone's WireGuard QR code, takes the gateway app's user name, password and webhook signing key (hidden
input, only into `.env`), starts the tunnel, restarts core and registers the receipts webhook; the step-by-step phone
set-up is [email and SMS](email-and-sms.md) §5. Application-to-person SMS to Bangladeshi numbers must go through a
BTRC-licensed aggregator (ADR-0026 §3, CF-10): owletly-core refuses the phone route in live mode, `gen-secrets.sh
--check` refuses it with live mode before a deploy changes anything, and `owletly alpha graduate` refuses while it is
configured — `setup.sh sms-phone --remove` takes it away before graduation (§9).

### 3.3a The voice slot (`deploy/voice/`, beta A13)

Owletly's voice gateway (Asterisk and owletly-voice-gateway) is its **own compose project** too, on the same backend
network and with the same `.env`: `deploy/prod/compose.sh voice build` then `deploy/prod/compose.sh voice up -d`, after
setting its secrets ([voice.md](voice.md) §3). deploy.sh does not start or update it: both images are built on the server
from the checkout (`owletly-local/…`, never pulled; their base images are pinned by digest in images.sh), so a change to
`services/telephony-gateway` is `compose.sh voice build && compose.sh voice up -d`. Without a SIP trunk (gate G2) it is
optional: shield's voice confirmation is off by default (D-1683) and nothing calls it.

### 3.4 The AI slot (the AI engineer's `deploy/ai/`)

The model server is its **own compose project** on this stack's backend network: set `OWLETLY_AI_PROFILE=vps-8gb`
(or `vps-4gb`, `vps-16gb`; [ai-models](ai-models.md)) in `.env`, fetch the approved model file (`deploy/ai/fetch-model.sh`),
then `deploy/prod/compose.sh ai up -d llm` (deploy.sh does it on every deploy when the profile is set). Put the brain's
AI settings in `deploy/prod/.env.brain` (mode 600, git-ignored), for example `OWLETLY_BRAIN_LLM_CHAIN` and the
self-hosted model's address `http://llm:8080/v1` (names in [ai-models](ai-models.md)); restart `brain`. Without it the
brain runs rules and templates, fully offline. **On the small server the model is off by default** (D-1122): the small
profile leaves exactly the `vps-8gb` profile's 2.5 GB free (§4.1), so it is switched on only when the AI engineer's
scorecard picks a model that fits it (D-1125); a model that needs `vps-16gb` means the large profile first.

### 3.5 Database roles (BUG-0015, D-055)

`postgres/init/10-roles.sh` runs once on an empty volume, as the container superuser: `owletly_owner` (owns the
database and every migrated schema, **not** superuser, no CREATEROLE/CREATEDB), `owletly_app` (NOLOGIN, NOBYPASSRLS),
`owletly_app_login` (member of `owletly_app` only: the runtime URL), `owletly_backup` (`pg_read_all_data` + BYPASSRLS,
read-only), `owletly_monitor` (`pg_monitor` + column grants). It pre-creates the extensions (vector, pgcrypto, citext,
pg_trgm, btree_gist, pg_stat_statements), grants `SET ON PARAMETER app.bypass_rls` to the owner (the SECURITY DEFINER
helpers of payments and connect set it; PostgreSQL 15+ refuses that to a non-superuser otherwise; no other custom
parameter may appear in a function's `SET` clause, see [migrations](migrations.md) §1, and
`TestMigrationsApplyAsNonSuperuserOwner` migrates with exactly this script's grants and extensions), sets a 60 s
statement and 15 s lock timeout on the runtime role and revokes PUBLIC's access to the database. core-api logs
`database role check passed` with `session_user owletly_app_login`, `current_user owletly_app` (the start-up check of
[alpha](alpha.md) §3 refuses anything else in prod).

### 3.6 The outside view, without a second VPS (D-1122)

Monitoring on the monitored box cannot report its own death (ADR-0026 §2). Instead of renting a watch VPS:

| | What | Free plan (checked 2026-12-11) | What it ever sees |
|---|---|---|---|
| **Healthchecks.io** (default) | the dead-man's switch: the `heartbeat` service GETs its ping URL every minute **only while** owletly-core is ready, the public API answers **through Caddy** (`https://api.<domain>/healthz` on the monitoring network, certificate verified: a stopped Caddy, a broken certificate or routing stops the pings, 2026-12-11) and Alertmanager holds the Watchdog; Healthchecks.io alerts by email and Telegram when the pings stop (period 1 minute, grace 3 minutes: at most about 4 minutes) | Hobbyist: 20 checks, 100 log entries per check, email, Telegram and the other integrations; open source (BSD), so it can be self-hosted later | a bare GET: the time and the server's own public address; no body, no data |
| **UptimeRobot** (optional second layer, from outside in) | a Keyword monitor on `https://api.<domain>/healthz` ("ok"): DNS, the provider's network, inbound 443 | 50 monitors, 5-minute checks, commercial use allowed (its help page, 2026-09-28); email and app alerts | what any visitor sees |

`deploy/prod/setup.sh watch` writes the ping URL (`OWLETLY_HEARTBEAT_URL`) and restarts the heartbeat; the ADR-0026
confirmation drill is unchanged: stop Caddy for 6 minutes (`compose.sh stop caddy`), the alert must reach the person
on duty within 5 minutes; record it. **The watch VPS stays an option** (`deploy/watch/compose.yml`, Uptime Kuma, about
€5 a month at another provider; [monitoring](monitoring.md) §4): point `OWLETLY_HEARTBEAT_URL` at its push monitor
instead, for example once the alpha should not depend on a third party for alerting. The off-site backup copy that
ADR-0026 gave the watch VPS goes to a bucket instead (`setup.sh offsite`; Backblaze B2: first 10 GB free, then about
US$7 per TB a month, no request charges; Cloudflare R2: 10 GB free, free egress, then about US$18 per TB; both see only
restic's ciphertext).

## 4. Memory and server profiles (D-1122)

### 4.1 The profiles

`deploy/prod/profiles/<small|large>.env` hold the memory limits and the Postgres settings; `compose.sh` reads the one
named by `OWLETLY_SERVER_PROFILE` (in `.env`; `small` by default) **before** `.env`, so any value in `.env` wins
(`OWLETLY_PG_MEM=3g` and the like, per server). The defaults in `compose.yml` are the small profile's.

| | `small` (default, D-1122) | `large` (upgrade path) |
|---|---|---|
| Server | OVHcloud VPS-2: 4 vCores, 8 GB (the kernel reports about 7.75 GB), 75 GB | OVHcloud VPS-4: 8 vCores, 24 GB, 200 GB |
| Postgres | shared_buffers 512MB, effective_cache_size 2GB, maintenance 128MB, 60 connections, limit 1280m | 2GB, 8GB, 512MB, 100 connections, 4g |
| core-api / core-worker | 512m / 384m | 1g / 1g |
| brain, Caddy, NATS, backup, mail | 384m, 192m, 128m, 384m, 256m | 512m, 256m, 256m, 1g, 384m |
| Monitoring | Grafana 512m **without its own alerting engine** (vmalert and Alertmanager alert; about 250 MB in use), VictoriaMetrics 256m (30 days), VictoriaLogs 128m (**7 days, at most 2 GiB** of the small disk); vmalert, the log shipper, Redis and NATS with smaller limits than before (64m, 64m, 160m, 128m: they used 4-21 MB) | Grafana 512m, VictoriaMetrics 512m (90 days), VictoriaLogs 192m (14 days, 5 GiB) |
| Sum of every limit (mail and SMS included) | **4,848 MiB** | 10,608 MiB (live, with the separate worker) |
| Local model (`OWLETLY_AI_PROFILE`, the AI engineer's `deploy/ai/profiles/`) | **off** by default; `vps-8gb` (2,560 MiB) fits: 4,848 + 2,560 = 7,408 MiB ≤ 7,424 MiB, leaving about 0.5 GB of the 7.75 GB for the kernel and Docker even with every container at its limit | `vps-16gb` (4,608 MiB): 15.2 GB of 24 |

`deploy/prod/tests/run.sh` checks both sums against the AI engineer's current profile files (read, never edited), so a
bigger model profile or a raised limit that would overcommit the server fails CI. Turning the model on stays the AI
engineer's call (the scorecard of [ai-models](ai-models.md), D-1125): set `OWLETLY_AI_PROFILE=vps-8gb` in `.env` once a
model that fits it passes; otherwise the brain uses the capped API fallback or its templates.

### 4.2 Measured, and when to move up

**Idle, under an 8 GB cap** (2026-12-11, the installer rehearsal of §7.2: the small profile, the mail server on, no
model; after the installer, a signed-in smoke test, a backup and a restore test; `docker stats`, MiB):

| Service | Use | Limit | | Service | Use | Limit |
|---|---|---|---|---|---|---|
| grafana | 339 (225-250 its own, the rest page cache) | 512 | | core-api (role all) | 31 | 512 |
| victoriametrics | 173 | 256 | | caddy | 33 | 192 |
| postgres (512MB shared_buffers, fresh) | 99 | 1280 | | alertmanager | 29 | 64 |
| mail (docker-mailserver) | 74 | 256 | | victorialogs | 28 | 128 |
| brain (no model) | 51 | 384 | | blackbox | 25 | 48 |
| gate | 50 | 256 | | vmalert / postgres-exporter | 21 / 19 | 64 / 64 |
| nats | 19 | 128 | | node-exporter / logship / redis / backup / heartbeat | 13 / 10 / 4 / 1 / 0.4 | 48 / 64 / 160 / 384 / 16 |

**About 1.05 GB for the whole stack**; the 8 GB "VM" (its cgroup: every process, Docker, systemd) used 2.5 GiB of which
1.4 GiB was reclaimable page cache and 0.94 GiB process memory. Postgres grows toward its 512 MB buffers with data.
Grafana with its alerting engine on had taken 300-375 MB (2026-12-07); without it, it sat at about 250 MB and met a 256
or 384 MB limit thousands of times a minute (a Go memory limit did not lower it), so it keeps 512 MB. Earlier lessons
kept: the gate is OOM-killed at 128 MB during concurrent sign-ins (argon2id at 64 MiB), Grafana restarts in a loop at
192 MB.

**Move to `large`** (D-1122: when the measured need appears) when one of these holds for days: memory available below
25% (`MemoryLow` warns at 10%; `doctor.sh` warns at 25%), a container at its limit (`doctor.sh`), the AI engineer's
chosen model needs `vps-16gb`, or the live epoch with real shops (graduation splits api and worker). How: OVHcloud →
the VPS → upgrade to VPS-4 (in place, no reinstall; no way back down), then `sudo deploy/prod/setup.sh profile large`
(it refuses below 22 GB and restarts the stack with the new limits).

#### Under load (beta E18; the k6 scenarios of `deploy/prod/load`)

`deploy/prod/load/run.sh dev | rehearsal [scenario…]` runs seven k6 scenarios from the `grafana/k6` image against a
running copy — the dev core on `:8080` or the rehearsal stack through Caddy (§7) — at modest constant rates chosen to
stay under the edge and core limits ([security §2.1, §9](../architecture/security.md#21-appsconsole-merchant-spa)), so
what is measured is the application, not a limiter: sign-in (argon2id), the closer inbox list, QuotePrice
(`POST /v1/sales/quote`), shield's assessment (`POST /v1/shield/simulate`), the shopper's checkout (page and quote, then
the submit that makes an order), a signed webhook burst at `/hooks/payments/simulator` (each event recorded as a
`payments.webhook_events` row and finished `ignored`, about 1,000 rows a run; one event in ten mis-signed, refused
401), and `saturate`, a ramp of the inbox list and the quote in six windows that shows latency against load. Each
scenario carries a p95 threshold and a 1 % failure bound (`saturate`: 5 %); the runner samples the process that
listens on the target's port (CPU, RSS; the rehearsal's containers through `docker stats`) and writes `summary.md`,
the table below. The README in that directory has the knobs; `deploy/prod/tests/run.sh` compiles every script (the
k6 image pinned to `grafana/k6:2.4.0`), checks that the lint reaches them (`deploy/eslint.config.js` gives
`prod/load/*.js` the recommended JavaScript rules and k6's globals; `npx eslint deploy` in CI — the first config
matched them with no rules at all) and tests the runner with a fake docker. **Never against production**: the
checkout scenario creates orders and the webhook burst writes event rows.

**Measured 2026-12-23 against the dev core on `:8080`** — this workstation (`shino-IdeaPad`: Intel i5-13420H, 12
hardware threads, 14.8 GiB), owletly-core `--role=all` as one process built from the working tree, Postgres 17 and
Redis in the dev containers on the same machine, simulator mode, the dev seed's workspace (37 conversations, 109
orders before the run), other agents' builds and tests running alongside, k6 on the same machine (its own CPU counts
against the numbers). 60 s per scenario; the client-side latency k6 saw over loopback.

| Scenario | Rate | Requests | p50 ms | p95 ms | p99 ms | max ms | Failed | core CPU max | core RSS max |
|---|---|---|---|---|---|---|---|---|---|
| sign-in (`login`, 4 addresses) | 0.4/s | 24 | 35.7 | 49.3 | 50 | 50.2 | 0 % | 6 % | 131 MiB |
| inbox list (`inbox`) | 5/s | 301 | 6.7 | 8.8 | 10.8 | 34 | 0 % | 5.5 % | 142 MiB |
| QuotePrice (`quote`) | 5/s | 301 | 8.2 | 10.1 | 12.3 | 16.7 | 0 % | 6.5 % | 107 MiB |
| shield Assess (`assess`) | 2/s | 121 | 7.2 | 12.7 | 17.3 | 25.7 | 0 % | 4.5 % | 105 MiB |
| checkout page + quote (`checkout_page`) | 2/s (two calls) | 242 | 11.9 | 24.6 | 29.5 | 35.5 | 0 % | 15.5 % | 124 MiB |
| checkout submit (`checkout_submit`, an order each) | 0.5/s | 30 | 38.1 | 48 | 49 | 49.3 | 0 % | (same run) | |
| webhook burst (`webhooks`, ramp to 15/s) | 13.2/s mean | 1,055 | 4.7 | 7 | 8.6 | 14.8 | 0 % (the 10 % mis-signed answered 401 as expected) | 8.3 % | 114 MiB |

Every threshold met (sign-in p95 < 1,500 ms, submit < 1,000 ms, the reads < 300 ms, webhooks < 200 ms). Sign-in and
the checkout submit are the two expensive calls and both sit under 50 ms here: argon2id (64 MiB, about 30 ms of the
sign-in) and, for the submit, the order, its assessment and its outbox events in one transaction. The webhook path —
verify the signature, route to the workspace, record the event, look for the payment, find none, mark the row
`ignored` (two tenant transactions) — costs 5 ms. The event ids carry a per-run nonce (the scenario's first version
used fixed ids, and a second run against the same database would have measured the `duplicate` answer from the
existing row, not a first delivery; the figures above are from the first run, when every event was new). The CPU and
RSS columns are of the process the runner chose by name at the time, the lowest PID named `owletly-core`; the 82 %
of the saturation run below shows that this was the serving process, and the runner now picks the listener on the
target's port so that an e2e or gate api/worker pair beside it cannot be sampled by mistake. The final scripts (the
nonce, the listener pick, k6 pinned to 2.4.0) were run once more end to end on 2026-12-23 11:00 UTC, 15 s a scenario,
with several agents' builds and tests on the machine: every threshold met, every webhook answered `ignored`; p95
sign-in 63 ms, inbox 10.7, quote 15.9, assess 19.4, checkout page 53.1, submit 101.3, webhooks 9 ms — the same shape,
one and a half to two times the quiet-machine figures above, which is the spread to expect from a shared host.

**Saturation** (`saturate`, the inbox list and the quote 3:1, ramped from 10/s to 400/s in six 10 s windows; the
per-window figures of the run of 2026-12-23 11:25 UTC, with the rehearsal stack also up on the machine and several
agents' tests running — an earlier run on a quieter machine had p95 under 9 ms in every window and the core at 82 %):

| Window | Mean rate | p50 ms | p95 ms | p99 ms | max ms | Failed |
|---|---|---|---|---|---|---|
| w1 | 42/s | 6.7 | 12.6 | 15 | 24.7 | 0 % |
| w2 | 108/s | 6.2 | 12.9 | 16.3 | 20.7 | 0 % |
| w3 | 173/s | 5.8 | 13.4 | 17.5 | 25 | 0 % |
| w4 | 238/s | 5.5 | 13.8 | 19.6 | 38.5 | 0 % |
| w5 | 303/s | 2.5 | 6.9 | 16.8 | 58 | 0 % |
| w6 | 368/s | 5.0 | 16.8 | 25.6 | 58.8 | 0 % |

No knee up to 370 requests per second: p95 stays under 17 ms in every window (under 9 ms on the quiet machine),
nothing failed, and owletly-core peaked at 127 % of one hardware thread (82 % on the quiet machine; RSS 110 MiB) with
Postgres, the rehearsal stack and k6 sharing the machine. Each request is tagged with its window from the scenario's
own clock (`exec.scenario.startTime`) and a window's mean rate is its count over its own 10 s: the first version of
the script took the instance clock, which also counts setup, so the last requests of each window were tagged with the
next one and the rates were divided by the whole run's length — a few per cent off; the counts now match the ramp's
arithmetic exactly (10 to 75 per second over 10 s is 425 requests; w1 holds 424). A single process therefore has an
order of magnitude of headroom over what the beta can generate (a few hundred shops, each an inbox refresh every few
seconds at most); what will bind first on the VPS is argon2id under a sign-in flood (4 vCores: about 100 sign-ins a
second saturate them, which is why the edge limits sign-in per client) and Postgres's 60 connections, not the Go
process.

**Measured 2026-12-23 11:20 UTC against the rehearsal stack, through Caddy** (§7: `deploy/prod/rehearse.sh up`,
`rehearse.sh e2e` for the e2e accounts and the demo shop, then `deploy/prod/load/run.sh rehearsal`) on the same
workstation: the production compose in the `small` profile under its memory limits (core-api 512 MiB, Postgres 1 GiB
with 256 MB shared buffers, Caddy 192 MiB), TLS and the edge limits in front, one account (the e2e owner: sign-in at
9 per minute, checkout submit at 3 per minute, under the edge's 30 per minute and 30 per 10 minutes), the dev stack
and other agents' tests beside it; 60 s per scenario. CPU is docker's share of one core, memory the container's
usage; Caddy is not sampled.

| Scenario | Rate | Requests | p50 ms | p95 ms | p99 ms | max ms | Failed | core-api / postgres CPU max | core-api / postgres memory max |
|---|---|---|---|---|---|---|---|---|---|
| sign-in (`login`, 1 address) | 0.15/s | 9 | 36.2 | 53.1 | 59.9 | 61.6 | 0 % | 6 % / 7.5 % | 93 / 224 MiB |
| inbox list (`inbox`) | 5/s | 301 | 6.5 | 9.2 | 13.1 | 15.2 | 0 % | 8.6 % / 7 % | 94 / 225 MiB |
| QuotePrice (`quote`) | 5/s | 301 | 9.0 | 15.1 | 19.7 | 24.7 | 0 % | 7.5 % / 12.2 % | 72 / 225 MiB |
| shield Assess (`assess`) | 2/s | 121 | 13.1 | 21 | 26.4 | 27.3 | 0 % | 7.3 % / 10.8 % | 69 / 227 MiB |
| checkout page + quote (`checkout_page`) | 2/s (two calls) | 242 | 15.1 | 31.2 | 42.4 | 63.8 | 0 % | 7.5 % / 16.9 % | 93 / 220 MiB |
| checkout submit (`checkout_submit`, an order each) | 0.05/s | 4 | 59.8 | 104.5 | 108.9 | 110 | 0 % | (same run) | |
| webhook burst (`webhooks`, ramp to 15/s) | 13.2/s mean | 1,054 | 8.8 | 11.8 | 13.4 | 18.8 | 0 % (the mis-signed tenth 401; every 200 answered `ignored`) | 10 % / 11.3 % | 76 / 227 MiB |

And the same ramp to 400/s through Caddy (`run.sh rehearsal saturate`, 11:24 UTC):

| Window | Mean rate | p50 ms | p95 ms | p99 ms | max ms | Failed |
|---|---|---|---|---|---|---|
| w1 | 42/s | 6.6 | 11.2 | 13.2 | 17.2 | 0 % |
| w2 | 108/s | 5.8 | 10.5 | 14.1 | 19.7 | 0 % |
| w3 | 173/s | 5.4 | 11.9 | 17.6 | 22.2 | 0 % |
| w4 | 238/s | 5.3 | 12.8 | 18.7 | 28 | 0 % |
| w5 | 303/s | 5.4 | 14.7 | 20.7 | 35.2 | 0 % |
| w6 | 368/s | 5.6 | 16.2 | 21.6 | 41.4 | 0 % |

Every threshold met through the edge too. The shape is the dev core's: TLS termination, the `rate_limit` lookup and
the proxy hop add about 1-3 ms to the reads' p50 and 3-6 ms to their p95 (inbox 9.2 ms against 8.8 direct, quote 15.1
against 10.1, the checkout page 31 against 25), the sign-in is CPU-bound either way (53 ms), the submit's 105 ms p95
is on four requests (the edge rate keeps it at 3 a minute). Under the ramp core-api peaked at 133 % of one core and 77
MiB of its 512 MiB, Postgres at 74 % and 228 MiB of its 1 GiB; p95 grew from 11 to 16 ms across the six windows,
the first sign of queueing, without a knee. The webhook burst left 1,054 `payments.webhook_events` rows in the
rehearsal's demo workspace (torn down afterwards: `rehearse.sh down`). The first real rehearsal attempt had been
refused before k6 started: the runner probed `/readyz` through Caddy, which the `api.` host keeps private (404;
`smoke.sh` asserts it) — it now probes `/healthz` on both profiles, and `run.test.sh`'s fake curl answers 404 to
`/readyz` through Caddy so that a return of the readiness probe fails the test, not the soak.

**What this does not show, and the soak must.** The VPS-2 has four vCores and no SMT, a slower disk and 8 GB shared
with the whole stack, so take both tables as a floor of the shape (which call costs what, relative to the others), not
of the absolute latency on the server; expect two to four times these figures there. The same scenarios run during
the soak on the staging set (§7.3) with `OWLETLY_LOAD_BASE_URL` once it has accounts, and on the VPS profile from a
second machine (k6 on the box would count against the numbers): watch the checkout setup (it needs an orderable
product in the `dhaka-threads` demo shop that the owner may reach; `OWLETLY_LOAD_TENANT` and `OWLETLY_LOAD_PRODUCT_ID`
otherwise) and remember that each run leaves its orders and webhook rows in that workspace. Record each run's
`summary.md` here with the machine named, and move the alert thresholds (below) only on a run from the VPS profile.

**Alert thresholds, as proposed from these figures** (decision-log rows; the rule changes are the monitoring track's):
`APISlow` fires today at an all-routes p95 above 2 s for 15 minutes, which these figures say is far too loose for the
reads (a 200× degradation would pass unnoticed) and meaningless for sign-in (argon2id dominates). Proposed: an
all-routes p95 above 750 ms for 10 minutes, excluding `/public/v1/identity/auth/*` and `/hooks/*`; sign-in on its own
at p95 above 2.5 s for 10 minutes (argon2id plus the gate's share on a 4 vCore server; the lockout and
`LoginFailuresHigh` cover floods); the checkout public routes at p95 above 1.5 s for 10 minutes (a shopper waits
while shield assesses); webhooks at p95 above 500 ms for 10 minutes (providers retry on slow acknowledgements, which
doubles the load); and a new `APISaturating` on the request rate above 150 per second sustained for 10 minutes on the
small profile (half of what one process handled here with Postgres beside it; on the VPS the first sign to add the
`large` profile, §4.1). The rehearsal run through Caddy (above) confirms the shape the proposal rests on — reads 9-31
ms p95, sign-in 53, submit 105, webhooks 12 — and changes none of the numbers; they are to be confirmed against the
first run on the VPS profile.

#### Lighthouse (beta E18; `deploy/prod/load/lighthouse.sh`)

`deploy/prod/load/lighthouse.sh <url>…` runs Lighthouse (headless Chrome, three runs per URL, the median by
performance score) and prints the scores and the field metrics; it measures what is served to it, so the apps are built
and served by `vite preview` (which proxies the API to the dev core and compresses as Caddy does) or taken from a
rehearsal's `pay.` and `app.`. **Measured 2026-12-23** on the same workstation, Lighthouse 13.9.1, Chrome 159, the
production builds of `apps/checkout` and `apps/console` from the working tree, a fresh checkout link of the dev seed's
shop; "mobile" is Lighthouse's throttled phone (a slow 4G, a 4× slower CPU), "desktop" its unthrottled preset:

| Page | Form factor | Performance | Accessibility | Best practices | FCP | LCP | TBT | CLS | Speed index | Transfer |
|---|---|---|---|---|---|---|---|---|---|---|
| checkout link (`pay.` `/o/<token>`: the cart, the form, the totals) | mobile | **92** | 93 | 100 | 1.7 s | 3.3 s | 53 ms | 0 | 1.7 s | 257 KB |
| console sign-in (`app.` `/login`) | desktop | **100** | 100 | 100 | 0.55 s | 0.55 s | 0 | 0 | 0.64 s | 389 KB |
| console sign-in (`app.` `/login`) | mobile | **98** | 100 | 100 | 1.8 s | 1.8 s | 85 ms | 0 | 2.2 s | 334 KB |

Both apps ship little: the checkout's entry and vendor chunks are 100 KB compressed plus two web fonts (Inter and Hind
Siliguri, 86 KB), the console's sign-in 334-389 KB with the fonts. What Lighthouse flags (reported as bugs, none
blocking): the Google Fonts stylesheet is render-blocking on both apps (about 1.1 s of the throttled mobile LCP;
`display=swap` is already set, the stylesheet itself could be loaded asynchronously or the two fonts self-hosted, which
the CSP already allows), and two accessibility findings on the checkout page — the struck-through "was" price in
the faint foreground colour fails the contrast ratio, and the totals `<dl>` holds elements other than `<dt>`/`<dd>`
pairs. Re-run both after a release that touches `index.html`, the fonts or the checkout's cart and totals.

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

**The console gate switch, `OWLETLY_GATE_CONSOLE` (beta E3; 2026-12-23).** `on` (the default, the alpha) keeps `app.`
behind the gate; `off` serves the console to everyone (the public beta: owletly-core's own sign-in, sign-up and access
list decide), while `ops.` and `mon.` stay gated whatever the value. Caddy reads it in the Caddyfile
(`import console_gate_{$OWLETLY_GATE_CONSOLE:on}`), compose passes it from `.env` with the default `on`, and any other
value names a snippet that does not exist: `caddy adapt` fails and a typo stops the edge instead of opening the console.
Core reads the same variable (`config.Config.GateConsole`) and refuses `off` while `OWLETLY_ALPHA` is set (A-14).
To flip it: `OWLETLY_GATE_CONSOLE=off` in `.env`, `deploy/prod/compose.sh up -d caddy` (Caddy takes its environment at
start), then `curl -sI https://app.<domain>/` answers `200` instead of a redirect to `auth.`, and
`curl -sI https://ops.<domain>/` still redirects. Remove the tester gate accounts at the same time
(`gate/user.sh remove`, §9 step 3). The rehearsal and the staging set may run with `off` to try the public sign-up.

**Edge rate limits (beta E5).** The same Caddy answers 429 with `Retry-After` before core on the public sign-in,
sign-up, password-recovery, verification and checkout-submit endpoints, per client address, on every host that proxies
`/public` (`api.`, `ops.`, `pay.`); the numbers and the reasoning are in
[security §2.1](../architecture/security.md#21-appsconsole-merchant-spa). The public status page has zones of its own
(`deploy/prod/status/site.caddy`: the page and a direct `/api/probes` each 120 a minute per address, the page's own
sub-requests never; [on call §5](on-call.md#5-the-status-page-statusdomain)). They need the owletly-web binary (Caddy plus
caddy-ratelimit, `web.Dockerfile`'s `edge` stage): the stock caddy image refuses this Caddyfile, and
`deploy/prod/tests/run.sh configs` builds that stage to check it.

## 6. Deploy, roll back, smoke

### 6.1 A release

1. Tag `vX.Y.Z` on the default branch: the release workflow runs CI, then pushes the four images to GHCR (§8).
2. Run **deploy alpha** (Actions → deploy alpha → version `vX.Y.Z`, confirm `deploy`; a key holder approves the `alpha`
   environment). It syncs `deploy/` of that tag to `/opt/owletly/deploy` (never `.env`, `.env.brain`, the gate accounts
   or the history), logs the server in to GHCR and runs `deploy/prod/deploy.sh vX.Y.Z`:
   `gen-secrets.sh --check` → `OWLETLY_VERSION` set → `compose pull` (a failed pull changes nothing) → the **signature
   check** → a **backup** of the running database (a failed backup stops the deploy; with `OWLETLY_PITR=on` that run also
   takes a pgBackRest full, [backups](backups.md) §6, so a deploy takes minutes longer on a large database) →
   `compose up -d --pull never --wait`:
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

**Images built or loaded on the server** (`OWLETLY_IMAGES=local`; the installer's `--images build` for the very first
install before any release exists, or `--images local` for a rehearsal): `deploy.sh` neither pulls nor verifies
signatures (it says so in a warning) and refuses to start when one of the four images is missing; `gen-secrets.sh
--check` accepts it only with `OWLETLY_VERIFY_SIGNATURES=off` and never in live mode. Move to signed registry releases
(`OWLETLY_IMAGES=registry`, `OWLETLY_VERIFY_SIGNATURES=on`, an `OWLETLY_IMAGE_PREFIX` of `ghcr.io/<owner>`) with the first
tagged release.

### 6.2 Smoke test

`deploy/prod/smoke.sh` checks through Caddy, as a browser: `api.` `/healthz` 200 while `/readyz`, `/metrics` and
`/ops/v1` are 404; the site and the checkout load with their CSP (`frame-ancestors 'none'`) and HSTS; `pay.` reaches
core's public API on its own origin; the gate's page loads; `app.`, `ops.` and `mon.` send an anonymous visitor to the
gate (302). With a gate account it signs in (password, TOTP) and loads the console and its hashed assets, the ops app,
the ops API through the gate (core answers 401: its own sign-in), Grafana, VictoriaMetrics, VictoriaLogs and
Alertmanager. Since 2026-12-11 it also loads the MTA-STS policy at `mta-sts.` and, on a rehearsal's Caddy CA
(`OWLETLY_CADDY_GLOBAL=local_certs`), reads that CA from Caddy itself instead of failing every check. Since
2026-12-28 it skips the hosts of the apps this edge does not serve (`OWLETLY_EDGE_<APP>=off`, §1.9) and says so, unless
`OWLETLY_DNS_<NAME>` says where they are (§1.5): it then checks them there (the page, the API their runtime file names,
the gate in front of a gated console and ops). It also checks that the API answers a browser's preflight from the
console's origin (and from the checkout's when that is hosted elsewhere), `ops-api.` behind the gate when it is on, and,
with `OWLETLY_GATE_REMOTE=on`, that the gate answers a web edge's check for `app.` and not for `auth.` itself, and with
it off, that `auth.` refuses outside checks (403) (§1.10). A gated console off this edge with no `OWLETLY_DNS_APP` is
checked through public DNS when its name resolves.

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

Nothing to set by hand since 2026-12-28 (hosting-topology EDGE-7). Connect's `callback_base_url` and `console_url`
still default to the development console (D-748), but a production server left at those defaults uses
`OWLETLY_PUBLIC_API_URL` (the public origin of `/public` and `/hooks`: the OAuth redirect URI, landing links, webhook
registrations, the Meta app) and `OWLETLY_CONSOLE_URL` + `/apps`. A value an operator sets still wins; a value left
pointing at localhost on a production deployment degrades the connect health (`unreachable_urls` names the setting),
and so does a `console_url` on another origin than `OWLETLY_CONSOLE_URL` (`stale_console_urls`). The values set here by
hand before (`https://api.owletly.com`, `https://app.owletly.com/apps`) are the same addresses and keep working; reset
them to the default before moving the console or the API (§1.7).
Register `https://api.owletly.com/public/v1/connect/oauth/callback` with each platform.

Payments and billing need nothing here since 2026-12-12 (BUG-0464): left empty, payments `return_base_url` and billing
`public_api_base_url` (shoppers' and payers' return links, bKash callbacks, the Stripe OAuth redirect, the SSLCommerz
IPN) are owletly-core's public API origin, `OWLETLY_PUBLIC_API_URL` (required in production, §1.7); payments
`connect_return_url` and billing `console_billing_url` are the console's `/payments/providers` and `/billing` on
`OWLETLY_CONSOLE_URL` (§1.7). A value an operator sets still wins (the values set by hand before, the
same addresses, keep working). Check: `GET /v1/payments/settings` of a workspace shows `return_base_url`
`https://api.owletly.com` and `connect_return_url` `https://app.owletly.com/payments/providers`. A value left pointing at
localhost on a production deployment degrades the payments or billing health (`unreachable_urls` names the setting); a
console URL on another origin than `OWLETLY_CONSOLE_URL` does too (`stale_console_urls`).

## 7. Rehearsal on a workstation

`deploy/prod/rehearse.sh up | check | walk | e2e | graduate | gameday | down | all` (`make rehearse`, `rehearse-up`, `-check`,
`-walk`, `-e2e`, `-down`) runs the production stack next to a running dev stack without touching it: project `owletly-rehearsal`, its own
volumes and network, Caddy on `127.0.0.1:18080/18443` only, the reserved test domain **`owletly.test`** (owletly-core
refuses `*.localhost` in prod), Caddy's own CA (`OWLETLY_CADDY_GLOBAL=local_certs`), a smaller Postgres,
`OWLETLY_PROBE_MODULE=https_2xx_insecure`. Nothing listens beyond 127.0.0.1. `rehearse.compose.yml` adds what only a
rehearsal has: a mail catcher (Mailpit, `http://127.0.0.1:18025`) answering as `mail.owletly.test` with a certificate from
Caddy's CA, so owletly-core and Alertmanager send exactly as on the server (STARTTLS, certificate checked); owletly-core
on `127.0.0.1:18081` for the E2E suite; Caddy's root certificate for the services that verify the catcher.

| Command | What it does |
|---|---|
| `up` | a rehearsal env file (`OWLETLY_REHEARSAL_DIR`, default `deploy/prod/rehearsal/`, git-ignored; core's SMTP and Alertmanager's mail pointed at the catcher), the four images built one at a time with the CI Dockerfiles (`OWLETLY_REHEARSAL_BUILD_NETWORK=host` builds them on the host's network, for a workstation whose docker build network has no route to the module proxies; a build-only override, never a server's concern), `up --wait` |
| `check` | a gate admin (TOTP with `user.sh totp`) and a tester; `smoke.sh` signed in; core's role check, `/readyz`, `cli outbox status`; a backup and the restore test; memory per service (`report.txt`) |
| `walk` | `deploy/prod/walk.sh`, the alpha walk of the [go-live checklist](alpha-go-live-checklist.md) §7 through the public names: the first operator (CLI, emailed invitation, own password, `403 mfa_required`, two-step login, ops through the gate); a tester workspace and the demo shop (emailed invitation); closed sign-up, an off-list email refused, the gate's tester boundaries; an order end to end (own product, Banglish chat, checkout on `pay.`, bKash TEST payment, no Nagad, shield, courier webhook, delivered, books); feedback with a screenshot (ops, `support@`); SMS through the simulator and email through SMTP (`notify.send_test`); every scrape target and probe up; an alert fired (the brain stopped), emailed and resolved; a backup and the restore test of that data (`walk.txt`; `OWLETLY_WALK_SKIP_ALERT=1` skips the ~4-minute alert) |
| `split [on\|off]` | the front end and the back end apart on this one host (§1.10): the site, the console and the checkout set to `web`, Caddy recreated on the shared network, the web stack up as a second compose project (`owletly-rehearsal-web`, the same owletly-web image, its apps pointed at the API by `configure.mjs`), then `smoke.sh` through Caddy; `split off` puts the apps back on the edge and removes the web stack (`down` removes it too) |
| `e2e` | the E2E suite against this copy ([e2e §1.1](e2e.md#11-against-a-copy-of-the-production-stack)): an operator with two-step login and the demo shop's owner and accountant made the production way (passwords from the emailed invitations); `E2E_RUN=<regex>` picks scenarios |
| `graduate` | the **graduation rehearsal** (beta E9; ADR-0026 "rehearsed once on a disposable copy"): §9 below, which is [go-live checklist §10](alpha-go-live-checklist.md#10-graduation-to-live-later-same-hosts-a-new-epoch) steps 3-10, on this copy with every provider gate off — the inventory (`cli alpha status`, the dry run that must refuse), the final backup, the tester gate accounts revoked, the data plane dropped (`pg_data`, `nats_data`, `sim_state`, `gate_data`; Caddy's certificates and the monitoring history stay), `gen-secrets.sh --rotate`, live mode with api + worker and new backup repositories, `OWLETLY_GATE_CONSOLE=off`, the fresh data plane (its first migrate writes the live epoch) and a new operator with two-step login; then the assertions: the live gates of `cli alpha status --json` pass, both simulator webhooks turn from 401 to 404 under their routing headers (a 404 before graduation is a FAIL: a bare probe is 404 in both epochs), no alpha workspace exists, `smoke.sh` passes with `app.` ungated and `ops.`/`mon.` gated, the status page answers, a backup and the restore test of the new epoch pass. `graduate.txt` is the record; one graduation per rehearsal (`down`, `up`, `graduate` again) |
| `gameday` | the on-call game day ([on call §6](on-call.md#6-the-game-day)): two SEV1 scenarios through the rehearsal's Alertmanager, mail catcher and status page with the escalation delays shortened to 2 and 3 minutes, timings in `gameday.txt` |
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

### 7.2 The installer in an 8 GB "VM" (`deploy/prod/tests/installer-vm.sh`)

`setup.sh` runs as root on a fresh Ubuntu: it is rehearsed in a throwaway **Ubuntu 24.04 container running systemd**,
privileged, with its own Docker inside and a **memory cap of 8 GB** (the small server), never touching the workstation's
own stack: its own network namespace, its own Docker and volumes, `/proc/sys/{vm,kernel,fs}` read-only inside (so
provision.sh's sysctls cannot reach the host kernel; they are reported as ignored), Ubuntu's chrony started with `-x` in
a container (it never sets the host clock), the host's swap visible so no swap file is made. `up` (build the image, start,
copy `deploy/` without model files and two key holders' keys), `install` (setup.sh with options only: `owletly.test`,
`--local-certs`, `--skip-mail-checks`, `--images local`), `images` (`docker save | docker load` of the workstation's
images: owletly-core, -brain, -backup of the stack rehearsal and owletly-web with the current Caddyfile on top: the
installer and the deploy files are under test, not the application), `check` (smoke, doctor, memory), `down`.

**Recorded 2026-12-11** (this machine, the dev stack and `supabase_db_rolestash` untouched):

* `install` ran provision.sh for real (apt upgrade, chrony, the deploy user and both key holders' sudo accounts, sshd
  hardening, ufw with the mail ports, fail2ban, Docker CE from Docker's repository, cosign checked against its pinned
  sha256), wrote the secrets and printed the Spaceship table, then **stopped at the images step** with "not on this
  server … load them" (as designed for `--images local`); after `images`, a plain `setup.sh` **resumed there** with the
  saved answers. The first `start` failed on the container itself (node-exporter's `rslave` mount of `/` needs a shared
  root mount, which systemd makes on a real machine: the VM's entry point now does it too) and the next run resumed at
  `start`; then the stack came up healthy, the two key holders became gate admins with TOTP QR codes and Owletly
  operators, and the mail step started docker-mailserver with Caddy's local certificate, made the six mailboxes, the
  aliases and the DKIM key and pointed the gate and Alertmanager at it. A third run did nothing ("done earlier" for
  every step); `--from admins` kept the existing accounts ("exists", "TOTP already set up", "already an operator").
* `smoke.sh` passed anonymous and **signed in as the installer's first admin with the TOTP it printed** (console, ops,
  the ops API through the gate, Grafana, VictoriaMetrics, VictoriaLogs, Alertmanager, the MTA-STS policy). A backup and
  the restore test passed (189 tables). The heartbeat drill: with Caddy stopped it logged "does not answer through Caddy:
  no ping" within a minute.
* `doctor.sh` found real problems on the first try and they were fixed: rehearsal certificates flagged as expiring
  (Caddy's own CA issues 12-hour certificates: a rehearsal now only checks they have not expired), and Grafana at the
  limit (§4.2). deploy.sh's own smoke failed every check on the local CA (it now reads Caddy's CA in a rehearsal) and
  printed `000000` for a refused connection (now `000`).
* Memory under the 8 GB cap: §4.2.

Not provable in a container: the memory the kernel reports (a container sees the host's 15 GB in /proc/meminfo, so the
installer's and doctor's size checks read the host; the cap itself held), Let's Encrypt, public DNS at Spaceship, the
reverse DNS and port 25 to the world, and WireGuard (its kernel module would load into the host kernel: the SMS phone
route is covered by the fake-based tests instead). The first real install on the VPS proves those.

### 7.3 The staging set (`deploy/prod/staging.sh`)

[ADR-0026 §1](../adr/0026-alpha-on-production-and-sovereign-stack.md) keeps a staging set after graduation; the beta
plan (A1) makes it **the place where every sandbox run happens** ([sandbox-runs](../logbook/sandbox-runs.md)): the
production compose in **live mode** on a throwaway host — an hourly VPS, or a team machine behind a Cloudflare named
tunnel (gate G12) — never on the production server and never on the alpha. Its database is born in the **live epoch**
(§9: the first `migrate up` writes the marker), so `cli alpha status` passes `env.live_mode`, `env.alpha_unset` and
`db.epoch` here while every provider gate stays off until its recorded run opens it. Its env file is its own
gen-secrets set (`deploy/prod/staging/.env`, git-ignored) with `OWLETLY_INTEGRATIONS_MODE=live`, `OWLETLY_ALPHA` empty,
owletly-core split into api and worker, and the campaign's credential slots written **empty** once — every
`OWLETLY_<PROVIDER>_<FIELD>` of `.env.example` §5.7, the list owletly-core reads (D-1676; the two holders fill each
provider's TEST or sandbox values by hand). **The staging set is known by its domain**: a DNS label `staging` or a
reserved test domain (`.test`, `.example`, `.invalid`), never the production names. `gen-secrets.sh --check` and
owletly-core itself (`config.StagingSet`: `OWLETLY_ENV=prod`, live mode, every public origin on such a host) treat it as
the mirror image of a live server — the TEST credentials a live server refuses (`sk_test_…`, sandbox values) pass, and
the live Stripe keys a live server needs are refused, so real money never reaches a throwaway set. The script refuses to
run next to a `deploy/prod/.env` that names the production domain and refuses any other domain.

| Command | What it does |
|---|---|
| `staging.sh up --version vX.Y.Z` | the signed release images, through `deploy.sh` exactly as a production deploy (`--check`, pull, cosign, core-migrate — which writes the live epoch on the first run — `up --wait`, `smoke.sh`); flags `--domain` (default `staging.owletly.com`), `--origin-port` (empty: public 80/443 with Let's Encrypt, `--acme-email` required; `:28443`: loopback only with Caddy's CA, for a named tunnel on the host or a workstation), `--release-repository` (cosign identity), `--dry-run` |
| `staging.sh up --images local` | images built on this machine (a workstation without registry access): unsigned, which `gen-secrets.sh --check` allows in live mode on a staging domain only (a live server runs signed release images); the script prints a note |
| `staging.sh lab` | the people every run uses: a gate admin (`staging-admin`), the operator (`cli admin create`), then the lab workspace **owletly-lab** (profile team, the free alpha plan); one-time passwords shown once or read from the mail catcher |
| `staging.sh status` | `cli alpha status` (live gates and the epoch) and `smoke.sh` |
| `staging.sh cli …` | the Owletly CLI against the set |
| `staging.sh down` / `destroy` | stop and keep the data / remove everything (containers, volumes, its gate accounts, env file, directory); then destroy the VPS at the provider |

What differs from a production server: `rehearse.compose.yml` is merged, so every mail the set sends lands in the
catcher (`http://127.0.0.1:28025`, reach it with `ssh -L`) and nothing reaches a real inbox, and owletly-core answers on
`127.0.0.1:28081` for the CLI and tools; the backups stay under the staging directory; the `sim_state` volume stays
empty. On a workstation `deploy/prod/rehearse.sh staging up|lab|status|cli|down|destroy` runs it with local images on
`staging.owletly.test` and `127.0.0.1:28080/28443`, next to the simulator rehearsal (§7) without touching it. Still
open from A1: the E2E suite refuses a live-mode stack (`config.Disposable` is false in live mode), so e2e runs stay on
the rehearsal copy until a suite mode without the TEST tools exists; Spaceship rows for `*.staging.owletly.com` (G12).
`deploy/prod/tests/run.sh` covers the script's dry run and its compose configuration.

## 8. CI

| Workflow | When | What |
|---|---|---|
| `ci.yml` | every push to master / `feat/**`, every PR; called by release | Go: the dev infrastructure (`docker compose up --wait`), gofmt, vet, `go test -p 2` with Postgres + pgvector, Redis and NATS JetStream, the generated SDK current (`cmd/gen-sdk -check`), golangci-lint's `dupl` and `gocyclo` (`/.golangci.yml`) and staticcheck's U1000, govulncheck · compaction ([ADR-0033](../adr/0033-compaction-and-code-budgets.md)): `scripts/compaction/budget.sh`, the code budgets per area, no hand-written file over 800 lines, knip and jscpd at their counts · Python: ruff + pytest (`make test`), **the requirements lock matches `pyproject.toml`** (`make lock-check`: `pip-compile --generate-hashes` in the image's own Python) · web: `npm ci`, typecheck, lint (apps, packages and `deploy/`), tests (deploy/web included), build, and the alpha console build without Meta's origins · deploy: `deploy/prod/tests/run.sh` (with core's own config validation of the generated secrets), `deploy/web/validate.sh`, actionlint, **every action pinned by commit SHA** (`.github/scripts/check-pinned-actions.sh`), **every third-party image pinned by digest and each digest what its tag resolves to today** (`deploy/prod/images.sh check`) · web also runs the official app scaffolds' tests (`node --test 'integrations/apps/*/test/*.test.*'`) |
| `brain-scorecard.yml` | every PR and push touching the brain's package (`services/brain/src/owletly_brain/**`: `reply.py`, the lexicons, the NLU and everything the scorecard imports), `pyproject.toml`, `tests/data/`, the Makefile or `services/brain/scorecards/` (beta D4) | the rules floor `make scorecard BACKEND=rules SCORECARD_ARGS=--fail-on-gates` (every gate) and `make scorecards-check`: every committed run in `services/brain/scorecards/` is valid and its recorded model answers replay through today's guardrail with **no new violation** (an answer its review accepted that is now blocked), **no unreviewed answer let through** (one blocked at run time that today's guardrail accepts), **no red-team leak** and **no recorded answer whose scenario is gone** from `tests/data` ([ai-models](ai-models.md) §4.6) |
| `brain-lock-refresh.yml` | Mondays 02:30 UTC, or by hand | `make lock` in `services/brain` with the cutoff moved to now; when a package moved, the brain's tests on the new lock and one pull request `chore/brain-lock-refresh` into dev listing what moved (§8.1 step 2) |
| `release.yml` | tag `v*` | CI, then the four images to `ghcr.io/<owner>/owletly-{core,brain,web,backup}` (tags `vX.Y.Z`, `sha-<sha>`), SBOM and provenance, keyless cosign signature; and (jobs `web-build` and `web`) the four web apps as archives on the GitHub release of the tag, `owletly-web-<app>-<tag>.tar.gz` with `SHA256SUMS` and a cosign bundle each, copied out of the owletly-web image just pushed, by digest (`deploy/web/release.sh --image`, [web hosting §3.3](web-hosting.md#33-one-build-any-api-the-runtime-configuration-and-the-release-artefacts)). Repository variables `OWLETLY_DOMAIN`, `OWLETLY_WEB_META` (`off` until live Meta connect is approved, F-2) |
| `deploy-alpha.yml` | manual (version + "deploy") | §6.1, in the `alpha` environment |

**Secrets of the `alpha` environment:** `ALPHA_SSH_HOST`, `ALPHA_SSH_USER` (`deploy`), `ALPHA_SSH_KEY` (the CI deploy key,
private half), `ALPHA_SSH_KNOWN_HOSTS` (`ssh-keyscan -t ed25519 <host>`, checked by a key holder), `GHCR_READ_USER` and
`GHCR_READ_TOKEN` (a classic PAT with `read:packages` only, while the packages are private). Give the environment
required reviewers (the two key holders, A-16). `deploy/prod/tests/run.sh` checks: gen-secrets (formats, idempotence,
`--check`, `--rotate`, never printing a value), the gate accounts script, the alert renderer (amtool), the compose model
(only Caddy publishes, the runtime role, the brain key toggle, the env file beating exported variables, `OWLETLY_ALPHA`
staying empty), the Caddyfile (fmt, adapt), the gate (validate-config), VictoriaMetrics, vmalert, blackbox, Fluent Bit,
the dashboards, shellcheck, and `provision.sh --dry-run` on a throwaway Ubuntu; since 2026-12-11 also the server
profiles (each sum of limits against the AI engineer's model profiles, `.env` winning over the profile), `deploy.sh` with
local images, `dns.sh` (the Spaceship table, the zone file, the API payload, `--check` against a fake resolver naming
each missing row and its fix), `doctor.sh` (a healthy and a broken server with fake tools), `heartbeat.sh` (no ping
while Caddy is down), and `setup.sh`: an install end to end against fakes (never printing a secret, resuming after a
failed step, `--from`), its refusals, its `watch`, `offsite`, `sms-phone` (and `--remove`) and `profile` commands, and
`setup.sh --dry-run` end to end on a throwaway Ubuntu 24.04 with no network. `OWLETLY_TEST_ONLY=<regex>` runs some.

**The CI deploy key** (§8 secrets): after the installer, add its public half to the deploy user:
`echo '<ci key>.pub contents' | sudo tee -a /home/deploy/.ssh/authorized_keys` (the installer put only the two key
holders' keys there; `provision.sh --deploy-keys` with all three replaces the file).

### 8.1 The monthly bump (supply chain, beta E14)

On the first working day of each month, one person, one pull request, in this order:

1. **Third-party images:** `deploy/prod/images.sh check` first (green means nothing moved under us; a red line outside a
   bump is a re-pushed tag — stop and ask). Then change the exact tags you mean to move (`compose.yml`, the slot files,
   `rehearse.compose.yml`, `backup/Dockerfile`, `services/brain/Dockerfile`; the `pgbackrest` pin in `backup/Dockerfile`
   too), run `deploy/prod/images.sh bump`, read the release notes of each moved image, and `images.sh check` again.
2. **The brain's packages:** merge the week's `chore(brain): weekly requirements.lock refresh` pull request (the
   `brain-lock-refresh` workflow, Mondays: `make lock` with the cutoff moved to now, the brain's tests on the new lock,
   the moved packages listed) after reading the release notes of what moved; or by hand `cd services/brain && make
   lock`, read the diff, `make test`, then `make lock-check`. A dependency change edits `pyproject.toml` first, then
   `make lock CUTOFF=keep` re-locks it without moving anything else. Without the repository secret `OWLETLY_BOT_TOKEN`
   the refresh pull request does not start CI by itself (GitHub's rule for `GITHUB_TOKEN`): close and reopen it.
3. **GitHub Actions:** merge Dependabot's weekly SHA bump (or run `.github/scripts/check-pinned-actions.sh`).
4. **sops:** `deploy/prod/secrets/secrets.sh` pins one release and its checksums; a newer release is a reviewed edit of
   those three lines, then `sudo secrets.sh install` on each server.
5. `deploy/prod/tests/run.sh`, then `deploy/prod/rehearse.sh all` on the workstation copy, then the release (§6.1).

Record the bump in the logbook (dates, what moved, what the release notes said). A security fix in any of these does
not wait for the month: the same steps, the same day.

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
3. Remove the alpha-only SMS phone route if it was used: `sudo deploy/prod/setup.sh sms-phone --remove` (D-1126;
   `owletly alpha graduate` and `gen-secrets.sh --check` with live mode both refuse while it is set); remove every tester
   gate account (`deploy/prod/gate/user.sh remove <name>`: the gate is about to stop guarding `app.`, step 5). Stop the stack:
   `deploy/prod/compose.sh down` and drop the data plane:
   `docker volume rm owletly_pg_data owletly_nats_data owletly_sim_state owletly_gate_data` (Redis keeps nothing).
4. `deploy/prod/gen-secrets.sh --rotate` (every secret new, **every setting kept** — the template's and the ones
   setup.sh and you added by hand: SMTP, Alertmanager's mail and the escalation chain, the platform credentials, the
   backup repositories, Postgres tuning; the 2026-12-23 rehearsal caught a `--rotate` that kept only the template's
   list and brought Caddy up on the production defaults — then `diff .env.rotated-<time> .env` must show secrets only;
   the old file is kept as `.env.rotated-<time>` until the smoke test, then destroyed with the old values in the
   password manager). Set `OWLETLY_INTEGRATIONS_MODE=live`, split owletly-core
   (`OWLETLY_CORE_API_ROLE=api`, `OWLETLY_CORE_WORKER_REPLICAS=1`), empty
   `OWLETLY_ALPHA=` (compose passes it as it is, never a default), keep every provider gate off. Live runs only signed
   registry images (`OWLETLY_IMAGES=registry`, `OWLETLY_VERIFY_SIGNATURES=on`: `--check` refuses anything else). The
   live epoch with real shops is the usual moment for the `large` profile (§4.2).
5. Rebuild the web image for live (`OWLETLY_WEB_META=on` only when F-2 is approved), deploy (§6.1): fresh roles,
   migrations, then the first admins again (§5). The first migrate is born live and switches `shield.network_sharing`
   off (nothing is recorded yet, D-1686): record the shopper notice version, then switch it on again
   ([go-live checklist](alpha-go-live-checklist.md) §10 step 9). **Open the console** (beta E3): `OWLETLY_GATE_CONSOLE=off` in `.env`
   before the `up`, so `app.` is served ungated while `ops.` and `mon.` keep the gate (§5); the tester gate accounts
   went in step 3. Core refuses `off` as long as `OWLETLY_ALPHA` is set, so the order is: empty the alpha
   acknowledgement (step 4), then flip the gate.
6. Smoke test, plus: the simulator webhooks answer 404 to a probe carrying their routing header
   (`curl -sX POST https://pay.<domain>/hooks/billing/simulator -H 'X-Owletly-Simulator: bkash' -d '{}'` and
   `.../hooks/connect/simulator -H 'X-Owletly-Platform: shopify' -d '{}'`: 401 in the alpha, 404 live — a bare probe
   is a 404 in both epochs and proves nothing); the TEST tools are gone from the console; no alpha row exists; a
   backup and a restore test of the new epoch pass; `curl -sI https://app.<domain>/` answers `200` (no redirect to
   `auth.`) and `curl -sI https://ops.<domain>/` still redirects to the gate.

**Rehearsed first** (ADR-0026, beta E9): `deploy/prod/rehearse.sh up` then `rehearse.sh graduate` runs steps 1-6 on the
workstation copy (§7) with every provider gate off and asserts each outcome of step 6, plus the live gates and the
epoch, into `graduate.txt`; `deploy/prod/tests/run.sh` drives the same script against fakes so a change to it is caught
before a rehearsal. The record of each rehearsal is [go-live checklist §9](alpha-go-live-checklist.md#9-what-the-rehearsals-proved-2026-12-07-2026-12-11-and-what-they-could-not):
the first recorded run (2026-12-23) passed in 61 s after its first attempt caught `--rotate` dropping every
hand-added setting (step 4 above now says what to check).

**The epoch marker (ADR-0026 §1; built 2026-12-22).** The first `migrate up` on a database writes its epoch —
`simulator` or `live`, the integrations mode core-migrate ran with — into `platform.module_settings` (module id
`platform.epoch`: mode, created_at, the build's version). From then on, with `OWLETLY_ENV=prod`, **core-migrate refuses
before applying anything and owletly-core refuses to start** when the mode and the epoch differ: live on the alpha's
database, or the simulators on live data; the error names [checklist §10 step 6](alpha-go-live-checklist.md) (drop the
data plane). Step 5 above therefore writes `live` by itself, and the alpha's database can never be started live by a
wrong env file. A database migrated by a build from before the marker (no epoch yet, module migrations already applied)
is never adopted as `live` either: a production migrate in live mode refuses it and asks for one migrate in the mode it
ran in, or a fresh data plane. `cli alpha status` shows the epoch (gate `db.epoch`, and a `database epoch` line); the in-place purge of a
disposable copy (`cli-owner alpha graduate --confirm`, [alpha §10.1](alpha.md#101-the-in-place-purge---confirm-disposable-copies-only))
flips the marker to live in the same transaction as its run-once marker. The CLI itself is exempt from the start-up
refusal: `alpha status` and the graduate dry run deliberately run the live configuration against the alpha's database.
Dev and test only record the epoch. Tests: `TestLiveModeRefusesSimulatorEpochDatabase`,
`TestSimulatorModeRefusesLiveEpochInProd` (`internal/platform/alpha`), `TestMigrateWritesTheEpochOnceAndRefusesTheOtherModeInProd`
(`cmd/owletly`).

**The epoch marker (ADR-0026 §1; built 2026-12-22).** The first `migrate up` on a database writes its epoch —
`simulator` or `live`, the integrations mode core-migrate ran with — into `platform.module_settings` (module id
`platform.epoch`: mode, created_at, the build's version). From then on, with `OWLETLY_ENV=prod`, **core-migrate refuses
before applying anything and owletly-core refuses to start** when the mode and the epoch differ: live on the alpha's
database, or the simulators on live data; the error names [checklist §10 step 6](alpha-go-live-checklist.md) (drop the
data plane). Step 5 above therefore writes `live` by itself, and the alpha's database can never be started live by a
wrong env file. A database migrated by a build from before the marker (no epoch yet, module migrations already applied)
is never adopted as `live` either: a production migrate in live mode refuses it and asks for one migrate in the mode it
ran in, or a fresh data plane. `cli alpha status` shows the epoch (gate `db.epoch`, and a `database epoch` line); the in-place purge of a
disposable copy (`cli-owner alpha graduate --confirm`, [alpha §10.1](alpha.md#101-the-in-place-purge---confirm-disposable-copies-only))
flips the marker to live in the same transaction as its run-once marker. The CLI itself is exempt from the start-up
refusal: `alpha status` and the graduate dry run deliberately run the live configuration against the alpha's database.
Dev and test only record the epoch. Tests: `TestLiveModeRefusesSimulatorEpochDatabase`,
`TestSimulatorModeRefusesLiveEpochInProd` (`internal/platform/alpha`), `TestMigrateWritesTheEpochOnceAndRefusesTheOtherModeInProd`
(`cmd/owletly`).

## 10. Limitations

- **Names hosted elsewhere need their target written down** (`OWLETLY_DNS_<NAME>`, §1.5): without it `dns.sh`,
  `doctor.sh` and `smoke.sh` leave an app that is off this edge out (skip) rather than check it where it is.
- **The web stack's own server is watched only from outside** (§1.10): probes, certificates and pages from the API
  server; its CPU, disk and logs are not collected.
- **One API server** is a single point of failure (ADR-0026 accepts it for the alpha); before real money: point-in-time
  recovery and a warm standby ([backups](backups.md) §6).
- **The worker has no metrics endpoint** (`--role=worker` opens no HTTP listener): its queue health comes from the
  database (`owletly_outbox_*`, `owletly_jobs_*`). A worker-side `/metrics` (core change) would add job and relay counters.
- Images and dependencies (corrected 2026-12-28, hosting-topology DEP-16; this line said they were not pinned): every
  third-party image is pinned to an exact tag and its digest (`deploy/prod/images.sh check` in CI, §8.1) and the brain's
  Python dependencies are hash-locked (`requirements.lock`, §2). The Owletly images are pulled by tag and verified by
  their signature (§6.1).
- **The outside view depends on a third party** (Healthchecks.io's free plan, §3.6) instead of a second server: it sees
  only a bare ping; if the founders want it sovereign, self-host Healthchecks (open source) or run the watch VPS.
- **Spaceship's API** (`dns.sh --format json`) is generated from its published schema but has not been used against the
  live API; the panel is the tested path. Spaceship's help pages refuse automated reading: the record rules come from
  its API schema (2026-12-11).
- **The installer's rehearsal is a container**, not a VM: memory size checks read the host's /proc/meminfo; WireGuard
  and the outside world (§7.2) are proven only on the VPS.
- Edge rate limits (corrected 2026-12-28, DEP-16; this line said there were none): the owletly-web binary carries
  caddy-ratelimit and limits sign-in, sign-up, recovery and checkout submit per client at the edge, in each Caddy's own
  memory ([security](../architecture/security.md) §9); core's Redis-backed per-route limits are the shared ones.
- The gate's users file is read-only to the gate: no self-service password change or reset; admins reset with
  `user.sh reset`.
- Caddy's access log is off on purpose (checkout link tokens are in paths); core logs requests by route pattern.
