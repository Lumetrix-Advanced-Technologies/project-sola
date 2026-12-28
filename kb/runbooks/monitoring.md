# Runbook — Monitoring, logs and alerts

> Status: **Living** · Owner: Platform / infra · Created 2026-12-07 · Reviewed 2026-12-08 (the slot probes, notify outcomes
> from the database, the Watchdog and the heartbeat) · Code: `deploy/prod/monitoring/`, `deploy/watch/` ·
> Related: [deploy](deploy.md), [backups](backups.md), [incident response](incident-response.md), [on call](on-call.md) (the rota,
> the escalation chain, the status page, the game day), [kill switch](kill-switch.md),
> [ADR-0026](../adr/0026-alpha-on-production-and-sovereign-stack.md) §2-§3

Lean and self-hosted (A-22, ADR-0026 §3), alerts to the person on duty: a named primary and backup, **10:00-22:00
Asia/Dhaka**, a founder as sponsor (A-20).

Contents: 1 The choice · 2 What is collected · 3 Alerts (one entry per alert) · 4 The outside view · 5 Logs ·
6 Dashboards and UIs · 7 Changing things · 8 The status page

## 1. The choice

| Need | Chosen | Why (memory measured in the rehearsal, [deploy](deploy.md) §4) |
|---|---|---|
| metrics store, Prometheus-compatible | **VictoriaMetrics** single node (30 days) | about 150 MB; scrapes Prometheus targets itself (no Prometheus server); one binary |
| alert rules | **vmalert** | 18 MB; Prometheus rule format |
| notifications | **Alertmanager** | 20 MB; Telegram and email built in, time intervals for the on-call window |
| logs | **VictoriaLogs** (14 days, at most 5 GB) + **Fluent Bit** reading Docker's json-file logs | 10 + 9 MB; LogsQL UI built in; no Docker socket needed |
| uptime from inside | **blackbox exporter** | 9 MB; HTTPS, certificate expiry, the gate's redirect |
| host, database | **node exporter**, **postgres exporter** (+ queue queries) | 10 + 13 MB |
| dashboards | **Grafana** (auth by the gate) | about 300 MB: the heaviest part; familiar and provisioned from files |
| outside view | **Uptime Kuma** on the watch VPS + a heartbeat from the core | the core cannot report its own death |

Rejected: Prometheus + Loki + Promtail (about 3-4 times the memory; Promtail is end-of-life), Netdata (heavier, cloud
features to switch off), hosted SaaS (sovereignty, A-22). Total for monitoring on the core: about 550 MB.

## 2. What is collected

`monitoring/victoriametrics/scrape.yml`, every 30 s, all on the private `monitoring` network:

| Job | Target | Gives |
|---|---|---|
| `owletly-core` | `core-api:8080/metrics`, or the admin listener when `OWLETLY_ADMIN_ADDR` is set (`core-api:9090`; [deploy](deploy.md) §1.8) | `http_requests_total{module,route,status}`, `http_request_duration_seconds`, module metrics (`payments_*`, `connect_*`, …), Go and process |
| `postgres` | postgres-exporter | `pg_*` plus the worker's queue from the database: `owletly_outbox_pending`, `owletly_outbox_oldest_pending_seconds`, `owletly_outbox_retrying`, `owletly_jobs_count{status}`, `owletly_jobs_oldest_due_seconds`, `owletly_db_size_bytes`, and notify's outcomes `owletly_notify_messages{channel,status}` (failed, bounced, complained in the last hour; `stuck` = queued 15+ minutes past due), aggregate counts from the SECURITY DEFINER function `notify.delivery_outcomes` (`postgres-exporter/queries.yml`; `owletly_monitor` reads only non-personal columns and that function, `postgres/grants.sh`) |
| `node`, `caddy`, `gate`, `monitoring` | node exporter, Caddy `:2020`, Authelia `:9959`, the monitoring components | host CPU, memory, disk, network; edge requests; sign-ins |
| `probe-internal` | `core-api /readyz` (on the same port as the metrics), `brain /healthz`, `nats /healthz` | liveness of what has no metrics of its own (the brain, the worker's dependencies) |
| `probe-public` | `https://{api,pay,app,ops,auth}.owletly.com`, `https://owletly.com` | TLS, certificate expiry, routing, the gate (302 for `app.`, `ops.`); straight at Caddy through its network aliases. A web app this edge does not serve (`OWLETLY_EDGE_<APP>=off`, [deploy §1.9](deploy.md#19-which-web-apps-the-edge-serves)) is left out, and so is not on the status page, unless `OWLETLY_PROBE_EXTERNAL_APPS=on`: then it is probed over the internet where it is hosted (the web stack, a CDN; its name resolves through public DNS on the monitoring network), with the same labels, alert and status-page line ([deploy §1.10](deploy.md#110-the-front-end-and-the-back-end-on-separate-servers-the-web-stack); hosting-topology DEP-8). An app set to `web` (the web stack on this host) is probed through this Caddy like one it serves |
| `probe-slots` | the optional slots, each **only while it is in use** (review 2026-12-08): **mail** (`mail.<domain>` 465 and 993 with TLS and the certificate verified, 587 up to STARTTLS: on while `OWLETLY_SMTP_URL` is set), **sms** (`http://sms-gateway:8085/health`, through the WireGuard tunnel to the phone; any HTTP answer is up: on while `OWLETLY_SMS_ANDROID_URL` is set), **ai** (`http://llm:8080/health`, 200 once the model is loaded: on while `OWLETLY_AI_PROFILE` is set). `OWLETLY_MONITOR_MAIL`, `_SMS`, `_AI` in `.env` override (empty = off; the rehearsal turns mail off: its catcher is no mail server) | the slot answers; mail's certificate expiry |
| pushed | the backup job | `owletly_backup_*`, `owletly_restore_test_*` ([backups](backups.md) §2) |

The worker (`--role=worker`) has no HTTP listener: its health is the queue gauges above ([deploy](deploy.md) §10), and
what it sends is counted from the database (`owletly_notify_messages`), not from its own counters.

## 3. Alerts

Rules: `monitoring/vmalert/rules/owletly.yml`. Routing: `monitoring/alertmanager/render.sh` renders Alertmanager's config
at start from `OWLETLY_ALERT_*` (never written to the repository):

- **critical**: at once, any hour, repeated hourly while firing; then the **escalation chain** (beta E12, [on call §4](on-call.md#4-the-critical-escalation-chain)):
  the same alert reaches the backup after 15 minutes (`OWLETLY_ALERT_BACKUP_*`) and the founder sponsor after 30
  (`OWLETLY_ALERT_SPONSOR_*`) unless it was acknowledged — a silence with the on-duty person's name — or resolved
  first; the delays are `OWLETLY_ALERT_ESCALATE_BACKUP_AFTER=15m` and `_SPONSOR_AFTER=30m`. Alertmanager prints the
  chain at start, or `WARNING no escalation chain` when no address is set;
- **warning**: only inside the on-call window 10:00-22:00 Asia/Dhaka; outside it the message waits for 10:00;
- channels: **Telegram** (`OWLETLY_ALERT_TELEGRAM_BOT_TOKEN`, `OWLETLY_ALERT_TELEGRAM_CHAT_ID`: the bot of the accounts
  runbook, A11) and **email** (`OWLETLY_ALERT_EMAIL_TO` with `OWLETLY_ALERT_SMTP_SMARTHOST=mail.<domain>:587`, the
  mail slot by the name on its certificate, and the `alerts@` login `OWLETLY_ALERT_SMTP_USERNAME` / `_PASSWORD`; STARTTLS
  is required and the certificate checked; `OWLETLY_ALERT_SMTP_CA_FILE` trusts a private CA, a rehearsal only). With
  neither, Alertmanager logs a warning and alerts only show at `https://mon.owletly.com/alertmanager/`;
- `PostgresDown` silences the API alerts it causes;
- **Watchdog** (always firing, `severity=none`) goes to a receiver that tells nobody: the heartbeat checks it (§4).

Silence during planned work: Alertmanager UI → New silence (matcher, duration, your name, the reason). A silence is
also how an alert is **acknowledged** (it stops the escalation chain): match the alert name, never `severity=critical`
alone, and expire it at resolution ([on call §4](on-call.md#4-the-critical-escalation-chain)).

#### PublicEndpointDown
A public address does not answer through Caddy for 3 minutes (critical). `compose.sh ps`; `compose.sh logs --tail 100
caddy`; certificate errors (DNS changed, port 80 blocked: ACME fails) or the upstream (`core-api`, `gate`). The watch
VPS should agree; if only it alerts, look at the network or the provider. An app set to `web` that answers 502: the web
stack on this host is down (`compose.sh web ps`, `compose.sh web logs edge`). An app hosted elsewhere (probed with
`OWLETLY_PROBE_EXTERNAL_APPS=on`): on its server `deploy/web/stack/web.sh ps` and `web.sh smoke`, or its CDN's status.

#### InternalServiceDown
core's `/readyz`, the brain or NATS fails for 2 minutes (critical). `/readyz` names the failing component
(`compose.sh exec core-api wget -qO- http://127.0.0.1:8080/readyz`, `:9090` with `OWLETLY_ADMIN_ADDR=:9090`; `draining`
means the process is stopping, `OWLETLY_DRAIN_DELAY`). Brain down: core falls back to its local heuristics;
restart `brain`. NATS down: the outbox keeps events (OutboxStuck follows); restart `nats`.

#### CoreAPIDown
`core-api` serves no metrics for 2 minutes (critical). `compose.sh logs --tail 200 core-api`: a refused start
(`refusing to start with OWLETLY_ENV=prod: …`, [alpha](alpha.md) §11), a database that does not answer, a crash loop.

#### GateDown
The gate is down (critical): nobody reaches the console, ops or monitoring; the API and shopper pages still work.
`compose.sh logs gate`; a bad `accounts/users.yml` (re-run the last `user.sh` change) or memory (§deploy 4).

#### CertificateExpiresSoon
A certificate expires within 7 days (warning): Caddy renews with a third of the lifetime left, so renewal has been
failing for days. `compose.sh logs caddy | grep -i acme`: DNS, port 80, Let's Encrypt rate limits.

#### MailServerDown
The mail server fails a probe for 5 minutes (critical; probed only while `OWLETLY_SMTP_URL` is set): 465 or 993 without a
valid TLS handshake, or 587 not offering STARTTLS. Invitations, one-time passwords and alert emails stop (Telegram still
works). `compose.sh --profile mail ps mail`; `compose.sh logs --tail 200 mail`; the certificate Caddy keeps for
`mail.<domain>` (CertificateExpiresSoon names it too); [email and SMS](email-and-sms.md). A message Postfix accepted but
cannot relay (port 25 blocked, deferred in its queue) shows as bounces later (NotifyDeliveryFailing) — check
`compose.sh exec mail postqueue -p`.

#### SMSTunnelDown
The SMS tunnel to the team's phone does not answer for 5 minutes (warning; probed only while `OWLETLY_SMS_ANDROID_URL` is
set, the alpha's route): the phone is off, out of signal, its gateway app stopped, or WireGuard is down
(`compose.sh --profile sms exec sms-gateway wg show`). SMS one-time codes stop; email still works.
[email and SMS](email-and-sms.md) §5.

#### ModelServerDown
The local model server's `/health` fails for 5 minutes (warning; probed only while `OWLETLY_AI_PROFILE` is set): killed
for memory, or the model did not load. The brain silently falls back to the next backend of its chain or to templates.
`compose.sh ai ps`, `compose.sh ai logs --tail 100 llm` (OOM: a smaller profile, [AI models](ai-models.md)).

#### CoreRestarting
core-api restarted 3 times in 30 minutes (warning): memory limit (`docker inspect … OOMKilled`), panics in the log.

#### APIErrorRateHigh
More than 5 % of API requests fail with 5xx for 10 minutes (warning). The overview dashboard's "5xx by route" names the
module; its logs in VictoriaLogs (`compose_service:core-api level:ERROR`); a module kill switch if one module misbehaves
([kill switch](kill-switch.md)).

#### APISlow
The 95th percentile above 2 s for 15 minutes (warning): "Slowest routes"; Postgres locks and slow statements
(`log_min_duration_statement=500ms` in the Postgres log); CPU on the host dashboard.

#### OutboxStuck
An event has waited more than 5 minutes in the outbox (critical): the worker or NATS is not relaying. `compose.sh ps
core-worker nats`; `compose.sh run --rm cli outbox status`; [outbox and events](outbox-and-events.md).

#### JobsBacklog
The oldest due job has waited 10 minutes (warning): worker down or overloaded. `compose.sh run --rm cli jobs list
--status=pending`; [jobs](jobs.md).

#### JobsDead
Jobs reached their maximum attempts in the last day (warning): `cli jobs list --status=dead`, the job's `last_error` in
ops, retry from ops after fixing the cause.

#### NotifyDeliveryFailing
Three or more emails or SMS (per channel) failed, bounced or were reported as spam in the last hour (warning). Counted
from the database (`owletly_notify_messages`, review 2026-12-08): it covers the worker of the live split, which serves no
`/metrics`, and bounces reported later by the bounce reader; core's own counter `notify_messages_total` is a fallback. Invitations carry one-time
passwords, so a broken route locks testers out. Ops → notify: `notify.status` (route health), the failed messages'
errors, `notify.mail_dns_check` for SPF/DKIM/PTR problems; [email and SMS](email-and-sms.md). After the fix,
`notify.retry_failed`.

#### NotifyQueueStuck
Messages are still queued or sending 15 minutes after they were due, for 10 minutes (warning): the delivery job does not
run (JobsBacklog, the worker) or the transport hangs. Ops → notify `notify.status`; `cli jobs list --status=pending`.

#### Watchdog
Always firing by design and routed to nobody. If it is **missing** from Alertmanager (`https://mon.<domain>/alertmanager/`),
VictoriaMetrics, vmalert or Alertmanager is down — and the heartbeat has stopped pinging the watch VPS (§4).

#### TwoStepLockout
An account's two-step sign-in was locked in the last hour (critical; review 2026-12-08): 10 wrong second-step codes
within a week, so someone signed in with that account's **correct password** and then guessed codes (security.md §9).
The lock lasts 15 minutes and doubles with every further wrong code (at most a day); the account holder got an email
(`two_step_locked`) on the first lock. Ops → audit, action `identity.two_step.locked` names the account
(`resource_id`); VictoriaLogs `compose_service:core-api "two-step sign-in locked"`. Contact the holder through a known
channel: if it was not them, reset the password (`identity.reset_password`) and look for the source of the leak; an
operator's account is an incident ([incident response](incident-response.md)). A genuine holder locked out after a
lost phone: `owletly admin reset-two-step <email>` (`identity.reset_two_step`) clears the lock and the count.

#### TwoStepCodeGuessing
20 or more wrong two-step codes in 15 minutes across all accounts (critical): guessing on several accounts at once,
each below its own lock. Same steps as TwoStepLockout for each locked account; the request log names the sources
(VictoriaLogs `compose_service:core-api "/public/v1/identity/auth/mfa" status:401`, field `ip`); the per-IP limit of
`/public/v1` and blocking those networks at the edge (Caddy) are the next levers.

#### LoginFailuresHigh
100 or more wrong or rate-limited password sign-ins in 15 minutes for 5 minutes (warning): credential stuffing or a
broken client. VictoriaLogs `compose_service:core-api "/public/v1/identity/auth/login"` (the request log's `ip` and
`status`); block abusive networks at the edge.

#### PostgresDown
The exporter cannot reach Postgres (critical). `compose.sh logs --tail 100 postgres`: disk full, memory, a crash.
Never delete files in the data volume; restore from backup if it does not start ([backups](backups.md) §5).

#### PostgresConnectionsHigh
More than 80 connections (of 100) for 10 minutes (warning): a leak or a stuck pool; `pg_stat_activity` by
`application_name`.

#### DiskSpaceLow
Less than 15 % (warning) or 7 % (critical) of the root disk free. Usual suspects: Docker images (`docker image prune`),
the backup directory ([backups](backups.md) §3), Postgres WAL, VictoriaLogs (capped at 5 GB).

#### MemoryLow
Less than 10 % of memory available for 10 minutes (warning): the host dashboard per process; the local model's profile
([deploy](deploy.md) §4).

#### BackupMissing, BackupOffsiteMissing, RestoreTestStale
[backups](backups.md) §3-§4. The rules look back with `last_over_time`: the backup pushes its metrics once a run, and an
instant query alone loses a once-a-day sample after a few minutes (found in the rehearsal).

#### PITRArchiveFailing, PITRArchiveLag
WAL archiving for point-in-time recovery ([backups](backups.md) §6, "When archiving fails"). The counters come from
postgres-exporter (`owletly_wal_archive_*`: `pg_stat_archiver` and the `.ready` files, as `pg_monitor` may read them).
`PITRArchiveFailing` (critical): segments wait and `archive_command` has failed in the last 15 minutes — recovery to a
second stops at the last archived segment and `pg_wal` grows. `PITRArchiveLag` (warning): more than four segments have
waited for 30 minutes — the bucket is slow or unreachable. Both are **ungated** on purpose: with `OWLETLY_PITR=off`
the archiver accepts every segment at once, so any failure is a fault (a typo in `OWLETLY_PITR` is one: the wrapper
makes PostgreSQL retry and the backup scheduler refuses to start, so `owletly_pitr_configured` never arrives).

#### PITRBackupMissing, PITRRestoreTestStale
Gated on `owletly_pitr_configured == 1` (pushed by the backup scheduler at start and with every backup): no pgBackRest
full in 26 hours, or no passed restore-to-a-second test in 8 days ([backups](backups.md) §6-§6.1). `compose.sh logs
backup` names the step; `compose.sh run --rm backup pitr check` says why the archive does not answer.

#### StandbyStale, StandbyBehind, StandbyNotReady
Gated on `owletly_standby_configured == 1` (`OWLETLY_STANDBY=on`). The warm standby reports every 15 minutes through
the off-site restic repository, and `standby-watch.sh` on this server turns the newest report into
`owletly_standby_*` ([backups](backups.md) §7.3). Stale: no report for 45 minutes (its server, its timer, or the bucket).
Behind: more than one WAL segment behind the archive for 45 minutes (it is not replaying; a promotion would lose that
much). Not ready: its images are not pulled and verified, it is not in recovery (promoted?), or it runs another release
than this server, for an hour. On the standby: `journalctl -u owletly-standby-refresh`, `standby.sh status`.

## 4. The outside view (the watch VPS)

Monitoring on the monitored box cannot report its own death (ADR-0026 §2). On the small watch VPS at another
provider: `docker compose -f deploy/watch/compose.yml up -d` (Uptime Kuma, UI on 127.0.0.1:3001 through an SSH tunnel).
In it:

1. HTTP(s) monitors every 60 s for `https://api.owletly.com/healthz` (keyword `"status":"ok"`),
   `https://pay.owletly.com/`, `https://owletly.com/` and `https://app.owletly.com/` (expect 302); certificate expiry on.
2. A **push** monitor (heartbeat interval 120 s); put its URL in the core's `OWLETLY_HEARTBEAT_URL`. The core's
   `heartbeat` service pings it every minute while owletly-core reports ready (database, Redis, NATS) **and**
   Alertmanager holds the always-firing **Watchdog** alert (review 2026-12-08): VictoriaMetrics scraped, vmalert
   evaluated and Alertmanager received. So a missing heartbeat means the server, its network, the stack **or its own
   alerting** is down: if the API answers, open `https://mon.<domain>/alertmanager/` and look for the Watchdog
   (`compose.sh logs heartbeat` says which check failed).
3. Notifications: the same Telegram bot and group, and email to the on-duty pair. A down alert within 5 minutes of
   the API going down is an ADR-0026 confirmation: **drill it once** (stop `caddy` for 6 minutes) and record it.

## 5. Logs

Every container logs to Docker's json-file driver (20 MB x 5 each) with its compose project and service as attributes;
Fluent Bit ships this project's records to VictoriaLogs (14 days, at most 5 GB). Query at
`https://mon.owletly.com/logs/select/vmui/` (LogsQL; the compose service is the stream field `compose_service`), for
example `compose_service:core-api level:ERROR`, `compose_service:gate "not authorized"`, `compose_service:postgres duration`. Without the UI: `deploy/prod/compose.sh logs --since 1h
core-api`. Core logs JSON without request bodies or secrets (security.md §6.4); Postgres logs statements slower than
500 ms **without** their parameters (`log_parameter_max_length=0`: no phone numbers in logs); Caddy keeps no access log
(checkout link tokens are in paths).

## 6. Dashboards and UIs

All at `https://mon.owletly.com`, behind the gate (admins with TOTP); Grafana signs the gate's user in (auth proxy) as
an admin, no Grafana passwords. Grafana believes that header only from Caddy's fixed address on the internal `monui`
network, the one network it is on (`GF_AUTH_PROXY_WHITELIST`; review 2026-12-08: another container could otherwise
send `Remote-User: admin`); VictoriaMetrics, VictoriaLogs and Alertmanager reach Caddy through `monui` too, and the
mail server is not on `monitoring` ([deploy](deploy.md) §3.1). Provisioned from `monitoring/grafana/dashboards/` (read-only in the UI):

| Dashboard | Shows |
|---|---|
| Owletly · Overview | public and internal probes, the gate, API rate by status, latency p50/p95/p99, slowest routes, 5xx by route, outbox, jobs, brain/NATS/core probe times, core memory, last backup, off-site copy, restore test, certificate expiry |
| Owletly · Postgres | up, size, connections by state, transactions, cache hit ratio, row changes, deadlocks and temp files, locks |
| Owletly · Host and edge | CPU, memory, root disk, swap, disk and network I/O, Caddy requests by server, monitoring memory |

Also: VictoriaMetrics' own UI `/vm/vmui/` (ad-hoc queries), VictoriaLogs `/logs/select/vmui/`, Alertmanager
`/alertmanager/`.

## 7. Changing things

Edit the files under `deploy/prod/monitoring/`, run `deploy/prod/tests/run.sh configs` (vmalert `-dryRun`, the scrape
config's dry run, `amtool check-config`, blackbox `--config.check`, Fluent Bit `--dry-run`, dashboard JSON), deploy,
then `compose.sh restart <service>` (they read their files at start). A new alert gets an entry in §3 in the same change.

## 8. The status page

`https://status.<domain>` is rendered by **Caddy itself** from the probes of §2, no other process (beta E12;
`deploy/prod/status/`, shipped in the owletly-web image; the Caddyfile's `status.` block imports `site.caddy`). On every
request Caddy's `templates` makes two sub-requests of the same host: `/api/probes`, a **fixed** rewrite to
VictoriaMetrics' `probe_success{job="probe-public"}` (the only VictoriaMetrics path reachable there, **GET and HEAD
only** — anything else is a 405 before the proxy, because VictoriaMetrics reads `query` from a POST form body before
the URL — and the rewrite replaces the query string too: a visitor cannot ask anything else, and the answer names only
public hostnames and 0/1), and `/notice.html`, the on-duty person's notice from Caddy's data volume
(`deploy/prod/status/notice.sh set|show|clear`; absent = nothing). One row per public name (`api.` API, `app.` the
merchant console, `pay.` checkout, `auth.` sign-in, `ops.`, the website), a headline ("All systems operational",
"N of M public services down", or "Status unknown: monitoring is not reporting" when the query returns nothing **or
VictoriaMetrics does not answer** — a deploy restarting it, OOM, the monitoring network: `handle_errors` turns the
proxy's 502/504 or its own 5xx into a 200 `{"status":"error"}` sub-request, so the page still renders, with a 200,
instead of an empty 500; the dial is capped at 2 s), a `data-state` attribute (`ok`, `down`, `unknown`) the game day
and the tests read. Never
gated, never cached (`Cache-Control: no-store`), no script (CSP `default-src 'none'`), refreshed every minute by a meta
tag, `noindex`. Rate limited per client address (caddy-ratelimit, as the `edge_limits` of the API hosts): the page and
a direct `/api/probes` each 120 a minute per address, a 429 with `Retry-After` beyond it before any query is made —
every render is one instant query on the VictoriaMetrics vmalert evaluates; the probes zone leaves out the loopback,
where the page's own sub-requests come from (one address for every visitor), and `handle_errors` turns only a 5xx
into the 200 error document, so a limited probe stays a 429. When the server is down the page is down too: that is
the outside heartbeat's case (§4). How it is used
in an incident, and why this rather than a product: [on call §5](on-call.md#5-the-status-page-statusdomain).
`smoke.sh` loads it, `dns.sh` and `doctor.sh` know the name, and `deploy/prod/tests/run.sh` serves it with the
owletly-web binary: first with no VictoriaMetrics at all (200, `unknown`), then against a fake one that echoes any
POST body and reports the URI it received (a POST is a 405 and nothing reaches it; a visitor's `?query=` is replaced).
