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
#   deploy/prod/rehearse.sh graduate the graduation to live (go-live checklist §10 steps 3-10, ADR-0026 §1) on this
#                                    disposable copy, with every provider gate off: the inventory, the final backup,
#                                    the tester gate accounts revoked, the data plane dropped, every secret rotated,
#                                    live mode with api + worker and the console gate off, the fresh data plane with
#                                    a new operator; then the assertions of step 10 (graduate.txt; kb/runbooks/deploy.md §9)
#   deploy/prod/rehearse.sh gameday  the on-call game day (monitoring/gameday.sh, on-call.md §6): an acknowledged
#                                    critical alert that escalates to nobody, an unacknowledged one that reaches the
#                                    backup and the sponsor, the status page, recovery — timings in gameday.txt
#   deploy/prod/rehearse.sh split [on|off]
#                                    the front end and the back end apart on this one host (ADR-0034, deploy.md §1.10):
#                                    the site, the console and the checkout set to `web`, so this rehearsal's Caddy keeps
#                                    their names, the gate and the API routes and forwards the rest to the web stack
#                                    (deploy/web/stack, its local layout: a second compose project, owletly-rehearsal-web,
#                                    the same owletly-web image, its apps pointed at the API by configure.mjs); then the
#                                    smoke test through Caddy. `split off` puts them back on this edge and removes the
#                                    web stack. The web stack on ANOTHER server is the same files with its remote layout
#                                    (deploy/web/stack/web.sh deploy <tag>; deploy.md §1.10 lists the steps)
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
# the report. OWLETLY_REHEARSAL_BUILD_NETWORK=host builds the images on the host's network (a workstation whose docker
# build network has no route out).
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
dir="${OWLETLY_REHEARSAL_DIR:-$here/rehearsal}"
export OWLETLY_ENV_FILE="$dir/.env"
export OWLETLY_COMPOSE_PROJECT=owletly-rehearsal
export OWLETLY_COMPOSE_EXTRA=rehearse.compose.yml
# OWLETLY_REHEARSAL_BUILD_NETWORK=host: the four images' build steps run on the host's network. For a workstation whose
# docker build network cannot reach the module proxies (an IPv6 route without connectivity: `go mod download`, xcaddy
# and npm all failed with "network is unreachable" on 2026-12-23). Only the builds change, through an override file
# in the rehearsal directory; a server never builds (deploy.sh pulls signed images), so this never applies there.
if [ -n "${OWLETLY_REHEARSAL_BUILD_NETWORK:-}" ]; then
  mkdir -p "$dir"
  { echo "services:"; for s in caddy core-api brain backup; do echo "  $s: { build: { network: $OWLETLY_REHEARSAL_BUILD_NETWORK } }"; done; } >"$dir/build-network.compose.yml"
  export OWLETLY_COMPOSE_EXTRA="$OWLETLY_COMPOSE_EXTRA:$dir/build-network.compose.yml"
fi
compose="$here/compose.sh"
core_port=18081
mail_api="http://127.0.0.1:18025/api/v1"
gate_users="$here/gate/accounts/users.yml"
report="$dir/report.txt"
grad_report="$dir/graduate.txt"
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
  # the escalation chain (on-call.md §4) ends in the catcher too: the backup and the founder sponsor as mailboxes
  set_kv OWLETLY_ALERT_BACKUP_EMAIL_TO backup@owletly.test
  set_kv OWLETLY_ALERT_SPONSOR_EMAIL_TO sponsor@owletly.test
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
  # shellcheck disable=SC2016 # expanded in the container: /readyz is on the admin listener when OWLETLY_ADMIN_ADDR is set
  "$compose" exec -T core-api sh -c 'wget -qO- "http://127.0.0.1${OWLETLY_ADMIN_ADDR:-:8080}/readyz"' | tee -a "$report"; echo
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

