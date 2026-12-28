#!/usr/bin/env bash
# Is this server healthy, and if not, what do I do? (D-1122; kb/runbooks/deploy.md §1.4). Checks the settings, the
# containers, DNS (as the internet sees it), the certificates, the mail records, the open ports, memory, disk, backups,
# the outside heartbeat and the alpha-only SMS route, and prints a plain-English fix under every problem. Changes nothing.
#
#   deploy/prod/doctor.sh                     every check (as root or the deploy user, on the server)
#   deploy/prod/doctor.sh --only dns,tls      some of: settings stack dns tls mail ports memory disk backups watch sms
#   options: --env-file PATH   --ipv4 IP (when behind NAT)   --resolver 1.1.1.1
#
# Exit 0 when nothing FAILs (warnings are fine), 1 otherwise. The tools it calls can be replaced for tests:
# OWLETLY_DOCTOR_COMPOSE, _DOCKER, _OPENSSL, _SS, _UFW, _MEMINFO (a file), _DF, and OWLETLY_DIG (dns.sh).
set -uo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
env_file="${OWLETLY_ENV_FILE:-$here/.env}"
only="" ipv4="" resolver="${OWLETLY_DNS_RESOLVER:-1.1.1.1}"
while [ $# -gt 0 ]; do
  case "$1" in
    --only) only=",$2,"; shift 2 ;;
    --env-file) env_file="$2"; shift 2 ;;
    --ipv4) ipv4="$2"; shift 2 ;;
    --resolver) resolver="$2"; shift 2 ;;
    -h|--help) sed -n '2,12p' "$0"; exit 0 ;;
    *) echo "doctor.sh: unknown option $1" >&2; exit 2 ;;
  esac
done
COMPOSE="${OWLETLY_DOCTOR_COMPOSE:-$here/compose.sh}"
DOCKER="${OWLETLY_DOCTOR_DOCKER:-docker}"
OPENSSL="${OWLETLY_DOCTOR_OPENSSL:-openssl}"
SS="${OWLETLY_DOCTOR_SS:-ss}"
UFW="${OWLETLY_DOCTOR_UFW:-ufw}"
MEMINFO="${OWLETLY_DOCTOR_MEMINFO:-/proc/meminfo}"
DF="${OWLETLY_DOCTOR_DF:-df}"

oks=0 warns=0 fails=0
ok() { oks=$((oks + 1)); printf 'ok    %s\n' "$1"; }
warn() { warns=$((warns + 1)); printf 'WARN  %s\n' "$1"; [ -z "${2:-}" ] || printf '      fix: %s\n' "$2"; }
fail() { fails=$((fails + 1)); printf 'FAIL  %s\n' "$1"; [ -z "${2:-}" ] || printf '      fix: %s\n' "$2"; }
section() { [ -z "$only" ] || [[ "$only" == *",$1,"* ]]; }
head_() { printf '\n== %s\n' "$1"; }
get() { grep -E "^$1=" "$env_file" 2>/dev/null | tail -n 1 | cut -d= -f2- || true; }

[ -r "$env_file" ] || { echo "doctor.sh: cannot read $env_file: run it as root or the deploy user, after deploy/prod/setup.sh" >&2; exit 2; }
domain="$(get OWLETLY_DOMAIN)"
profile="$(get OWLETLY_SERVER_PROFILE)"; profile="${profile:-small}"
rehearsal=0; [ "$(get OWLETLY_CADDY_GLOBAL)" = local_certs ] && rehearsal=1
[ -n "$ipv4" ] || ipv4="$(ip -4 route get 1.1.1.1 2>/dev/null | sed -n 's/.* src \([0-9.]*\).*/\1/p' | head -n 1)"
smtp_url="$(get OWLETLY_SMTP_URL)"
own_mail=0; [[ "$smtp_url" == *"@mail.$domain:"* ]] && own_mail=1
# the names this server's Caddy answers, and where the others are (deploy/prod/targets.sh, OWLETLY_DNS_<NAME>;
# hosting-topology.md DEP-13): a web app this edge does not serve (OWLETLY_EDGE_SITE, _CONSOLE, _OPS, _CHECKOUT=off,
# deploy.md §1.9) is hosted elsewhere, so it has no certificate here (dns.sh leaves its records out the same way); a name
# pointed at another server (A:<ip>, such as the web stack's) or a CDN (CNAME:<target>) has its certificate checked
# there, over the internet, since what users reach is that host's
# shellcheck source=deploy/prod/targets.sh
. "$here/targets.sh"
hosts=() elsewhere=() remote=()
for n in "${owletly_names[@]}"; do
  h="$(label_of "$n")."; [ "$h" = @. ] && h=""
  tgt="$(target_of "$n")"
  case "$tgt" in
    server) hosts+=("$h") ;;
    A:*) a="${tgt#A:}"; remote+=("$h$domain|${a%%,*}") ;;
    CNAME:*) remote+=("$h$domain|$h$domain") ;;
    external) if [ -n "$(app_of "$n")" ] && [ -z "$(get "OWLETLY_DNS_$n")" ]; then elsewhere+=("$h$domain (OWLETLY_EDGE_$(app_of "$n")=off)"); else elsewhere+=("$h$domain (OWLETLY_DNS_$n=external)"); fi ;;
  esac
