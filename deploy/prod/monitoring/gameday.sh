#!/usr/bin/env bash
# The on-call game day, on the workstation rehearsal only (deploy/prod/rehearse.sh gameday; kb/runbooks/on-call.md §6,
# incident-response.md §10; beta E12). It plays two SEV1 scenarios against the rehearsal stack and times what the
# on-call runbook promises, through the same Alertmanager, mail and status page a real incident would use:
#
#   A  "acknowledged": the brain stops; InternalServiceDown fires; the person on duty is emailed; they acknowledge
#      with a silence (amtool, their name in the comment); the backup is NOT paged although the alert stays critical
#      past the escalation delay; the brain comes back; the alert resolves; the silence is expired
#   B  "nobody answers": owletly-core's api stops; the critical alerts fire; the person on duty is emailed; the public
#      status page shows the API down; the backup is emailed after the first delay and the founder sponsor after the
#      second; core comes back; the alerts resolve; the status page is green again; the resolved mail arrives
#
# The escalation delays are shortened for the day (OWLETLY_GAMEDAY_BACKUP_AFTER, default 2m; _SPONSOR_AFTER, default
# 3m: Alertmanager is restarted with them and put back to the server defaults afterwards). Not shorter: in scenario A
# the acknowledgement can only follow the on-duty mail (a silence placed earlier would suppress that mail too), which
# arrives about 35 s after the alert (the root group_wait of 30 s, SMTP, the 1 s polling); with a 1 m backup delay a
# slow delivery would leave no margin and fail the day for the wrong reason. Timings (seconds from each scenario's
# start) go to gameday.txt as the markdown rows the on-call runbook records. Exit 1 if any promise failed.
# OWLETLY_GAMEDAY_FAST=1 (tests against fakes) skips the waits.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
env_file="${OWLETLY_ENV_FILE:?run through deploy/prod/rehearse.sh gameday}"
dir="$(dirname "$env_file")"
compose="$here/../compose.sh"
get() { grep -E "^$1=" "$env_file" | tail -n 1 | cut -d= -f2-; }
set_kv() { # key value
  local tmp
  tmp="$(mktemp "$dir/.env.XXXXXX")"; chmod 600 "$tmp"
  grep -vE "^$1=" "$env_file" >"$tmp" || true
  printf '%s=%s\n' "$1" "$2" >>"$tmp"
  mv "$tmp" "$env_file"
}
domain="$(get OWLETLY_DOMAIN)"
port_suffix="$(get OWLETLY_ORIGIN_PORT)"
port="${port_suffix#:}"; port="${port:-443}"
case "$domain" in *.test|*.example|*.invalid) ;; *) echo "gameday.sh: $domain is not a reserved test domain: the game day runs on a rehearsal only" >&2; exit 2 ;; esac
cacert="$dir/caddy-root.crt"
mail_api="http://127.0.0.1:${OWLETLY_REHEARSAL_MAIL_UI:-18025}/api/v1"
report="$dir/gameday.txt"
fast="${OWLETLY_GAMEDAY_FAST:-}"
backup_after="${OWLETLY_GAMEDAY_BACKUP_AFTER:-2m}"
sponsor_after="${OWLETLY_GAMEDAY_SPONSOR_AFTER:-3m}"
on_duty="$(get OWLETLY_ALERT_EMAIL_TO)"; backup_to="$(get OWLETLY_ALERT_BACKUP_EMAIL_TO)"; sponsor_to="$(get OWLETLY_ALERT_SPONSOR_EMAIL_TO)"
[ -n "$on_duty" ] && [ -n "$backup_to" ] && [ -n "$sponsor_to" ] || { echo "gameday.sh: OWLETLY_ALERT_EMAIL_TO, _BACKUP_EMAIL_TO and _SPONSOR_EMAIL_TO must be set (rehearse.sh up sets them)" >&2; exit 2; }

failed=0
ok() { printf 'ok    %s\n' "$*" | tee -a "$report"; }
bad() { printf 'FAIL  %s\n' "$*" | tee -a "$report"; failed=1; }
step() { printf '\n== %s\n' "$*" | tee -a "$report"; }
now() { date +%s; }
secs() { printf '%ds' "$(( $(now) - $1 ))"; } # since a scenario's start
seconds_of() { # a Prometheus duration (1m, 90s, 1h) → seconds
  case "$1" in *s) echo "${1%s}" ;; *m) echo $(( ${1%m} * 60 )) ;; *h) echo $(( ${1%h} * 3600 )) ;; *) echo "$1" ;; esac
}
pause() { [ -n "$fast" ] || sleep "$1"; }
wait_for() { # seconds description command…: retries until the command succeeds; prints nothing, returns 1 on timeout
  local n="$1" i; shift 2
  [ -z "$fast" ] || n=5
  for ((i = 0; i < n; i++)); do "$@" && return 0; pause 1; done
  return 1
}

