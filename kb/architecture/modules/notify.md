# notify — Owletly · Notifications (own email and SMS, owners' alerts, in-app feedback)

> Module id `notify` · product parent **Owletly** (`owletly`, colour `#0E2E32`, the Owletly ink, BUG-0863) · tier `platform` · version 0.1.0 · depends on `identity`
> Decisions: founders' answers of 2026-12-07 — **P2-12** (self-managed email and SMS: "we want to be sovereign"), **A-27**
> (build the email/SMS sending for the alpha), **A-19** (in-app feedback button), **A-20** (on-call 10:00-22:00 Dhaka),
> **B-01** ("Owletly" in prose, "Lumetrix · Owletly team", never patiHash), **A-09** (no real shopper data), **D-1127**
> (2026-12-11: feedback sorting is automatic in-app, no named sorter; the teams name admins and on-call) · design:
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
* **Feedback** (A-19, D-1127): a "Send feedback" button in the console and ops posts reports (text, optional screenshot,
  page, app version, severity, the app's recent errors); they are stored per workspace and **sorted automatically**
  (§3.1): area, kind, severity by explicit rules, the owning team's queue, duplicates and clusters of similar reports by
  local text similarity, context; the tester is acknowledged at once (in the app, and by email), high-severity
  clusters are escalated to the on-call alert channel, each team gets a daily digest of new clusters, and people
  override the sorting and move clusters to fixed and released on ops' triage board; testers hear about it.

Nothing leaves a developer's machine: without configuration every transport is a simulator.

## 2. Manifest summary

| | |
|---|---|
| Permissions | `notify.messages.inspect` — the workspace's delivery log (owners and admins; deliberately not a read verb, so viewers do not get other members' addresses). Preferences and feedback are self-service for every signed-in member (no permission). |
| Settings | `email.{from_name, from_address, reply_to, bounce_address, security_address}`, `console_url`, `ops_url` (empty = `OWLETLY_CONSOLE_URL` / `OWLETLY_OPS_URL`, else derived from the checkout's host; 2026-12-28; a value on another origin than the set variable degrades health, `stale_console_urls`), `sms_routes.{BD,AU,default}`, `limits.*` (per recipient per hour, per workspace per day, global per minute, phone codes per hour), `quiet_hours.{start,end}`, `sync_failure_alert_after`, `deliver_invitations`, `invitation_timeout_seconds`, `max_attempts`, `feedback.*` (forward_to, digest_to, digest_hour_dhaka, max_screenshot_kb, per_user_per_hour, forward_chat, screenshot_window_minutes; triage: oncall_to, oncall_phones, teams.<team>.{queue_to, oncall_to}, routing (area → team), cluster_similarity_percent 45, duplicate_similarity_percent 85, cross_area_similarity_percent 70, cluster_window_days 30, widespread_reporters 3), `retention.*`. Everything but `limits.sms_per_tenant_per_day`, `quiet_hours` and `sync_failure_alert_after` is platform-wide (`x-global-only`). |
| Flags (kill switches per channel) | `notify.email_sending`, `notify.sms_sending` (off: queued messages wait, nothing is dropped; invitations fall back to showing the password), `notify.feedback`, `notify.feedback_auto_triage` (off: reports stay `new`, are only copied to the team; the sweep catches up when it is back on). The module kill switch stops everything (jobs pause without spending attempts). |
| Actions | `notify.status`, `notify.send_test`, `notify.mail_dns_check`, `notify.suppression_add`, `notify.suppression_remove` (dangerous), `notify.suppression_list`, `notify.retry_failed`, `notify.purge_messages` (dangerous), `notify.feedback_list`, `notify.feedback_triage`, the triage board's `notify.feedback_clusters`, `notify.feedback_cluster`, `notify.feedback_cluster_update`, `notify.feedback_cluster_merge`, `notify.feedback_move`, `notify.feedback_retriage` — all global. |
| Publishes | `notify.message.failed` (`message_id, channel, template, category, attempts, reason`), `notify.feedback.submitted` (`feedback_id, kind, severity, app`), `notify.feedback.triaged` (`feedback_id, kind, severity, area, team, cluster_id, duplicate`), `notify.feedback.escalated` (`cluster_id, severity, team, area, reports`) — ids and codes only, never an address or a text. |
| Consumes | `connect.oversell.detected`, `connect.sync.failed`, `connect.connection.errored`, `connect.webhook_endpoint.disabled` (`notify__connect_alerts`); `connect.privacy.completed` (`notify__privacy_confirmations`); `billing.invoice.issued`, `billing.subscription.past_due`, `billing.subscription.suspended`, `billing.payment.failed` (`notify__billing_reminders`); `shield.advance_fee.refund_due`, `shield.advance_fee.refund_overdue` (`notify__shield_refunds`, BUG-0503). |
| Jobs | `notify.deliver` (per message), `notify.triage_feedback` (per report), `notify.escalate_feedback` (per cluster and severity), `notify.feedback_triage_sweep` (10 min: reports the triage has not reached), `notify.forward_feedback`, `notify.feedback_digest` (hourly, sends once a day), `notify.maintenance` (6 h), `notify.bounce_poll` (2 min, only with a bounce mailbox), `notify.sms_poll` (5 min, only with a polling route). |
| Ports provided | `contracts.Invitations` (identity's invitations), `contracts.Notifier`, `contracts.FeedbackDesk` (ops), `contracts.SMSReach` (2026-12-25, public beta C9: whether members have a verified number with SMS alerts on and not on the suppression list for alerts — a STOP reply, a delivery failed for good, an operator's block, read in a platform transaction because suppressions are platform-wide; `Suppressed` says so — never the number; pilot's live gate `pilot.owner_phone_verified_for_money_out`, [pilot.md](pilot.md) §11). |
| Capabilities | Router `/v1/notify`, PublicRouter `/public/v1/notify` (unsubscribe), HookRouter `/hooks/notify` (SMS receipts and replies), Subscriber, ActionRunner, HealthChecker, LiveGater, AlphaPurger. |
| Metrics | `notify_messages_total{channel,status}`, `notify_feedback_total{severity}`, `notify_bounces_total{kind}`, `notify_feedback_triaged_total{kind,severity,team}`, `notify_feedback_escalations_total{team,severity}`. |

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
and never retried from storage. Data keys listed as **links** carry a capability link that a queued message must
still send (the autopilot's approve link `pilot_approval.action_url` and stop link `pilot_digest.stop_url`, identity's
`email_verify`, `password_reset_request` and `identity_closure_confirm` links): the stored copy — what the delivery log shows — holds a placeholder
(`https://link-removed.invalid/<key>`), the link waits in `notify.messages.links` (never listed, never exported) and
is put into the copy that leaves only when it is sent; a final status drops it (migration 0072, BUG-1416). The footer
of an alert, billing or privacy message tells an owner they own the workspace and a member reached by id (an admin
approver) that they are a member of it (BUG-1420). Optional categories carry a signed one-click unsubscribe link (RFC
8058).

**Preferences** (`notify.preferences`, per workspace and member): email categories on by default; SMS off until a
number is verified by a 6-digit code (HMAC-hashed, 10 minutes, 5 tries, 3 requests an hour); quiet hours (default
22:00-09:00, the workspace's time zone) hold SMS — and alert/billing email when the member asks — until they end;
urgent alerts (oversell) break through unless the member says otherwise; language (`en`/`bn`, default the workspace's).
Each person sets them on the console's **Settings → Notifications** page (`/settings/notifications`, bn/en): the email
categories, a phone verified by its texted code with SMS alerts and billing, quiet hours and the language of their
messages (BUG-1428).

**Suppressions** (`notify.suppressions`, platform-wide): hard bounces, spam complaints, SMS STOP replies and operator
blocks. Addresses are stored as HMAC-SHA256 (`OWLETLY_PII_PEPPER`) plus a masked hint, never in clear. An opt-out
(STOP) does not block the account messages a person asks for themselves (their phone code); START lifts an opt-out
only; verifying a number lifts an earlier holder's opt-out.

**Feedback** (`notify.feedback`, `notify.feedback_screenshots`, `notify.feedback_clusters`): kind (bug, idea, question,
praise, other), severity (low, normal, high, blocker) — both the triaged values, with what the tester chose kept as
`reported_kind` / `reported_severity` — text (≤ 5000), page, app, version, locale; area, team, severity reasons,
cluster, duplicate, similarity, `triage_source` (pending, auto, human), context; status **new → triaged → in_progress →
fixed → released**, or resolved | wont_fix | duplicate (closed without a release), assignee, `BUG-NNNN` reference into
`kb/logbook/bugs.md`, note, `released_in`; the tester's latest in-app update (code, when, read or not). Screenshots:
PNG, JPEG or WebP checked by their magic bytes, ≤ 2 MiB, attached once by the author within 60 minutes, served with
`Content-Security-Policy: sandbox` and `nosniff`.

### 3.1 Automatic triage (D-1127: no person sorts reports)

Owletly's own rules (`triage.go`, pure and tested) and a job (`triage_service.go`). **No external AI, nothing leaves the
server**: the classification is keyword rules in English, Bangla and Banglish, the similarity is computed locally,
and no report trains anything (D-746). Text and terms are folded to one form first: lower case, and Bangla's nukta
letters (ড় ঢ় য়) as the base letter + nukta whichever form the keyboard or a paste produced, a khanda ta written with a
zero-width joiner as ৎ, other zero-width joiners dropped (review 2026-12-11: "হারিয়ে" typed with the precomposed য় missed
the data-loss rule; `TestBanglaTermsMatchInEitherUnicodeForm`).

1. **On submit** (synchronous): **kind** — bug, question, idea or praise from the words (a problem's words weigh most;
   the tester's own choice adds a prior; "thanks, but …" is not praise); **area** — the module of the page (the
   console path's first segment: `/sales` → sales, `/apps` → connect, ops → ops, checkout → checkout), else the area
   the words name when the page says nothing (home, settings), else `general`; **team** — the area's product family
   (sales, crm, closer, play, checkout → owlKEEPER; books, stock, shield, pulse → owlERP; connect, payments, billing,
   identity, notify, developer, ops, general → the Owletly platform team; edu → owlEDU; live → owlLIVE; try → owlXR),
   or `feedback.routing`; **severity** with explicit rules:

   | Rule | Applies to | Raises to |
   |---|---|---|
   | `security` — someone else's data, a leak, a hack, a permission bypass | every kind but praise | high |
   | `data_loss` — records lost, deleted, disappeared | problems | high |
   | `money` — a wrong charge, total or refund, bKash / Nagad, tokens, payouts, a ৳ amount | problems | high |
   | `blocked` — cannot log in, save, continue; a crash, a blank page, a 500 | problems | high |
   | `reported_blocker` — the tester chose "Blocks my work" | problems | blocker |
   | `widespread` — `feedback.widespread_reporters` different testers report it (cluster) | problems | high |

   Otherwise a problem keeps the tester's severity (normal by default); ideas, questions and praise are low. The
   answer carries the **acknowledgement** in the tester's language (where it went, which team has it, whether on-call
   was alerted) and it becomes the report's first in-app update (`received`).
2. **The triage job** (`notify.triage_feedback`, one at a time under an advisory lock so two similar reports never open
   two clusters): the nearest open report by similarity — 0.6 × the cosine of the stemmed words (stop words out; phone
   and order numbers never features) + 0.4 × the Jaccard index of their character trigrams (spelling, Bangla
   inflection, typos) — joins its **cluster** at ≥ `cluster_similarity_percent` (same kind; another area only at
   ≥ `cross_area_similarity_percent`); a **duplicate** is ≥ `duplicate_similarity_percent`, or the same person
   repeating themselves within a day. Nothing similar: a new cluster titled with the report's words. Fixed and closed
   clusters take no new reports: a similar one starts a new cluster with `context.similar_closed` (a possible
   regression). A cluster a person pinned (§5.3) gives its area, kind, team and severity to new reports. **Context**:
   the app version, the page path, the server's build, the tester's last failed calls and script errors (status, code,
   request id, method, path — the console's `createErrorTrail`; query strings dropped, emails and numbers scrubbed) and
   the workspace's background jobs that failed in the two hours before (kind, attempts, a scrubbed error). Then status
   `triaged`, the **acknowledgement email** (`feedback_received`, unless the tester turned feedback email off), the
   team's copy (`feedback_forward`, now saying how it was sorted), `notify.feedback.triaged`, an audit row.
3. **Escalation** (`notify.escalate_feedback`): a cluster that reaches high or blocker for the first time (and again
   when it rises to blocker, or after a person lowered it) goes **at once, any hour** to the on-call: email
   `feedback_escalation` to the team's `oncall_to`, else `feedback.oncall_to`, else `forward_to`; the on-call alert
   channel (the Telegram group Alertmanager pages, `OWLETLY_ALERT_TELEGRAM_BOT_TOKEN` / `_CHAT_ID` in core's
   environment; without it, the feedback chat); and, when **critical** (a blocker, or a security or data-loss report),
   an SMS to `feedback.oncall_phones` (the alpha's Android route, D-1126). Never the tester's address. A report sent
   more than a day before it is triaged (the sweep's backfill of reports from before automatic triage, or sent while
   it was off) never pages on-call: the board and the digest show it (`TestFeedbackBackfillDoesNotPageOnCall`).
4. **Daily digest** at `digest_hour_dhaka` (or a run within the 3 hours after it, never past midnight: the hourly job drifts, and the per-date dedupe keys send it once): the clusters that appeared since the last digest, to each team's
   `queue_to` (its clusters) and to `digest_to` (all, by team), with the open counts.
5. **Status flow and testers**: a person moves a cluster (every report in it) or one report through in_progress →
   fixed → released (`released_in`); each change is the tester's in-app update; fixed and released are also emailed
   (`feedback_resolved`, unless feedback email is off); resolved, wont_fix and duplicate are emailed when the person asks.
   The sweep (`notify.feedback_triage_sweep`, 10 min) triages what the job has not reached (reports from before, or
   sent while the switch was off).

## 4. Data and access patterns

* `messages`, `feedback`, `feedback_screenshots`: tenant RLS; `tenant_id` NULL = a platform row (an operator's
  invitation, the team's copy of a report, an operator's own report). The policy never matches NULL, so only platform
  transactions (the job worker, the receipt hooks, ops through `FeedbackDesk`) see them; a workspace transaction can
  neither read nor write them (tested).
* `preferences`: tenant RLS.
* `suppressions`: RLS forced with a bypass-only policy (like edu's global content).
* `feedback_clusters` (migration 0071): a cluster groups similar reports across workspaces, so it is platform data:
  RLS forced with a bypass-only policy; a workspace transaction can neither read nor write one
  (`TestFeedbackClustersArePlatformOnly`). Reports point to it (`cluster_id`, `ON DELETE SET NULL`).
* Monitoring (2026-12-08): `notify.delivery_outcomes(interval)` (migration 0042) is a SECURITY DEFINER function that
  returns aggregate counts only — channel, outcome (`failed`, `bounced`, `complained` within the interval; `stuck` =
  queued or sending 15+ minutes past due) and how many — for the postgres exporter (`owletly_monitor`, EXECUTE granted
  by `deploy/prod/postgres/grants.sh`). The alerts NotifyDeliveryFailing and NotifyQueueStuck read it, so they cover
  the worker of the live split (no `/metrics`) and bounces (`TestDeliveryOutcomesForMonitoring`).
* Retention (job `notify.maintenance`): delivery records 180 days, screenshots 90 days, closed (released, resolved,
  wont_fix, duplicate) reports 365 days, clusters left without reports after a day, expired blocks and phone codes at
  once. `owletly alpha graduate` purges every platform row, every cluster and every suppression (`PurgeAlpha`);
  workspace rows go with their workspace.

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
| `POST /feedback` `{text, kind?, severity?, app, page_url?, app_version?, locale?, context?: {recent_errors[≤10]}}` | any signed-in person (operators without a workspace too) | 201 `{id, status, created_at, screenshot_upload, ack: {code, message, at, unread}, kind, severity, area, team}`; 20 an hour; 503 `feedback_disabled` |
| `PUT /feedback/{id}/screenshot` (raw image body) | the author | 204; 409 `screenshot_exists` / `screenshot_window_closed` |
| `GET /feedback` | any signed-in person | own reports with status, area and team (with names) and the latest `update` (in their language; `unread`); triage internals, context and other reports' ids stripped |
| `POST /feedback/seen` | any signed-in person | marks the updates on their own reports read → `{seen}` |
| `GET /feedback/{id}/screenshot` | the author | the image (sandboxed) |

### 5.2 Public and hooks

* `GET /public/v1/notify/unsubscribe?t=` — a confirmation page (link scanners follow GETs, so nothing changes);
  `POST` (the page's button or a mail client's one-click) turns that category off for that member. Tokens: HMAC of
  (workspace, member, category, channel, expiry 180 days) with a key derived from `OWLETLY_LINK_SECRET`; verified with
  it, then each `OWLETLY_LINK_SECRET_PREVIOUS`, so a link mailed before a rotation keeps working (BUG-1001).
* `POST /hooks/notify/sms/{twilio|android|simulator}` — delivery receipts and replies, signature verified first
  (Twilio `X-Twilio-Signature`; the Android gateway `X-Signature` = HMAC-SHA256(key, body + `X-Timestamp`), ±5 min;
  the simulator `X-Owletly-Signature`). 401 on a bad signature, 404 for an unconfigured route.

### 5.3 Ops

Manifest actions (`/ops/v1/modules/notify/actions/{key}`, audited by ops): see §2. The feedback queue is
`notify.feedback_list` (texts shortened, no screenshots: the result is audited) and `notify.feedback_triage`.
**The triage board** (ops → Feedback → Board, `apps/ops/src/pages/feedback/FeedbackBoard.tsx`; read on open or Refresh
only): `notify.feedback_clusters` `{status[]?, team?, area?, severity?, limit?}` → clusters (most severe, biggest,
latest first) with `open_by_team` and the area and team choices; `notify.feedback_cluster` `{cluster_id}` → the cluster
and its reports (excerpts, similarity, duplicates, recent-error counts; no address, no user agent);
`notify.feedback_cluster_update` `{cluster_id, title?, area?, kind?, severity?, team?, status?, assignee?, bug_ref?,
note?, released_in?, notify_testers?}` — area, kind, severity, team or title **pin** the cluster (automatic triage never
changes them again; new reports follow them); the status and the rest apply to every report in it, testers are told
(§3.1 step 5), a rise to high or blocker escalates; `notify.feedback_cluster_merge` `{into_cluster_id,
from_cluster_id}`; `notify.feedback_move` `{feedback_id, cluster_id?}` (without a cluster: a new one of its own);
`notify.feedback_retriage` `{limit?, dry_run?}` (queue the triage of reports it has not reached). Every change is
audited (`notify.feedback_cluster.updated|merged|escalated`, `notify.feedback.moved|auto_triaged|triaged`).
`PATCH /ops/v1/feedback/{id}` also takes `kind`, `severity`, `area`, `team` and `released_in` (a person's override of
one report, `triage_source` human).
`contracts.FeedbackDesk` (`ListFeedback`, `GetFeedback`, `TriageFeedback`, `FeedbackScreenshot`) serves ops'
feedback desk (`/ops/v1/feedback`, [ops.md](ops.md) §9.1): every read of it is audited as a view of the workspace
(`ops.tenant_data.viewed`) with the operator's access reason, the list once per workspace in the page since its rows
are the full reports (2026-12-11).

## 6. Ports and integrations

* **`contracts.Invitations`** (identity resolves it lazily): `SendInvitation` answers `Sent=true` only when a *real*
  mail server accepted the email within `invitation_timeout_seconds`; with the simulator, the setting off, a suppressed
  address, a refusal or a timeout it answers `Sent=false` and identity shows the one-time password to the operator
  once, as before (A-27 option 1). Kinds: `workspace_user`, `platform_admin`, `password_reset`, and `two_step_reset`
  (`contracts.InvitationTwoStepReset`, no password; identity's `ResetTwoStep` sends it when two-step login was on and
  reports `Sent` to the operator as `notice_sent`, BUG-0852).
* **`contracts.Notifier`**: `Notify(tenantID, Notice{Template, Audience owners|user|email, UserID, Email, Name, Data,
  DedupeKey})` → `{queued, skipped}`. `generic_alert` takes `title`, `title_bn`, `body`, `body_bn`, `action_path`,
  `action_label`. Templates with secrets and team templates are refused.
* **`contracts.Workspace`** (identity) for the workspace's name, language, time zone and owners, and
  **`contracts.WorkspaceMembers`** (identity, since 2026-12-25, public beta C5) for a notice to one member who is not
  an owner (`Audience: user`): an admin who approves the autopilot's proposals is reached by their user id. Without the
  port only owners are reachable (an unknown or disabled member is 404).
* **Transports** (`integrations/messaging`, chosen by environment variables, never by `OWLETLY_INTEGRATIONS_MODE`):
  `SMTPMailer` (STARTTLS / implicit TLS, AUTH PLAIN only over TLS, 5xx → permanent, 4xx / network / auth → temporary),
  `BounceReader` (POP3S) + `ParseBounce` (RFC 3464 DSN, RFC 5965 ARF; VERP `bounces+<message id>@` or the original
  Message-ID), `SSLWireless` (`csms_id` from the message id: retries answer DUPLICATE), `AlphaSMS` (+ status polling),
  `Twilio` (+ signed callbacks), `Android` (local-server API through the tunnel; refused in live mode), simulators,
  `ChatForwarder` (Telegram, Slack; user text escaped, never interpreted). SMS routes per destination country
  (`sms_routes`); within one attempt a temporary failure or a provider-side refusal moves to the next provider, a
  refusal of the number stops. A route that answers 2xx but whose answer cannot be read (cut off part way, or empty)
  took the message: it is `sent` with the status reason `messaging.NoteAnswerLost`, never sent again on that route or
  the next (before 2026-12-27 it was a temporary failure, and the next route sent it a second time; BUG-1566,
  `TestSMSWhoseAnswerWasLostIsSentOnce`). A receipt settles it where Owletly chose the reference (SSL Wireless'
  `csms_id`, the Android gateway's message id); Alpha SMS's and Twilio's were in the answer that was lost. A chat post
  answered so was posted.

## 7. Delivery

1. `enqueue` (one transaction): render, check the channel flag and suppressions, compute quiet hours (`clock.QuietUntil`:
   the helper moved to `platform/clock` on 2026-12-25 so the autopilot's owner policies apply the same rule, [pilot.md](pilot.md) §6), insert the row,
   queue `notify.deliver` (unique per message).
2. `deliver`: re-checks (kill switch → the job pauses without spending an attempt; channel off → wait 5 minutes;
   suppression; rate limits → wait until a token is free), marks `sending`, sends outside the transaction, records the
   outcome. Waits are re-scheduled follow-ups (coalesced job), so they never burn attempts.
3. Temporary failure: the job retries with exponential backoff (2 s … 1 h) up to `max_attempts` (8), then `failed` +
   `notify.message.failed`. Permanent failure: `failed` at once. `notify.retry_failed` re-queues recent failures
   (never account messages, nor a template with capability Links such as `pilot_approval` and `pilot_digest`: the
   link is dropped when the message fails, so a retry would send its placeholder).
4. Receipts move `sent` → `delivered` / `failed` (never backwards); bounces move `sent` → `bounced` / `complained` and
   suppress the address.

## 8. What sends what

| Trigger | Template | Category | Channels | De-duplicated per |
|---|---|---|---|---|
| identity: new member / tester owner (`Invite`, `ops.create_tester_workspace`) | `invitation_workspace_user` | account | email (sync) | — |
| identity: `owletly admin create`, `identity.create_platform_admin` | `invitation_platform_admin` | account | email (sync) | — |
| identity: `identity.reset_password` | `password_reset` | account | email (sync) | — |
| identity: `identity.reset_two_step` / `owletly admin reset-two-step` when two-step login was on (BUG-0852, 2026-12-13) | `two_step_reset` | account | email (sync) | — |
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
| `shield.advance_fee.refund_due` not `automatic` (a late or duplicate payment, automatic refunds off) or with a `failure_code` (a refund refused for good: at once, or after payments retried it; `refund_manual_required`: to be made in the provider's merchant panel and confirmed under Payments; with `refund_mode: api`, or no `refund_mode` and a provider other than Nagad, Owletly lost the provider's answer and the provider may have made it, so the copy says to look in the panel before refunding, BUG-1002) — BUG-0503 | `shield_advance_refund_due` (amount, order number, deadline in the workspace's time, reason, refusal — or, for a manual refund, the provider's panel, and for one whose answer was lost "check a refund", look first; button to `/shield/orders/<id>`) | alerts | email, SMS | advance and deadline (a refusal, or a manual refund, is a new message — one per `payment_refund_id` when the event names one) |
| `shield.advance_fee.refund_overdue` | `shield_advance_refund_overdue` (urgent) | alerts | email, SMS | advance and deadline |
| pilot: a proposal waits for an approval (public beta C5, `Notifier`, one notice per owner and admin) | `pilot_approval` (urgent: the action, the amount, the expiry in the workspace's time; the approver's own signed, single-use link to `/public/v1/pilot/decide/{token}`, in the email's button and the SMS text; money out says it is approved only after signing in) | alerts | email, SMS | approval and approver |
| pilot: the daily digest (public beta C6, `Notifier`, one notice per owner and admin at 09:00 in the workspace's zone) | `pilot_digest` (**not urgent**, so quiet hours hold it: what the autopilot did in 24 hours — done, failed, not done, waiting, suggested, the dry run's would-haves, paused actions, the largest items — and the person's own signed stop link to `/public/v1/pilot/stop/{token}`, in the email and the SMS) | alerts | email, SMS | workspace and local date |
| pilot: the anomaly stop paused an action (public beta C7, `Notifier`, the owners) | `pilot_anomaly` (urgent: which action, what was unusual, the ops incident's code; resume it on the Policies page) | alerts | email, SMS | the pause |
| feedback triaged (sent since automatic triage) | `feedback_received` → the tester (acknowledgement) | feedback | email | report |
| feedback triaged | `feedback_forward` → `feedback.forward_to` (+ chat), with how it was sorted | team | email | report |
| a cluster reaches high or blocker | `feedback_escalation` → the team's on-call / `oncall_to` / `forward_to` (+ on-call chat); critical: SMS to `oncall_phones` | team (urgent) | email, SMS | cluster and severity (and phone) |
| daily at `feedback.digest_hour_dhaka` (catch-up 3 h) | `feedback_digest` → each team's `queue_to` (its new clusters) and `feedback.digest_to` (all) | team | email | team and Dhaka date |
| a report or cluster becomes fixed or released; resolved, wont_fix, duplicate with `notify_submitter` / `notify_testers` | `feedback_resolved` | feedback | email | report and status |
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
* Automatic triage: rules and similarity run inside core; no report goes to a model or another service (D-746). The
  context keeps codes, request ids and paths only (query strings dropped; emails, phone and long numbers scrubbed);
  testers never see another report, its cluster or its context; escalations and digests carry no tester address;
  clusters are platform-only (RLS); the board's results are excerpts (the action result is audited).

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
  operator creation emails the password and stores it masked (fallback to the operator on a refusal), identity's
  two-step reset emails the notice (`TestTwoStepResetNoticeThroughIdentity`, BUG-0852), alerts to owners
  with preferences and de-duplication (shield's refund clock: `TestShieldRefundAlertsOncePerDeadline`; end to end with
  shield and payments: shield's `TestAdvanceRefundAlertsReachTheOwners`), quiet hours with a verified phone, retries then `notify.message.failed`, rate
  limits and paused channels without spent attempts, the kill switch, bounces / complaints / STOP / START, receipts,
  one-click unsubscribe, the feedback flow end to end (screenshot rules, forwarding, ops triage, digest), RLS isolation
  and authorization, alpha purge, live gates, retention.
* Automatic triage: `triage_test.go` (area from page then words, kind, every severity rule in English and Bangla, routing
  and settings override, similarity and duplicates, matching rules, messages in both languages, scrubbing);
  `triage_integration_test.go` (end to end: acknowledgement and context on submit, clustering across workspaces,
  duplicates, separate clusters per problem, escalation once per cluster and severity to the team's on-call with SMS
  when critical, the team's copy, the digest of new clusters; a person's override pinned for new reports, in
  progress → fixed → released with testers told in the app and by email unless they turned it off, seen, possible
  regressions, merge, move, the board's reads and validation, global-only actions, audit; per-report override and the
  switch with the sweep; clusters platform-only under RLS). Frontends: `apps/ops/src/pages/feedback/
  FeedbackBoard.test.tsx`, `apps/console/src/shell/FeedbackUpdates.test.tsx`, `packages/sdk` (`createErrorTrail`).

## 12. Known limitations and open questions

* **identity**: self-service "forgot password" and email verification for self sign-up (A-14 "later they register
  first") are identity's to build on `contracts.Invitations` (an operator's two-step reset is announced since
  2026-12-13, BUG-0852).
* **billing** publishes no event per dunning reminder day (only `past_due` on day 1 and `suspended`): notify cannot send
  the intermediate reminders until billing emits one (proposal: `billing.dunning.reminded`).
* **console**: the "Send feedback" button, the notification settings page and the phone verification form are the
  frontend's (SDK ready); the unsubscribe page's "done" text points to them.
* ~~Only workspace **owners** receive alerts (no port for members by id or role)~~ Since 2026-12-25 (public beta C5) a
  notice to one member reaches any active member through identity's `WorkspaceMembers`; the event-driven alerts still
  go to the owners.
* ~~Event catalog (`kb/architecture/event-catalog.md`) and the contract's module table need the notify rows~~ Done
  2026-12-19: the catalog's §3.18 and its consumers (BUG-1061), the contract's §1 map, tier table and §7 ports
  (BUG-1057, BUG-1060), both checked against the manifests by `services/core/internal/modules/all`.
* MTA-STS needs `mta-sts.<domain>` served by Caddy (`deploy/mail/mta-sts.caddy`, infra's Caddyfile).
* **Automatic triage follow-ups** (2026-12-11): core needs `OWLETLY_ALERT_TELEGRAM_BOT_TOKEN` and `_CHAT_ID` in its
  environment (deploy/prod/compose.yml, the core block) for escalations to reach the on-call Telegram group; until then
  they go by email and the feedback chat. The teams set `feedback.teams.<team>.{queue_to, oncall_to}` and
  `feedback.oncall_phones` in ops → Settings → notify once they name them (D-1127). The feedback dialog in `packages/ui`
  still says "someone reads every report each day"; it should say Owletly sorts it at once (the console shows the
  acknowledgement as a notice and in "Your reports"). The event catalog lists `notify.feedback.triaged` and
  `notify.feedback.escalated` since 2026-12-19 (`implemented†`: no test asserts the feedback events yet). Rules are keyword lists: tune them (and the similarity thresholds, settings) on the
  alpha's real reports; a local model can replace the kind and area guess later behind the same `classify` without
  changing the job.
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
* 2026-12-11 — **automatic feedback triage** (D-1127, no named sorter; migration 0071): kind (+ praise), area, severity by
  explicit rules, the owning team's queue, duplicates and clusters by local text similarity, context (versions, the
  app's recent errors, the workspace's failed jobs), the tester's acknowledgement in the app and by email, escalation of
  high-severity clusters to on-call at once, the status flow with fixed and released told to testers, a daily digest
  of new clusters per team, ops' triage board with a person's override, merge and move (§3.1, §5.3).