done
hosts+=(mta-sts.)
echo "Owletly doctor: $domain ($profile profile$([ "$rehearsal" = 1 ] && echo ', a rehearsal with Caddy'"'"'s own CA'))"

# ───────────────────────── settings ─────────────────────────
if section settings; then
  head_ "settings (deploy/prod/.env)"
  if out="$("$here/gen-secrets.sh" --env-file "$env_file" --check 2>&1)"; then ok "every secret and setting is valid"
  else fail "the settings have problems: $(tail -n +2 <<<"$out" | tr '\n' ';' | sed 's/;$//')" "fix each line above in $env_file (deploy/prod/gen-secrets.sh --check explains them)"; fi
  [ "$(get OWLETLY_INTEGRATIONS_MODE)" = simulator ] && ok "simulator mode: the alpha (ADR-0026), no real money, orders or platforms"
  # the brain's own env file (deploy.md §3.4): OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN stays unset (D-746, D-1685; beta D7)
  brain_env="$(dirname "$env_file")/.env.brain"
  if [ -f "$brain_env" ]; then
    # the value as compose's env_file reads it: an inline " # note" is a comment, so "=true # note" turns it on
    may_train="$(grep -E '^[[:space:]]*(export[[:space:]]+)?OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN=' "$brain_env" 2>/dev/null | tail -n 1 | cut -d= -f2- | sed -E 's/[[:space:]]+#.*$//' | tr -d "\"' " | tr '[:upper:]' '[:lower:]')"
    if grep -qE '^[[:space:]]*(export[[:space:]]+)?OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN=' "$brain_env" 2>/dev/null; then
      case "$may_train" in
        1|true|yes|on) fail "the brain may use AI backends that train on prompts (OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN=$may_train in .env.brain)" \
          "delete that line from $brain_env and restart the brain: it stays unset (D-1685; kb/runbooks/ai-models.md §2.2)" ;;
        *) warn "OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN is written in .env.brain (=$may_train)" "delete the line: the switch stays unset, not set to false (D-1685)" ;;
      esac
    else ok "the brain allows no AI backend that trains on prompts (.env.brain leaves OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN unset)"; fi
  fi
fi

