# notify — Owletly · Notifications (own email and SMS, owners' alerts, in-app feedback)

> Module id `notify` · product parent **Owletly** (`owletly`, colour `#0E2E32`, the Owletly ink, BUG-0863) · tier `platform` · version 0.1.0 · depends on `identity`
> Decisions: founders' answers of 2026-12-07 — **P2-12** (self-managed email and SMS: "we want to be sovereign"), **A-27**
> (build the email/SMS sending for the alpha), **A-19** (in-app feedback button), **A-20** (on-call 10:00-22:00 Dhaka),
> **B-01** ("Owletly" in prose, "Lumetrix · Owletly team", never patiHash), **A-09** (no real shopper data) · design:
> [ADR-0026](../../adr/0026-alpha-on-production-and-sovereign-stack.md) §3 · plan: [alpha-plan](../../product/alpha-plan.md) §4.9-4.10 (E1-E5)
> Code: `services/core/internal/modules/notify` · transports `internal/integrations/messaging` · ports
> `internal/contracts/notify.go` (+ `invitations.go`) · SDK `packages/sdk/src/modules/notify.ts` · deploy `deploy/prod/mail`,
> `deploy/prod/sms`, `deploy/mail`, `deploy/sms` · runbook [email-and-sms](../../runbooks/email-and-sms.md) · created 2026-12-07

## 1. Purpose

Owletly could not send email or SMS. notify is the one place that does, on infrastructure Lumetrix runs itself:

* **Email** through Owletly's own mail server (docker-mailserver: Postfix, Dovecot, OpenDKIM, OpenDMARC, policyd-spf) by
  SMTP submission, DKIM-signed for `owletly.com`, with bounces and spam complaints read back from our own bounce mailbox.
* **SMS** through owletly-core's own router (templates, queue, rate limits, opt-out, receipts, audit) over licensed
  aggregators (SSL Wireless, Alpha SMS for Bangladesh; Twilio for other countries) and, for the internal alpha only,
  the team's own Android phone.
* **What sends**: invitations and one-time passwords (identity), password and two-step resets, connect's oversell,
  failed-sync, broken-connection and disabled-webhook alerts, privacy-request confirmations, billing's invoice, overdue,
  suspension and failed-payment reminders, and anything another module asks through `contracts.Notifier`.
* **Feedback** (A-19): a "Send feedback" button in the console and ops posts reports (text, optional screenshot, page,
  app version, severity); they are stored per workspace, copied to the team by email (and chat when configured),
  triaged in ops, and summarised in a daily digest for the person sorting them.

Nothing leaves a developer's machine: without configuration every transport is a simulator.

## 2. Manifest summary

