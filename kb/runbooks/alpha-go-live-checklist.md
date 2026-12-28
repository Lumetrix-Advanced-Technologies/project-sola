# Runbook — Alpha go-live checklist (Singapore VPS) and graduation to live

> Status: **Living** · Owner: Release engineering · Created 2026-12-07 · Reviewed 2026-12-11 ("Alpha in 10 steps", the
> guided installer, D-1122 to D-1127) · Decisions: founders' answers of 2026-12-07
> (A-01 option 2, A-02, A-09, A-13, A-14, A-16, A-19, A-20, A-21, A-22, A-23, A-27, B-01, NEW-1, NEW-2, NEW-14, NEW-15,
> NEW-25, P2-12, Q-3; "Nagad only for our subscriptions") and of 2026-12-11 (D-1122 cost- and user-friendly set-up,
> D-1123 Nagad only for Owletly's own billing, D-1126 SMS by email and the alpha phone, D-1127 accounts as we go,
> owletly.com at Spaceship, teams name admins and on-call, automatic feedback sorting, in-house and pilot testers), [ADR-0026](../adr/0026-alpha-on-production-and-sovereign-stack.md)
> · Accounts first: [accounts and secrets](accounts-and-secrets.md) · The manuals this checklist sequences:
> [deploy](deploy.md), [alpha](alpha.md), [email and SMS](email-and-sms.md), [backups](backups.md),
> [monitoring](monitoring.md), [AI models](ai-models.md), [kill switch](kill-switch.md), [incident response](incident-response.md)

## Alpha in 10 steps

The short version (D-1122). Each step is one command or one page; the sections below hold the details and the
evidence to keep. Accounts are opened as each step needs them (D-1127).

| # | Step | Command or place | Done when |
|---|---|---|---|
| 1 | **Rent the server**: OVHcloud **VPS-2** (8 GB) in Singapore, Ubuntu 24.04; set its reverse DNS to `mail.owletly.com` | OVHcloud panel (Lumetrix account, two-step login) | you can `ssh root@<ip>` |
| 2 | **Two key holders' SSH keys** (A-16): each makes `ssh-keygen -t ed25519` on their own device | their laptops | two `.pub` files |
| 3 | **Run the installer** on the server, as root: it asks for the domain, both holders' emails and keys, an optional SMTP relay and the alert channel; provisions, writes every secret, prints the DNS records, starts Owletly and creates both key holders as admins | `git clone <repository> /opt/owletly && /opt/owletly/deploy/prod/setup.sh` (a read-only deploy key or token while the repository is private; `--dry-run` first to see every step) | it prints "done" ([deploy §1.4](deploy.md#14-the-guided-installer-deployprodsetupsh-d-1122)) |
| 4 | **DNS at Spaceship**: add the rows the installer printed (A records, CAA, mail records) | Spaceship → Advanced DNS → Custom records; `deploy/prod/dns.sh --check` | every row `ok` |
| 5 | **Check it**: certificates, DNS, ports, memory, backups, in plain words | `deploy/prod/doctor.sh` | no FAIL |
| 6 | **Email** (D-1126): the own mail server once port 25 and the reverse DNS work; then the DKIM row at Spaceship | `deploy/prod/setup.sh mail`; ops → `notify.send_test` | a test mail lands in a Gmail inbox, not spam |
| 7 | **Outside view and backups**: a free Healthchecks.io check (1 minute, grace 3) and a Backblaze B2 bucket | `deploy/prod/setup.sh watch` and `deploy/prod/setup.sh offsite` | the check is green; "off-site yes"; the Caddy-stopped drill alerted within 5 minutes |
| 8 | **SMS for the team phase** (optional, alpha only): the team's Android phone | `deploy/prod/setup.sh sms-phone` ([email and SMS §5](email-and-sms.md#5-the-alphas-android-phone-alpha-only)) | `notify.send_test` SMS reaches a team phone |
| 9 | **People**: the in-house testers' gate accounts and workspaces, the demo shop; the teams name the admins (at most 3) and the on-call pair (D-1127) | §5 below | each tester signs in |
| 10 | **Walk and go**: the acceptance walk, one restore test, the off-switch rehearsed; C1 says go. Friendly pilot shops only after their tester agreement | §7 below | Phase A starts |

Releases after that: tag, then Actions → **deploy alpha** (§3). Before graduation: `setup.sh sms-phone --remove` (§10).

---