# enrol_two_step <api> <email> <password>: enrols TOTP for an operator through the API (the suite and the graduation
# answer its challenges) and prints the secret
enrol_two_step() {
  local token secret code
  token="$(curl -fsS "$1/public/v1/identity/auth/login" -H 'Content-Type: application/json' \
    -d "$(jq -n --arg e "$2" --arg p "$3" '{email:$e,password:$p}')" | jq -r .access_token)"
  secret="$(curl -fsS "$1/v1/identity/mfa/totp/setup" -H "Authorization: Bearer $token" -H 'Content-Type: application/json' \
    -d "$(jq -n --arg p "$3" '{password:$p}')" | jq -r .secret)"
  code="$(totp_code "$secret")"
  curl -fsS "$1/v1/identity/mfa/totp/enable" -H "Authorization: Bearer $token" -H 'Content-Type: application/json' \
    -d "{\"code\":\"$code\"}" >/dev/null
  printf '%s' "$secret"
}
totp_code() { # base32 secret → the current RFC 6238 code
  python3 -c 'import base64,hashlib,hmac,struct,sys,time
s=sys.argv[1].upper();k=base64.b32decode(s+"="*(-len(s)%8));h=hmac.new(k,struct.pack(">Q",int(time.time())//30),hashlib.sha1).digest();o=h[-1]&15
print("%06d"%((struct.unpack(">I",h[o:o+4])[0]&0x7FFFFFFF)%1000000))' "$1"
}

# e2e runs the E2E suite (services/core/e2e) against this copy of the production stack. The copy has no dev seed: an
# operator is made with `owletly admin create` and enrols two-step login through the API (the suite answers its TOTP
# challenges), the demo shop is loaded with `owletly alpha demo-shop` (simulator mode only) with the suite's owner and
# accountant as members; their one-time passwords arrive by email (the mail catcher), as on the alpha. The suite reads
# GET /ops/v1/system first and refuses any OWLETLY_ENV=prod stack that is not disposable (simulator mode on a reserved
# test domain): it can never run against the alpha on owletly.com.
e2e() {
  local api="http://127.0.0.1:$core_port" logins="$dir/e2e-logins.env" otp pw out secret owner_pw acct_pw hook
  curl -fsS -m 5 "$api/readyz" >/dev/null || { echo "rehearse: owletly-core is not up on $api (rehearse.sh up)" >&2; exit 1; }
  if [ ! -f "$logins" ]; then
    log "e2e: an operator with two-step login, and the demo shop with the suite's owner and accountant"
    out="$("$compose" run --rm -T cli admin create --email e2e-ops@owletly.test --name "E2E operator")"
    otp="$(cli_password "$out" e2e-ops@owletly.test "Your Owletly operator account")" ||
      { echo "rehearse: no one-time password for e2e-ops (CLI or mail catcher)" >&2; exit 1; }
    pw="$(own_password "$api" e2e-ops@owletly.test "$otp")"
    secret="$(enrol_two_step "$api" e2e-ops@owletly.test "$pw")"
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


# ── the graduation rehearsal (beta E9) ────────────────────────────────────────────────────────────────────────────
# The go-live checklist §10 steps 3-10 on this disposable copy, with every provider gate off (no credential is set, so
# every rail and platform stays closed), the way deploy.md §9 runs them on the server: the inventory, the final backup,
# the tester gate accounts revoked, the data plane dropped, every secret rotated, live mode with owletly-core split
# into api and worker, the console gate off, the fresh data plane deployed (its first migrate writes the live epoch,
# ADR-0026), a new operator with two-step login, then the assertions of steps 9-10: the live gates named by the
# checklist pass, the simulator webhooks turn from 401 to 404, no alpha workspace exists, smoke.sh passes (app.
# ungated, ops. and mon. gated), a backup and a restore test of the new epoch pass, the status page answers.
# graduate.txt is the record (checklist §9); exit 1 if any assertion failed. Not the live procedure itself: that is
# deploy.md §9 on the server, which this rehearses (ADR-0026: "rehearsed once on a disposable copy").
#
# The webhook probes carry the routing header each simulator hook reads (billing: X-Owletly-Simulator naming a
# simulated provider; connect: X-Owletly-Platform naming a platform): with it, simulator mode verifies the signature
# of the empty body and answers 401, live mode answers 404 — the one answer that differs between the epochs. Without
# the header both hooks answer 404 in BOTH modes (an unnamed simulator is "not found" either way), and the TEST
# payment page answers 404 for an unknown token in both too: a 404 to a bare probe proves nothing (review 2026-12-23).
sim_hook_header() { case "$1" in billing) echo 'X-Owletly-Simulator: bkash' ;; connect) echo 'X-Owletly-Platform: shopify' ;; esac; }
grad_failed=0 grad_step="" grad_done=0 grad_t0=""
gok() { printf 'ok    %s\n' "$*" | tee -a "$grad_report"; }
gbad() { printf 'FAIL  %s\n' "$*" | tee -a "$grad_report"; grad_failed=1; }
gnote() { printf 'note  %s\n' "$*" | tee -a "$grad_report"; }
gstep() { grad_step="$*"; log "$*"; }
# a command of a step failing under set -e (a volume compose never made, `up --wait` timing out, the rotation) must
# not leave graduate.txt looking like a record that stopped short: the EXIT trap writes the step, the command and
# the FAILED line; finish_graduate disarms it
grad_abort() { # exit-code command
  [ "$grad_done" = 1 ] && return 0
  gbad "aborted during \"$grad_step\": \`$2\` exited $1"
  finish_graduate
}
# fetch METHOD URL [curl args…]: the status code through Caddy (the public names on the loopback port, Caddy's CA);
# the body in $gbody, the headers in $ghdrs
gbody="" ghdrs=""
fetch() {
  local m="$1" u="$2" code h; shift 2
  local domain port_suffix port R=()
  domain="$(get OWLETLY_DOMAIN)"; port_suffix="$(get OWLETLY_ORIGIN_PORT)"; port="${port_suffix#:}"; port="${port:-443}"
  for h in "" app. ops. pay. api. auth. mon. status.; do R+=(--resolve "${h}${domain}:${port}:127.0.0.1"); done
  code="$(curl -sS -m 20 -o "$gbody" -D "$ghdrs" -w '%{http_code}' "${R[@]}" --cacert "$dir/caddy-root.crt" -X "$m" "$@" "$u" 2>/dev/null)" || code=000
  printf '%s' "${code:-000}"
}
gurl() { printf 'https://%s%s%s' "$1" "$(get OWLETLY_DOMAIN)" "$(get OWLETLY_ORIGIN_PORT)"; }
gheader() { grep -i "^$1:" "$ghdrs" | head -n 1 | cut -d: -f2- | sed 's/^ //; s/\r$//'; }
expect_code() { # what want METHOD URL [curl args…]
  local what="$1" want="$2" code; shift 2
  code="$(fetch "$@")"
  if [ "$code" = "$want" ]; then gok "$what ($code)"; else gbad "$what: answered $code, want $want"; fi
}

graduate() {
  local project="$OWLETLY_COMPOSE_PROJECT" api="http://127.0.0.1:$core_port" out status key jwt_before admin_pw uri secret otp pw h
  gbody="$(mktemp)"; ghdrs="$(mktemp)"
  # the preflight first: a refusal must not overwrite the record of the graduation that already ran
  [ "$(get OWLETLY_INTEGRATIONS_MODE)" = live ] && { echo "rehearse: $OWLETLY_ENV_FILE is already live: graduate runs once per rehearsal (down, up, graduate)" >&2; exit 1; }
  [ -f "$dir/caddy-root.crt" ] || "$compose" exec -T caddy cat /data/caddy/pki/authorities/local/root.crt >"$dir/caddy-root.crt"
  [ "$(fetch GET "$(gurl api.)/healthz")" = 200 ] || { echo "rehearse: the stack is not up (rehearse.sh up)" >&2; exit 1; }
  { echo "graduation rehearsal on $(get OWLETLY_DOMAIN) (project $project), $(date -u +%FT%TZ)"; echo; } >"$grad_report"
  grad_t0="$(date +%s)"
  trap 'grad_abort $? "$BASH_COMMAND"' EXIT

  gstep "§10 step 3: the inventory with the alpha's configuration (status, and the dry run that must refuse)"
  "$compose" run --rm -T cli alpha status 2>&1 | tee -a "$grad_report" | tail -n 3
  out="$("$compose" run --rm -T cli alpha graduate 2>&1)" && gbad "alpha graduate (dry run) did not refuse on the alpha's configuration" || true
  if grep -q 'REFUSED' <<<"$out"; then gok "alpha graduate (dry run) refused on the live gates, as it must in the alpha"; else gbad "the dry run printed no REFUSED: $(tail -n 3 <<<"$out")"; fi
  printf '%s\n' "$out" | grep -E 'alpha workspaces to purge|BLOCKS' >>"$grad_report" || true
  # before: the simulator webhooks, probed with their routing header, verify the (empty) body and answer 401: they are
  # served. A 404 here is a FAIL, not a note — it would mean the probe itself proves nothing and the 404s asserted
  # after graduation would hold in either epoch
  for h in billing connect; do
    out="$(fetch POST "$(gurl pay.)/hooks/$h/simulator" -H "$(sim_hook_header "$h")" -H 'Content-Type: application/json' --data '{}')"
    if [ "$out" = 401 ]; then gok "before graduation $h's simulator webhook is served (401 invalid signature, not 404)"
    else gbad "before graduation $h's simulator webhook answered $out, want 401: the probe would prove nothing in the live epoch"; fi
  done
  out="$(fetch GET "$(gurl api.)/public/v1/payments/sim/graduation-probe")"
  gnote "the TEST payment page answers $out to an unknown token in the alpha, as it will in the live epoch: it is not an epoch assertion (env.live_mode and the webhooks are)"

  gstep "§10 step 4: the final backup of the alpha epoch"
  "$compose" run --rm -T backup backup 2>&1 | tail -n 2 | tee -a "$grad_report"

  gstep "§10 step 5: alpha-only parts: the tester gate accounts revoked (no SMS phone route on a rehearsal)"
  for a in rehearsal-tester rehearsal-shop; do OWLETLY_GATE_USERS="$gate_users" "$here/gate/user.sh" remove "$a" >/dev/null 2>&1 || true; done
  out="$(OWLETLY_GATE_USERS="$gate_users" "$here/gate/user.sh" list 2>&1)"
  if grep -q 'testers' <<<"$out"; then gbad "tester gate accounts remain: $(grep testers <<<"$out" | tr '\n' ' ')"; else gok "gate accounts: admins only"; fi

  gstep "§10 step 6: drop the data plane (down; pg_data, nats_data, sim_state, gate_data removed; mail, Caddy and monitoring stay)"
  "$compose" --profile tools --profile mail --profile sms down --remove-orphans
  docker volume rm "${project}_pg_data" "${project}_nats_data" "${project}_sim_state" "${project}_gate_data" >/dev/null
  for v in pg_data nats_data sim_state gate_data; do
    docker volume inspect "${project}_$v" >/dev/null 2>&1 && gbad "volume ${project}_$v still exists" || true
  done
  if docker volume inspect "${project}_caddy_data" >/dev/null 2>&1; then gok "the data plane is gone; Caddy's certificates and the monitoring history stay"; else gbad "caddy_data was removed too"; fi

  gstep "§10 step 7: new secrets (every one rotated), live mode, api + worker, new backup repositories; step 7a: the console gate off"
  jwt_before="$(get OWLETLY_JWT_SECRET)"
  "$here/gen-secrets.sh" --env-file "$OWLETLY_ENV_FILE" --rotate >/dev/null
  if [ "$(get OWLETLY_JWT_SECRET)" != "$jwt_before" ]; then gok "secrets rotated (the old file kept as .env.rotated-*)"; else gbad "gen-secrets --rotate kept the JWT secret"; fi
  set_kv OWLETLY_INTEGRATIONS_MODE live
  set_kv OWLETLY_ALPHA ''
  set_kv OWLETLY_CORE_API_ROLE api
  set_kv OWLETLY_CORE_WORKER_REPLICAS 1
  # the live epoch's backups go to new repositories with the new RESTIC_PASSWORD; the alpha's stay where they were
  set_kv OWLETLY_BACKUP_DIR "$dir/backups-live"
  mkdir -p "$dir/backups-live"
  set_kv OWLETLY_GATE_CONSOLE off
  if out="$("$here/gen-secrets.sh" --env-file "$OWLETLY_ENV_FILE" --check 2>&1)"; then gok "gen-secrets --check passes the live configuration (local images allowed: a reserved test domain)"
  else gbad "gen-secrets --check refuses the live configuration: $out"; fi
  gnote "step 8 (the live web build): the rehearsal's web image is already a live build (OWLETLY_WEB_META=off); Caddy reads OWLETLY_GATE_CONSOLE at start"

  gstep "§10 step 9: deploy the fresh data plane (roles, migrations with the live epoch), then the first operator with two-step login"
  "$compose" up -d --no-build --wait --wait-timeout 300
  out="$("$compose" run --rm -T cli admin create --email grad-ops@owletly.test --name "Graduation operator" 2>&1)"
  otp="$(cli_password "$out" grad-ops@owletly.test "Your Owletly operator account")" || { gbad "no one-time password for the new operator (CLI or mail catcher): $out"; finish_graduate; return; }
  pw="$(own_password "$api" grad-ops@owletly.test "$otp")"
  secret="$(enrol_two_step "$api" grad-ops@owletly.test "$pw")"
  if [ -n "$secret" ]; then gok "operator grad-ops created, own password, two-step login enrolled"; else gbad "two-step enrolment failed"; fi
  status="$("$compose" run --rm -T cli alpha status --json 2>/dev/null)"
  printf '%s\n' "$status" | jq -r '.gates[] | "  \(if .ok then "ok" elif .blocking then "BLOCKS" else "warn" end)\t\(.key)\t\(.detail // "")"' >>"$grad_report" 2>/dev/null || gbad "alpha status --json did not parse"
  for key in env.prod env.live_mode env.alpha_unset env.operator_mfa db.runtime_role identity.operators_two_step db.epoch platform.not_graduated payments.no_simulated_accounts brain.no_training_backends \
    pilot.policies_all_off_at_graduation pilot.redteam_actions_green pilot.owner_phone_verified_for_money_out shield.network_notice_recorded; do
    if jq -e --arg k "$key" '.gates[] | select(.key == $k) | .ok' <<<"$status" >/dev/null 2>&1; then gok "live gate $key passes"; else gbad "live gate $key does not pass: $(jq -r --arg k "$key" '.gates[] | select(.key == $k) | .detail // "missing"' <<<"$status" 2>/dev/null)"; fi
  done
  out="$(jq -r '[.gates[] | select(.blocking and (.ok | not)) | .key] | join(" ")' <<<"$status" 2>/dev/null)"
  [ -z "$out" ] || gnote "blocking gates that pass only after their own sandbox run (ADR-0021): $out"
  if [ "$(jq -r '.epoch.mode // empty' <<<"$status")" = live ]; then gok "database epoch: live (written by the first migrate)"; else gbad "database epoch is '$(jq -r '.epoch.mode // "none"' <<<"$status")', want live"; fi

  gstep "§10 step 10: smoke the new epoch"
  # the gate's device store went with gate_data: the admin enrols TOTP again, with a new one-time password
  admin_pw="$(OWLETLY_GATE_USERS="$gate_users" "$here/gate/user.sh" reset rehearsal-admin | sed -n 's/.*: //p' | tail -n 1)"
  sleep 3
  uri="$(OWLETLY_GATE_USERS="$gate_users" "$here/gate/user.sh" totp rehearsal-admin --force)"
  secret="$(printf '%s' "$uri" | sed -n 's/.*[?&]secret=\([A-Z2-7]*\).*/\1/p')"
  if OWLETLY_SMOKE_CACERT="$dir/caddy-root.crt" OWLETLY_SMOKE_GATE_USER=rehearsal-admin OWLETLY_SMOKE_GATE_PASSWORD="$admin_pw" \
    OWLETLY_SMOKE_GATE_TOTP_SECRET="$secret" "$here/smoke.sh" >"$dir/graduate-smoke.txt" 2>&1; then gok "smoke.sh passed (graduate-smoke.txt)"; else gbad "smoke.sh failed: $(grep FAIL "$dir/graduate-smoke.txt" | head -n 5 | tr '\n' ';')"; fi
  # the same probes as before graduation (routing header on): 401 in the alpha, 404 now — the live epoch from outside
  for h in billing connect; do
    expect_code "$h's simulator webhook answers 404 in the live epoch (401 before)" 404 POST "$(gurl pay.)/hooks/$h/simulator" -H "$(sim_hook_header "$h")" -H 'Content-Type: application/json' --data '{}'
  done
  out="$(fetch GET "$(gurl api.)/public/v1/payments/sim/graduation-probe")"
  gnote "the TEST payment page answers $out to an unknown token (the same as before graduation; the live epoch is proven by env.live_mode and the webhooks above)"
  if [ "$(jq -r '.workspaces | length' <<<"$status")" = 0 ]; then gok "no alpha workspace exists"; else gbad "$(jq -r '.workspaces | length' <<<"$status") alpha workspace(s) exist"; fi
  out="$(fetch GET "$(gurl app.)/" -H 'Accept: text/html')"
  if [ "$out" = 200 ] && grep -q '<div id="root">' "$gbody"; then gok "app. is served ungated (200, the console)"; else gbad "app. answered $out (location '$(gheader location)'), want 200 without the gate"; fi
  for h in ops. mon.; do
    out="$(fetch GET "$(gurl "$h")/" -H 'Accept: text/html')"
    if [ "$out" = 302 ] && [[ "$(gheader location)" == "https://auth."* ]]; then gok "${h%.} still redirects to the gate"; else gbad "${h%.} answered $out (location '$(gheader location)'), want 302 to auth."; fi
  done
  expect_code "status page answers" 200 GET "$(gurl status.)/"
  if grep -q 'Owletly status' "$gbody"; then gok "status page is rendered"; else gbad "status page lacks its title"; fi
  out="$("$compose" run --rm -T backup backup 2>&1 | tail -n 2)"; printf '%s\n' "$out" >>"$grad_report"
  if grep -q 'backup done in' <<<"$out"; then gok "backup of the new epoch (new repositories under backups-live)"; else gbad "backup of the new epoch: $out"; fi
  # the verdict line is "restore test … PASSED in Ns" (restore-test.sh) or the service's "restore test passed in Ns";
  # the PITR note and the metrics push follow it
  out="$("$compose" run --rm -T restore-test 2>&1 | tail -n 6)"; printf '%s\n' "$out" >>"$grad_report"
  if grep -qiE 'restore test.*passed' <<<"$out"; then gok "restore test of the new epoch passed"; else gbad "restore test: $out"; fi
  finish_graduate
}
finish_graduate() {
  grad_done=1; trap - EXIT
  {
    echo
    echo "elapsed: $(( $(date +%s) - ${grad_t0:-$(date +%s)} )) s"
    if [ "$grad_failed" = 0 ]; then echo "GRADUATION REHEARSAL PASSED"; else echo "GRADUATION REHEARSAL FAILED"; fi
  } | tee -a "$grad_report"
  echo "record: $grad_report"
  [ "$grad_failed" = 0 ] || exit 1
}

split() { # on | off: the web stack on this host as its own compose project (deploy.md §1.10)
  [ -f "$OWLETLY_ENV_FILE" ] || { echo "rehearse.sh split: run rehearse.sh up first" >&2; exit 2; }
  local a
  case "${1:-on}" in
    on)
      log "split: the site, the console and the checkout served by the web stack (owletly-rehearsal-web) behind this Caddy"
      for a in SITE CONSOLE CHECKOUT; do set_kv "OWLETLY_EDGE_$a" web; done
      # Caddy joins the shared network (compose.web.yml) and renders the three hosts in their web form
      "$compose" up -d --no-build --no-deps caddy
      "$compose" web up -d --no-build
      log "smoke test through Caddy, the apps from the web stack"
      "$here/smoke.sh" | tee -a "$report"
      ;;
    off)
      log "split off: every app back on this edge, the web stack removed"
      "$compose" web down -v --remove-orphans || true
      for a in SITE CONSOLE CHECKOUT OPS; do set_kv "OWLETLY_EDGE_$a" on; done
      "$compose" up -d --no-build --no-deps caddy
      docker network rm "$OWLETLY_COMPOSE_PROJECT-web" >/dev/null 2>&1 || true
      ;;
    *) echo "rehearse.sh split on|off" >&2; exit 2 ;;
  esac
}