# ───────────────────────── containers ─────────────────────────
if section stack; then
  head_ "containers"
  ps_json="$("$COMPOSE" ps -a --format json 2>/dev/null)"
  if [ -z "$ps_json" ]; then fail "the stack is not running" "deploy/prod/deploy.sh <version> (or deploy/prod/setup.sh)"
  else
    while IFS=$'\t' read -r svc st health; do
      [ -n "$svc" ] || continue
      case "$svc" in core-migrate|db-grants) [ "$st" = exited ] && continue ;; esac
      if [ "$st" != running ]; then fail "$svc is $st" "deploy/prod/compose.sh logs --tail 50 $svc, then deploy/prod/compose.sh up -d $svc"
      elif [ "$health" = unhealthy ]; then fail "$svc is running but unhealthy" "deploy/prod/compose.sh logs --tail 50 $svc"
      else ok "$svc ${health:-running}"; fi
    done < <(python3 -c '
import json, sys
raw = sys.stdin.read().strip()
rows = json.loads(raw) if raw.startswith("[") else [json.loads(l) for l in raw.splitlines() if l.strip()]
for r in rows:
    print("\t".join([r.get("Service", ""), r.get("State", ""), r.get("Health", "")]))' <<<"$ps_json")
    # shellcheck disable=SC2046 # one container id per word
    oom="$("$DOCKER" inspect -f '{{.Name}} {{.State.OOMKilled}} {{.RestartCount}}' $("$COMPOSE" ps -q 2>/dev/null) 2>/dev/null \
      | awk '$2 == "true" || $3 > 3 {print substr($1, 2) " (out of memory: " $2 ", restarts: " $3 ")"}')"
    [ -z "$oom" ] || while IFS= read -r l; do
      fail "$l" "the container hit its memory limit or keeps crashing: deploy/prod/compose.sh logs it; if memory, raise its limit in .env (deploy.md §4) or move to the large profile"
    done <<<"$oom"
  fi
fi

# ───────────────────────── DNS ─────────────────────────
if section dns; then
  head_ "DNS (as $resolver answers it)"
  if [ "$rehearsal" = 1 ] || [[ "$domain" == *.test ]]; then warn "a rehearsal on $domain: no public DNS to check"
  else
    mail_opt=(); [ "$own_mail" = 1 ] || mail_opt=(--no-mail)
    from=(); [ "$own_mail" = 1 ] && from=(--from-container)
    if out="$("$here/dns.sh" --env-file "$env_file" --ipv4 "$ipv4" --resolver "$resolver" --check "${mail_opt[@]}" "${from[@]}" 2>&1)"; then
      ok "every DNS record is in place ($(tail -n 1 <<<"$out"))"
    else
      while IFS= read -r l; do
        case "$l" in
          MISS*) fails=$((fails + 1)); printf 'FAIL  %s\n' "${l#MISS  }" ;;
          WARN*) warns=$((warns + 1)); printf '%s\n' "$l" ;;
          "      fix:"*) printf '%s\n' "$l" ;;
        esac
      done <<<"$out"
    fi
    [ "$own_mail" = 1 ] || warn "mail records not checked: Owletly's own mail server is not set up" "deploy/prod/setup.sh mail (or keep the relay)"
  fi
fi

# ───────────────────────── certificates ─────────────────────────
if section tls; then
  head_ "certificates (Caddy, port 443 on this server)"
  for e in "${elsewhere[@]}"; do printf 'skip  %s: served by another host, its certificate is that host'"'"'s\n' "$e"; done
  targets=()
  for h in "${hosts[@]}" $([ "$own_mail" = 1 ] && echo mail.); do targets+=("$h$domain|127.0.0.1"); done
  for r in "${remote[@]}"; do targets+=("$r"); done
  for r in "${targets[@]}"; do
    name="${r%%|*}" at="${r#*|}"
    cert="$(echo | "$OPENSSL" s_client -connect "$at:443" -servername "$name" 2>/dev/null | "$OPENSSL" x509 -noout -issuer -enddate 2>/dev/null)"
    if [ -z "$cert" ] && [ "$at" != 127.0.0.1 ]; then
      fail "$name: no certificate at $at (another host, OWLETLY_DNS_*)" "that host gets it once $name points at it; a CDN whose CA is not in OWLETLY_CAA_ISSUERS cannot (deploy/prod/dns.sh)"
      continue
    elif [ -z "$cert" ]; then
      fail "$name: no certificate" "Caddy gets it once the A record of $name points here and ports 80 and 443 are open (deploy/prod/compose.sh logs caddy | grep $name)"
      continue
    fi
    issuer="$(sed -n 's/^issuer=//p' <<<"$cert")"
    end="$(sed -n 's/^notAfter=//p' <<<"$cert")"
    days=$(( ($(date -d "$end" +%s 2>/dev/null || echo 0) - $(date +%s)) / 86400 ))
    if [ "$rehearsal" = 0 ] && [[ "$issuer" == *"Caddy Local Authority"* ]]; then
      fail "$name: a self-made certificate ($issuer)" "Let's Encrypt has not issued it yet: check its DNS record and that OWLETLY_CADDY_GLOBAL is empty in .env"
    elif [ "$rehearsal" = 1 ]; then
      # Caddy's own CA issues 12-hour certificates and renews them by itself: only an expired one is wrong
      if echo | "$OPENSSL" s_client -connect "$at:443" -servername "$name" 2>/dev/null | "$OPENSSL" x509 -noout -checkend 0 >/dev/null 2>&1; then
        ok "$name: valid (Caddy's own CA, a rehearsal: renewed every few hours)"
      else fail "$name: the rehearsal certificate has expired" "deploy/prod/compose.sh logs caddy"; fi
    elif [ "$days" -lt 14 ]; then
      fail "$name: expires in $days days" "Caddy renews 30 days ahead: it is failing (deploy/prod/compose.sh logs caddy); check the DNS record and port 80"
    else ok "$name: valid $days more days (${issuer##*CN = })"; fi
  done
