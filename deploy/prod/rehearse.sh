#!/usr/bin/env bash
# Rehearses the production stack on a workstation (kb/runbooks/deploy.md §7), next to a running dev stack and without
# touching it: its own compose project (owletly-rehearsal), its own volumes, Caddy on 127.0.0.1:18080/18443 only,
# the domain owletly.test (a reserved test name; owletly-core refuses *.localhost in prod) and Caddy's own CA instead of
# Let's Encrypt. Every image is built locally (one at a time), with the same Dockerfiles as CI.
#
#   deploy/prod/rehearse.sh up       secrets, build, start, wait until healthy
#   deploy/prod/rehearse.sh check    gate accounts, smoke test (signed in), a backup, the restore test, memory per service
#   deploy/prod/rehearse.sh walk     the alpha walk (walk.sh): first operator, tester workspace, demo shop, access list,
#                                    an order end to end, feedback, email and SMS, monitoring and an alert, backup
#   deploy/prod/rehearse.sh e2e      the E2E suite against this disposable copy (an operator with two-step login, the
#                                    demo shop and its people made the production way; E2E_RUN=<regex> picks scenarios)
#   deploy/prod/rehearse.sh down     stop and delete everything the rehearsal made (containers, volumes, files)
#   deploy/prod/rehearse.sh all      up, check, walk, e2e, down
#   deploy/prod/rehearse.sh staging up|lab|status|cli …|down|destroy
#                                    the staging set (staging.sh, deploy.md §7.3) as a workstation copy: LIVE mode, api
#                                    + worker, local images, staging.owletly.test on 127.0.0.1:28080/28443 — its own
#                                    project (owletly-staging), env file (deploy/prod/staging/) and ports, next to this
#                                    simulator rehearsal; `down` here never touches it
#
# The mail and SMS slots are merged as on a server (their profiles stay off), plus rehearse.compose.yml: a mail catcher
# that receives what owletly-core and Alertmanager send (http://127.0.0.1:18025) and owletly-core on 127.0.0.1:18081
# for the E2E suite. OWLETLY_REHEARSAL_DIR (default deploy/prod/rehearsal, git-ignored) holds the env file, backups and
# the report.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
dir="${OWLETLY_REHEARSAL_DIR:-$here/rehearsal}"
export OWLETLY_ENV_FILE="$dir/.env"
export OWLETLY_COMPOSE_PROJECT=owletly-rehearsal
export OWLETLY_COMPOSE_EXTRA=rehearse.compose.yml
compose="$here/compose.sh"
core_port=18081
mail_api="http://127.0.0.1:18025/api/v1"
gate_users="$here/gate/accounts/users.yml"
report="$dir/report.txt"
# the gate accounts the rehearsal makes (check, walk); down removes them again
gate_accounts=(rehearsal-admin rehearsal-tester rehearsal-ops rehearsal-shop)

log() { printf '\n== rehearse: %s\n' "$*"; }
get() { grep -E "^$1=" "$OWLETLY_ENV_FILE" | tail -n 1 | cut -d= -f2-; }
set_kv() { # key value
  local tmp
  tmp="$(mktemp "$dir/.env.XXXXXX")"; chmod 600 "$tmp"
  grep -vE "^$1=" "$OWLETLY_ENV_FILE" >"$tmp" || true
  printf '%s=%s\n' "$1" "$2" >>"$tmp"
  mv "$tmp" "$OWLETLY_ENV_FILE"
}