down() {
  log "removing the rehearsal (containers, volumes, images' containers, files)"
  # the web stack of `split` first: its edge sits on this stack's shared network
  [ -f "$OWLETLY_ENV_FILE" ] && "$compose" web down -v --remove-orphans >/dev/null 2>&1 || true
  [ -f "$OWLETLY_ENV_FILE" ] && "$compose" --profile tools --profile mail --profile sms down -v --remove-orphans || true
  # the shared network compose.web.yml made, left once no app is set to web any more
  docker network rm "$OWLETLY_COMPOSE_PROJECT-web" >/dev/null 2>&1 || true
  for a in "${gate_accounts[@]}"; do OWLETLY_GATE_USERS="$gate_users" "$here/gate/user.sh" remove "$a" >/dev/null 2>&1 || true; done
  if [ -f "$dir/users.yml.server" ]; then mv "$dir/users.yml.server" "$gate_users"; fi
  # root-owned files the backup container wrote
  [ -d "$dir/backups" ] && docker run --rm -v "$dir:/r" alpine:3.24 rm -rf /r/backups /r/backups-live
  rm -rf "$dir"
}

case "${1:-}" in
  up) up ;;
  check) check ;;
  walk) walk ;;
  e2e) e2e ;;
  graduate) graduate ;;
  gameday) exec "$here/monitoring/gameday.sh" ;;
  down) down ;;
  split) split "${2:-on}" ;;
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
  *) sed -n '2,40p' "$0"; exit 2 ;;
esac