fi

# ───────────────────────── mail ─────────────────────────
if section mail; then
  head_ "email"
  if [ -z "$smtp_url" ]; then
    warn "no email: invitations and one-time passwords are shown to operators instead of mailed" "deploy/prod/setup.sh mail"
  elif [ "$own_mail" = 0 ]; then
    ok "email through a relay ($(sed -E 's#^smtp://[^@]*@([^?]*).*#\1#' <<<"$smtp_url"))"
  else
    if [ -n "$("$COMPOSE" ps -q mail 2>/dev/null)" ]; then ok "the mail server runs"
    else fail "the mail server is not running" "deploy/prod/compose.sh --profile mail up -d mail"; fi
    if timeout 6 bash -c '</dev/tcp/gmail-smtp-in.l.google.com/25' 2>/dev/null; then ok "outbound port 25 is open"
    else fail "outbound port 25 is blocked: no mail reaches anyone" "ask the VPS provider to open port 25 (email-and-sms.md §2), or use a relay"; fi
    [ -f "$env_file.mail" ] && warn "$env_file.mail still holds the team mailboxes' first passwords" "move them to the password manager, then delete the file"
  fi
fi

# ───────────────────────── ports ─────────────────────────
if section ports; then
  head_ "ports"
  listening="$("$SS" -Hltun 2>/dev/null | awk '{print $1 " " $5}')"
  for p in 80 443; do
    if grep -qE "tcp .*:$p$" <<<"$listening"; then ok "port $p is listening (Caddy)"
    else fail "nothing listens on port $p" "deploy/prod/compose.sh up -d caddy"; fi
  done
  if command -v "${UFW%% *}" >/dev/null 2>&1 && ufw_out="$($UFW status 2>/dev/null)"; then
    if grep -q 'Status: active' <<<"$ufw_out"; then
      ok "the firewall (ufw) is on"
      for p in 80/tcp 443/tcp; do grep -qE "^$p +ALLOW" <<<"$ufw_out" || fail "the firewall does not allow $p" "sudo ufw allow $p"; done
      if [ "$own_mail" = 1 ]; then for p in 25 465 587 993; do grep -qE "^$p/tcp +ALLOW" <<<"$ufw_out" || fail "the firewall does not allow mail port $p" "sudo deploy/prod/provision.sh … --mail (or sudo ufw allow $p/tcp)"; done; fi
      extra="$(grep -E 'ALLOW' <<<"$ufw_out" | awk '{print $1}' | grep -vxE '22(/tcp)?|80/tcp|443/tcp|443/udp|25/tcp|465/tcp|587/tcp|993/tcp|51820/udp' | sort -u | tr '\n' ' ')"
      [ -z "$extra" ] || warn "the firewall also allows: $extra" "remove what Owletly does not need: sudo ufw delete allow <port>"
    else fail "the firewall (ufw) is off" "sudo ufw --force enable (provision.sh sets it up)"; fi
  else warn "cannot read the firewall (run as root to check ufw)"; fi
  if [ -n "$(get OWLETLY_SMS_ANDROID_URL)" ]; then
    if grep -qE "udp .*:51820$" <<<"$listening"; then ok "UDP 51820 open for the SMS phone's tunnel"
    else fail "the SMS tunnel does not listen on UDP 51820" "deploy/prod/compose.sh --profile sms up -d sms-gateway"; fi
  fi
