# Runbook — On call

> Status: **Living** · Owner: Platform / infra · Created 2026-12-23 (beta E12; D-1692, A-20) · Code:
> `deploy/prod/monitoring/alertmanager/render.sh` (the escalation chain), `deploy/prod/status/` (the status page),
> `deploy/prod/monitoring/gameday.sh` (the game day) · Related: [monitoring](monitoring.md) §3 (every alert), [incident
> response](incident-response.md) (roles, the first 15 minutes, communication), [backups](backups.md) §8 (the failover),
> [kill switch](kill-switch.md), [go-live checklist](alpha-go-live-checklist.md) §6.3 and §8, [ADR-0026](../adr/0026-alpha-on-production-and-sovereign-stack.md) §2

Who answers when Owletly breaks, when, and what happens when they do not. The names are external facts the founders
supply (beta gate G22); everything else here is built, tested and rehearsed without them.

Contents: 1 The commitment · 2 The rota · 3 Being on duty · 4 The critical escalation chain · 5 The status page ·
6 The game day · 7 Handover · 8 Tests

---

## 1. The commitment (D-1692)

- **SEV1 cover is 10:00-22:00 Asia/Dhaka**, every day, by a named **primary** with a named **backup** and a founder as
  **sponsor** (A-20). Inside the window a SEV1 is acknowledged within 15 minutes and merchants hear from us every 30
  ([incident response §3](incident-response.md#3-severity-and-response-times)).
- **Critical alerts page at any hour**, and so does the escalation chain (§4): a server that dies at 03:00 reaches the
  primary at once, the backup after 15 minutes and the sponsor after 30. Outside the window the answer is best effort;
  the public promise (the status page, the terms) says cover, not 24/7.
- **Warnings wait** for 10:00 (Alertmanager's `on-call` time interval): nobody is woken for a slow query.
- The outside heartbeat ([monitoring §4](monitoring.md#4-the-outside-view-the-watch-vps), [deploy §3.6](deploy.md#36-the-outside-view-without-a-second-vps-d-1122))
  reaches the same people the same way when the whole server, or its own alerting, is gone.

## 2. The rota

Three roles, one week at a time, handover Monday 10:00 Dhaka (§7). A founder stays sponsor for the whole beta; the
primary and the backup swap. One person may be primary two weeks running when the team is two engineers; nobody is
primary and backup at once.

| Week (Mon-Sun) | Primary | Backup | Sponsor | Notes |
|---|---|---|---|---|
| ⟨2026-W18⟩ | ⟨name, phone, Telegram⟩ | ⟨name⟩ | ⟨founder⟩ | public beta opens (beta plan §7) |
| ⟨2026-W19⟩ | ⟨name⟩ | ⟨name⟩ | ⟨founder⟩ | |
| ⟨2026-W20⟩ | ⟨name⟩ | ⟨name⟩ | ⟨founder⟩ | Eid week: deploy freeze ([incident response §3](incident-response.md#3-severity-and-response-times)) |
| … | | | | |

The rota is a table in this file until it outgrows one: copy the row, fill the names, keep the old weeks (they are the
record of who was on duty when an incident happened). Nothing reads this table: **the server knows the rota only
through `deploy/prod/.env`**, so a change of names is a change of three settings and a restart of Alertmanager:

| Setting | Who it reaches | Channel |
|---|---|---|
| `OWLETLY_ALERT_TELEGRAM_CHAT_ID`, `OWLETLY_ALERT_EMAIL_TO` | the **primary** (and anyone else in the alerts group) | the alerts Telegram group (A11 bot) and the `alerts@` mail (the person's own address, or a shared one they both read) |
| `OWLETLY_ALERT_BACKUP_TELEGRAM_CHAT_ID`, `OWLETLY_ALERT_BACKUP_EMAIL_TO` | the **backup**, after 15 minutes unacknowledged | a private chat with the same bot (the chat id of the person's own conversation with it), or their email, or both |
| `OWLETLY_ALERT_SPONSOR_TELEGRAM_CHAT_ID`, `OWLETLY_ALERT_SPONSOR_EMAIL_TO` | the **sponsor**, after 30 minutes unacknowledged | likewise |

Then `deploy/prod/compose.sh up -d alertmanager` (it renders its configuration at start and prints the chain:
`critical alerts escalate: backup after 15m (email), sponsor after 30m (telegram email)`); `deploy/prod/doctor.sh`
shows the alert channels. The alerts Telegram group may hold the whole team; the backup and sponsor steps are **direct**
on purpose, so that a quiet group does not swallow the second and third page. A step without an address is left out,
and Alertmanager says so at start (`WARNING no escalation chain`) — on a server with real shops that warning is a
go-live blocker ([go-live checklist §6.3](alpha-go-live-checklist.md#63-alerts-and-the-outside-view-a-20)).

## 3. Being on duty

What the day holds is the table of [go-live checklist §8](alpha-go-live-checklist.md#8-running-the-alpha): the 10:00
feedback triage, alerts in Telegram and email, `deploy/prod/doctor.sh` whenever something looks wrong, the ops console
and the [kill switch](kill-switch.md). Have at hand before 10:00: the phone with the Telegram bot's group **and** a chat
opened with the bot (so a direct page can reach you), SSH to the server, the gate's TOTP, Bitwarden (`alerts@`, the
escrowed env file), this runbook and [incident response](incident-response.md) §4 printed or pinned.

When an alert arrives: **acknowledge first** (§4; the silence is the acknowledgement and stops the chain), then the
first 15 minutes of [incident response §4](incident-response.md#4-the-first-15-minutes). The status page (§5) is the
first merchant-facing word, at minute 12-15 at the latest. When the server itself is gone, the backups runbook's §8 is
the procedure and two people decide ([incident response §8](incident-response.md#8-special-cases)).

## 4. The critical escalation chain

**The promise:** a critical alert that nobody acknowledged reaches the backup after 15 minutes and the founder sponsor
after 30. It is Alertmanager's own routing, rendered by `render.sh` from the settings of §2; no scheduler, no bot of
ours, nothing that can be down while the server is up.

| When | Who | How |
|---|---|---|
| T+0 | — | vmalert's rule has held for its `for` clause (2-3 minutes for the Down alerts, [monitoring §3](monitoring.md#3-alerts)) and the alert reaches Alertmanager |
| T+30 s | **primary** | the `on-duty` receiver: the alerts group and `alerts@`; repeated hourly while it fires |
| T+15 min | **backup** | the `backup` receiver, unless a silence or a resolution came first; repeated hourly |
| T+30 min | **sponsor** | the `sponsor` receiver, unless a silence or a resolution came first; repeated every 4 hours |
| resolution | everyone paged | the resolved notice (`send_resolved`) |

How it is built: three sibling routes for `severity="critical"` with `continue: true`, each with its own `group_wait`
(the delay). Alertmanager holds an alert group for a route until its wait ends and then sends it — **unless every
alert of the group is silenced or resolved by then**, in which case it sends nothing. So a silence placed inside the
first 15 minutes stops the backup and the sponsor steps; one placed between 15 and 30 stops the sponsor's.

**Acknowledging is a silence with your name.** Alertmanager has no other acknowledgement. Either in the UI
(`https://mon.<domain>/alertmanager/`, Silence on the alert, your name as author, "ack: working on it, INC-…" as the
comment, a duration no longer than you expect the incident to last) or from the server:

```sh
deploy/prod/compose.sh exec alertmanager amtool --alertmanager.url=http://localhost:9093/alertmanager \
  silence add alertname=CoreAPIDown --author "<your name>" --comment "ack: on it, INC-0042" --duration 2h
```

Rules of the silence: match **the alert name** (and `instance` when only one of several is yours); never a blanket
`severity=critical` (it would also hide the next, unrelated outage from everyone); **expire it at resolution**
(`amtool silence expire <id>`; a silence outlives the incident and hides the alert's return). A silence is the
acknowledgement of the *alert*; the incident itself is opened in the ops console as before ([incident response
§4](incident-response.md#4-the-first-15-minutes)).

What the **backup** does when paged: call the primary; if there is no answer within five minutes, acknowledge, take
incident commander and work it. What the **sponsor** does when paged: the executive sponsor's role ([incident response
§2](incident-response.md#2-roles)): reach both engineers by phone, decide on outside help and on what merchants are
told; the sponsor is not expected to type on the server.

The delays are settings (`OWLETLY_ALERT_ESCALATE_BACKUP_AFTER=15m`, `OWLETLY_ALERT_ESCALATE_SPONSOR_AFTER=30m`; `<n>s`,
`<n>m` or `<n>h`, anything else stops the container rather than rendering a chain that never escalates). The game day
(§6) shortens them on a rehearsal and puts them back. To see the chain for a given alert without firing anything:

```sh
deploy/prod/compose.sh exec alertmanager amtool config routes test --config.file=/tmp/alertmanager.yml \
  severity=critical alertname=CoreAPIDown        # → on-duty,backup,sponsor
```

Limits, known and accepted: the chain is **per alert group** (`alertname`, `instance`), so two different critical alerts
of one outage each run their own chain — `PostgresDown` inhibits the API alerts it causes, which keeps one outage to
one chain in the common case; a resolved alert that fires again starts a fresh chain; an alert silenced by someone who
then falls asleep escalates to nobody, which is why the silence carries a name and the sponsor reads the incident
channel. Alertmanager's own death is covered by the outside heartbeat, not by this chain.

## 5. The status page (`status.<domain>`)

**What it is.** A public page Caddy renders itself, on every request, from two things it already has: the
**blackbox probes** of the public names (`probe_success{job="probe-public"}`: `api.`, `app.`, `ops.`, `pay.`, `auth.`, the site;
the same probes that raise `PublicEndpointDown`) through one fixed, read-only VictoriaMetrics query (GET and HEAD
only; a POST body or a visitor's own `?query=` never reaches VictoriaMetrics), and a **notice** the person on duty
writes. No script, no cookies, no third party; never gated, never cached; refreshed every minute by a meta tag; "All
systems operational", "N of M public services down" or "Status unknown: monitoring is not reporting" — the last one
also when VictoriaMetrics itself is down or restarting: the page still renders (a 200), it never shows a blank error.
Rate limited per client address like every public endpoint (review 2026-12-23): each page render and each direct
`/api/probes` is one VictoriaMetrics query on the instance vmalert evaluates, so one address gets 120 of each a minute
(two a second; an office or carrier address refreshing every minute stays far under it) and a 429 with `Retry-After`
beyond, before anything is queried. The page's own sub-request for `/api/probes` comes from Caddy itself on the
loopback (one address for every visitor), so that zone leaves the loopback out — otherwise the page would read
"unknown" for everyone at 120 visitors a minute; on the server the loopback is only the server itself.
Code: `deploy/prod/status/` (`site.caddy` imported by the Caddyfile's `status.` block, `index.html` the template,
`status.css`, `notice.sh`), shipped in the owletly-web image; [monitoring §8](monitoring.md#8-the-status-page).

**Why this and not a status-page product or a second host.** The 8 GB server has no room for another container with a
database, a hosted product costs money and a third account every month (A-22), and both would show the *same* truth
the probes already hold. Caddy's `templates` directive renders a page from a sub-request at no cost and with nothing
new to patch; the whole page is 150 lines, tested with the real binary. The limitation is honest and stated on the
page: **when the server is gone, the status page is gone with it**. That case is the outside heartbeat's
([monitoring §4](monitoring.md#4-the-outside-view-the-watch-vps)): the person on duty is paged from outside and tells
merchants through the console's banner channel and WhatsApp/Messenger ([incident response §6](incident-response.md#6-communication)).
When the beta earns a second host (the warm standby of [backups §7](backups.md#7-warm-standby) is one), the same page
can be served from it as a static copy fed by the standby's probes; the page needs no change for that.

**During an incident** (the communications lead, or the IC alone):

```sh
deploy/prod/status/notice.sh set "Checkout is slow for some shops" "We are working on it. Orders already placed are safe. Next update by 15:05 Dhaka time."
deploy/prod/status/notice.sh show
deploy/prod/status/notice.sh clear          # at resolution
```

Plain text only (markup is escaped), in the words of the incident template of [incident response
§6](incident-response.md#6-communication) — what merchants may notice, what we are doing, when the next update comes —
and updated at the cadence of §3 there even when nothing changed. The notice is written into Caddy's data volume and
shows on the next request; no deploy, no restart. Planned work goes up the same way the day before.

**From the console.** The console's banner links merchants to `https://status.<domain>` (beta E12). *Pending on the
console's side at the time of writing:* the banner the console shows when it cannot reach the API should carry the
link, built from `VITE_OWLETLY_API_URL`'s domain; the deploy side (the host, the page, its tests, `smoke.sh`, `dns.sh`
and `doctor.sh`) is done.

## 6. The game day

`deploy/prod/rehearse.sh gameday` (`deploy/prod/monitoring/gameday.sh`) plays two SEV1s against the **rehearsal stack**
on a workstation ([deploy §7](deploy.md#7-rehearsal-on-a-workstation)) — never against a server: it refuses any domain
that is not a reserved test name — through the same Alertmanager, mail and status page a real incident uses, with the
escalation delays shortened for the day (`OWLETLY_GAMEDAY_BACKUP_AFTER=2m`, `OWLETLY_GAMEDAY_SPONSOR_AFTER=3m`; put
back afterwards, also when the day fails, to what `.env` held before it — the renderer's 15 m / 30 m when it held
nothing — not shorter: in scenario A the acknowledgement can only follow the on-duty mail,
which arrives about 35 s after the alert, so a 1 m backup delay would leave a slow mail delivery no margin):

- **A — acknowledged.** The brain stops; `InternalServiceDown` fires; the primary is emailed (the mail catcher holds
  `alerts@`, `backup@` and `sponsor@owletly.test`); the primary acknowledges with a silence; the backup is **not**
  paged although the alert stays critical past the delay; the brain returns; the alert resolves; the silence is
  expired.
- **B — nobody answers.** owletly-core's api stops; `CoreAPIDown`, `InternalServiceDown` and `PublicEndpointDown`
  fire; the primary is emailed; the status page shows the API down; the backup is emailed after the first delay and
  the sponsor after the second; core returns; the alerts resolve; the status page is green again; the resolved mail
  arrives.

It takes about 20 minutes (the `for` clauses of the rules dominate) and writes `gameday.txt` with every timing from the
scenario's start and the markdown rows below. Exit 1 if any promise failed. Run it **each quarter, before each major
launch, and whenever the chain's addresses or delays change** ([incident response §10](incident-response.md#10-rehearsal));
a new engineer shadows one before joining the rota.

**Record** (paste `gameday.txt`'s rows here, newest first, and the full file into `kb/logbook/incidents/`):

| Date | Stack | Scenario | Detected | On duty notified | Acknowledged | Status page | Backup paged | Sponsor paged | Recovered | Green again | Resolved mail |
|---|---|---|---|---|---|---|---|---|---|---|---|
| 2026-12-23 | rehearsal, graduated to live (2m / 3m) | A brain down, acknowledged | 198 s | 198 s | 198 s | n/a | not paged (checked at 408 s) | not paged | 467 s | n/a | silenced |
| 2026-12-23 | rehearsal, graduated to live (2m / 3m) | B core-api down, nobody answers | 179 s | 179 s | never | 179 s | 299 s | 360 s | 362 s | 408 s | 480 s |

*2026-12-23, the first timed run* (`gameday.txt`, to be filed in `kb/logbook/incidents/`; images rebuilt from this branch,
run on the stack right after `rehearse.sh graduate`, so in live mode with api + worker): **GAME DAY PASSED** in
16 minutes. Detection took about 3 minutes from the stop (the rules' 2-minute `for` clause, a 30 s scrape, vmalert's
evaluation and Alertmanager's 30 s `group_wait`), the on-duty mail and the status page followed within the same
second, the backup and the sponsor came 2 m 0 s and 3 m 1 s after the first page — the chain's delays are measured from
the first notification, as on-call.md §4 says — and an acknowledged alert paged nobody else for 3.5 minutes past the
backup delay. Recovery: the alerts resolved within a minute of the service's return, the page was green 46 s later
(the next probe), the resolved mail took 2 minutes (Alertmanager's `group_interval`). The delays went back to
15 m / 30 m afterwards. The timings are what a server with the same rules gives, plus the 15 m / 30 m instead of 2 m /
3 m. What the game day cannot show, and the first production incident will: Telegram delivery, a real phone at 03:00,
the outside heartbeat's own page.

## 7. Handover (Monday 10:00 Dhaka)

- [ ] The outgoing primary: open incidents and their next-update times; silences still active (`amtool silence
      query` — expire what the incident no longer needs); yesterday's feedback digest; anything `doctor.sh` reports.
- [ ] The incoming primary: a test page from Alertmanager reaches them in the group **and** directly (`amtool alert
      add Test severity=critical …` as in [go-live checklist §6.3](alpha-go-live-checklist.md#63-alerts-and-the-outside-view-a-20);
      expire it); the gate's TOTP and SSH work from the phone and the laptop they will carry.
- [ ] If the names changed: `.env` (§2), `compose.sh up -d alertmanager`, the chain line in its log, this table.
- [ ] The status page shows green and no stale notice (`notice.sh show`).

## 8. Tests

`deploy/prod/tests/run.sh` ([deploy §8](deploy.md#8-ci)): the escalation chain rendered with every combination of
addresses and walked with `amtool config routes test` (critical → `on-duty,backup,sponsor`; warning → `on-duty`;
Watchdog → `watchdog`), the delays validated, a step without its transport refused, compose and `.env.example` in step
with the renderer; the status page served by the owletly-web binary from a fake VictoriaMetrics (never gated, never
cached, no script, no other VictoriaMetrics path reachable, the notice rendered and escaped; the rate limits with one
loopback source address per client: the 120th page of an address renders with rows, the 121st is a 429 with
`Retry-After`, another address and the page's own sub-requests are untouched, a direct-probe flood is a 429 and never
the 200 error document); `gameday.sh` against fakes (both scenarios, the delays put back to what the file held, also
after a failed day, a chain that pages nobody fails, a production domain refused); `smoke.sh`, `dns.sh` and
`doctor.sh` know `status.`.
