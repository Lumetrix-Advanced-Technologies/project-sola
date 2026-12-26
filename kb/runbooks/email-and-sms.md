# Runbook — Owletly's own email and SMS (and the feedback queue)

> Status: **Living** · Owner: the notifications engineer with ops · Created 2026-12-07 · Module:
> [`notify`](../architecture/modules/notify.md) · Design: [ADR-0026](../adr/0026-alpha-on-production-and-sovereign-stack.md) §3 ·
> Founders: P2-12 (self-managed, sovereign), A-27 (send in the alpha), A-19 (feedback button), A-20 (on duty 10:00-22:00
> Dhaka), B-01 ("Lumetrix · Owletly team"), D-1126 (2026-12-11: the team phase sends by **email and the alpha-only
> Android phone**), D-1127 (owletly.com's DNS at Spaceship) · Set-up reviewed 2026-12-11: the guided installer's `mail`
> and `sms-phone` steps (`deploy/prod/setup.sh`, [deploy](deploy.md) §1.4) · Related: [deploy](deploy.md) §3.3, [accounts-and-secrets](accounts-and-secrets.md)
> §4.11-4.12 and S19, [backups](backups.md), [alpha](alpha.md), [kill-switch](kill-switch.md)

Contents: 1 The model · 2 Mail server set-up · 3 DNS checklist · 4 SMS routes · 5 The alpha's Android phone · 6 Settings
and variables · 7 Development · 8 Testing · 9 Operating it · 10 Feedback triage · 11 Troubleshooting · 12 Graduation

## 1. The model

```
owletly-core (notify)                                 the VPS                               the world
  templates, queue, retries, limits,  ──SMTP 587──▶  mail (docker-mailserver)  ──25──▶  recipients' mail servers
  quiet hours, opt-outs, audit        ◀─POP3S 995──  no-reply@ mailbox         ◀─25──  bounces, complaints (DSN, ARF)
                                      ──HTTPS──────────────────────────────────────▶  SMS aggregator (SSL Wireless, Alpha SMS, Twilio)
                                      ──8085──▶  sms-gateway (WireGuard) ──▶  the team's Android phone  (ALPHA ONLY)
  /hooks/notify/sms/*  ◀── signed receipts and STOP replies (Twilio, the phone)
```

* Nothing is configured → every transport is a **simulator**: messages are recorded as `simulated`, identity keeps
  showing one-time passwords to operators, nobody gets mail. This is the safe default on every machine.
* Transports follow their own variables, not `OWLETLY_INTEGRATIONS_MODE`: the alpha (simulator mode) sends real email
  to its testers (A-27) while shops, payments and couriers stay simulated.
* Owletly is **Lumetrix**: every message signs "Lumetrix · Owletly team" from `no-reply@owletly.com`; replies go to
  `support@`; patiHash never appears.

## 2. Mail server set-up (once, on the core VPS)

Prerequisites (one-time, outside the repo):

1. **Port 25 outbound.** Most providers block it on new servers (Vultr, Linode/Akamai, DigitalOcean); OVHcloud does not
   block it preventively ([accounts-and-secrets](accounts-and-secrets.md) A5). Check from the VPS:
   `timeout 5 bash -c '</dev/tcp/gmail-smtp-in.l.google.com/25' && echo open`. If closed, open a ticket ("transactional
   mail for our own domain, SPF/DKIM/DMARC configured, low volume") before anything else.
2. **Reverse DNS (PTR)** of the VPS's IPv4 (and IPv6, if used) = `mail.owletly.com`, set in the provider's panel.
   Gmail rejects mail from addresses whose PTR does not match their forward name.
3. **Firewall**: `deploy/prod/provision.sh --mail` opens 25, 465, 587 and 993. POP3 (110/995) stays private.
4. **Caddy holds the certificate of `mail.<domain>`** (its `mail.` site): the A record of `mail.` must point to the VPS
   and Caddy must have obtained the certificate (`deploy/prod/compose.sh logs caddy | grep mail.`) before the mail
   server starts.

Set-up (about ten minutes). **The guided installer does it** (2026-12-11): its `mail` step, or
`deploy/prod/setup.sh mail` later, checks port 25, the reverse DNS and Caddy's certificate (and waits, saying what to
fix, while one is missing), then runs the commands below, points the gate and Alertmanager at the server as `alerts@`
and prints the DNS table again with the DKIM row for Spaceship. By hand:

```sh
deploy/prod/compose.sh --profile mail up -d mail          # it waits up to 120 s for its first account…
deploy/mail/setup.sh                                       # …which this creates (run it right away; idempotent)
deploy/prod/compose.sh --profile mail up -d --force-recreate mail   # load the new DKIM key (a NEW container is needed)
deploy/prod/compose.sh up -d core-api core-worker          # core picks up OWLETLY_SMTP_* and OWLETLY_MAIL_BOUNCE_*
deploy/prod/dns.sh --from-container                        # every record to add at Spaceship, DKIM included (§3)
```

**Sender-spoof protection is on** (`SPOOF_PROTECTION=1` in `deploy/prod/mail/compose.yml`, 2026-12-07): every login
may send only with its own address (or an alias it owns) as the envelope sender. Core logs in as `no-reply@` and sends
MAIL FROM `no-reply@` (notify setting `email.bounce_address` empty, the default), so bounces return to the `no-reply@`
mailbox, which core's bounce reader drains (`OWLETLY_MAIL_BOUNCE_URL=pop3s://no-reply%40<domain>@mail.<domain>:995`,
same password) and matches to their message by the original `Message-ID`. Address extensions (VERP `bounces+<id>@`) are
refused under spoof protection; a relay that allows them can still use `email.bounce_address`. The gate logs in as
`alerts@` and sends as `alerts@` (`OWLETLY_GATE_SMTP_SENDER`), Alertmanager too. A server set up before 2026-12-07 with
a `bounces@` bounce URL is moved to `no-reply@` by re-running `setup.sh`; the old `bounces@` mailbox can be deleted.