fi

# ───────────────────────── memory ─────────────────────────
if section memory; then
  head_ "memory ($profile profile)"
  total_kb="$(awk '/^MemTotal:/ {print $2}' "$MEMINFO")"
  avail_kb="$(awk '/^MemAvailable:/ {print $2}' "$MEMINFO")"
  swap_kb="$(awk '/^SwapTotal:/ {print $2}' "$MEMINFO")"
  total_gb=$(( (total_kb + 524288) / 1048576 ))
  pct=$(( avail_kb * 100 / (total_kb > 0 ? total_kb : 1) ))
  case "$profile" in
    small) need=7000000 ;;
    large) need=22000000 ;;
    *) need=0 ;;
  esac
  if [ "$total_kb" -lt "$need" ]; then
    if [ "$profile" = large ]; then
      fail "${total_gb} GB of memory, less than the $profile profile needs" "resize the VPS to 24 GB (deploy.md §4.2), or: deploy/prod/setup.sh profile small"
    else # the small profile is the minimum: only a bigger server helps
      fail "${total_gb} GB of memory, less than the $profile profile needs" "resize the VPS to at least 8 GB (deploy.md §4; OVHcloud: VPS → Upgrade): the small profile is the minimum"
    fi
  else ok "${total_gb} GB of memory for the $profile profile"; fi
  if [ "$pct" -lt 10 ]; then fail "only $pct% of memory is available" "find the biggest container (docker stats); a local model is the usual one (OWLETLY_AI_PROFILE); or move to the large profile (deploy.md §4.2)"
  elif [ "$pct" -lt 25 ]; then warn "$pct% of memory is available" "keep an eye on it (Grafana, Owletly · Host); the large profile is the upgrade path (deploy.md §4.2)"
  else ok "$pct% of memory is available"; fi
  if [ "${swap_kb:-0}" -gt 0 ]; then ok "swap is on ($((swap_kb / 1024)) MB)"; else warn "no swap" "sudo deploy/prod/provision.sh … (it adds a 2 GB swap file)"; fi
  if ids="$("$COMPOSE" ps -q 2>/dev/null)" && [ -n "$ids" ]; then
    # shellcheck disable=SC2086 # one id per word
    near="$("$DOCKER" stats --no-stream --format '{{.Name}} {{.MemPerc}}' $ids 2>/dev/null | awk '{p=$2; sub(/%/, "", p); if (p + 0 >= 90) print $1 " at " $2 " of its limit"}')"
    if [ -z "$near" ]; then ok "every container is below 90% of its memory limit"
    else while IFS= read -r l; do
      warn "$l" "raise its limit in .env (the OWLETLY_*_MEM of deploy/prod/profiles/$profile.env) or use the large profile"
    done <<<"$near"; fi
  fi
fi

# ───────────────────────── disk ─────────────────────────
if section disk; then
  head_ "disk"
  read -r size avail <<<"$("$DF" -Pk / 2>/dev/null | awk 'NR == 2 {print $2, $4}')"
  if [ -n "${size:-}" ]; then
    free_pct=$(( avail * 100 / size )); free_gb=$(( avail / 1048576 ))
    if [ "$free_pct" -lt 10 ]; then fail "only $free_pct% ($free_gb GB) of the disk is free: Postgres stops when it is full" "docker system prune (old images), shorter OWLETLY_LOGS_RETENTION, or a bigger disk"
    elif [ "$free_pct" -lt 20 ]; then warn "$free_pct% ($free_gb GB) of the disk is free" "docker image prune -a --filter until=720h removes old release images"
    else ok "$free_pct% ($free_gb GB) of the disk is free"; fi
  fi
fi