up() {
  mkdir -p "$dir/backups"
  chmod 700 "$dir"
  [ -f "$OWLETLY_ENV_FILE" ] || "$here/gen-secrets.sh" --env-file "$OWLETLY_ENV_FILE" --domain owletly.test --origin-port :18443 \
    --image-prefix owletly-rehearsal >/dev/null
  set_kv OWLETLY_VERSION rehearsal
  set_kv OWLETLY_HTTP_BIND 127.0.0.1:18080
  set_kv OWLETLY_HTTPS_BIND 127.0.0.1:18443
  set_kv OWLETLY_CADDY_GLOBAL local_certs
  set_kv OWLETLY_PROBE_MODULE https_2xx_insecure
  set_kv OWLETLY_BACKUP_DIR "$dir/backups"
  set_kv OWLETLY_SERVER_NAME rehearsal
  set_kv OWLETLY_NETWORK owletly-rehearsal
  # a workstation shares its memory with the dev stack: a smaller database
  set_kv OWLETLY_PG_SHARED_BUFFERS 256MB
  set_kv OWLETLY_PG_EFFECTIVE_CACHE_SIZE 1GB
  set_kv OWLETLY_PG_MEM 1g
  # owletly-core mails exactly as on a server (SMTP submission, STARTTLS, the certificate checked against Caddy's
  # local CA) to mail.owletly.test, which is the rehearsal's mail catcher (rehearse.compose.yml)
  set_kv OWLETLY_SMTP_URL 'smtp://no-reply%40owletly.test@mail.owletly.test:1025?tls=starttls&ca_file=/srv/caddy-ca/root.crt'
  # the catcher is no mail server (no 465, 587 or 993): no mail slot probes (scrape.yml probe-slots)
  set_kv OWLETLY_MONITOR_MAIL ''
  grep -q '^OWLETLY_SMTP_PASSWORD=.' "$OWLETLY_ENV_FILE" || set_kv OWLETLY_SMTP_PASSWORD "$(openssl rand -hex 16)"
  # Alertmanager mails the on-duty person the same way (the mail slot's address mail.<domain>, STARTTLS, a login)
  set_kv OWLETLY_ALERT_EMAIL_TO alerts@owletly.test
  set_kv OWLETLY_ALERT_SMTP_SMARTHOST mail.owletly.test:1025
  set_kv OWLETLY_ALERT_SMTP_FROM 'Owletly alerts <alerts@owletly.test>'
  set_kv OWLETLY_ALERT_SMTP_USERNAME alerts@owletly.test
  grep -q '^OWLETLY_ALERT_SMTP_PASSWORD=.' "$OWLETLY_ENV_FILE" || set_kv OWLETLY_ALERT_SMTP_PASSWORD "$(openssl rand -hex 16)"
  set_kv OWLETLY_ALERT_SMTP_CA_FILE /srv/caddy-ca/root.crt
  "$here/gen-secrets.sh" --env-file "$OWLETLY_ENV_FILE" --check
  # the gate's accounts file of a rehearsal must not be a server's: keep any existing one aside
  if [ -f "$gate_users" ] && [ ! -f "$dir/users.yml.server" ] && grep -q '^  [a-z]' "$gate_users"; then
    mv "$gate_users" "$dir/users.yml.server"
  fi
  log "building images one at a time (core, brain, web, backup)"
  for s in core-api brain caddy backup; do "$compose" build "$s"; done
  log "starting the stack"
  "$compose" up -d --no-build --wait --wait-timeout 300
  "$compose" ps --format 'table {{.Service}}\t{{.Status}}'
}

check() {
  : >"$report"
  local cacert="$dir/caddy-root.crt" admin_pw uri secret ids
  "$compose" exec -T caddy cat /data/caddy/pki/authorities/local/root.crt >"$cacert"
  log "gate accounts: one admin (TOTP enrolled without mail) and one tester"
  OWLETLY_GATE_USERS="$gate_users" "$here/gate/user.sh" remove rehearsal-admin >/dev/null 2>&1 || true
  OWLETLY_GATE_USERS="$gate_users" "$here/gate/user.sh" remove rehearsal-tester >/dev/null 2>&1 || true
  admin_pw="$(OWLETLY_GATE_USERS="$gate_users" "$here/gate/user.sh" add rehearsal-admin admin@owletly.test admins "Rehearsal admin" | sed -n 's/.*: //p' | tail -n 1)"
  OWLETLY_GATE_USERS="$gate_users" "$here/gate/user.sh" add rehearsal-tester tester@owletly.test testers >/dev/null
  sleep 3 # the gate reloads users.yml on change
  uri="$(OWLETLY_GATE_USERS="$gate_users" "$here/gate/user.sh" totp rehearsal-admin --force)"
  secret="$(printf '%s' "$uri" | sed -n 's/.*[?&]secret=\([A-Z2-7]*\).*/\1/p')"
  [ -n "$secret" ] || { echo "rehearse: no TOTP secret from the gate" >&2; exit 1; }

  log "smoke test through Caddy (owletly.test via 127.0.0.1:18443, Caddy's local CA)"
  OWLETLY_SMOKE_CACERT="$cacert" OWLETLY_SMOKE_GATE_USER=rehearsal-admin OWLETLY_SMOKE_GATE_PASSWORD="$admin_pw" \
    OWLETLY_SMOKE_GATE_TOTP_SECRET="$secret" "$here/smoke.sh" | tee -a "$report"

  log "core: role check and readiness"
  "$compose" logs core-api 2>/dev/null | grep -o '"msg":"database role check passed"[^}]*' | head -n 1 | tee -a "$report"
  "$compose" exec -T core-api wget -qO- http://127.0.0.1:8080/readyz | tee -a "$report"; echo
  "$compose" run --rm -T cli outbox status | tail -n 5 | tee -a "$report"

  log "backup now, then the restore test in a throwaway container"
  "$compose" run --rm -T backup backup 2>&1 | tail -n 4 | tee -a "$report"
  "$compose" run --rm -T restore-test 2>&1 | tail -n 12 | tee -a "$report"

  log "memory per service (docker stats, idle stack)"
  mapfile -t ids < <("$compose" ps -q)
  docker stats --no-stream --format '{{.Name}}\t{{.MemUsage}}' "${ids[@]}" \
    | sed "s/^$OWLETLY_COMPOSE_PROJECT-//" | sort | tee -a "$report"
  echo "report: $report"
}