`setup.sh` creates `no-reply@` (core's login and bounce mailbox), `privacy@` (P1-19), `support@`,
`security@`, `postmaster@`, `alerts@`, the aliases `abuse@`, `dmarc@`, `tls-reports@`, `hostmaster@` → `postmaster@`,
and the DKIM key (RSA 2048, selector `owl1`). It writes core's four variables into `deploy/prod/.env` (never
overwriting) and the team mailboxes' first passwords into `deploy/prod/.env.mail` (mode 600, git-ignored): move them to
the password manager (two custodians, S19) and delete that file. It never prints a password.

Then check from ops: action `notify.mail_dns_check` (after DNS), `notify.send_test {channel: email, to: <a Gmail and an
Outlook address you own>}` and a spam-score test (`notify.send_test` to the address mail-tester.com gives you; aim for
9/10 or better). Point the gate's and Alertmanager's mail at `mail.<domain>:587` (with that name, so their TLS check
matches the certificate): `OWLETLY_GATE_SMTP_ADDRESS=submission://mail.<domain>:587`,
`OWLETLY_ALERT_SMTP_SMARTHOST=mail.<domain>:587` with a mailbox login (`alerts@`).

**Warm-up.** A new IP has no reputation. Week 1-2: invitations, resets and alerts only (the alpha's few dozen mails a
day); keep `limits.email_global_per_minute` at 30; watch DMARC reports at `postmaster@` and bounces in
`notify.status`. Raise slowly. If inbox placement fails (CF-09), the same SMTP adapter can point at a paid relay by
changing `OWLETLY_SMTP_URL` only — a founders' decision (sovereignty).

RAM: the mail server measured about 40 MB idle (docker-mailserver v17 with antivirus, Amavis, SpamAssassin and Rspamd
off; 74 MB in the 8 GB installer rehearsal of 2026-12-11); its limit is 256 MB in the small server profile and 384 MB in
the large one (`OWLETLY_MAIL_MEM`, [deploy](deploy.md) §4). Backups include its three volumes (`/files/mail` in the backup service).

## 3. DNS checklist

owletly.com's DNS is at **Spaceship** (D-1127). `deploy/prod/dns.sh --from-container` prints every record of the server
(web, CAA and these mail records) as rows for Spaceship's panel (Advanced DNS → DNS records → Custom records; Host
without the domain, `@` for the domain; TXT values typed **without quotes**, one value even for the 2048-bit DKIM key);
`--check` verifies them against 1.1.1.1 and prints the row to add for each one missing ([deploy](deploy.md) §1.5).
`deploy/mail/dns-records.sh --domain owletly.com --ipv4 <IP> [--ipv6 <IP>] --from-container [--check]` still prints the
mail records alone, in zone-file form:

| Record | Name | Value | Why |
|---|---|---|---|
| MX | `owletly.com` | `10 mail.owletly.com.` | inbound mail (privacy@, support@, bounces) |
| A / AAAA | `mail` | the VPS | the mail host (also Caddy's `mail.` certificate) |
| TXT (SPF) | `owletly.com` | `v=spf1 mx -all` | only our mail host sends for the domain |
| TXT (SPF) | `mail` | `v=spf1 a -all` | the HELO name |
| TXT (DKIM) | `owl1._domainkey` | `v=DKIM1; h=sha256; k=rsa; p=…` | signatures by the server (selector `owl1`) |
| TXT (DMARC) | `_dmarc` | `v=DMARC1; p=none; rua=mailto:dmarc@owletly.com; adkim=s; aspf=s; fo=1` | alignment, reports to our own mailbox |
| TXT (MTA-STS) | `_mta-sts` | `v=STSv1; id=<yyyymmdd01>` | senders must use TLS to us |
| A | `mta-sts` | the VPS | serves the policy: the production Caddyfile has the `mta-sts.` site since 2026-12-11 (`OWLETLY_MTA_STS_MODE` testing → enforce) |
| TXT (TLS-RPT) | `_smtp._tls` | `v=TLSRPTv1; rua=mailto:tls-reports@owletly.com` | TLS failure reports |
| PTR | the IP | `mail.owletly.com.` | set in the VPS panel |

Policy steps: DMARC `p=none` → after 2-4 weeks of clean reports `p=quarantine` (re-run with `--dmarc-policy
quarantine`); MTA-STS `testing` → `enforce` after two clean weeks of TLS-RPT (`OWLETLY_MTA_STS_MODE=enforce` in `.env`,
`compose.sh up -d caddy`, and a new `id` with `deploy/prod/dns.sh --mta-sts-id <yyyymmdd>02`). DKIM rotation yearly:
`setup.sh --selector owl2`, publish `owl2`, switch, retire `owl1` after a week.

## 4. SMS routes

The router is owletly-core itself; routes are tried in the order of the setting `sms_routes` per destination (`BD`,
`AU`, `default`), using only providers configured on the server; with none, SMS go to the simulator (and phone
verification is refused in production: 409 `sms_not_available`).

| Route | When | Needs | Delivery reports |
|---|---|---|---|
| `sslwireless` (ISMS Plus API v3) | Bangladesh | a contract with SSL Wireless and an approved masking sender ID ("Owletly"); `OWLETLY_SMS_SSLWIRELESS_API_TOKEN`, `_SID` | none documented: stays `sent` |
| `alphasms` (sms.net.bd) | Bangladesh, second route | an Alpha SMS account; `OWLETLY_SMS_ALPHASMS_API_KEY`, `_SENDER_ID` | polled every 5 minutes |
| `twilio` | Australia and other countries | Twilio (ACMA-registered sender ID for Australia); `OWLETLY_SMS_TWILIO_*` | signed callbacks to `https://api.<domain>/hooks/notify/sms/twilio` |
| `android` | **internal alpha only** | §5 | signed webhooks from the phone (±5 min timestamp; a repeated callback is acknowledged but never applied twice: the nonce store, 2026-12-07) |

Bangladesh's rules (CF-10, accounts-and-secrets C5): application-to-person SMS must go through a **BTRC-enlisted A2P
aggregator** with a registered sender ID; BTRC cancelled many enlistments in 2025-2026, so check the current list at
signing. The aggregator contract likely needs the Bangladeshi entity (CF-01). Until a route exists, owners get email
only and SMS stays simulated — nothing breaks.

Cost guards: `limits.sms_per_tenant_per_day` (50), `limits.sms_per_recipient_per_hour` (5), `limits.sms_global_per_minute`
(20). Bangla text is UCS-2: 70 characters per SMS, 67 per part when longer; the delivery log shows `segments`.

Opt-out: a reply of STOP (or বন্ধ, UNSUBSCRIBE, CANCEL, END, QUIT) to a route that forwards replies (the phone, Twilio)
suppresses the number; START (or চালু) lifts it. Ops can block or unblock any number (`notify.suppression_*`).

## 5. The alpha's Android phone (alpha only)

For the team phase only, before an aggregator contract exists: a phone the team owns, with its own SIM, sends the
alpha's SMS to the team's and testers' own **verified** numbers (never shoppers; notify has no shopper audience).
Sending A2P SMS from a SIM is not a lawful business route in Bangladesh (CF-10): core refuses it in live mode and
`owletly alpha graduate` is blocked while it is configured. Keep the volume tiny (it is also limited by the SIM's own
operator).

**D-1126 (2026-12-11): the team phase uses both routes** — email (§2) for everyone, and this phone for real SMS to the
team's own numbers. The guided installer sets it up step by step: `sudo deploy/prod/setup.sh sms-phone` (about 15
minutes with the phone in hand). What you need: an Android phone the team owns (Android 5 or later), its own SIM with
an SMS bundle, Wi-Fi or mobile data, and a charger — the phone stays on, plugged in, at someone's desk.