# ── Alertmanager through amtool in its container (the same API the UI and the heartbeat use) ───────────────────────
am() { "$compose" exec -T alertmanager amtool --alertmanager.url=http://localhost:9093/alertmanager "$@"; }
active() { # alertname… → 0 when at least one is active (firing and not silenced)
  local q; q="$(am alert query -o json 2>/dev/null)" || return 1
  jq -e --argjson names "$(printf '%s\n' "$@" | jq -R . | jq -s .)" \
    '[.[] | select(.labels.alertname as $a | $names | index($a)) | select(.status.state == "active")] | length > 0' <<<"$q" >/dev/null
}
gone() { # alertname… → 0 when none of them is in Alertmanager any more (resolved; silenced ones count as present)
  local q; q="$(am alert query -o json --silenced 2>/dev/null)" || return 1
  jq -e --argjson names "$(printf '%s\n' "$@" | jq -R . | jq -s .)" \
    '[.[] | select(.labels.alertname as $a | $names | index($a))] | length == 0' <<<"$q" >/dev/null
}

# ── the mail catcher: a message to <recipient> whose subject names one of the alerts, created after <since> ─────────
mailed() { # recipient since-epoch subject-part… → 0 when such a message exists
  local to="$1" since="$2" q created; shift 2
  q="$(jq -rn --arg q "to:$to" '$q|@uri')"
  while IFS= read -r created; do
    [ -n "$created" ] || continue
    [ "$(date -d "$created" +%s 2>/dev/null || echo 0)" -ge "$since" ] && return 0
  done < <(curl -fsS -m 5 "$mail_api/search?query=$q" 2>/dev/null |
    jq -r --argjson names "$(printf '%s\n' "$@" | jq -R . | jq -s .)" \
      '.messages[]? | select(.Subject as $s | $names | map(. as $n | $s | contains($n)) | any) | .Created')
  return 1
}

# ── the public status page through Caddy ─────────────────────────────────────────────────────────────────────────
status_state() { # → ok | down | unknown (the page's data-state)
  curl -sS -m 10 --resolve "status.$domain:$port:127.0.0.1" --cacert "$cacert" "https://status.$domain$port_suffix/" 2>/dev/null |
    sed -n 's/.*data-state="\([a-z]*\)".*/\1/p' | head -n 1
}
status_is() { [ "$(status_state)" = "$1" ]; }

apply_delays() { # backup sponsor: Alertmanager rendered again with these escalation delays
  set_kv OWLETLY_ALERT_ESCALATE_BACKUP_AFTER "$1"
  set_kv OWLETLY_ALERT_ESCALATE_SPONSOR_AFTER "$2"
  "$compose" up -d alertmanager >/dev/null 2>&1
  wait_for 60 "Alertmanager up" am alert query -o json >/dev/null 2>&1 || true
}

[ -f "$cacert" ] || "$compose" exec -T caddy cat /data/caddy/pki/authorities/local/root.crt >"$cacert"
: >"$report"
{
  echo "game day on $domain, $(TZ=Asia/Dhaka date '+%Y-%m-%d %H:%M %Z') (escalation delays for the day: backup $backup_after, sponsor $sponsor_after)"
} | tee -a "$report"
wait_for 60 "Alertmanager" am alert query -o json >/dev/null 2>&1 || { echo "gameday.sh: Alertmanager does not answer (rehearse.sh up)" >&2; exit 1; }
# the delays the env file held before the day go back afterwards (also on a failure); unset = the renderer's defaults
backup_before="$(get OWLETLY_ALERT_ESCALATE_BACKUP_AFTER || true)"; sponsor_before="$(get OWLETLY_ALERT_ESCALATE_SPONSOR_AFTER || true)"
apply_delays "$backup_after" "$sponsor_after"
restore_delays() { apply_delays "${backup_before:-15m}" "${sponsor_before:-30m}"; }
trap restore_delays EXIT

# timings
a_detect="" a_notify="" a_ack="" a_recover=""
b_detect="" b_notify="" b_status="" b_backup="" b_sponsor="" b_recover="" b_green="" b_resolved_mail=""

# ═════ A. acknowledged ══════════════════════════════════════════════════════════════════════════════════════════
step "A. the brain stops; the person on duty acknowledges; the backup is not paged"
tA="$(now)"
"$compose" stop brain >/dev/null 2>&1
ok "T+0 brain stopped (InternalServiceDown after its 2-minute for clause)"
if wait_for 400 "InternalServiceDown active" active InternalServiceDown; then a_detect="$(secs "$tA")"; ok "T+$a_detect InternalServiceDown active in Alertmanager (vmalert → Alertmanager)"
else bad "InternalServiceDown did not fire within 400 s"; fi
if wait_for 180 "mail to on duty" mailed "$on_duty" "$tA" InternalServiceDown; then a_notify="$(secs "$tA")"; ok "T+$a_notify the person on duty was emailed ($on_duty)"
else bad "no InternalServiceDown mail to $on_duty within 3 minutes of firing"; fi
sid="$(am silence add 'alertname=InternalServiceDown' --author "on-duty (game day)" --comment "ack: on duty, working on it (game day)" --duration 1h 2>/dev/null | tail -n 1)"
a_ack="$(secs "$tA")"
[ -n "$sid" ] && ok "T+$a_ack acknowledged: silence $sid with the on-duty person's name (the escalation stops here)" || bad "the acknowledgement silence was not created"
pause "$(( $(seconds_of "$backup_after") + 90 ))"
if mailed "$backup_to" "$tA" InternalServiceDown; then bad "the backup ($backup_to) was paged although the alert was acknowledged within $backup_after"
else ok "T+$(secs "$tA") the backup was NOT paged: acknowledged alerts escalate to nobody"; fi
"$compose" start brain >/dev/null 2>&1
if wait_for 400 "InternalServiceDown gone" gone InternalServiceDown; then a_recover="$(secs "$tA")"; ok "T+$a_recover brain back, the alert resolved"
else bad "InternalServiceDown did not resolve within 400 s of the brain's return"; fi
[ -z "$sid" ] || am silence expire "$sid" >/dev/null 2>&1 || true

# ═════ B. nobody answers ════════════════════════════════════════════════════════════════════════════════════════
step "B. owletly-core's api stops; nobody acknowledges; the chain reaches the backup and the sponsor; the status page"
tB="$(now)"
critical=(CoreAPIDown InternalServiceDown PublicEndpointDown)
"$compose" stop core-api >/dev/null 2>&1
ok "T+0 core-api stopped (CoreAPIDown and InternalServiceDown after 2 minutes, PublicEndpointDown after 3)"
if wait_for 400 "a critical alert" active "${critical[@]}"; then b_detect="$(secs "$tB")"; ok "T+$b_detect first critical alert active in Alertmanager"
else bad "no critical alert fired within 400 s"; fi
if wait_for 180 "mail to on duty" mailed "$on_duty" "$tB" "${critical[@]}"; then b_notify="$(secs "$tB")"; ok "T+$b_notify the person on duty was emailed"
else bad "no critical mail to $on_duty within 3 minutes of firing"; fi
if wait_for 120 "status page down" status_is down; then b_status="$(secs "$tB")"; ok "T+$b_status status.$domain shows the API down (from the same probes)"
else bad "the status page did not show the outage (state '$(status_state)')"; fi
if wait_for "$(( $(seconds_of "$backup_after") + 120 ))" "mail to the backup" mailed "$backup_to" "$tB" "${critical[@]}"; then b_backup="$(secs "$tB")"; ok "T+$b_backup the backup was emailed ($backup_to), unacknowledged for $backup_after"
else bad "the backup ($backup_to) was not emailed within $backup_after + 2 min"; fi
if wait_for "$(( $(seconds_of "$sponsor_after") + 120 ))" "mail to the sponsor" mailed "$sponsor_to" "$tB" "${critical[@]}"; then b_sponsor="$(secs "$tB")"; ok "T+$b_sponsor the founder sponsor was emailed ($sponsor_to), unacknowledged for $sponsor_after"
else bad "the sponsor ($sponsor_to) was not emailed within $sponsor_after + 2 min"; fi
"$compose" start core-api >/dev/null 2>&1
tR="$(now)"
if wait_for 400 "critical alerts gone" gone "${critical[@]}"; then b_recover="$(secs "$tB")"; ok "T+$b_recover core-api back, every critical alert resolved"
else bad "the critical alerts did not resolve within 400 s of core's return"; fi
if wait_for 120 "status page green" status_is ok; then b_green="$(secs "$tB")"; ok "T+$b_green status page: all systems operational"
else bad "the status page did not return to green (state '$(status_state)')"; fi
if wait_for 180 "resolved mail" mailed "$on_duty" "$tR" RESOLVED; then b_resolved_mail="$(secs "$tB")"; ok "T+$b_resolved_mail the resolved notice reached the person on duty"
else bad "no RESOLVED mail to $on_duty within 3 minutes"; fi

# ═════ the record ═══════════════════════════════════════════════════════════════════════════════════════════════
{
  echo
  echo "## Game-day record ($(TZ=Asia/Dhaka date '+%Y-%m-%d'), rehearsal stack, delays backup $backup_after / sponsor $sponsor_after)"
  echo
  echo "| Scenario | Detected | On duty notified | Acknowledged | Status page | Backup paged | Sponsor paged | Recovered | Green again | Resolved mail |"
  echo "|---|---|---|---|---|---|---|---|---|---|"
  echo "| A brain down, acknowledged | ${a_detect:--} | ${a_notify:--} | ${a_ack:--} | n/a (internal) | not paged | not paged | ${a_recover:--} | n/a | silenced |"
  echo "| B core-api down, nobody answers | ${b_detect:--} | ${b_notify:--} | never | ${b_status:--} | ${b_backup:--} | ${b_sponsor:--} | ${b_recover:--} | ${b_green:--} | ${b_resolved_mail:--} |"
  echo
  if [ "$failed" = 0 ]; then echo "GAME DAY PASSED"; else echo "GAME DAY FAILED"; fi
} | tee -a "$report"
echo "record: $report"
[ "$failed" = 0 ]