| | |
|---|---|
| Permissions | `notify.messages.inspect` — the workspace's delivery log (owners and admins; deliberately not a read verb, so viewers do not get other members' addresses). Preferences and feedback are self-service for every signed-in member (no permission). |
| Settings | `email.{from_name, from_address, reply_to, bounce_address, security_address}`, `console_url`, `ops_url`, `sms_routes.{BD,AU,default}`, `limits.*` (per recipient per hour, per workspace per day, global per minute, phone codes per hour), `quiet_hours.{start,end}`, `sync_failure_alert_after`, `deliver_invitations`, `invitation_timeout_seconds`, `max_attempts`, `feedback.*` (forward_to, digest_to, digest_hour_dhaka, max_screenshot_kb, per_user_per_hour, forward_chat, screenshot_window_minutes), `retention.*`. Everything but `limits.sms_per_tenant_per_day`, `quiet_hours` and `sync_failure_alert_after` is platform-wide (`x-global-only`). |
| Flags (kill switches per channel) | `notify.email_sending`, `notify.sms_sending` (off: queued messages wait, nothing is dropped; invitations fall back to showing the password), `notify.feedback`. The module kill switch stops everything (jobs pause without spending attempts). |
| Actions | `notify.status`, `notify.send_test`, `notify.mail_dns_check`, `notify.suppression_add`, `notify.suppression_remove` (dangerous), `notify.suppression_list`, `notify.retry_failed`, `notify.purge_messages` (dangerous), `notify.feedback_list`, `notify.feedback_triage` — all global. |
| Publishes | `notify.message.failed` (`message_id, channel, template, category, attempts, reason`), `notify.feedback.submitted` (`feedback_id, kind, severity, app`) — ids and codes only, never an address or a text. |
| Consumes | `connect.oversell.detected`, `connect.sync.failed`, `connect.connection.errored`, `connect.webhook_endpoint.disabled` (`notify__connect_alerts`); `connect.privacy.completed` (`notify__privacy_confirmations`); `billing.invoice.issued`, `billing.subscription.past_due`, `billing.subscription.suspended`, `billing.payment.failed` (`notify__billing_reminders`). |
| Jobs | `notify.deliver` (per message), `notify.forward_feedback`, `notify.feedback_digest` (hourly, sends once a day), `notify.maintenance` (6 h), `notify.bounce_poll` (2 min, only with a bounce mailbox), `notify.sms_poll` (5 min, only with a polling route). |
| Ports provided | `contracts.Invitations` (identity's invitations), `contracts.Notifier`, `contracts.FeedbackDesk` (ops). |
| Capabilities | Router `/v1/notify`, PublicRouter `/public/v1/notify` (unsubscribe), HookRouter `/hooks/notify` (SMS receipts and replies), Subscriber, ActionRunner, HealthChecker, LiveGater, AlphaPurger. |
| Metrics | `notify_messages_total{channel,status}`, `notify_feedback_total{severity}`, `notify_bounces_total{kind}`. |

## 3. Domain

**Message** (`notify.messages`): one email or SMS to one address. Categories: `account` (mandatory: invitations,
password and two-step notices, phone codes, test messages), `alerts`, `billing`, `privacy`, `feedback` (optional),
`team` (the Owletly team's own mail, never to customers). Statuses: `queued` (also while held by quiet hours, a rate
limit or a paused channel: `not_before`), `sending`, `sent` (the transport accepted it), `delivered` (receipt),
`failed`, `suppressed`, `skipped` (channel off, opted out, no transport), `simulated` (a simulator took it), `bounced`,
`complained`. A unique key (workspace or platform, channel, `dedupe_key`) makes event redeliveries and retries send
once.

**Templates** are Owletly's reviewed copy in Bangla and English (`templates.go`): subject, text, HTML (generated from
the text with one layout, every value escaped, links limited to http(s)), SMS, and an optional action button. The
sign-off is "Lumetrix · Owletly team"; patiHash never appears (tested). Data keys listed as **secrets**
(`temporary_password`, `code`) are masked (`••••••`) in the stored copy; messages carrying one are sent synchronously
and never retried from storage. Optional categories carry a signed one-click unsubscribe link (RFC 8058).