On the **server** (`setup.sh sms-phone`), and on the **phone**, in this order:

1. Server: it explains the alpha-only rule, opens **UDP 51820** in the firewall, builds the small tunnel image locally
   (`owletly-local/owletly-sms-tunnel:1`, never pulled; about 5 MB of memory) and prints a **WireGuard QR code**.
2. Phone: install **SMS Gateway for Android** (sms-gate.app, from Google Play or its GitHub releases) and the official
   **WireGuard** app. Grant the gateway the SMS and phone permissions it asks for.
3. Phone, WireGuard: **+ → Scan from QR code** → scan the code on the server's screen → name the tunnel `owletly` → turn
   it **on**. The QR code is the phone's private key: do not photograph it or send it anywhere.
4. Phone, SMS Gateway: **Settings → Local server: ON, port 8080**; note the **user name** and set a long **password**
   (the app shows both on its home screen once the server runs). Then **Settings → Webhooks → Signing key**: type a
   long random key (for example 32 letters and digits from the password manager).
5. Phone, Android settings: **battery optimisation OFF** for both apps (Settings → Apps → each app → Battery →
   Unrestricted), so Android never stops the tunnel or the gateway at night.
6. Server: type the gateway's user name, password and signing key when asked (hidden; they go only into
   `deploy/prod/.env` as `OWLETLY_SMS_ANDROID_USERNAME`, `_PASSWORD`, `_WEBHOOK_KEY`, with
   `OWLETLY_SMS_ANDROID_URL=http://sms-gateway:8085`). It starts the tunnel, restarts owletly-core and registers the
   receipts and STOP replies webhook (`https://api.<domain>/hooks/notify/sms/android`). If the phone is not reachable
   yet (tunnel off), it says so: turn the tunnel on and run `setup.sh sms-phone` again (idempotent).
7. Test: ops → Modules → notify → `notify.send_test {channel: sms, to: <a team member's own number>}`; the delivery log
   shows `sent`, then `delivered` once the phone's receipt arrives. `deploy/prod/doctor.sh` flags the route as
   alpha-only every time it runs.

By hand, the same: `compose.sh --profile sms build sms-gateway`; `compose.sh --profile sms run --rm sms-gateway init
<server IP>`; `sudo ufw allow 51820/udp`; the four variables in `.env`; `compose.sh --profile sms up -d sms-gateway`;
`compose.sh up -d core-api`; then register the webhooks with the credentials in the shell's environment and passed BY
NAME only (never `-e NAME=value`: any local user reads a running command's arguments, and a typed value lands in the
shell history): `read -r -p 'gateway user: ' OWLETLY_SMS_ANDROID_USERNAME; read -rs -p 'gateway password: '
OWLETLY_SMS_ANDROID_PASSWORD; export OWLETLY_SMS_ANDROID_USERNAME OWLETLY_SMS_ANDROID_PASSWORD`, then `compose.sh --profile
sms run --rm -e OWLETLY_SMS_ANDROID_USERNAME -e OWLETLY_SMS_ANDROID_PASSWORD sms-gateway register-webhooks
https://api.<domain>/hooks/notify/sms/android`, then `unset OWLETLY_SMS_ANDROID_PASSWORD`. Inside the tunnel the
credentials reach curl as a config on its standard input, never as an argument (review 2026-12-11).