# ───────────────────────── backups ─────────────────────────
if section backups; then
  head_ "backups"
  q() { # PromQL → the newest value of the series in the last 15 days, or nothing
    "$COMPOSE" exec -T victoriametrics wget -qO- "http://127.0.0.1:8428/vm/api/v1/query?query=$(python3 -c 'import sys, urllib.parse; print(urllib.parse.quote(sys.argv[1]))' "last_over_time($1[15d])")" 2>/dev/null \
      | python3 -c 'import json, sys
try:
    r = json.load(sys.stdin)["data"]["result"]
    print(int(float(r[0]["value"][1])) if r else "")
except Exception:
    print("")'
  }
  now="$(date +%s)"
  age() { [ -n "$1" ] && echo $(( (now - $1) / 3600 )) || echo ""; }
  last="$(q owletly_backup_last_success_timestamp_seconds)"; h="$(age "$last")"
  if [ -z "$h" ]; then fail "no successful backup recorded" "deploy/prod/compose.sh run --rm backup backup (it runs nightly at 02:30 Dhaka by itself; backups.md)"
  elif [ "$h" -gt 26 ]; then fail "the last backup is $h hours old" "deploy/prod/compose.sh logs backup; run one now: deploy/prod/compose.sh run --rm backup backup"
  else ok "last backup $h hours ago"; fi
  if [ -z "$(get OWLETLY_BACKUP_REMOTE_REPO)" ]; then warn "no off-site copy: losing this server loses every backup" "deploy/prod/setup.sh offsite (Backblaze B2, first 10 GB free)"
  else
    last="$(q owletly_backup_remote_last_success_timestamp_seconds)"; h="$(age "$last")"
    if [ -z "$h" ] || [ "$h" -gt 26 ]; then fail "the off-site copy is ${h:-never} hours old" "deploy/prod/compose.sh logs backup (bucket, key and endpoint in .env: setup.sh offsite)"
    else ok "off-site copy $h hours ago"; fi
  fi
  last="$(q owletly_restore_test_last_success_timestamp_seconds)"; h="$(age "$last")"
  if [ -z "$h" ] || [ "$h" -gt 192 ]; then warn "no restore test in the last 8 days" "deploy/prod/compose.sh run --rm restore-test (weekly by itself; one before the friendly shops join, A-23)"
  else ok "restore test passed $((h / 24)) days ago"; fi
fi

# ───────────────────────── the outside view ─────────────────────────
if section watch; then
  head_ "outside view (ADR-0026 §2)"
  if [ -z "$(get OWLETLY_HEARTBEAT_URL)" ]; then
    warn "no outside heartbeat: if this server dies, nobody is told" "deploy/prod/setup.sh watch (Healthchecks.io, free)"
  else
    recent="$("$COMPOSE" logs --since 3m heartbeat 2>/dev/null | grep -E 'no ping|did not answer' | tail -n 1)"
    if [ -n "$recent" ]; then fail "the heartbeat is not pinging: ${recent#*| }" "the message says which check fails; deploy/prod/compose.sh logs heartbeat"
    else ok "the heartbeat pings the outside service every minute"; fi
  fi
  if [ -z "$(get OWLETLY_ALERT_TELEGRAM_CHAT_ID)$(get OWLETLY_ALERT_EMAIL_TO)" ]; then
    warn "no alert channel: alerts are only visible at https://mon.$domain/alertmanager/" "set OWLETLY_ALERT_TELEGRAM_* or OWLETLY_ALERT_EMAIL_TO in .env, then deploy/prod/compose.sh up -d alertmanager"
  else ok "alerts go to $( [ -n "$(get OWLETLY_ALERT_TELEGRAM_CHAT_ID)" ] && printf 'Telegram ')$( [ -n "$(get OWLETLY_ALERT_EMAIL_TO)" ] && printf 'email')"; fi
fi

# ───────────────────────── SMS ─────────────────────────
if section sms; then
  head_ "SMS"
  if [ -n "$(get OWLETLY_SMS_ANDROID_URL)" ]; then
    warn "the Android phone route is ON: alpha only (D-1126), graduation refuses while it is configured" "before graduation: deploy/prod/setup.sh sms-phone --remove"
  elif [ -n "$(get OWLETLY_SMS_SSLWIRELESS_API_TOKEN)$(get OWLETLY_SMS_ALPHASMS_API_KEY)$(get OWLETLY_SMS_TWILIO_ACCOUNT_SID)" ]; then ok "a licensed SMS route is configured"
  else ok "SMS go to the simulator (nothing leaves the server; owners get email)"; fi
fi

printf '\n%s ok, %s warnings, %s problems\n' "$oks" "$warns" "$fails"
[ "$fails" = 0 ]