walk() {
  [ -f "$dir/caddy-root.crt" ] || "$compose" exec -T caddy cat /data/caddy/pki/authorities/local/root.crt >"$dir/caddy-root.crt"
  log "the alpha walk (walk.sh): first operator, tester, demo shop, an order end to end, feedback, mail, SMS, alert"
  "$here/walk.sh" 2>&1 | tee "$dir/walk.txt"
}

# mailed_password <email> <subject part>: the one-time password owletly-core emailed (the mail catcher)
mailed_password() {
  local q id i
  q="$(jq -rn --arg q "to:$1" '$q|@uri')"
  for ((i = 0; i < 45; i++)); do
    id="$(curl -fsS -m 5 "$mail_api/search?query=$q" | jq -r --arg s "$2" '[.messages[]? | select(.Subject | contains($s))][0].ID // empty')"
    [ -n "$id" ] && break
    sleep 1
  done
  [ -n "$id" ] || return 1
  curl -fsS -m 5 "$mail_api/message/$id" | jq -r .Text |
    sed -n 's/^\(One-time password\|এককালীন পাসওয়ার্ড\): *\([^ ]*\).*/\2/p' | head -n 1 | tr -d '\r'
}
# own_password <api> <email> <one-time password>: signs in once and chooses a new password (as the console makes a
# person do), printing it
own_password() {
  local token pw
  token="$(curl -fsS "$1/public/v1/identity/auth/login" -H 'Content-Type: application/json' \
    -d "$(jq -n --arg e "$2" --arg p "$3" '{email:$e,password:$p}')" | jq -r .access_token)"
  pw="E2e-$(openssl rand -hex 12)"
  curl -fsS "$1/v1/identity/auth/change-password" -H "Authorization: Bearer $token" -H 'Content-Type: application/json' \
    -d "$(jq -n --arg c "$3" --arg n "$pw" '{current_password:$c,new_password:$n}')" >/dev/null
  printf '%s' "$pw"
}
# a one-time password from the CLI's output, or from the invitation it says was emailed
cli_password() { # output email subject-part
  local p
  p="$(printf '%s\n' "$1" | grep -F "$2" -A 1 | grep -o 'one-time password[^:]*: *[^ ;]*' | sed 's/.*: *//' | head -n 1)"
  [ -n "$p" ] && { printf '%s' "$p"; return; }
  mailed_password "$2" "$3"
}

