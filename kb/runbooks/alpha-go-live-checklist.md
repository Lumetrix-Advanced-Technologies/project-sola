# Runbook — Alpha go-live checklist (Singapore VPS) and graduation to live

> Status: **Living** · Owner: Release engineering · Created 2026-12-07 · Decisions: founders' answers of 2026-12-07
> (A-01 option 2, A-02, A-09, A-13, A-14, A-16, A-19, A-20, A-21, A-22, A-23, A-27, B-01, NEW-1, NEW-2, NEW-14, NEW-15,
> NEW-25, P2-12, Q-3; "Nagad only for our subscriptions"), [ADR-0026](../adr/0026-alpha-on-production-and-sovereign-stack.md)
> · Accounts first: [accounts and secrets](accounts-and-secrets.md) · The manuals this checklist sequences:
> [deploy](deploy.md), [alpha](alpha.md), [email and SMS](email-and-sms.md), [backups](backups.md),
> [monitoring](monitoring.md), [AI models](ai-models.md), [kill switch](kill-switch.md), [incident response](incident-response.md)

This is the **order of work** to stand the internal alpha up on the Singapore VPS once the accounts exist, to run it,
and later to graduate the same hosts to live. It does not repeat the manuals: every step names the command and the
check that proves it worked, and links the section that explains it. Tick the boxes in a copy of this page (or the
team's tracker) and keep the evidence lines (dates, versions, outputs) — they are the Genesis gate evidence (A-23).

**People.** C1 = the founder at Lumetrix, C2 = the second key holder (A-16); they hold every secret and approve every
deploy. **On-call** = the named primary and backup, 10:00-22:00 Dhaka (A-20). **Sorter** = the person who triages
feedback daily (A-19). **Eng** = whoever runs the commands with C1 watching. The public name is always
"Lumetrix · Owletly team" (B-01); patiHash appears in no public text, account name or email.

**Everything was rehearsed** on a workstation on 2026-12-07 with the same images, scripts and compose files
(`deploy/prod/rehearse.sh up | check | walk | e2e | down`, [deploy §7](deploy.md#7-rehearsal-on-a-workstation)); §9 lists
what that rehearsal proved and what it could not.

Contents: 0 Before you start · 1 The server · 2 DNS · 3 Images and the deploy workflow · 4 Secrets and the first deploy ·
5 People: operators, testers, the demo shop · 6 Mail, SMS, alerts, backups, the watch VPS · 7 Acceptance (the alpha
walk) · 8 Running the alpha · 9 What the rehearsal proved · 10 Graduation to live

---

## 0. Before you start

- [ ] Every "alpha" account of [accounts and secrets §0 and §2](accounts-and-secrets.md#0-this-week--what-lumetrix-opens-one-screen)
      exists in **Lumetrix's** name with two-step login on, and is recorded in the Bitwarden organisation: the
      owletly.com registrar (A3), Cloudflare DNS (A4, DNS only), the **OVHcloud core VPS** in Singapore (A5), the
      **watch VPS at another provider** (A6), SSH keys (A7), Bitwarden (A8), the GitHub organisation with the repository
      transferred (A9), the backup bucket (A10), the Telegram bot and alerts group (A11).
- [ ] The founders have named: the 2-3 operators (A-13, at most 3), on-call primary and backup (A-20), the sorter
      (A-19), the team testers for Phase A and the 3-5 friendly shops for Phase B (A-02).
- [ ] The release to deploy is merged on the default branch, CI is green, and **the rehearsal passed on that commit**:
      `deploy/prod/rehearse.sh up && rehearse.sh check && rehearse.sh walk && rehearse.sh e2e && rehearse.sh down` (about
      45-60 minutes on a 16 GB workstation; record the date and the commit).
- [ ] The legal drafts the site publishes (`kb/legal/drafts/`: terms, privacy, acceptable use, data deletion, and the
      unlisted alpha tester agreement) have been read by the founders. While a draft's status line says Draft, its page
      says "Draft for review" and is not indexed; the console's sign-in links to the tester agreement.
- [ ] Where the secrets live: **the stack reads `/opt/owletly/deploy/prod/.env`** (mode 600, owner `deploy`) and
      `deploy/prod/.env.brain`. [accounts and secrets §1.2](accounts-and-secrets.md#12-custody-a-16-and-where-values-live)
      still names `/etc/owletly/core.env` — the deploy runbook is what the scripts do; read that row as this file.

## 1. The server (C1 + Eng, about an hour)

[deploy §1](deploy.md#1-the-server). Proposal: OVHcloud **VPS-4** (8 vCores, 24 GB; room for the local model and the mail
server) or VPS-2 (8 GB) without a local model ([deploy §4](deploy.md#4-memory-measured-and-sizing)).

- [ ] Order Ubuntu 24.04 LTS in Singapore. Note its IPv4 (and IPv6) in Bitwarden.
- [ ] In the provider's panel set the **reverse DNS (PTR)** of the IPv4 (and IPv6) to `mail.owletly.com`.
- [ ] Port 25 outbound is open: on the VPS, `timeout 5 bash -c '</dev/tcp/gmail-smtp-in.l.google.com/25' && echo open`.
      If not, open the provider ticket now ([email and SMS §2](email-and-sms.md#2-mail-server-set-up-once-on-the-core-vps)).
- [ ] Each key holder has an ed25519 key; make the **CI deploy key** (its own key pair, no passphrase, private half only
      in the GitHub `alpha` environment).
- [ ] As root, copy `deploy/prod/provision.sh` and the public keys to the server, look first, then run:
      ```bash
      ./provision.sh --dry-run --deploy-keys deploy-and-holders.pub --admin <c1> --admin-keys c1.pub --admin <c2> --admin-keys c2.pub --mail [--ssh-from <CIDRs>]
      ./provision.sh            --deploy-keys deploy-and-holders.pub --admin <c1> --admin-keys c1.pub --admin <c2> --admin-keys c2.pub --mail [--ssh-from <CIDRs>]
      ```
- [ ] Check: `ssh deploy@<ip>` works with a key and `ssh root@<ip>` is refused; `sudo ufw status` lists 22 (or your
      CIDRs), 80, 443 and 25/465/587/993; `systemctl is-active fail2ban unattended-upgrades docker`; `swapon --show`.
- [ ] Watch VPS (another provider, ~€5/month): Ubuntu, the same keys, Docker; it needs no mail ports.

## 2. DNS (C1, Cloudflare, "DNS only" — never proxied)

[deploy §1.2 step 4](deploy.md#12-provisioning-once-then-whenever-the-script-changes). TTL 300 while setting up.

- [ ] A (and AAAA) for `owletly.com`, `www`, `app`, `ops`, `pay`, `api`, `auth`, `mon`, `mail` → the core VPS.
- [ ] Check from anywhere: `for h in "" www. app. ops. pay. api. auth. mon. mail.; do dig +short ${h}owletly.com; done`
      prints the VPS address nine times.
- [ ] No HSTS preload (NEW-25). The mail records (MX, SPF, DKIM, DMARC, MTA-STS, TLS-RPT) come in §6.1, after the mail
      server made its DKIM key.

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
- [ ] Public addresses in module settings, once, in the ops console after §5.1 ([deploy §6.4](deploy.md#64-after-the-first-deploy-public-addresses-in-module-settings)):
      connect `callback_base_url=https://api.owletly.com`, connect `console_url=https://app.owletly.com/apps`, payments
      `connect_return_url=https://app.owletly.com/payments/providers`, billing `console_billing_url=https://app.owletly.com/billing`.

## 5. People: operators, testers, the demo shop

Two separate doors, both needed ([deploy §5](deploy.md#5-access-the-sign-in-gate-a-13-a-14)): the **sign-in gate** at
`auth.owletly.com` decides who may load `ops.`, `mon.` and `app.`; **owletly-core** decides who may sign in to the
console and ops (its access list, its own two-step login for operators). Every operator and tester therefore gets a
gate account **and** an Owletly account. Pass every password and setup key privately, never by email or a group chat
(A-27) — except the invitation emails Owletly sends itself once mail works (§6.1).

### 5.1 Operators (A-13: at most three, two-step login everywhere)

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
Caddy already holds the certificate of `mail.owletly.com` (`deploy/prod/compose.sh logs caddy | grep mail.owletly.com`).

- [ ] ```bash
      deploy/prod/compose.sh --profile mail up -d mail
      deploy/mail/setup.sh                                           # mailboxes, aliases, DKIM key, core's SMTP settings
      deploy/prod/compose.sh --profile mail up -d --force-recreate mail
      deploy/prod/compose.sh up -d core-api core-worker              # core reads OWLETLY_SMTP_* and OWLETLY_MAIL_BOUNCE_*
      deploy/mail/dns-records.sh --domain owletly.com --ipv4 <VPS IPv4> --from-container
      ```
- [ ] Publish the printed MX, SPF, DKIM (`owl1._domainkey`), DMARC, MTA-STS and TLS-RPT records in Cloudflare; then
      `deploy/mail/dns-records.sh … --check`.
- [ ] Move the team mailboxes' first passwords from `deploy/prod/.env.mail` into Bitwarden, then delete that file.
- [ ] Point the gate and Alertmanager at the mail server **by the certificate's name** (the server answers as
      `mail.owletly.com` on the networks the gate and Alertmanager use): in `deploy/prod/.env`
      `OWLETLY_GATE_SMTP_ADDRESS=submission://mail.owletly.com:587`, `OWLETLY_GATE_SMTP_USERNAME`/`_PASSWORD` (the `alerts@`
      mailbox), `OWLETLY_ALERT_EMAIL_TO=<on-call addresses>`, `OWLETLY_ALERT_SMTP_SMARTHOST=mail.owletly.com:587`,
      `OWLETLY_ALERT_SMTP_USERNAME=alerts@owletly.com`, `OWLETLY_ALERT_SMTP_PASSWORD`; then
      `deploy/prod/compose.sh up -d gate alertmanager`. Once the gate can mail one-time codes, testers may move to
      two-step at the gate too (`OWLETLY_GATE_CONSOLE_POLICY=two_factor`).
- [ ] Check in ops (Modules → notify → actions): `notify.mail_dns_check`; `notify.send_test {channel: email, to: <a Gmail
      and an Outlook address you own>}`; a mail-tester.com score of 9/10 or better. Warm up slowly: invitations, resets
      and alerts only in weeks 1-2.

### 6.2 SMS

- [ ] Nothing to do for the team phase: with no route configured, SMS go to the **simulator** (nothing leaves the
      server) and phone verification answers `409 sms_not_available`; owners get email.
- [ ] Only if the founders want real SMS during the team phase: the alpha-only Android phone route
      ([email and SMS §5](email-and-sms.md#5-the-alphas-android-phone-alpha-only)) — legally an internal stopgap (CF-10),
      to the team's own verified numbers; graduation refuses while it is configured. A licensed aggregator (SSL Wireless,
      Alpha SMS) needs the Bangladeshi entity and is a launch item.

### 6.3 Alerts and the outside view (A-20)

- [ ] Telegram: send a test from Alertmanager (`deploy/prod/compose.sh exec alertmanager amtool alert add Test
      severity=critical --alertmanager.url=http://localhost:9093/alertmanager`); it reaches the alerts group at any hour;
      warnings only 10:00-22:00 Dhaka ([monitoring §3](monitoring.md#3-alerts)).
- [ ] Watch VPS: `docker compose -f deploy/watch/compose.yml up -d`; in Uptime Kuma (SSH tunnel to 127.0.0.1:3001) the
      HTTPS monitors and the push monitor of [monitoring §4](monitoring.md#4-the-outside-view-the-watch-vps); put the push
      URL in `OWLETLY_HEARTBEAT_URL` and `deploy/prod/compose.sh up -d heartbeat`.
- [ ] **Drill**: stop `caddy` for 6 minutes; the watch VPS must alert on-call within 5 minutes (ADR-0026 confirmation).
      Record the time it took.
- [ ] Grafana at `https://mon.owletly.com` (gate, admins with TOTP): the overview dashboard shows every service.

### 6.4 Backups (A-22: nightly, encrypted, 14 days, one restore test before the shops)

- [ ] `deploy/prod/compose.sh run --rm backup backup` → "backup done … off-site yes".
- [ ] `deploy/prod/compose.sh run --rm restore-test` → "restore test passed" (row counts equal, forced RLS as dumped,
      tenant isolation on the copy). Record the date: this is the restore A-23 asks for, and must be repeated **before
      the friendly shops join** (the nightly job's `RestoreTestStale` alert says when it is due).
- [ ] Check the backup and restore metrics reached monitoring (`BackupMissing` resolves).

### 6.5 AI (A-11, A-22)

- [ ] Nothing to do to start: the brain answers with rules and templates, offline, at no cost.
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
| 10:00 Dhaka daily | Sorter | the feedback digest at `support@`; triage with `notify.feedback_triage` (BUG-NNNN in [bugs](../logbook/bugs.md)); blockers acknowledged within the hour ([email and SMS §10](email-and-sms.md#10-feedback-triage-a-19-a-20)) |
| 10:00-22:00 Dhaka | On-call | Telegram and email alerts ([monitoring §3](monitoring.md#3-alerts)); [incident response](incident-response.md); the off-switch ([kill switch](kill-switch.md)) |
| Nightly (automatic) | — | backup to the server and off-site, 14 days; weekly restore test; alerts if either is missing |
| Weekly | C1 | `cli alpha status` (alpha rows, live gates), disk and memory on Grafana, the gate's account list (`user.sh list`), the access list (`cli allowlist list`) |
| New tester | Operator | §5.2 |
| Someone leaves | Operator | `cli allowlist remove`, `gate/user.sh disable`; for an operator also `identity.disable_user` |
| Every 90 days | C1 + C2 | the rotation calendar of [accounts and secrets §5](accounts-and-secrets.md#5-rotation-calendar) |

## 9. What the rehearsal proved (2026-12-07) and what it could not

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
a workstation copy first (ADR-0026: "rehearsed once on a disposable copy before it is used").

1. [ ] **Decide** (founders): the date, the tester notice period for alpha backups (proposal 30 days), and which live
       gates open first (payments `live_mode` per rail, connect per platform: F-1…F-6).
2. [ ] **Freeze and export**: announce the end to testers; export the feedback queue, the bug-log evidence and the
       Genesis gate evidence (Q-6) to the KB.
3. [ ] **Inventory**: `cli alpha status` and `cli alpha graduate` (dry run): it lists every alpha workspace and refuses
       on the live gates — keep its output as the record of what the alpha held.
4. [ ] **Final backup**: `deploy/prod/compose.sh run --rm backup backup`. Keep alpha backups only as long as the tester
       notice allows, then delete the restic repositories (local and off-site). They are never restored into live.
5. [ ] **Remove alpha-only parts**: the Android SMS route if it was used (unset `OWLETLY_SMS_ANDROID_*`,
       `compose.sh --profile sms down`, delete the `sms_data` volume); revoke every tester gate account
       (`gate/user.sh remove`).
6. [ ] **Drop the data plane**: `deploy/prod/compose.sh down`, then
       `docker volume rm owletly_pg_data owletly_nats_data owletly_sim_state owletly_gate_data` (Redis keeps nothing).
       The mail volumes, Caddy's certificates and the monitoring history stay.
7. [ ] **New secrets**: `deploy/prod/gen-secrets.sh --rotate`; set `OWLETLY_INTEGRATIONS_MODE=live`, empty
       `OWLETLY_ALPHA=` (compose passes it empty, never a default), and split owletly-core into api and worker
       (`OWLETLY_CORE_API_ROLE=api`, `OWLETLY_CORE_WORKER_REPLICAS=1`; the alpha runs one process because the simulators
       keep their state in memory, [deploy §3.1](deploy.md#31-services)); `gen-secrets.sh --check`. A new `RESTIC_PASSWORD` and
       new repositories for the live epoch; rotate the `no-reply@` mailbox password (core's SMTP login and its
       bounce reader; sender-spoof protection is on, [email and SMS §2](email-and-sms.md)) (`setup email update …`,
       then the env file). Escrow the new root keys; destroy the alpha set in Bitwarden only
       after step 10 passes.
8. [ ] **Live web build**: rebuild and release with `OWLETLY_WEB_META=on` only if live Meta (F-2) is approved; otherwise
       keep `off`.
9. [ ] **Deploy** the release (§4 deploy alpha): fresh roles, migrations, then the operators again (§5.1, new accounts,
       new two-step login). `cli alpha status` must now show `env.live_mode`, `env.alpha_unset`, `env.operator_mfa`,
       `db.runtime_role` and `identity.operators_two_step` passing; billing's gates pass only after billing's own
       sandbox run (ADR-0021).
10. [ ] **Smoke the new epoch**: `smoke.sh`; the TEST tools and the simulator webhooks answer 404; no alpha workspace
       exists; a backup and a restore test of the new epoch pass; the access list stays on (identity setting
       `access_allowlist`) until the founders open sign-up (A-14 "later they register first").
10a. [ ] **No full-access API keys** (NEW-18, D-1080): `cli alpha status` shows `identity.no_full_access_keys` passing;
       if not, ops action `identity.reissue_full_access_keys` (dry run, then `{"dry_run": false}`) and tell the owners to
       create narrower keys ([open-platform §2.1](../architecture/open-platform.md)). New keys default to Sales; an
       assistant key is never Owner.
10b. [ ] **AI-assistant sign-in** (NEW-27): `curl https://api.<domain>/.well-known/oauth-authorization-server` names
       `issuer` = `https://api.<domain>` (set `OWLETLY_PUBLIC_API_URL`), `code_challenge_methods_supported: ["S256"]`;
       `curl -i -X POST https://api.<domain>/mcp` answers 401 with `resource_metadata=`; identity setting
       `oauth.consent_url` empty (derived `https://app.<domain>`) or set; connect Claude.ai once with a test workspace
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