**Remove it before graduation**: `sudo deploy/prod/setup.sh sms-phone --remove` (unsets the variables, removes the
tunnel and its `sms_data` volume, closes UDP 51820, restarts core). `gen-secrets.sh --check` refuses the route with
`OWLETLY_INTEGRATIONS_MODE=live`, so a live deploy stops before anything changes if it is still set.

## 6. Settings and variables

Server variables (only in `deploy/prod/.env`, mode 600; full list with comments: `deploy/mail/notify.env.example`; the
SMS aggregators' variables are also platform credentials under D-1676 — `deploy/prod/.env.example` §5.7 lists them,
`gen-secrets.sh --check` refuses a half-set route, and `GET /ops/v1/credentials` shows their presence):
`OWLETLY_SMTP_URL` (+ `?tls=starttls|implicit|none&server_name=&ca_file=&helo=`), `OWLETLY_SMTP_PASSWORD`,
`OWLETLY_MAIL_BOUNCE_URL`, `OWLETLY_MAIL_BOUNCE_PASSWORD`, `OWLETLY_SMS_SSLWIRELESS_*`, `OWLETLY_SMS_ALPHASMS_*`,
`OWLETLY_SMS_TWILIO_*`, `OWLETLY_SMS_ANDROID_*`, `OWLETLY_SMS_ALLOW_REAL_IN_DEV`, `OWLETLY_FEEDBACK_TELEGRAM_BOT_TOKEN`,
`OWLETLY_FEEDBACK_TELEGRAM_CHAT_ID`, `OWLETLY_FEEDBACK_SLACK_WEBHOOK_URL`. The slots (`deploy/prod/mail/compose.yml`,
`deploy/prod/sms/compose.yml`) pass them to `core-api` and `core-worker`. core refuses to start on an unsafe
combination: `tls=none` with `OWLETLY_ENV=prod`, the Android route in live mode, the Android route without its webhook
key, Twilio without a sender, half a Telegram configuration, a non-https Slack URL.

Runtime settings (ops → modules → notify): sender identity, console and ops origins for links, `sms_routes`, limits,
default quiet hours, the sync-failure alert threshold, `deliver_invitations` (off = identity shows passwords again),
invitation timeout, attempts, feedback addresses and digest hour, retention. Flags: `notify.email_sending`,
`notify.sms_sending`, `notify.feedback`.

## 7. Development

* Default: the simulator. Invitations show the one-time password as before; messages appear in the workspace's
  delivery log (`GET /v1/notify/messages`, owners) as `simulated`.
* To see real emails: `docker compose -f deploy/mail/compose.dev.yml up -d` (Mailpit, about 20 MB), set
  `OWLETLY_SMTP_URL=smtp://localhost:51025?tls=none`, restart core, open http://localhost:58025. Invitations are now
  "sent" and the password is in the Mailpit message.
* Real SMS routes are ignored in dev and test (a warning is logged) unless `OWLETLY_SMS_ALLOW_REAL_IN_DEV=1`.

## 8. Testing

* Go: `go test ./internal/integrations/messaging/ ./internal/modules/notify/` (integration tests need
  `OWLETLY_TEST_DATABASE_URL`).
* The real mail server: `deploy/mail/test/live.sh` starts a throw-away docker-mailserver with a self-signed certificate,
  runs `setup.sh` against it and checks submission with STARTTLS and login, the DKIM signature, **sender-spoof
  protection** (MAIL FROM `security@` or `no-reply+x@` as `no-reply@` is refused), POP3S from `no-reply@` and the
  parsing of a real bounce by Message-ID (about 200 MB for a minute; nothing leaves the machine).
* The SMS tunnel: `docker build deploy/sms`; `init` prints a phone config; `run` brings `wg0` up and listens on 8085.

## 9. Operating it

* **Status**: action `notify.status` (transports, waiting / held / failed in 24 h); module health is `degraded` in
  production without SMTP; metrics `notify_messages_total{channel,status}`, `notify_bounces_total{kind}`; the queue in
  ops → jobs (`notify.deliver`).