**Preferences** (`notify.preferences`, per workspace and member): email categories on by default; SMS off until a
number is verified by a 6-digit code (HMAC-hashed, 10 minutes, 5 tries, 3 requests an hour); quiet hours (default
22:00-09:00, the workspace's time zone) hold SMS — and alert/billing email when the member asks — until they end;
urgent alerts (oversell) break through unless the member says otherwise; language (`en`/`bn`, default the workspace's).

**Suppressions** (`notify.suppressions`, platform-wide): hard bounces, spam complaints, SMS STOP replies and operator
blocks. Addresses are stored as HMAC-SHA256 (`OWLETLY_PII_PEPPER`) plus a masked hint, never in clear. An opt-out
(STOP) does not block the account messages a person asks for themselves (their phone code); START lifts an opt-out
only; verifying a number lifts an earlier holder's opt-out.

**Feedback** (`notify.feedback`, `notify.feedback_screenshots`): kind (bug, idea, question, other), severity (low,
normal, high, blocker), text (≤ 5000), page, app, version, locale; status new → triaged → in_progress → resolved |
wont_fix | duplicate, assignee, `BUG-NNNN` reference into `kb/logbook/bugs.md`, note. Screenshots: PNG, JPEG or WebP
checked by their magic bytes, ≤ 2 MiB, attached once by the author within 60 minutes, served with
`Content-Security-Policy: sandbox` and `nosniff`.

## 4. Data and access patterns

* `messages`, `feedback`, `feedback_screenshots`: tenant RLS; `tenant_id` NULL = a platform row (an operator's
  invitation, the team's copy of a report, an operator's own report). The policy never matches NULL, so only platform
  transactions (the job worker, the receipt hooks, ops through `FeedbackDesk`) see them; a workspace transaction can
  neither read nor write them (tested).
* `preferences`: tenant RLS.
* `suppressions`: RLS forced with a bypass-only policy (like edu's global content).
* Monitoring (2026-12-08): `notify.delivery_outcomes(interval)` (migration 0042) is a SECURITY DEFINER function that
  returns aggregate counts only — channel, outcome (`failed`, `bounced`, `complained` within the interval; `stuck` =
  queued or sending 15+ minutes past due) and how many — for the postgres exporter (`owletly_monitor`, EXECUTE granted
  by `deploy/prod/postgres/grants.sh`). The alerts NotifyDeliveryFailing and NotifyQueueStuck read it, so they cover
  the worker of the live split (no `/metrics`) and bounces (`TestDeliveryOutcomesForMonitoring`).
* Retention (job `notify.maintenance`): delivery records 180 days, screenshots 90 days, closed reports 365 days,
  expired blocks and phone codes at once. `owletly alpha graduate` purges every platform row and every suppression
  (`PurgeAlpha`); workspace rows go with their workspace.

## 5. API

### 5.1 Workspace (`/v1/notify`)

| Method and path | Who | |
|---|---|---|
| `GET /preferences` | a member (not an API key) in a workspace | own preferences + `sms_available`, `categories` |
| `PUT /preferences` | same | partial update; SMS categories need a verified phone (409 `phone_not_verified`); audited |
| `POST /preferences/phone` `{phone, locale?}` | same | texts a code; 202 `{pending_phone (masked), expires_at, simulated}`; 409 `sms_not_available` in production without a route; 429 |
| `POST /preferences/phone/verify` `{code}` | same | 400 `invalid_code`, 409 `no_pending_code` |
| `DELETE /preferences/phone` | same | forgets the number, SMS off |
| `GET /messages?channel&status&template&limit&cursor` | `notify.messages.inspect` | the workspace's delivery log |
| `POST /feedback` | any signed-in person (operators without a workspace too) | 201 `{id, status, created_at, screenshot_upload}`; 20 an hour; 503 `feedback_disabled` |
| `PUT /feedback/{id}/screenshot` (raw image body) | the author | 204; 409 `screenshot_exists` / `screenshot_window_closed` |
| `GET /feedback` | any signed-in person | own reports with status (triage internals stripped) |
| `GET /feedback/{id}/screenshot` | the author | the image (sandboxed) |

### 5.2 Public and hooks

* `GET /public/v1/notify/unsubscribe?t=` — a confirmation page (link scanners follow GETs, so nothing changes);
  `POST` (the page's button or a mail client's one-click) turns that category off for that member. Tokens: HMAC of
  (workspace, member, category, channel, expiry 180 days) with a key derived from `OWLETLY_LINK_SECRET`.
* `POST /hooks/notify/sms/{twilio|android|simulator}` — delivery receipts and replies, signature verified first
  (Twilio `X-Twilio-Signature`; the Android gateway `X-Signature` = HMAC-SHA256(key, body + `X-Timestamp`), ±5 min;
  the simulator `X-Owletly-Signature`). 401 on a bad signature, 404 for an unconfigured route.

### 5.3 Ops

Manifest actions (`/ops/v1/modules/notify/actions/{key}`, audited by ops): see §2. The feedback queue is
`notify.feedback_list` (texts shortened, no screenshots: the result is audited) and `notify.feedback_triage`.
`contracts.FeedbackDesk` (`ListFeedback`, `GetFeedback`, `TriageFeedback`, `FeedbackScreenshot`) serves ops'
feedback desk (`/ops/v1/feedback`, [ops.md](ops.md) §9.1): every read of it is audited as a view of the workspace
(`ops.tenant_data.viewed`) with the operator's access reason, the list once per workspace in the page since its rows
are the full reports (2026-12-11).

## 6. Ports and integrations

* **`contracts.Invitations`** (identity resolves it lazily): `SendInvitation` answers `Sent=true` only when a *real*
  mail server accepted the email within `invitation_timeout_seconds`; with the simulator, the setting off, a suppressed
  address, a refusal or a timeout it answers `Sent=false` and identity shows the one-time password to the operator
  once, as before (A-27 option 1). Kinds: `workspace_user`, `platform_admin`, `password_reset`, and `two_step_reset`
  (`contracts.InvitationTwoStepReset`, no password; identity must call it from `ResetTwoStep`, §12).
* **`contracts.Notifier`**: `Notify(tenantID, Notice{Template, Audience owners|user|email, UserID, Email, Name, Data,
  DedupeKey})` → `{queued, skipped}`. `generic_alert` takes `title`, `title_bn`, `body`, `body_bn`, `action_path`,
  `action_label`. Templates with secrets and team templates are refused.
* **`contracts.Workspace`** (identity) for the workspace's name, language, time zone and owners. Only owners are
  reachable today (identity has no "member by id" port).
* **Transports** (`integrations/messaging`, chosen by environment variables, never by `OWLETLY_INTEGRATIONS_MODE`):
  `SMTPMailer` (STARTTLS / implicit TLS, AUTH PLAIN only over TLS, 5xx → permanent, 4xx / network / auth → temporary),
  `BounceReader` (POP3S) + `ParseBounce` (RFC 3464 DSN, RFC 5965 ARF; VERP `bounces+<message id>@` or the original
  Message-ID), `SSLWireless` (`csms_id` from the message id: retries answer DUPLICATE), `AlphaSMS` (+ status polling),
  `Twilio` (+ signed callbacks), `Android` (local-server API through the tunnel; refused in live mode), simulators,
  `ChatForwarder` (Telegram, Slack; user text escaped, never interpreted). SMS routes per destination country
  (`sms_routes`); within one attempt a temporary failure or a provider-side refusal moves to the next provider, a
  refusal of the number stops.

## 7. Delivery

1. `enqueue` (one transaction): render, check the channel flag and suppressions, compute quiet hours, insert the row,
   queue `notify.deliver` (unique per message).
2. `deliver`: re-checks (kill switch → the job pauses without spending an attempt; channel off → wait 5 minutes;
   suppression; rate limits → wait until a token is free), marks `sending`, sends outside the transaction, records the
   outcome. Waits are re-scheduled follow-ups (coalesced job), so they never burn attempts.
3. Temporary failure: the job retries with exponential backoff (2 s … 1 h) up to `max_attempts` (8), then `failed` +
   `notify.message.failed`. Permanent failure: `failed` at once. `notify.retry_failed` re-queues recent failures
   (never account messages).
4. Receipts move `sent` → `delivered` / `failed` (never backwards); bounces move `sent` → `bounced` / `complained` and
   suppress the address.

## 8. What sends what

| Trigger | Template | Category | Channels | De-duplicated per |
|---|---|---|---|---|
| identity: new member / tester owner (`Invite`, `ops.create_tester_workspace`) | `invitation_workspace_user` | account | email (sync) | — |
| identity: `owletly admin create`, `identity.create_platform_admin` | `invitation_platform_admin` | account | email (sync) | — |
| identity: `identity.reset_password` | `password_reset` | account | email (sync) | — |
| identity: `identity.reset_two_step` (once identity calls it) | `two_step_reset` | account | email (sync) | — |
| identity: two-step sign-in locked after 10 wrong codes in a week (first lock of the window; review 2026-12-08) | `two_step_locked` (urgent) | account | email | account and lock |
| member: phone verification | `phone_verification` | account | SMS (sync) | — |
| `connect.oversell.detected` | `connect_oversell` (urgent) | alerts | email, SMS | alert |
| `connect.sync.failed` at ≥ `sync_failure_alert_after` | `connect_sync_failed` | alerts | email, SMS | connection and Dhaka day |
| `connect.connection.errored` | `connect_connection_errored` | alerts | email, SMS | event |
| `connect.webhook_endpoint.disabled` | `connect_webhook_disabled` | alerts | email | event |
| `connect.privacy.completed` | `connect_privacy_completed` | privacy | email | request and kind |
| `billing.invoice.issued` (open, not Stripe-mirrored) | `billing_invoice_issued` | billing | email | invoice |
| `billing.subscription.past_due` | `billing_past_due` | billing | email, SMS | subscription and day |
| `billing.subscription.suspended` | `billing_suspended` | billing | email, SMS | event |
| `billing.payment.failed` | `billing_payment_failed` | billing | email | event |
| feedback submitted | `feedback_forward` → `feedback.forward_to` (+ chat) | team | email | report |
| daily at `feedback.digest_hour_dhaka` | `feedback_digest` → `feedback.digest_to` | team | email | Dhaka date |
| ops triage with `notify_submitter` | `feedback_resolved` | feedback | email | report and status |
| `notify.send_test` | `test_message` | account | email or SMS (sync) | — |

## 9. Operations

Runbook: [email-and-sms](../../runbooks/email-and-sms.md) (mail server set-up, DNS, port 25, reverse DNS, warm-up,
bounces, SMS routes, the Android tunnel, kill switches, troubleshooting). Health is `degraded` in production while no
SMTP server is configured. Live gates (`owletly alpha graduate`): the Android gateway must be off (blocking); a real
mail server and a licensed SMS route are reported.

## 10. Security and privacy

* Secrets: transport credentials only in the server's environment (`OWLETLY_SMTP_*`, `OWLETLY_MAIL_BOUNCE_*`,
  `OWLETLY_SMS_*`, `OWLETLY_FEEDBACK_*`), never in settings, logs, events, audit or answers (`notify.status` shows the
  server and login name only). One-time passwords and codes exist in memory and in the one message that leaves.
* PII: recipients are workspace members and operators (never shoppers: notify has no shopper audience). Addresses are
  stored in workspace-scoped rows; suppressions keep only an HMAC and a mask; events carry ids and codes only.
* Production refuses plain SMTP/POP3 (`tls=none`); PLAIN authentication is sent only over TLS; live mode refuses the
  Android gateway; dev and test ignore real SMS routes unless `OWLETLY_SMS_ALLOW_REAL_IN_DEV=1`.
* Abuse limits: feedback 20 an hour per person, phone codes 3 an hour, SMS per workspace per day (cost guard), email
  per recipient per hour, global per minute (IP warm-up).
* Screenshots: magic-byte sniffing, size cap, author-only upload window, sandboxed serving.

## 11. Testing

* `internal/integrations/messaging`: MIME (encoded headers, multipart, header injection refused), an in-process SMTP
  server with STARTTLS and AUTH (5xx permanent, 4xx and 535 temporary, no STARTTLS refused, untrusted certificate
  refused), DSN/ARF parsing, the POP3 reader (dot-unstuffing, delete only handled), GSM-7/UCS-2 segments, each SMS
  adapter against a fake API (including signed callbacks and replay windows), chat forwarders, configuration rules.
* `deploy/mail/test/live.sh` runs `TestLiveMailServer` against a real docker-mailserver v17 with sender-spoof protection
  on: STARTTLS + login, DKIM signature `d=<domain>; s=owl1`, MAIL FROM `security@` or a VERP extension refused for the
  `no-reply@` login, a DSN returned to `no-reply@` over POP3S and parsed into a hard bounce of the right message (by
  Message-ID). Measured: about 39 MiB of RAM.
* `internal/modules/notify`: templates in both languages (no patiHash, secrets only in the sent copy, escaping,
  unsafe links dropped), quiet hours, settings schema, unsubscribe tokens, DNS check; integration tests: identity's
  operator creation emails the password and stores it masked (fallback to the operator on a refusal), alerts to owners
  with preferences and de-duplication, quiet hours with a verified phone, retries then `notify.message.failed`, rate
  limits and paused channels without spent attempts, the kill switch, bounces / complaints / STOP / START, receipts,
  one-click unsubscribe, the feedback flow end to end (screenshot rules, forwarding, ops triage, digest), RLS isolation
  and authorization, alpha purge, live gates, retention.

## 12. Known limitations and open questions

* **identity**: call `deliverInvitation(… Kind: contracts.InvitationTwoStepReset …)` from `ResetTwoStep` (one line) so
  an operator's two-step reset is announced; self-service "forgot password" and email verification for self sign-up
  (A-14 "later they register first") are identity's to build on `contracts.Invitations`.
* **billing** publishes no event per dunning reminder day (only `past_due` on day 1 and `suspended`): notify cannot send
  the intermediate reminders until billing emits one (proposal: `billing.dunning.reminded`).
* **console**: the "Send feedback" button, the notification settings page and the phone verification form are the
  frontend's (SDK ready); the unsubscribe page's "done" text points to them.
* Only workspace **owners** receive alerts (no port for members by id or role).
* Event catalog (`kb/architecture/event-catalog.md`) and the contract's module table need the notify rows (owners of
  those files).
* MTA-STS needs `mta-sts.<domain>` served by Caddy (`deploy/mail/mta-sts.caddy`, infra's Caddyfile).
* Stalwart may replace docker-mailserver for production (JMAP, lower ops) once its scripted set-up is verified.

## 13. Change history

* 2026-12-07 — v0.1.0: module created (P2-12, A-27, A-19).
* 2026-12-07 — phase-1 review gaps (platform engineer): **nonce store for signed SMS callbacks** — a repeated delivery
  report or reply (same provider, signature, timestamp and body) inside 11 minutes is acknowledged (204) but not
  applied, so a captured STOP or START cannot be replayed within the Android gateway's ±5-minute window
  (`replayedCallback`, `TestSMSCallbackReplayIsIgnored`); **envelope sender = the From mailbox** (`no-reply@`): setting
  `email.bounce_address` now defaults to empty because the mail server's sender-spoof protection refuses VERP extensions;
  bounces return to `no-reply@` and are matched by Message-ID (runbook email-and-sms §2, live test `deploy/mail/test/live.sh`).
* 2026-12-08 — reliability review: `notify.delivery_outcomes` for the monitoring stack (§4); the delivery alert no longer
  depends on the counters of whichever process sends ([monitoring](../../runbooks/monitoring.md) §3).
* 2026-12-08 / 2026-12-11 — reviews: the nonce of a signed SMS callback is the provider plus **the signature that
  provider verified, in canonical form** (`messaging.CallbackIdentity(provider, r)`: Android the lower-cased hex
  `X-Signature` and `X-Timestamp`, Twilio `X-Twilio-Signature`, the simulator `X-Owletly-Signature`), not the raw
  headers and body: the gateway's hex verifies in any letter case (12-08), and a header the receiving provider never
  checks, such as another provider's signature, made the same capture "new" again (12-11). A provider without a
  signature scheme there falls back to the body (`TestSMSCallbackReplayIsIgnored`, `TestCallbackIdentityIsCanonical`).