This is the **order of work** to stand the internal alpha up on the Singapore VPS once the accounts exist, to run it,
and later to graduate the same hosts to live. It does not repeat the manuals: every step names the command and the
check that proves it worked, and links the section that explains it. Tick the boxes in a copy of this page (or the
team's tracker) and keep the evidence lines (dates, versions, outputs) — they are the Genesis gate evidence (A-23).

**People.** C1 = the founder at Lumetrix, C2 = the second key holder (A-16); they hold every secret and approve every
deploy. **On-call** = the primary and backup the teams name, 10:00-22:00 Dhaka (A-20, D-1127). Feedback is **sorted
automatically in the app** (D-1127: no named sorter); the on-call acknowledges blockers. **Testers** = in-house testers
first, then the friendly pilot businesses (D-1127). **Eng** = whoever runs the commands with C1 watching. The public name is always
"Lumetrix · Owletly team" (B-01); patiHash appears in no public text, account name or email.

**Everything was rehearsed** on a workstation on 2026-12-07 with the same images, scripts and compose files
(`deploy/prod/rehearse.sh up | check | walk | e2e | down`, [deploy §7](deploy.md#7-rehearsal-on-a-workstation)); §9 lists
what that rehearsal proved and what it could not.

Contents: 0 Before you start · 1 The server · 2 DNS · 3 Images and the deploy workflow · 4 Secrets and the first deploy ·
5 People: operators, testers, the demo shop · 6 Mail, SMS, alerts, backups, the watch VPS · 7 Acceptance (the alpha
walk) · 8 Running the alpha · 9 What the rehearsal proved · 10 Graduation to live

---

## 0. Before you start

- [ ] The "alpha" accounts of [accounts and secrets §0 and §2](accounts-and-secrets.md#0-this-week--what-lumetrix-opens-one-screen)
      are opened **as each step needs them** (D-1127), in **Lumetrix's** name with two-step login on, and recorded in the
      Bitwarden organisation: owletly.com at **Spaceship** (A3; its DNS stays there, A4), the **OVHcloud VPS-2** in
      Singapore (A5), SSH keys (A7), Bitwarden (A8), the GitHub organisation (A9, needed for registry releases; the first
      install can build its images on the server), the backup bucket (A10, Backblaze B2), the Telegram bot and alerts
      group (A11), **Healthchecks.io** (A6, free; no watch VPS).
- [ ] The teams have named: the 2-3 operators (A-13, at most 3), on-call primary and backup (A-20, D-1127), the
      in-house testers for Phase A and the friendly pilot businesses for Phase B (A-02, D-1127). No sorter: feedback is
      sorted in the app.
- [ ] The release to deploy is merged on the default branch, CI is green, and **the rehearsal passed on that commit**:
      `deploy/prod/rehearse.sh up && rehearse.sh check && rehearse.sh walk && rehearse.sh e2e && rehearse.sh down` (about
      45-60 minutes on a 16 GB workstation; record the date and the commit).
- [ ] The legal drafts the site publishes (`kb/legal/drafts/`: terms, privacy, acceptable use, data deletion, and the
      unlisted alpha tester agreement) have been read by the founders. While a draft's status line says Draft, its page
      says "Draft for review" and is not indexed; the console's sign-in links to the tester agreement.
- [ ] Where the secrets live: **the stack reads `/opt/owletly/deploy/prod/.env`** (mode 600, owner `deploy`) and
      `deploy/prod/.env.brain`. [accounts and secrets §1.2](accounts-and-secrets.md#12-custody-a-16-and-where-values-live)
      still names `/etc/owletly/core.env` — the deploy runbook is what the scripts do; read that row as this file.

## 1. The server (C1 + Eng, about an hour with the installer)

[deploy §1](deploy.md#1-the-server). **OVHcloud VPS-2** (4 vCores, 8 GB, the `small` profile; D-1122); VPS-4 (24 GB)
is the upgrade path when the measured need appears ([deploy §4](deploy.md#4-memory-and-server-profiles-d-1122)). The guided
installer (`deploy/prod/setup.sh`, [deploy §1.4](deploy.md#14-the-guided-installer-deployprodsetupsh-d-1122)) does the
provisioning below, the secrets of §4, the DNS list of §2, the first deploy and the first admins of §5.1 in one run;
the boxes stay as the record of what was checked.

- [ ] Order Ubuntu 24.04 LTS in Singapore. Note its IPv4 (and IPv6) in Bitwarden.
- [ ] In the provider's panel set the **reverse DNS (PTR)** of the IPv4 (and IPv6) to `mail.owletly.com`.
- [ ] Port 25 outbound is open: on the VPS, `timeout 5 bash -c '</dev/tcp/gmail-smtp-in.l.google.com/25' && echo open`.
      If not, open the provider ticket now ([email and SMS §2](email-and-sms.md#2-mail-server-set-up-once-on-the-core-vps)).
- [ ] Each key holder has an ed25519 key; make the **CI deploy key** (its own key pair, no passphrase, private half only
      in the GitHub `alpha` environment).
- [ ] As root on the server: `git clone <repository> /opt/owletly`, look first with
      `/opt/owletly/deploy/prod/setup.sh --dry-run`, then run `/opt/owletly/deploy/prod/setup.sh` and answer its
      questions (the domain, both key holders' emails and `.pub` keys, an SMTP relay or none, the alert email/Telegram).
      It runs `provision.sh` with the holders' keys and `--mail` (by hand: [deploy §1.2](deploy.md#12-provisioning-once-then-whenever-the-script-changes)).
- [ ] Check: `ssh deploy@<ip>` works with a key and `ssh root@<ip>` is refused; `sudo ufw status` lists 22 (or your
      CIDRs), 80, 443 and 25/465/587/993; `systemctl is-active fail2ban unattended-upgrades docker`; `swapon --show`.
- [ ] No watch VPS (D-1122): the outside view is Healthchecks.io's free plan (§6.3). The watch VPS stays an option.

## 2. DNS (C1, at Spaceship, where owletly.com is registered: D-1127)

[deploy §1.5](deploy.md#15-dns-at-spaceship-d-1127-and-cloudflare-later). TTL 300 while setting up (Spaceship allows
60-3600 s).

- [ ] The installer prints the table (`deploy/prod/dns.sh` again any time): in Spaceship → Advanced DNS → DNS records →
      Custom records, add the A (and AAAA) records for `@`, `www`, `app`, `ops`, `pay`, `api`, `auth`, `mon`, `mail`,
      `mta-sts`, the three CAA records (Let's Encrypt only, no wildcard, iodef to security@) and the mail records;
      delete Spaceship's parking or forwarding records for `@` and `www` first. TXT values without quotes.
- [ ] If owletly.com is on **Vercel** ([deploy §1.5](deploy.md#15-dns-at-spaceship-d-1127-and-cloudflare-later)): do **not** add the server's `@` and `www`
      rows (they would take the site down or split its traffic); keep Vercel's. `dns.sh --check` and `doctor.sh` then report
      those two names as wrong, which is expected; every other row must be `ok`.
- [ ] `deploy/prod/dns.sh --check` prints `ok` for every row (the DKIM row comes in §6.1, after the mail server made
      its key; the PTR is set in OVHcloud's panel).
- [ ] No HSTS preload (NEW-25). Moving the DNS to Cloudflare later is optional ([deploy §1.5](deploy.md#15-dns-at-spaceship-d-1127-and-cloudflare-later)).

## 3. Images and the deploy workflow (C1 in GitHub)

[deploy §6 and §8](deploy.md#8-ci).

- [ ] Repository variables: `OWLETLY_DOMAIN=owletly.com`, `OWLETLY_WEB_META=off` (NEW-15: no Meta script while the alpha
      runs the simulator).
- [ ] Environment **`alpha`** with required reviewers C1 and C2, and the secrets `ALPHA_SSH_HOST`, `ALPHA_SSH_USER`
      (`deploy`), `ALPHA_SSH_KEY` (the CI key's private half), `ALPHA_SSH_KNOWN_HOSTS` (`ssh-keyscan -t ed25519 <host>`,
      compared by a key holder with the server's own `ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub`),
      `GHCR_READ_USER` and `GHCR_READ_TOKEN` (a classic PAT with `read:packages` only).
- [ ] Tag the release (for example `v0.7.0`) on the default branch. The release workflow runs CI, then pushes
      `owletly-{core,brain,web,backup}` to GHCR with SBOM, provenance and a cosign signature. Check the four images and
      their tags in the organisation's packages.

## 4. Secrets and the first deploy (C1 + C2 at the server, Eng typing)

The installer's `secrets` and `start` steps did this (with the images from the registry when a release tag exists, or
built on the server for the very first install: [deploy §1.4](deploy.md#14-the-guided-installer-deployprodsetupsh-d-1122)).
Check the boxes against what it printed; by hand:

- [ ] Run **deploy alpha** once (Actions → deploy alpha → the tag, confirm `deploy`; C2 approves). It copies `deploy/`
      to `/opt/owletly/deploy` and then stops at the settings check (`.env does not exist`): expected on the first run.
- [ ] On the server as `deploy`, generate every internal secret **on the server, never on a laptop**
      ([deploy §1.3](deploy.md#13-secrets-and-settings-deployprodenv)):
      ```bash
      cd /opt/owletly
      deploy/prod/gen-secrets.sh --domain owletly.com --image-prefix ghcr.io/<github org, lower case>
      deploy/prod/gen-secrets.sh --check        # refuses dev, short, equal or malformed values, and ALPHA=1 with live mode
      ```
      It sets `OWLETLY_ALPHA=1` and `OWLETLY_INTEGRATIONS_MODE=simulator` (A-01 option 2: the production system in
      simulator mode) and never prints a value.
- [ ] Copy every value into Bitwarden (`server-prod`, the **alpha set**, A-16); put `OWLETLY_VAULT_KEY`,
      `OWLETLY_PII_PEPPER` and `RESTIC_PASSWORD` also into the two offline escrow copies. Losing them makes saved
      logins, the fraud network and every backup unreadable.
- [ ] Edit `deploy/prod/.env` by hand: `OWLETLY_ACME_EMAIL=alerts@owletly.com`, `OWLETLY_ALERT_TELEGRAM_BOT_TOKEN` and
      `_CHAT_ID` (A11), the off-site backup (`OWLETLY_BACKUP_REMOTE_REPO=s3:https://<endpoint>/<bucket>/owletly`,
      `OWLETLY_BACKUP_S3_ACCESS_KEY_ID`, `_SECRET_ACCESS_KEY`; [backups §1](backups.md#1-set-up)). Leave
      `OWLETLY_AI_PROFILE` empty unless the founders approved a model download (§6.5).
- [ ] Re-run **deploy alpha** with the same tag. It pulls, migrates as the owner role, starts everything with
      `--wait` and runs `smoke.sh`. Evidence: the workflow log ends with `deploy.sh: vX.Y.Z is live` and
      `smoke.sh: every check passed`.
- [ ] Check the runtime role (BUG-0015): `deploy/prod/compose.sh logs core-api | grep 'database role check passed'`
      shows `session_user owletly_app_login`, `current_user owletly_app`; `deploy/prod/compose.sh run --rm cli alpha status`
      prints the live gates (all "blocking" in the alpha — that is right).
- [ ] Public addresses in module settings ([deploy §6.4](deploy.md#64-after-the-first-deploy-public-addresses-in-module-settings)):
      nothing to set by hand since 2026-12-28 (EDGE-7). Connect (`callback_base_url`, `console_url`), payments
      (`return_base_url`, `connect_return_url`) and billing (`public_api_base_url`, `console_billing_url`) derive theirs
      from `OWLETLY_PUBLIC_API_URL` and `OWLETLY_CONSOLE_URL` when left at their defaults (BUG-0464); evidence: a
      workspace's `GET /v1/payments/settings` shows `return_base_url` `https://api.owletly.com`, and the connect, payments
      and billing health in ops lists no `unreachable_urls` and no `stale_console_urls`. Connect values set by hand by an
      earlier version of this step are the same addresses and keep working; reset them to the default before the console
      or the API ever moves ([deploy §1.7](deploy.md#17-public-origins-the-api-the-web-apps-and-cors)).

## 5. People: operators, testers, the demo shop

Two separate doors, both needed ([deploy §5](deploy.md#5-access-the-sign-in-gate-a-13-a-14)): the **sign-in gate** at
`auth.owletly.com` decides who may load `ops.`, `mon.` and `app.`; **owletly-core** decides who may sign in to the
console and ops (its access list, its own two-step login for operators). Every operator and tester therefore gets a
gate account **and** an Owletly account. Pass every password and setup key privately, never by email or a group chat
(A-27) — except the invitation emails Owletly sends itself once mail works (§6.1).

### 5.1 Operators (A-13: at most three, two-step login everywhere)

The installer's `admins` step made the **two key holders** the first operators (a gate account with its TOTP QR code,
and an Owletly operator); a third operator the teams name (D-1127) is added by hand:

- [ ] Gate account per operator: `deploy/prod/gate/user.sh add <name> <email> admins "<Display Name>"` (prints a
      one-time gate password once) and `deploy/prod/gate/user.sh totp <name>` (prints the otpauth URI once: show it as a
      QR code with `qrencode -t ansiutf8 '<uri>'`). A fourth admin is refused.
- [ ] Owletly account: `deploy/prod/compose.sh run --rm cli admin create --email <email> --name "<Name>"`. With the mail
      server up (§6.1) the one-time password is **emailed** ("Your Owletly operator account") and the command says so;
      before that it is printed once.
- [ ] The operator signs in at `https://ops.owletly.com`: the gate (password + TOTP), then Owletly with the one-time
      password → chooses an own password → sets up two-step login (QR code, first code, **10 recovery codes stored
      offline**). Until then `/ops/v1` answers `403 mfa_required`. Lost phone: another operator runs
      `cli admin reset-two-step --email …` and the person sets it up again ([alpha §4](alpha.md#4-operators-and-the-ops-console-a-13)).

### 5.2 Testers (A-14: only allow-listed emails reach the console; A-02: the team first, then 3-5 friendly shops)

For each tester (Phase B: only after the shop signed the tester agreement, A-21):

- [ ] Gate: `deploy/prod/gate/user.sh add <name> <email> testers` (one factor at the gate by default,
      `OWLETLY_GATE_CONSOLE_POLICY`).
- [ ] Workspace: a team member gets every module, a shop the main flow + connect + owlEDU ([alpha §6](alpha.md#6-tester-workspaces-and-the-demo-shop-a-27)):
      ```bash
      deploy/prod/compose.sh run --rm cli workspace create --name "Team: Shamim" --slug team-shamim --owner-email shamim@… --owner-name Shamim --profile team
      deploy/prod/compose.sh run --rm cli workspace create --name "Rangpur Crafts" --slug rangpur-crafts --owner-email mina@… --owner-name Mina --profile shop
      deploy/prod/compose.sh run --rm cli workspace add-member --workspace rangpur-crafts --email rafi@… --name Rafi --role sales
      ```
      Each puts the email on the access list and puts the workspace on the free **alpha** plan (never invoiced, never
      suspended). The invitation ("You're invited to … on Owletly") carries the one-time password; the CLI says "the
      one-time password was emailed to …" (or prints it once while mail is off). The ops console's **Alpha** page does the
      same.
- [ ] The shared demo shop, once, with every tester as a member:
      `deploy/prod/compose.sh run --rm cli alpha demo-shop --member <email>:<Name>[:role] …` (simulator mode only; its
      demo staff have random passwords nobody knows).
- [ ] Tell testers the data rules (A-09): made-up shopper names, **made-up Bangladeshi phone numbers** and addresses;
      their own products and prices are fine. No real customer data, ever (real numbers would enter the shared fraud
      list).
- [ ] Taking someone off: `cli allowlist remove <email>` (their console session ends within a minute) and
      `deploy/prod/gate/user.sh disable <name>`.

## 6. Mail, SMS, alerts, backups, the watch VPS

### 6.1 Self-hosted email (P2-12, A-27)

[email and SMS §2-§3](email-and-sms.md#2-mail-server-set-up-once-on-the-core-vps). Preconditions: PTR set, port 25 open,
Caddy already holds the certificate of `mail.owletly.com`. The installer's `mail` step checks all three and waits
(pending, nothing breaks) until they are true; then **`deploy/prod/setup.sh mail`** does the boxes below in one run.

- [ ] `deploy/prod/setup.sh mail` → "ok" for port 25, the reverse DNS and the certificate; it starts the mail server,
      runs `deploy/mail/setup.sh` (mailboxes, aliases, the DKIM key, core's SMTP settings), recreates the server, points
      the gate and Alertmanager at it as `alerts@`, restarts them and core, and prints the table again with the DKIM row.
      By hand: [email and SMS §2](email-and-sms.md#2-mail-server-set-up-once-on-the-core-vps).
- [ ] Add the DKIM row (`owl1._domainkey`, one TXT value without quotes) at Spaceship; then `deploy/prod/dns.sh --check`
      (or `deploy/prod/doctor.sh`) shows every mail record `ok`.
- [ ] Move the team mailboxes' first passwords from `deploy/prod/.env.mail` into Bitwarden, then delete that file.
- [ ] (done by `setup.sh mail`) Point the gate and Alertmanager at the mail server **by the certificate's name** (the server answers as
      `mail.owletly.com` on the networks the gate and Alertmanager use): in `deploy/prod/.env`
      `OWLETLY_GATE_SMTP_ADDRESS=submission://mail.owletly.com:587`, `OWLETLY_GATE_SMTP_USERNAME`/`_PASSWORD` (the `alerts@`
      mailbox), `OWLETLY_ALERT_EMAIL_TO=<on-call addresses>`, `OWLETLY_ALERT_SMTP_SMARTHOST=mail.owletly.com:587`,
      `OWLETLY_ALERT_SMTP_USERNAME=alerts@owletly.com`, `OWLETLY_ALERT_SMTP_PASSWORD`; then
      `deploy/prod/compose.sh up -d gate alertmanager`. Once the gate can mail one-time codes, testers may move to
      two-step at the gate too (`OWLETLY_GATE_CONSOLE_POLICY=two_factor`).
- [ ] Check in ops (Modules → notify → actions): `notify.mail_dns_check`; `notify.send_test {channel: email, to: <a Gmail
      and an Outlook address you own>}`; a mail-tester.com score of 9/10 or better. Warm up slowly: invitations, resets
      and alerts only in weeks 1-2.

### 6.2 SMS: both routes for the team phase (D-1126)

- [ ] **Email** (§6.1) reaches owners and testers: invitations, resets, alerts.
- [ ] **The alpha-only Android phone**: `deploy/prod/setup.sh sms-phone` and the phone steps of
      [email and SMS §5](email-and-sms.md#5-the-alphas-android-phone-alpha-only) (WireGuard QR code, the gateway app's
      local server, its webhook signing key); then ops → `notify.send_test {channel: sms, to: <a team member's own
      number>}`. Legally an internal stopgap (CF-10): only the team's and testers' own verified numbers, never shoppers;
      owletly-core refuses it in live mode, `gen-secrets.sh --check` refuses it with live mode, and graduation refuses
      while it is configured (§10 step 5: `setup.sh sms-phone --remove`).
- [ ] Without the phone route, SMS go to the **simulator** (nothing leaves the server) and phone verification answers
      `409 sms_not_available`. A licensed aggregator (SSL Wireless, Alpha SMS) needs the Bangladeshi entity and is a
      launch item.

### 6.3 Alerts and the outside view (A-20)

- [ ] Telegram: send a test from Alertmanager (`deploy/prod/compose.sh exec alertmanager amtool alert add Test
      severity=critical --alertmanager.url=http://localhost:9093/alertmanager`); it reaches the alerts group at any hour;
      warnings only 10:00-22:00 Dhaka ([monitoring §3](monitoring.md#3-alerts)).
- [ ] Outside heartbeat, free (D-1122; [deploy §3.6](deploy.md#36-the-outside-view-without-a-second-vps-d-1122)): a
      Healthchecks.io account (Lumetrix role address), a check with period 1 minute and grace 3 minutes, its Email and
      Telegram integrations; then `deploy/prod/setup.sh watch` with the ping URL. The check turns green within two
      minutes. Optional: an UptimeRobot keyword monitor on `https://api.owletly.com/healthz` ("ok", 5 minutes).
- [ ] **Drill**: `deploy/prod/compose.sh stop caddy` for 6 minutes; Healthchecks.io must alert on-call within 5 minutes
      (ADR-0026 confirmation; the heartbeat checks the API through Caddy since 2026-12-11). Record the time it took, then
      `deploy/prod/compose.sh start caddy`. (The watch VPS of [monitoring §4](monitoring.md#4-the-outside-view-the-watch-vps)
      stays an option.)
- [ ] Grafana at `https://mon.owletly.com` (gate, admins with TOTP): the overview dashboard shows every service.
- [ ] **The escalation chain** (beta E12, [on call §2, §4](on-call.md#4-the-critical-escalation-chain)): the backup's and
      the sponsor's addresses in `.env` (`OWLETLY_ALERT_BACKUP_EMAIL_TO` / `_TELEGRAM_CHAT_ID`, `OWLETLY_ALERT_SPONSOR_*`),
      `compose.sh up -d alertmanager`, and its log says `critical alerts escalate: backup after 15m …, sponsor after
      30m …` (not `WARNING no escalation chain`); the rota table of on-call.md §2 filled for the first weeks (G22).
      `https://status.owletly.com/` shows every public name operational (`notice.sh show`: no notice).

### 6.4 Backups (A-22: nightly, encrypted, 14 days, one restore test before the shops)

- [ ] Off-site bucket: a private Backblaze B2 bucket and an application key limited to it (first 10 GB free), then
      `deploy/prod/setup.sh offsite` → its first backup says "off-site yes" (Cloudflare R2 or any S3 work the same way).
- [ ] `deploy/prod/compose.sh run --rm backup backup` → "backup done … off-site yes".
- [ ] `deploy/prod/compose.sh run --rm restore-test` → "restore test passed" (row counts equal, forced RLS as dumped,
      tenant isolation on the copy). Record the date: this is the restore A-23 asks for, and must be repeated **before
      the friendly shops join** (the nightly job's `RestoreTestStale` alert says when it is due).
- [ ] Check the backup and restore metrics reached monitoring (`BackupMissing` resolves).

### 6.5 AI (A-11, A-22)

- [ ] Nothing to do to start: the brain answers with rules and templates, offline, at no cost. On the small server
      the local model is **off by default** (D-1122); its profile leaves exactly the `vps-8gb` model's 2.5 GB free
      ([deploy §4.1](deploy.md#41-the-profiles)), so it is turned on only if the scorecard picks a model that fits it
      (D-1125); a bigger one means the large profile first.
- [ ] A self-hosted model only after the founders approve the exact model file and the scorecard passes
      ([AI models §2-§4](ai-models.md#2-turn-it-on)): `OWLETLY_AI_PROFILE`, `deploy/ai/fetch-model.sh`, `deploy/prod/.env.brain`.
      A paid or free API key only with a spend cap and a recorded "no training on our data" term.

## 7. Acceptance: the alpha walk (C1, one operator, one team tester; about an hour)

The same walk the rehearsal scripts (`deploy/prod/walk.sh`), by hand on the real names:

- [ ] **Operator**: §5.1 end to end; `https://ops.owletly.com` shows the overview; Modules lists every module healthy
      (notify degraded only while mail is off).
- [ ] **Access list**: a sign-up attempt at the console says the alpha is invite-only; an email taken off the list is
      refused; a tester's gate account opens `app.` but not `ops.` or `mon.`.
- [ ] **Tester**: signs in with the emailed one-time password, chooses an own password, sees both workspaces (own and
      the demo shop).
- [ ] **An order end to end** in the demo shop (chat → order → TEST payment → courier → books): the tester adds an own
      product with stock; in closer's sandbox chat asks its price by code in Banglish, orders one, gives a made-up
      number and an address; the agent sends a checkout link; on `pay.owletly.com` the shopper sees **bKash and cash on
      delivery, no Nagad**, pays with bKash on the **TEST** page; the order becomes paid, shield approves it and it is
      handed to the courier simulator; the simulated courier reports it delivered about 36 hours after booking (its
      tracking; the rehearsal's `walk.sh` sends the courier's signed webhook at once instead); books shows the bKash
      payment, the paid invoice and a balanced trial balance.
- [ ] **Feedback**: the owl button in the console sends a report with a screenshot; it appears in ops (notify →
      `notify.feedback_list`), at `support@` and (if configured) in Telegram.
- [ ] **Email and SMS**: `notify.send_test` email to a real inbox arrives (not spam); `notify.send_test` SMS to a made-up
      number is `simulated`.
- [ ] **Emergency off-switch**, rehearsed once before the shops join (A-20): turn one module off for the demo shop in
      ops and back on ([kill switch](kill-switch.md)); record it.
- [ ] **E2E on a copy of the alpha** (A-23 "end-to-end tests pass on a copy of the alpha"): on a workstation, the same
      release: `deploy/prod/rehearse.sh up && rehearse.sh e2e && rehearse.sh down`. The suite refuses to run against
      the alpha itself: it reads `GET /ops/v1/system` and runs only on a simulator stack whose public names are on a
      reserved test domain ([e2e §1.1](e2e.md#11-against-a-copy-of-the-production-stack)).

Phase A (the team, about 2 weeks) starts when every box above is ticked and C1 gives the go. Phase B (3-5 shops) starts
after: no open S1/S2 bug, the restore test repeated, the off-switch rehearsed, every shop's tester agreement signed
(A-21), and C1's go.

## 8. Running the alpha

| When | Who | What |
|---|---|---|
| Every release | Eng + C2 approves | tag → release workflow → **deploy alpha**; `deploy.sh` backs up first and rolls back with `deploy.sh --rollback` ([deploy §6](deploy.md#6-deploy-roll-back-smoke)) |
| 10:00 Dhaka daily | On-call | feedback is sorted automatically in the app (D-1127); the digest at `support@`; real bugs get a BUG-NNNN in [bugs](../logbook/bugs.md) with `notify.feedback_triage`; blockers acknowledged within the hour ([email and SMS §10](email-and-sms.md#10-feedback-triage-a-19-a-20)) |
| Any time something looks wrong | On-call | `deploy/prod/doctor.sh`: every problem with its fix in plain words |
| 10:00-22:00 Dhaka | On-call | Telegram and email alerts ([monitoring §3](monitoring.md#3-alerts)); [incident response](incident-response.md); the off-switch ([kill switch](kill-switch.md)) |
| Nightly (automatic) | — | backup to the server and off-site, 14 days; weekly restore test; alerts if either is missing |
| Weekly | C1 | `cli alpha status` (alpha rows, live gates), disk and memory on Grafana, the gate's account list (`user.sh list`), the access list (`cli allowlist list`) |
| New tester | Operator | §5.2 |
| Someone leaves | Operator | `cli allowlist remove`, `gate/user.sh disable`; for an operator also `identity.disable_user` |
| Every 90 days | C1 + C2 | the rotation calendar of [accounts and secrets §5](accounts-and-secrets.md#5-rotation-calendar) |

## 9. What the rehearsals proved (2026-12-07, 2026-12-11) and what they could not

**The installer, 2026-12-11** ([deploy §7.2](deploy.md#72-the-installer-in-an-8-gb-vm-deployprodtestsinstaller-vmsh)):
`deploy/prod/setup.sh` on a fresh Ubuntu 24.04 with systemd, capped at **8 GB**, with options only: provisioning for real,
secrets, the Spaceship table, a stop at the images step and a resume after loading them, the stack healthy, both key
holders as gate admins (TOTP QR codes) and Owletly operators, the own mail server with its mailboxes and DKIM key;
re-runs changed nothing. The signed-in smoke test passed as the installer's first admin; a backup and a restore test
passed; with Caddy stopped the heartbeat stopped pinging. The stack used about **1.05 GB** idle (the VM 2.5 GiB with page
cache), so the small server has room for the vps-8gb model. Not provable there: Let's Encrypt, Spaceship's DNS, the
reverse DNS and port 25 to the world, WireGuard to a real phone — the first install on the VPS proves those (§1-§2,
§6), with `deploy/prod/doctor.sh` saying what is missing.

**The stack, 2026-12-07:**

On this workstation, the production compose under its own project (`owletly-rehearsal`), loopback ports and the
reserved domain `owletly.test`, Caddy's local CA, images built from the release commit:

- **check** — smoke test through Caddy anonymously and signed in at the gate with TOTP; core's role check
  (`owletly_app_login` → `owletly_app`); `/readyz`; a backup and the restore test.
- **walk** — every step of §5 and §7 above, scripted: operator invitation emailed, own password, `403 mfa_required`
  before two-step login, two-step login, ops through the gate; a shop-profile tester workspace and the demo shop with the
  tester (invitation emailed); sign-up closed, an off-list email refused, the gate's tester boundaries; the order end to
  end (own product, Banglish chat, checkout on `pay.`, bKash TEST payment, no Nagad, shield, courier, delivered, books
  payment, paid invoice, balanced trial balance and integrity); feedback with a screenshot, seen in ops and emailed to
  `support@`; an SMS through the simulator route and a test email through SMTP; every scrape target up; an alert
  (the brain stopped) fired in Alertmanager, reached the alert mailbox by email and resolved; a backup and the restore
  test of the walk's data.
- **e2e** — the whole E2E suite against that copy (§7), the suite's people made the production way: 24 tests and 62
  sub-tests passed in about two minutes.

**The graduation rehearsal and the game day (beta E9, E12; built 2026-12-23).** `deploy/prod/rehearse.sh graduate` runs
§10 steps 3-10 on the workstation copy with every provider gate off and asserts step 10 ([deploy §7, §9](deploy.md#9-graduation-to-live-adr-0026-1)):
the dry run refuses on the alpha's configuration, the tester gate accounts are gone, the data plane is dropped and
Caddy's certificates kept, every secret rotated, live mode with api + worker, the console gate off, the fresh data
plane's epoch `live`, a new operator with two-step login, the live gates `env.prod`, `env.live_mode`, `env.alpha_unset`,
`env.operator_mfa`, `db.runtime_role`, `identity.operators_two_step`, `db.epoch`, `platform.not_graduated`,
`payments.no_simulated_accounts`, `brain.no_training_backends` and (since 2026-12-25) the autopilot's
`pilot.policies_all_off_at_graduation`, `pilot.redteam_actions_green` and `pilot.owner_phone_verified_for_money_out`
([autopilot](autopilot.md) §5) passing, both simulator webhooks turning from 401
to 404 under their routing headers (below), no alpha workspace, `smoke.sh` with `app.` ungated and `ops.`/`mon.`
gated, the status page, a backup and the restore test of the new epoch — `graduate.txt` is the record, exit 1 on any
failed assertion.
`rehearse.sh gameday` plays the two on-call SEV1 scenarios and times them ([on call §6](on-call.md#6-the-game-day)).
Both are driven against fakes by `deploy/prod/tests/run.sh` (every assertion shown to bite; a failing step aborts
with a FAILED record; a chain that pages nobody fails; a production domain refused).

**Recorded run, 2026-12-23** (images rebuilt from this branch, `rehearse.sh up`, `check`, `graduate`; `graduate.txt`):
`GRADUATION REHEARSAL PASSED` in 61 s — the dry run refused on five gates in the alpha (`billing.bd_collection_account`,
`billing.live_mode`, `identity.operators_two_step`, `env.alpha_unset`, `env.live_mode`); final backup 225 tables;
gate accounts admins only; data plane gone, `caddy_data` kept; secrets rotated, `gen-secrets --check` passed the live
configuration; operator `grad-ops` with two-step login; the ten live gates pass; epoch `live` written by the first
migrate; `smoke.sh` passed with `app.` ungated (200) and `ops.`/`mon.` redirecting to the gate; the TEST payment page
and both simulator webhooks 404; no alpha workspace; the status page 200; backup of the new epoch into the new
repositories; restore test passed in 5 s. Two notes the run left: the TEST page and the simulator webhooks already
answer 404 for an unknown token in the alpha, so those three assertions prove the live epoch only together with the
`env.live_mode` gate; the blocking gates `billing.bd_collection_account` and `billing.live_mode` pass only after their
own sandbox run (ADR-0021), as on the server.

**Review of that run, the same day: the three 404 lines were vacuous, and are now real.** A bare probe — no routing
header, an unknown token — is a 404 in *both* epochs: billing's hook answers "not found" whenever `X-Owletly-Simulator`
names no simulated provider, connect's whenever `X-Owletly-Platform` names no platform, and the TEST page for any
unknown token, live or not. The rehearsal now sends `X-Owletly-Simulator: bkash` to `/hooks/billing/simulator` and
`X-Owletly-Platform: shopify` to `/hooks/connect/simulator` with an empty body: simulator mode verifies the signature
and answers **401**, live mode has no such hook and answers **404** — the one answer that differs between the epochs.
A 404 *before* graduation is a FAIL (the probe would prove nothing afterwards), not a note; the TEST page's 404 is
recorded as a note and never counted as an epoch assertion. Checked against the development core in simulator mode
(401 with the header, 404 without, 404 for the TEST page) and against the handlers for live mode; the fakes of
`deploy/prod/tests/run.sh` answer as core does and a webhook still served after graduation, or not served before it,
fails the rehearsal. The recorded run's live epoch stands on `env.live_mode`, the epoch marker and the console gate
flip; the webhook lines of that record are superseded by the next run. The same review found `gen-secrets.sh --rotate`
cutting a carried-over value at a backslash (`awk -v` reads `\n`, `\t`, `\\` as escapes): fixed (the line goes through
the environment), its test carries a backslash value byte for byte, and `--check` now refuses a file with a stray
non-`KEY=` line (the second half of such a value), naming the line number and never the text.

**What the first attempt found, the same day** (the reason rehearsals exist): `gen-secrets.sh --rotate` kept only the
settings its template lists and dropped every key an operator or `setup.sh` had added — core's SMTP, Alertmanager's
mail and the escalation chain, `OWLETLY_MONITOR_MAIL`, the Postgres tuning, the workstation's binds and `local_certs`.
The fresh data plane came up with Caddy on the production defaults (0.0.0.0:80/443, asking Let's Encrypt and ZeroSSL
for `*.owletly.test`) and every edge assertion answered 000. On a server, §10 step 7 would have silently lost the
platform credentials (D-1676) and the mail. Fixed in `gen-secrets.sh` (every non-secret key is carried over; its test
now rotates a file with hand-added keys) and the diff check was added to step 7 below; the second attempt passed.
The rehearsal also showed the web image needs `brand/legal-entity.json` in its context (web.Dockerfile and its
dockerignore; a test now checks every out-of-directory import of the web apps).

The game day's rows are in [on call §6](on-call.md#6-the-game-day) (run on the same graduated stack right after).

Found and fixed by the rehearsal: a gate account added while the gate was reading its file could load without its
group (every page "forbidden"), and the gate missed an account change made within a second of the previous one; the
gate and Alertmanager could not reach the mail server (wrong network); the operator was not told when a tester's
one-time password had been emailed; `notify.send_test` reported the message as it was before sending; the site with
the legal pages was not in the web image (a placeholder was); the E2E suite could not run on a production copy. The
E2E run on the copy then found what only the production layout shows: Meta's TEST consent page and four other
database helpers returned nothing under the production roles (fixed by migrations); the simulators keep their state
per process, so the alpha now runs owletly-core as **one process** (`OWLETLY_CORE_API_ROLE=all`, no separate worker)
until graduation; settings, flag and kill-switch changes now reach every process at once; an operator's AU workspace
was created in BDT. Final run: `check`, `walk` (74 checks) and `e2e` (every scenario) passed; the graduation dry run
refused on the live gates as it must. Not provable on a workstation, so first seen on the VPS: Let's Encrypt certificates,
real DNS and PTR, port 25 and inbox placement, the off-site bucket, Telegram, the watch VPS, GHCR pulls and the deploy
workflow over SSH.

## 10. Graduation to live (later, same hosts, a new epoch)

[ADR-0026 §1](../adr/0026-alpha-on-production-and-sovereign-stack.md) is binding: **a fresh data plane and a new secret
set; nothing from the alpha is restored into live**. The manuals: [deploy §9](deploy.md#9-graduation-to-live-adr-0026-1),
[alpha §10](alpha.md#10-graduating-to-live), [email and SMS §12](email-and-sms.md#12-graduation-alpha--live). The
public-launch gates of [alpha-plan §9](../product/alpha-plan.md) decide **when**; this decides **how**. Rehearse it once on
a workstation copy first (ADR-0026: "rehearsed once on a disposable copy before it is used"): `deploy/prod/rehearse.sh
up` then `rehearse.sh graduate` runs steps 3-10 below and asserts step 10 (beta E9; the record in §9).

1. [ ] **Decide** (founders): the date, the tester notice period for alpha backups (proposal 30 days), and which live
       gates open first (payments `live_mode` per rail, connect per platform: F-1…F-6).
2. [ ] **Freeze and export**: announce the end to testers; export the feedback queue, the bug-log evidence and the
       Genesis gate evidence (Q-6) to the KB.
3. [ ] **Inventory**: `cli alpha status` and `cli alpha graduate` (dry run): it lists every alpha workspace and refuses
       on the live gates — keep its output as the record of what the alpha held.
4. [ ] **Final backup**: `deploy/prod/compose.sh run --rm backup backup`. Keep alpha backups only as long as the tester
       notice allows, then delete the restic repositories (local and off-site). They are never restored into live.
5. [ ] **Remove alpha-only parts**: the Android SMS route if it was used (`deploy/prod/setup.sh sms-phone --remove`:
       unsets `OWLETLY_SMS_ANDROID_*`, removes the tunnel and its `sms_data` volume, closes UDP 51820; D-1126); revoke every tester gate account
       (`gate/user.sh remove`).
6. [ ] **Drop the data plane**: `deploy/prod/compose.sh down`, then
       `docker volume rm owletly_pg_data owletly_nats_data owletly_sim_state owletly_gate_data` (Redis keeps nothing).
       The mail volumes, Caddy's certificates and the monitoring history stay.
7. [ ] **New secrets**: `deploy/prod/gen-secrets.sh --rotate` (every secret new, every setting kept: check with
       `diff .env.rotated-<time> .env`, which must show only the secrets); set `OWLETLY_INTEGRATIONS_MODE=live`, empty
       `OWLETLY_ALPHA=` (compose passes it empty, never a default), and split owletly-core into api and worker
       (`OWLETLY_CORE_API_ROLE=api`, `OWLETLY_CORE_WORKER_REPLICAS=1`; the alpha runs one process because the simulators
       keep their state in memory, [deploy §3.1](deploy.md#31-services)); `gen-secrets.sh --check`. A new `RESTIC_PASSWORD` and
       new repositories for the live epoch; rotate the `no-reply@` mailbox password (core's SMTP login and its
       bounce reader; sender-spoof protection is on, [email and SMS §2](email-and-sms.md)) (`setup email update …`,
       then the env file). Escrow the new root keys; destroy the alpha set in Bitwarden only
       after step 10 passes.
7a. [ ] **Open the console** (beta E3, [deploy §5](deploy.md#5-access-the-sign-in-gate-a-13-a-14)): set
       `OWLETLY_GATE_CONSOLE=off` in `.env` **after** `OWLETLY_ALPHA=` is empty (core refuses `off` while the alpha
       acknowledgement is set). `app.<domain>` is then served to everyone and owletly-core's sign-in, sign-up and access
       list decide; `ops.` and `mon.` stay behind the gate with the admins' TOTP. The tester gate accounts went in
       step 5; `gate/user.sh list` shows admins only. The edge rate limits on sign-in, sign-up, recovery and checkout
       submit (beta E5, [security §2.1](../architecture/security.md#21-appsconsole-merchant-spa)) are in the web image
       and need no step.
8. [ ] **Live web build**: rebuild and release with `OWLETLY_WEB_META=on` only if live Meta (F-2) is approved; otherwise
       keep `off`.
9. [ ] **Deploy** the release (§4 deploy alpha): fresh roles, migrations, then the operators again (§5.1, new accounts,
       new two-step login). `cli alpha status` must now show `env.live_mode`, `env.alpha_unset`, `env.operator_mfa`,
       `db.runtime_role` and `identity.operators_two_step` passing; billing's gates pass only after billing's own
       sandbox run (ADR-0021). **The shopper notice** (D-1686): the first migrate switched `shield.network_sharing` off
       (nothing was recorded on the fresh data plane), so `shield.network_notice_recorded` passes and nothing is
       shared. Once the notice text is approved, set shield's global `network_notice_version` to the version the
       shopper pages show (`GET /v1/shield/network-notice` → `shown_version`) in ops → module settings, **then** switch
       `shield.network_sharing` on again ([alpha §10](alpha.md#10-graduating-to-live)). The rehearsal asserts the gate
       passes after its fresh data plane.
10. [ ] **Smoke the new epoch**: `smoke.sh`; the simulator webhooks answer 404 **to a probe carrying their routing
       header** (`curl -sX POST https://pay.<domain>/hooks/billing/simulator -H 'X-Owletly-Simulator: bkash' -d '{}'`
       and `.../hooks/connect/simulator -H 'X-Owletly-Platform: shopify' -d '{}'`: 401 in the alpha, 404 now; a bare
       probe is a 404 in both epochs and proves nothing); the TEST tools are gone from the console; no alpha workspace
       exists; a backup and a restore test of the new epoch pass; the access list stays on (identity setting
       `access_allowlist`) until the founders open sign-up (A-14 "later they register first"). The gate flip of step 7a
       took: `curl -sI https://app.<domain>/` answers `200` (no redirect to `auth.`), `curl -sI https://ops.<domain>/`
       and `https://mon.<domain>/` still redirect to the gate.
10a. [ ] **No full-access API keys** (NEW-18, D-1080): `cli alpha status` shows `identity.no_full_access_keys` passing;
       if not, ops action `identity.reissue_full_access_keys` (dry run, then `{"dry_run": false}`) and tell the owners to
       create narrower keys ([open-platform §2.1](../architecture/open-platform.md)). New keys default to Sales; an
       assistant key is never Owner.
10b. [ ] **AI-assistant sign-in** (NEW-27): `curl https://api.<domain>/.well-known/oauth-authorization-server` names
       `issuer` = `https://api.<domain>` (set `OWLETLY_PUBLIC_API_URL`), `code_challenge_methods_supported: ["S256"]`;
       `curl -i -X POST https://api.<domain>/mcp` answers 401 with `resource_metadata=`; identity setting
       `oauth.consent_url` empty (= `OWLETLY_CONSOLE_URL`, else derived `https://app.<domain>`) or set; connect Claude.ai once with a test workspace
       and revoke it from the console ([open-platform §4.4](../architecture/open-platform.md)).
10c. [ ] **Assistant order confirmation amounts** set by the founders (connect `open_platform.mcp_confirm_above`,
       per currency; defaults Tk 10,000 / US$100 / A$150).
11. [ ] **Open gates one by one**, each after its public-launch gate passes (payments `live_mode` per rail, connect per
       platform), never all at once.

Two things are still to build before this runs for real (tracked in the release report of 2026-12-07): the **epoch
marker** of ADR-0026 (core refusing live mode on a database that ran the simulator), and a staging set for e2e runs and
demos after graduation (ADR-0026: `*.staging.owletly.com`, a disposable VPS per run). [Alpha §10](alpha.md#10-graduating-to-live)
and [deploy §9](deploy.md#9-graduation-to-live-adr-0026-1) describe this same procedure (2026-12-08): `alpha graduate` is the
dry-run inventory of step 3; its in-place `--confirm` purge (alpha §10.1, run as the owner through `cli-owner`) serves
disposable copies only.