* **Stop sending** (incident, a spam wave, an IP listing): flag `notify.email_sending` or `notify.sms_sending` off
  (globally or for one workspace). Queued messages wait and resume when it is back on; nothing is lost. Invitations then
  show passwords to operators. The module kill switch stops everything, including new feedback.
* **Failures**: after fixing the server or a route, `notify.retry_failed {since_hours: 24}` (dry run first). Account
  messages are never re-sent (their passwords and codes were not stored): re-run the invitation instead. Nor are the
  autopilot's approval and digest messages (their signed link is dropped when they fail): the approval stays in the
  console's Approvals inbox, and the next digest carries a fresh stop link.
* **Bounces and complaints** come back to `no-reply@` and are read every 2 minutes; hard bounces and complaints block the
  address (`notify.suppression_list`). Unblock only when you know why (`notify.suppression_remove`, dangerous).
* **Retention**: delivery records 180 days, screenshots 90, closed reports 365 (job `notify.maintenance`; action
  `notify.purge_messages` for an immediate run).
* **Rotation**: SMTP and bounce passwords every 180 days (`setup email update <addr> <pw>` in the mail container, then
  the env file, then restart core); SMS keys every 90 days (S19, rotation table).

## 10. Feedback triage (A-19, A-20)

* Every report lands in ops (action `notify.feedback_list`; the full view and screenshots once ops mounts
  `/ops/v1/feedback`), is emailed to `support@` (`feedback.forward_to`) and, when configured, posted to the team's
  Telegram or Slack. The named sorter (A-19) gets a daily digest at 10:00 Dhaka (`feedback.digest_hour_dhaka`), the
  start of the on-duty window (A-20).
* Triage: `notify.feedback_triage {feedback_id, status, assignee, bug_ref: "BUG-NNNN", note, notify_submitter}`. Log
  real bugs in `kb/logbook/bugs.md` and put the reference on the report; `notify_submitter` emails the tester when it
  is closed.
* Blockers (severity `blocker`) during on-duty hours: acknowledge in the team chat within the hour.
* Testers are asked never to paste shoppers' data (A-09); if a report contains personal data, edit nothing — ask the
  tester, and delete the report with the workspace or at retention.

## 11. Troubleshooting

| Symptom | Check |
|---|---|
| Invitations still show passwords | `notify.status`: email transport `simulator` (no `OWLETLY_SMTP_URL`), `deliver_invitations` off, `notify.email_sending` off, or the server refused (the delivery log has a `failed` row with the reason) |
| `smtp: … STARTTLS` / certificate errors | core must connect to `mail.<domain>` (the network alias), not `mail`; a rehearsal with Caddy's local CA needs `ca_file=` and `OWLETLY_MAIL_CERT_ISSUER=local` |
| The mail container restarts every 2 minutes | no account yet: run `deploy/mail/setup.sh` |
| Mail is not DKIM-signed | the container was restarted, not recreated, after the key was made: `up -d --force-recreate mail` |
| Gmail: "PTR record … does not match" / spam folder | PTR (§2), SPF/DKIM/DMARC (`notify.mail_dns_check`), warm-up |
| Messages stay `queued` with `rate_limited` | the limits (§6) are doing their job; raise them slowly |
| Messages stay `queued` with `channel_paused` | the channel flag is off |
| SMS `failed` with `INVALID` / `BLOCKED` | the number (SSL Wireless verdict); with `http_401` the route's credentials |
| Phone verification 409 `sms_not_available` | no real SMS route for that country in production (§4) |
| Android route times out | the phone is offline, the WireGuard app is off, or UDP 51820 is closed (`compose.sh --profile sms exec sms-gateway wg show`) |

## 12. Graduation (alpha → live)

`owletly alpha graduate` refuses while the Android route is configured (live gate `notify.android_gateway_off`; remove it
with `sudo deploy/prod/setup.sh sms-phone --remove`, §5) and
reports whether a real mail server and a licensed SMS route exist. It purges notify's platform rows and every
suppression. The mail server, its mailboxes and DKIM key stay (the same hosts and domain carry into the live epoch,
ADR-0026 §1); rotate the `no-reply@` password (SMTP and bounce reader) with the other secrets.