# e2e runs the E2E suite (services/core/e2e) against this copy of the production stack. The copy has no dev seed: an
# operator is made with `owletly admin create` and enrols two-step login through the API (the suite answers its TOTP
# challenges), the demo shop is loaded with `owletly alpha demo-shop` (simulator mode only) with the suite's owner and
# accountant as members; their one-time passwords arrive by email (the mail catcher), as on the alpha. The suite reads
# GET /ops/v1/system first and refuses any OWLETLY_ENV=prod stack that is not disposable (simulator mode on a reserved
# test domain): it can never run against the alpha on owletly.com.
e2e() {
  local api="http://127.0.0.1:$core_port" logins="$dir/e2e-logins.env" otp pw out token secret code owner_pw acct_pw hook
  curl -fsS -m 5 "$api/readyz" >/dev/null || { echo "rehearse: owletly-core is not up on $api (rehearse.sh up)" >&2; exit 1; }
  if [ ! -f "$logins" ]; then
    log "e2e: an operator with two-step login, and the demo shop with the suite's owner and accountant"
    out="$("$compose" run --rm -T cli admin create --email e2e-ops@owletly.test --name "E2E operator")"
    otp="$(cli_password "$out" e2e-ops@owletly.test "Your Owletly operator account")" ||
      { echo "rehearse: no one-time password for e2e-ops (CLI or mail catcher)" >&2; exit 1; }
    pw="$(own_password "$api" e2e-ops@owletly.test "$otp")"
    token="$(curl -fsS "$api/public/v1/identity/auth/login" -H 'Content-Type: application/json' \
      -d "$(jq -n --arg e e2e-ops@owletly.test --arg p "$pw" '{email:$e,password:$p}')" | jq -r .access_token)"
    secret="$(curl -fsS "$api/v1/identity/mfa/totp/setup" -H "Authorization: Bearer $token" -H 'Content-Type: application/json' \
      -d "$(jq -n --arg p "$pw" '{password:$p}')" | jq -r .secret)"
    code="$(python3 -c 'import base64,hashlib,hmac,struct,sys,time
k=base64.b32decode(sys.argv[1]+"="*(-len(sys.argv[1])%8));h=hmac.new(k,struct.pack(">Q",int(time.time())//30),hashlib.sha1).digest();o=h[-1]&15
print("%06d"%((struct.unpack(">I",h[o:o+4])[0]&0x7FFFFFFF)%1000000))' "$secret")"
    curl -fsS "$api/v1/identity/mfa/totp/enable" -H "Authorization: Bearer $token" -H 'Content-Type: application/json' \
      -d "{\"code\":\"$code\"}" >/dev/null
    out="$("$compose" run --rm -T cli alpha demo-shop --member "e2e-owner@owletly.test:E2E Owner:owner" \
      --member "e2e-accounts@owletly.test:E2E Accountant:accountant")"
    otp="$(cli_password "$out" e2e-owner@owletly.test "Dhaka Threads")" || { echo "rehearse: no password for e2e-owner" >&2; exit 1; }
    owner_pw="$(own_password "$api" e2e-owner@owletly.test "$otp")"
    otp="$(cli_password "$out" e2e-accounts@owletly.test "Dhaka Threads")" || { echo "rehearse: no password for e2e-accounts" >&2; exit 1; }
    acct_pw="$(own_password "$api" e2e-accounts@owletly.test "$otp")"
    (
      umask 077
      {
        echo "OWLETLY_E2E_OPS_EMAIL=e2e-ops@owletly.test"
        echo "OWLETLY_E2E_OPS_PASSWORD=$pw"
        echo "OWLETLY_E2E_OPS_TOTP_SECRET=$secret"
        echo "OWLETLY_E2E_OWNER_EMAIL=e2e-owner@owletly.test"
        echo "OWLETLY_E2E_OWNER_PASSWORD=$owner_pw"
        echo "OWLETLY_E2E_ACCOUNTANT_EMAIL=e2e-accounts@owletly.test"
        echo "OWLETLY_E2E_ACCOUNTANT_PASSWORD=$acct_pw"
      } >"$logins"
    )
  fi
  log "e2e: the suite against $api (a disposable copy of the production stack)"
  hook="$(get OWLETLY_LINK_SECRET)"
  (
    set -a
    # shellcheck source=/dev/null
    . "$logins"
    set +a
    export OWLETLY_E2E_BASE_URL="$api" OWLETLY_E2E_WEBHOOK_SECRET="$hook"
    cd "$here/../../services/core" && go test -count=1 -timeout 45m -v -run "${E2E_RUN:-.}" ./e2e/
  )
}

down() {
  log "removing the rehearsal (containers, volumes, images' containers, files)"
  [ -f "$OWLETLY_ENV_FILE" ] && "$compose" --profile tools --profile mail --profile sms down -v --remove-orphans || true
  for a in "${gate_accounts[@]}"; do OWLETLY_GATE_USERS="$gate_users" "$here/gate/user.sh" remove "$a" >/dev/null 2>&1 || true; done
  if [ -f "$dir/users.yml.server" ]; then mv "$dir/users.yml.server" "$gate_users"; fi
  # root-owned files the backup container wrote
  [ -d "$dir/backups" ] && docker run --rm -v "$dir:/r" alpine:3.24 rm -rf /r/backups
  rm -rf "$dir"
}

case "${1:-}" in
  up) up ;;
  check) check ;;
  walk) walk ;;
  e2e) e2e ;;
  down) down ;;
  all) up; check; walk; e2e; down ;;
  staging)
    # the workstation flavour of deploy/prod/staging.sh: the production compose in LIVE mode (the database is born in
    # the live epoch, ADR-0026) with images built here, on a reserved test domain and loopback ports that do not
    # collide with this rehearsal's; staging.sh sets its own env file, project and compose extras
    shift
    export OWLETLY_STAGING_DOMAIN="${OWLETLY_STAGING_DOMAIN:-staging.owletly.test}"
    export OWLETLY_STAGING_ORIGIN_PORT="${OWLETLY_STAGING_ORIGIN_PORT:-:28443}"
    export OWLETLY_STAGING_IMAGES="${OWLETLY_STAGING_IMAGES:-local}"
    exec "$here/staging.sh" "$@" ;;
  *) sed -n '2,24p' "$0"; exit 2 ;;
esac
