#!/usr/bin/env bash
# Tests of deploy/prod (kb/runbooks/deploy.md §8): the scripts' behaviour and every config checked by its own tool,
# in that tool's official image (docker required, nothing is served, containers run with --network none).
#
#   deploy/prod/tests/run.sh            everything
#   deploy/prod/tests/run.sh scripts    gen-secrets.sh, gate/user.sh, the alert renderer (no docker for the first two)
#   deploy/prod/tests/run.sh configs    compose, Caddyfile, Authelia, VictoriaMetrics, vmalert, blackbox, Fluent Bit,
#                                       Grafana dashboards, shellcheck
# OWLETLY_TEST_CORE_CONFIG=1 also checks that owletly-core's own config validation accepts the generated secrets
# (builds the owletly CLI with go).
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
prod="$(cd "$here/.." && pwd)"
repo="$(cd "$prod/../.." && pwd)"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
pass=0
fail=0
t() { # name command...
  local name="$1"; shift
  if out="$("$@" 2>&1)"; then pass=$((pass + 1)); printf 'ok    %s\n' "$name"
  else fail=$((fail + 1)); printf 'FAIL  %s\n' "$name"; printf '%s\n' "$out" | tail -n 25 | sed 's/^/      /'; fi
}
get() { grep -E "^$1=" "$2" | tail -n 1 | cut -d= -f2-; }
set_kv() { local tmp; tmp="$(mktemp)"; grep -vE "^$1=" "$3" >"$tmp" || true; echo "$1=$2" >>"$tmp"; cat "$tmp" >"$3"; rm -f "$tmp"; }

# ───────────────────────── gen-secrets.sh ─────────────────────────
gen="$prod/gen-secrets.sh"
secrets=(OWLETLY_JWT_SECRET OWLETLY_PII_PEPPER OWLETLY_LINK_SECRET OWLETLY_VAULT_KEY OWLETLY_BRAIN_API_KEY
  OWLETLY_PG_SUPERUSER_PASSWORD OWLETLY_DB_OWNER_PASSWORD OWLETLY_DB_APP_PASSWORD OWLETLY_DB_BACKUP_PASSWORD
  OWLETLY_DB_MONITOR_PASSWORD OWLETLY_REDIS_PASSWORD OWLETLY_NATS_PASSWORD OWLETLY_GATE_SESSION_SECRET
  OWLETLY_GATE_STORAGE_KEY OWLETLY_GATE_RESET_SECRET OWLETLY_GRAFANA_SECRET_KEY RESTIC_PASSWORD)

test_gen_creates_valid_private_file() {
  local f="$work/g1.env" out
  out="$("$gen" --env-file "$f" --domain example.org)"
  [ "$(stat -c %a "$f")" = 600 ] || { echo "mode $(stat -c %a "$f")"; return 1; }
  for n in "${secrets[@]}"; do [ -n "$(get "$n" "$f")" ] || { echo "missing $n"; return 1; }; done
  [ "$(get OWLETLY_DOMAIN "$f")" = example.org ] || return 1
  [ "$(get OWLETLY_ALPHA "$f")" = 1 ] && [ "$(get OWLETLY_INTEGRATIONS_MODE "$f")" = simulator ] || return 1
  "$gen" --env-file "$f" --check >/dev/null
  # never prints a value
  for n in "${secrets[@]}"; do v="$(get "$n" "$f")"; if grep -qF -- "$v" <<<"$out"; then echo "printed $n"; return 1; fi; done
}
test_gen_formats() {
  local f="$work/g2.env" v
  "$gen" --env-file "$f" >/dev/null
  for n in OWLETLY_JWT_SECRET OWLETLY_PII_PEPPER OWLETLY_LINK_SECRET; do
    v="$(get "$n" "$f")"; [ "${#v}" -ge 64 ] || { echo "$n length ${#v}"; return 1; }
    [ "$(printf '%s' "$v" | openssl base64 -d -A | wc -c)" = 48 ] || { echo "$n not 48 bytes"; return 1; }
  done
  v="$(get OWLETLY_VAULT_KEY "$f")"
  [[ "$v" == v1:* ]] || { echo "vault key id"; return 1; }
  [ "$(printf '%s' "${v#v1:}" | openssl base64 -d -A | wc -c)" = 32 ] || { echo "vault key not 32 bytes"; return 1; }
  for n in OWLETLY_DB_APP_PASSWORD OWLETLY_REDIS_PASSWORD OWLETLY_NATS_PASSWORD; do
    [[ "$(get "$n" "$f")" =~ ^[0-9a-f]{64}$ ]] || { echo "$n not 64 hex"; return 1; }
  done
  # every secret is different
  [ "$(for n in "${secrets[@]}"; do get "$n" "$f"; done | sort | uniq -d | wc -l)" = 0 ] || { echo "duplicate values"; return 1; }
}
test_gen_is_idempotent_and_fills_missing() {
  local f="$work/g3.env" before after
  "$gen" --env-file "$f" >/dev/null
  before="$(sha256sum <"$f")"
  "$gen" --env-file "$f" >/dev/null
  [ "$(sha256sum <"$f")" = "$before" ] || { echo "second run changed the file"; return 1; }
  local jwt; jwt="$(get OWLETLY_JWT_SECRET "$f")"
  grep -v '^OWLETLY_NATS_PASSWORD=' "$f" >"$f.tmp"; cat "$f.tmp" >"$f"; rm -f "$f.tmp"
  out="$("$gen" --env-file "$f")"
  grep -q OWLETLY_NATS_PASSWORD <<<"$out" || { echo "did not report the added key"; return 1; }
  [ -n "$(get OWLETLY_NATS_PASSWORD "$f")" ] && [ "$(get OWLETLY_JWT_SECRET "$f")" = "$jwt" ] || return 1
}
test_gen_check_refuses_bad_values() {
  local f="$work/g4.env" bad
  "$gen" --env-file "$f" >/dev/null
  for bad in "OWLETLY_JWT_SECRET=dev-only-insecure-jwt-secret-change-me-0000" "OWLETLY_PII_PEPPER=short" \
             "OWLETLY_VAULT_KEY=v1:dG9vc2hvcnQ=" "OWLETLY_DB_APP_PASSWORD=p@ss word" "OWLETLY_DOMAIN=owletly.localhost" \
             "OWLETLY_ORIGIN_PORT=18443" "OWLETLY_INTEGRATIONS_MODE=both"; do
    cp -p "$f" "$f.case"
    set_kv "${bad%%=*}" "${bad#*=}" "$f.case"
    if "$gen" --env-file "$f.case" --check >/dev/null 2>&1; then echo "accepted $bad"; return 1; fi
  done
  cp -p "$f" "$f.case"; set_kv OWLETLY_LINK_SECRET "$(get OWLETLY_JWT_SECRET "$f")" "$f.case"
  if "$gen" --env-file "$f.case" --check >/dev/null 2>&1; then echo "accepted equal JWT and link secrets"; return 1; fi
  cp -p "$f" "$f.case"; set_kv OWLETLY_INTEGRATIONS_MODE live "$f.case"
  if "$gen" --env-file "$f.case" --check >/dev/null 2>&1; then echo "accepted live mode with OWLETLY_ALPHA=1"; return 1; fi
  # the simulators keep their state in memory per process: in simulator mode owletly-core is ONE process (2026-12-07)
  cp -p "$f" "$f.case"; set_kv OWLETLY_CORE_API_ROLE api "$f.case"; set_kv OWLETLY_CORE_WORKER_REPLICAS 1 "$f.case"
  if "$gen" --env-file "$f.case" --check >/dev/null 2>&1; then echo "accepted a split api / worker in simulator mode"; return 1; fi
  cp -p "$f" "$f.case"; set_kv OWLETLY_CORE_API_ROLE worker "$f.case"
  if "$gen" --env-file "$f.case" --check >/dev/null 2>&1; then echo "accepted OWLETLY_CORE_API_ROLE=worker"; return 1; fi
  cp -p "$f" "$f.case"; chmod 644 "$f.case"
  if "$gen" --env-file "$f.case" --check >/dev/null 2>&1; then echo "accepted mode 644"; return 1; fi
  return 0
}
test_gen_rotate_replaces_every_secret_keeps_settings() {
  local f="$work/g5.env" n old
  "$gen" --env-file "$f" --domain shop.example >/dev/null
  set_kv OWLETLY_ALERT_TELEGRAM_CHAT_ID -1001 "$f"; chmod 600 "$f"
  cp "$f" "$work/g5.before"
  "$gen" --env-file "$f" --rotate >/dev/null
  for n in "${secrets[@]}"; do
    old="$(get "$n" "$work/g5.before")"
    [ "$(get "$n" "$f")" != "$old" ] || { echo "$n not rotated"; return 1; }
  done
  if [ "$(get OWLETLY_DOMAIN "$f")" != shop.example ] || [ "$(get OWLETLY_ALERT_TELEGRAM_CHAT_ID "$f")" != -1001 ]; then echo "settings lost"; return 1; fi
  local kept=("$f".rotated-*)
  [ -f "${kept[0]}" ] && [ "$(stat -c %a "${kept[0]}")" = 600 ] || { echo "old file not kept 600"; return 1; }
  "$gen" --env-file "$f" --check >/dev/null
}
test_core_accepts_generated_secrets() {
  # owletly-core's config.Validate in prod: the generated values must pass; the error must be the database, not config
  local f="$work/g6.env" bin="$work/owletly" out
  "$gen" --env-file "$f" --domain owletly.com >/dev/null
  (cd "$repo/services/core" && go build -o "$bin" ./cmd/owletly)
  set -a; # shellcheck disable=SC1090
  . "$f"; set +a
  out="$(OWLETLY_ENV=prod OWLETLY_DATABASE_URL="postgres://owletly_app_login:$OWLETLY_DB_APP_PASSWORD@127.0.0.1:1/owletly" \
    OWLETLY_MIGRATE_DATABASE_URL="postgres://owletly_owner:$OWLETLY_DB_OWNER_PASSWORD@127.0.0.1:1/owletly" \
    OWLETLY_PUBLIC_BASE_URL=https://pay.owletly.com OWLETLY_PUBLIC_API_URL=https://api.owletly.com \
    OWLETLY_CORS_ORIGINS=https://app.owletly.com OWLETLY_CORS_CREDENTIAL_ORIGINS=https://app.owletly.com \
    OWLETLY_NATS_URL='' OWLETLY_REDIS_URL='' OWLETLY_SEED_PASSWORD='' "$bin" migrate status 2>&1 || true)"
  if grep -qiE 'OWLETLY_[A-Z_]+ (must|is required)|refusing' <<<"$out"; then echo "$out"; return 1; fi
  grep -qiE 'connect|dial|refused' <<<"$out" || { echo "unexpected: $out"; return 1; }
}

# ───────────────────────── gate/user.sh ─────────────────────────
fake_hasher() { printf 'Pw%s\t%s%s\n' "$RANDOM$RANDOM" "\$argon2id\$v=19\$m=65536,t=3,p=2\$c2FsdHNhbHQ\$" "$(openssl rand -hex 16)"; }
export -f fake_hasher
user() { OWLETLY_GATE_USERS="$work/users.yml" OWLETLY_GATE_HASHER=fake_hasher "$prod/gate/user.sh" "$@"; }
test_gate_users_lifecycle() {
  rm -f "$work/users.yml"
  grep -q 'one-time password' <<<"$(user add ana ana@example.com admins "Ana Admin")" || return 1
  [ "$(stat -c %a "$work/users.yml")" = 600 ] || { echo "users.yml not 600"; return 1; }
  user add tom tom@example.com testers >/dev/null
  if user add tom other@example.com testers >/dev/null 2>&1; then echo "duplicate username accepted"; return 1; fi
  if user add tim TOM@example.com testers >/dev/null 2>&1; then echo "duplicate email accepted"; return 1; fi
  if user add eve eve@example.com root >/dev/null 2>&1; then echo "unknown group accepted"; return 1; fi
  if user add 'bad name' x@example.com testers >/dev/null 2>&1; then echo "bad username accepted"; return 1; fi
  # a new file holds one disabled placeholder, so the gate can start before the first real account exists
  grep -q 'disabled: true' <<<"$(user block disabled-placeholder)" || { echo "no disabled placeholder"; return 1; }
  user add bo bo@example.com admins >/dev/null; user add cy cy@example.com admins >/dev/null
  if user add di di@example.com admins >/dev/null 2>&1; then echo "a 4th admin accepted (A-13: at most 3)"; return 1; fi
  local before; before="$(user block tom | grep password)"
  grep -q 'one-time password' <<<"$(user reset tom)" || return 1
  [ "$(user block tom | grep password)" != "$before" ] || { echo "reset kept the hash"; return 1; }
  user disable tom >/dev/null; grep -q 'disabled: true' <<<"$(user block tom)" || { echo "not disabled"; return 1; }
  user enable tom >/dev/null; grep -q 'disabled: false' <<<"$(user block tom)" || { echo "not enabled"; return 1; }
  grep -q '^ana .*ana@example.com.*\[admins\]' <<<"$(user list)" || { user list; return 1; }
  if grep -q argon2 <<<"$(user list)"; then echo "list shows a hash"; return 1; fi
  user remove bo >/dev/null; if [ -n "$(user block bo)" ]; then echo "bo not removed"; return 1; fi
  user add di di@example.com admins >/dev/null # room again after a removal
  grep -q 'displayname: "Ana Admin"' <<<"$(user block ana)" || return 1
  grep -q 'groups: \["testers"\]' <<<"$(user block tom)" || return 1
  # every change replaces the file in one rename: the gate reloads on the first write it sees, and an append in
  # several writes once let it load an account without its groups line (every page "forbidden"; rehearsal 2026-12-07)
  local inode; inode="$(stat -c %i "$work/users.yml")"
  user add eli eli@example.com testers >/dev/null
  [ "$(stat -c %i "$work/users.yml")" != "$inode" ] || { echo "add wrote into the live file instead of replacing it"; return 1; }
  [ "$(stat -c %a "$work/users.yml")" = 600 ] || { echo "users.yml not 600 after add"; return 1; }
  if ls "$work"/users.yml.* >/dev/null 2>&1; then echo "add left a temporary file"; return 1; fi
  # the gate misses a second change within about a second of the previous one (rehearsal 2026-12-07: a remove and an
  # add 0.3 s apart gave one reload and an account the gate did not know): consecutive changes land over a second apart
  local m1 m2
  m1="$(date -r "$work/users.yml" +%s%N)"
  user remove eli >/dev/null
  m2="$(date -r "$work/users.yml" +%s%N)"
  [ $((m2 - m1)) -ge 1000000000 ] || { echo "two changes $(((m2 - m1) / 1000000)) ms apart: the gate would miss the second"; return 1; }
  # still YAML the gate reads (python's yaml if present; otherwise the structure check above)
  if python3 -c 'import yaml' 2>/dev/null; then
    python3 - "$work/users.yml" <<'PY'
import sys, yaml
d = yaml.safe_load(open(sys.argv[1]))
assert set(d["users"]) == {"disabled-placeholder", "ana", "tom", "cy", "di"}, d["users"].keys()
assert d["users"]["disabled-placeholder"]["disabled"] is True
assert d["users"]["tom"]["groups"] == ["testers"] and d["users"]["tom"]["password"].startswith("$argon2id$")
PY
  fi
}

# ───────────────────────── the alert renderer ─────────────────────────
render() { # env pairs... → rendered config on stdout, checked by amtool
  docker run --rm --network none --entrypoint /bin/sh -e OWLETLY_RENDER_ONLY=1 "$@" \
    -v "$prod/monitoring/alertmanager/render.sh:/render.sh:ro" prom/alertmanager:v0.35.1 \
    -c 'sh /render.sh && amtool check-config /tmp/alertmanager.yml >&2 && cat /tmp/alertmanager.yml'
}
test_alerts_render_without_channels() {
  local out; out="$(render 2>&1)" || { echo "$out"; return 1; }
  grep -q 'no alert channel configured' <<<"$out" && grep -q 'location: Asia/Dhaka' <<<"$out"
}
test_alerts_render_telegram_and_email() {
  local out
  out="$(render -e OWLETLY_ALERT_TELEGRAM_BOT_TOKEN='123:abc"x' -e OWLETLY_ALERT_TELEGRAM_CHAT_ID=-100123 \
    -e OWLETLY_ALERT_EMAIL_TO=oncall@example.com -e OWLETLY_ALERT_SMTP_SMARTHOST=mail:587 2>&1)" || { echo "$out"; return 1; }
  grep -q 'chat_id: -100123' <<<"$out" && grep -q 'bot_token: "123:abc\\"x"' <<<"$out" && grep -q 'to: "oncall@example.com"' <<<"$out" \
    && grep -q 'active_time_intervals: \[on-call\]' <<<"$out"
}
test_alerts_refuse_bad_chat_id() {
  if render -e OWLETLY_ALERT_TELEGRAM_BOT_TOKEN=x -e OWLETLY_ALERT_TELEGRAM_CHAT_ID=@channel >/dev/null 2>&1; then return 1; fi
}
# the mail server's certificate is checked by name (mail.<domain>); a private CA (the rehearsal's Caddy CA) is trusted
# only through OWLETLY_ALERT_SMTP_CA_FILE, never by switching the check off
test_alerts_render_email_ca_file() {
  local out
  out="$(render -e OWLETLY_ALERT_EMAIL_TO=oncall@example.com -e OWLETLY_ALERT_SMTP_SMARTHOST=mail.example.com:587 \
    -e OWLETLY_ALERT_SMTP_CA_FILE=/srv/caddy-ca/root.crt 2>&1)" || { echo "$out"; return 1; }
  grep -q 'ca_file: "/srv/caddy-ca/root.crt"' <<<"$out" || { echo "no ca_file: $out"; return 1; }
  if grep -q 'insecure_skip_verify: true' <<<"$out"; then echo "TLS check switched off"; return 1; fi
  out="$(render -e OWLETLY_ALERT_EMAIL_TO=oncall@example.com -e OWLETLY_ALERT_SMTP_SMARTHOST=mail.example.com:587 2>&1)" || return 1
  if grep -q 'ca_file' <<<"$out"; then echo "a ca_file without OWLETLY_ALERT_SMTP_CA_FILE"; return 1; fi
}

# ───────────────────────── configs ─────────────────────────
test_compose_config() {
  local f="$work/c.env" out
  "$gen" --env-file "$f" --domain owletly.com >/dev/null
  out="$(OWLETLY_ENV_FILE="$f" "$prod/compose.sh" --profile tools config 2>&1)" || { echo "$out"; return 1; }
  # the brain enforces the key core sends (accounts-and-secrets.md §7 G1): both get the same one
  [ "$(awk '/^  brain:/{b=1} b && /OWLETLY_BRAIN_API_KEY:/{print $2; exit}' <<<"$out")" = "$(get OWLETLY_BRAIN_API_KEY "$f")" ] || { echo "brain key not passed to the brain"; return 1; }
  [ "$(awk '/^  core-api:/{b=1} b && /OWLETLY_BRAIN_API_KEY:/{print $2; exit}' <<<"$out")" = "$(get OWLETLY_BRAIN_API_KEY "$f")" ] || { echo "brain key not passed to core"; return 1; }
  out="$(OWLETLY_ENV_FILE="$f" "$prod/compose.sh" config 2>&1)"
  # only Caddy publishes ports
  [ "$(grep -c 'published:' <<<"$out")" = 3 ] || { grep -B8 'published:' <<<"$out"; return 1; }
  # the env file wins over a developer's exported dev values (the root Makefile exports .env)
  out="$(OWLETLY_JWT_SECRET=dev-only-insecure-jwt-secret-change-me-0000 OWLETLY_DOMAIN=localhost OWLETLY_ENV_FILE="$f" \
    "$prod/compose.sh" config 2>&1)"
  if grep -q 'dev-only-insecure' <<<"$out" || ! grep -q 'OWLETLY_PUBLIC_BASE_URL: https://pay.owletly.com$' <<<"$out"; then
    echo "an exported variable replaced the env file's value"; return 1
  fi
  # the runtime pool never logs in as the owner
  grep -q 'OWLETLY_DATABASE_URL: postgres://owletly_app_login:' <<<"$out" || return 1
  if grep -q 'OWLETLY_DATABASE_URL: postgres://owletly_owner' <<<"$out"; then echo "owner as runtime login"; return 1; fi
  grep -q 'OWLETLY_PUBLIC_BASE_URL: https://pay.owletly.com$' <<<"$out" && grep -q 'OWLETLY_CORS_CREDENTIAL_ORIGINS: https://app.owletly.com$' <<<"$out" || return 1
  # every one-shot (restart "no") outside the tools profile is a service_completed_successfully dependency of another
  # service: otherwise `up --wait` (deploy.sh) fails when it exits, even with 0 (found in the 2026-12-07 rehearsal)
  OWLETLY_ENV_FILE="$f" "$prod/compose.sh" config --format json | python3 -c '
import json, sys
d = json.load(sys.stdin)["services"]
one_shots = {n for n, s in d.items() if s.get("restart") == "no"}
waited = {dep for s in d.values() for dep, c in (s.get("depends_on") or {}).items() if c.get("condition") == "service_completed_successfully"}
missing = sorted(one_shots - waited)
assert not missing, f"one-shot services nobody waits for: {missing}"
' || return 1
  # the mail slot serves core, the gate and Alertmanager under the certificate's name mail.<domain>: each of them must
  # share a network with the mail server where it carries that alias (the gate and Alertmanager could not reach it
  # before 2026-12-07: mail sat on `backend` only)
  OWLETLY_ENV_FILE="$f" "$prod/compose.sh" --profile mail config --format json | python3 -c '
import json, sys
d = json.load(sys.stdin)["services"]
nets = lambda s: d[s].get("networks") or {}
alias = "mail.owletly.com"
on = sorted(nets("mail"))
reach = {n for n, c in nets("mail").items() if alias in ((c or {}).get("aliases") or [])}
for consumer in ("core-api", "core-worker", "gate", "alertmanager"):
    assert reach & set(nets(consumer)), f"{consumer} cannot reach {alias} (mail is on {on}, aliased on {sorted(reach)})"
' || return 1
  # the alpha (simulator mode) runs owletly-core as ONE process: the payment and commerce simulators keep their state
  # in memory per process, and a worker apart from the API could not refund or deliver what the API's simulator
  # started (rehearsal 2026-12-07); live mode splits it again (deploy.md §9)
  OWLETLY_ENV_FILE="$f" "$prod/compose.sh" config --format json | python3 -c '
import json, sys
d = json.load(sys.stdin)["services"]
assert d["core-api"]["command"] == ["--role=all"], d["core-api"]["command"]
assert d["core-worker"]["deploy"]["replicas"] == 0, d["core-worker"]["deploy"]
' || { echo "the alpha does not run owletly-core as one process"; return 1; }
  # graduation empties OWLETLY_ALPHA: compose must pass it empty, never fall back to 1 (core refuses ALPHA=1 with live)
  set_kv OWLETLY_ALPHA '' "$f"; set_kv OWLETLY_INTEGRATIONS_MODE live "$f"
  out="$(OWLETLY_ENV_FILE="$f" "$prod/compose.sh" config 2>&1)"
  [ "$(awk '/^  core-api:/{c=1} c && /OWLETLY_ALPHA:/{print $2; exit}' <<<"$out")" = '""' ] || { echo "OWLETLY_ALPHA not empty after graduation"; return 1; }
  set_kv OWLETLY_CORE_API_ROLE api "$f"; set_kv OWLETLY_CORE_WORKER_REPLICAS 1 "$f"
  OWLETLY_ENV_FILE="$f" "$prod/compose.sh" config --format json | python3 -c '
import json, sys
d = json.load(sys.stdin)["services"]
assert d["core-api"]["command"] == ["--role=api"] and d["core-worker"]["command"] == ["--role=worker"], "roles"
assert d["core-worker"]["deploy"]["replicas"] == 1, d["core-worker"]["deploy"]
' || { echo "live mode does not split the api and the worker"; return 1; }
}
test_caddyfile_valid() {
  local d="$work/caddy"; mkdir -p "$d/apps"
  for app in site console ops checkout; do mkdir -p "$d/apps/$app"; cp "$repo/deploy/web/hosts/$app/site.caddy" "$d/apps/$app/"; done
  # owletly.com is apps/site (the landing and the legal pages the console's sign-in links to, with its generated
  # headers and real 404s), never a hand-written placeholder (2026-12-07)
  grep -qx $'\timport /etc/caddy/apps/site/site.caddy' "$prod/caddy/Caddyfile" || { echo "the apex does not serve apps/site"; return 1; }
  grep -q 'npm run build -w @owletly/site' "$prod/web.Dockerfile" || { echo "web.Dockerfile does not build apps/site"; return 1; }
  # with the variables exactly as compose passes them (an empty OWLETLY_CADDY_GLOBAL, the ACME email set)
  local email
  email="$(OWLETLY_ENV_FILE="$work/caddy.env" bash -c '"$0" --env-file "$OWLETLY_ENV_FILE" >/dev/null && "$1" config' "$gen" "$prod/compose.sh" \
    | awk '/^  caddy:/{c=1} c && /OWLETLY_ACME_EMAIL:/{print $2; exit}')"
  [ -n "$email" ] || { echo "compose passes an empty OWLETLY_ACME_EMAIL to Caddy"; return 1; }
  docker run --rm --network none -e OWLETLY_DOMAIN=owletly.com -e OWLETLY_ACME_EMAIL="$email" -e OWLETLY_CADDY_GLOBAL= \
    -v "$prod/caddy/Caddyfile:/etc/caddy/Caddyfile:ro" \
    -v "$d/apps:/etc/caddy/apps:ro" caddy:2.11-alpine sh -c 'caddy fmt --diff /etc/caddy/Caddyfile && caddy adapt --config /etc/caddy/Caddyfile >/dev/null'
}
test_gate_config_valid() {
  local f="$work/a.env"
  "$gen" --env-file "$f" --domain owletly.com >/dev/null
  local digest="\$argon2id\$v=19\$m=65536,t=3,p=2\$c2FsdHNhbHQ\$aGFzaGhhc2hoYXNoaGFzaGhhc2hoYXNoaGFzaA"
  printf 'users:\n  ana:\n    disabled: false\n    displayname: "Ana"\n    email: "ana@example.com"\n    password: "%s"\n    groups: ["admins"]\n' \
    "$digest" >"$work/users-a.yml"
  docker run --rm --network none -e X_AUTHELIA_CONFIG_FILTERS=template -e OWLETLY_DOMAIN=owletly.com -e OWLETLY_ORIGIN_PORT= \
    -e OWLETLY_GATE_CONSOLE_POLICY=one_factor -e OWLETLY_GATE_SESSION_SECRET="$(get OWLETLY_GATE_SESSION_SECRET "$f")" \
    -e OWLETLY_GATE_STORAGE_KEY="$(get OWLETLY_GATE_STORAGE_KEY "$f")" -e OWLETLY_GATE_RESET_SECRET="$(get OWLETLY_GATE_RESET_SECRET "$f")" \
    -e OWLETLY_REDIS_PASSWORD=x -v "$prod/gate/configuration.yml:/config/configuration.yml:ro" -v "$work/users-a.yml:/config/accounts/users.yml:ro" \
    authelia/authelia:4.39 authelia validate-config --config /config/configuration.yml
}
test_metrics_configs_valid() {
  docker run --rm --network none -e OWLETLY_DOMAIN=owletly.com -e OWLETLY_PROBE_MODULE=https_2xx \
    -v "$prod/monitoring/victoriametrics/scrape.yml:/s.yml:ro" victoriametrics/victoria-metrics:v1.157.0 \
    -promscrape.config=/s.yml -promscrape.config.dryRun -promscrape.config.strictParse
  docker run --rm --network none -v "$prod/monitoring/vmalert/rules:/rules:ro" victoriametrics/vmalert:v1.157.0 \
    -rule='/rules/*.yml' -dryRun
  docker run --rm --network none -v "$prod/monitoring/blackbox/blackbox.yml:/b.yml:ro" prom/blackbox-exporter:v0.30.0 \
    --config.file=/b.yml --config.check
}
test_logship_config_valid() {
  docker run --rm --network none -e OWLETLY_COMPOSE_PROJECT=owletly \
    -v "$prod/monitoring/fluent-bit/owletly.yaml:/fluent-bit/etc/owletly.yaml:ro" \
    -v "$prod/monitoring/fluent-bit/parsers.yaml:/fluent-bit/etc/owletly-parsers.yaml:ro" fluent/fluent-bit:5.2.1 \
    -c /fluent-bit/etc/owletly.yaml --dry-run
}
test_logship_ships_only_this_project() {
  # the real pipeline (filters as shipped), its output swapped for stdout, over two fixture container logs
  local d="$work/fb" out name="owletly-logship-test-$$"
  mkdir -p "$d/c/a" "$d/c/b"
  printf '%s\n' '{"log":"{\"time\":\"2026-12-07T04:35:00Z\",\"level\":\"ERROR\",\"msg\":\"boom\",\"service\":\"owletly-core\"}\n","stream":"stderr","attrs":{"com.docker.compose.project":"owletly","com.docker.compose.service":"core-api"},"time":"2026-12-07T04:35:00.1Z"}' >"$d/c/a/a-json.log"
  printf '%s\n' '{"log":"not ours\n","stream":"stdout","attrs":{"com.docker.compose.project":"other","com.docker.compose.service":"db"},"time":"2026-12-07T04:35:00.2Z"}' >"$d/c/b/b-json.log"
  sed -e 's#/var/lib/docker/containers#/c#; s#read_from_head: false#read_from_head: true#; s#/state/#/tmp/#' \
    "$prod/monitoring/fluent-bit/owletly.yaml" | awk '/^  outputs:/ {exit} {print}' >"$d/fb.yaml"
  printf '  outputs:\n    - name: stdout\n      match: "*"\n      format: json_lines\n' >>"$d/fb.yaml"
  docker run -d --name "$name" --network none -e OWLETLY_COMPOSE_PROJECT=owletly -v "$d/c:/c:ro" -v "$d/fb.yaml:/fb.yaml:ro" \
    -v "$prod/monitoring/fluent-bit/parsers.yaml:/fluent-bit/etc/owletly-parsers.yaml:ro" fluent/fluent-bit:5.2.1 -c /fb.yaml >/dev/null
  local i; for i in 1 2 3 4 5 6 7 8 9 10; do out="$(docker logs "$name" 2>&1 | grep '^{' || true)"; [ -n "$out" ] && break; sleep 1; done
  docker rm -f "$name" >/dev/null
  [ "$(grep -c . <<<"$out")" = 1 ] || { echo "want exactly one record: $out"; return 1; }
  local want
  for want in '"compose_service":"core-api"' '"msg":"boom"' '"level":"ERROR"'; do
    grep -qF "$want" <<<"$out" || { echo "missing $want in: $out"; return 1; }
  done
  if grep -q 'not ours' <<<"$out"; then echo "another project's record was shipped"; return 1; fi
}
test_dashboards_valid() {
  python3 - "$prod"/monitoring/grafana/dashboards/*.json <<'PY'
import json, sys
uids = set()
for p in sys.argv[1:]:
    d = json.load(open(p))
    assert d["uid"] not in uids and d["title"].startswith("Owletly"), p
    uids.add(d["uid"])
    for panel in d["panels"]:
        assert panel["datasource"]["uid"] == "victoriametrics" and panel["targets"], (p, panel["title"])
PY
}
test_shellcheck() {
  local files
  files="$(cd "$repo" && ls deploy/prod/*.sh deploy/prod/backup/*.sh deploy/prod/gate/user.sh deploy/prod/tests/*.sh \
    deploy/prod/monitoring/heartbeat.sh deploy/prod/monitoring/alertmanager/render.sh deploy/prod/postgres/grants.sh \
    deploy/prod/postgres/init/*.sh)"
  # shellcheck disable=SC2086
  docker run --rm --network none -v "$repo:/r:ro" -w /r koalaman/shellcheck:stable -x -P SCRIPTDIR -S style $files
}
test_provision_dry_run() {
  # the real thing changes a host: on a throwaway Ubuntu container, --dry-run must run end to end
  echo 'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIEXAMPLEEXAMPLEEXAMPLEEXAMPLEEXAMPLEEXAMPL ci@owletly' >"$work/keys.pub"
  local out
  out="$(docker run --rm --network none -v "$prod/provision.sh:/p.sh:ro" -v "$work/keys.pub:/keys.pub:ro" ubuntu:24.04 \
    bash /p.sh --dry-run --deploy-keys /keys.pub --admin ana --admin-keys /keys.pub --ssh-from 203.0.113.7/32 --mail)" || { echo "$out"; return 1; }
  local want
  for want in 'PermitRootLogin no' 'ufw allow from 203.0.113.7/32 to any port 22' 'ufw allow 25/tcp' \
    'Automatic-Reboot-Time "21:30"' 'AllowUsers deploy ana' 'ana ALL=(ALL) NOPASSWD:ALL'; do
    grep -qF "$want" <<<"$out" || { echo "missing: $want"; tail -n 40 <<<"$out"; return 1; }
  done
}

what="${1:-all}"
if [ "$what" = all ] || [ "$what" = scripts ]; then
  t "gen-secrets: creates a complete mode-600 file and never prints a value" test_gen_creates_valid_private_file
  t "gen-secrets: formats owletly-core and the services accept" test_gen_formats
  t "gen-secrets: idempotent, fills only what is missing" test_gen_is_idempotent_and_fills_missing
  t "gen-secrets --check: refuses dev, short, malformed, equal and unsafe values" test_gen_check_refuses_bad_values
  t "gen-secrets --rotate: every secret new, settings kept, old file kept 600" test_gen_rotate_replaces_every_secret_keeps_settings
  t "gate/user.sh: add, refuse duplicates and a 4th admin, reset, disable, list without hashes, remove" test_gate_users_lifecycle
  if [ "${OWLETLY_TEST_CORE_CONFIG:-}" = 1 ]; then
    t "owletly-core's prod config validation accepts the generated secrets" test_core_accepts_generated_secrets
  fi
fi
if [ "$what" = all ] || [ "$what" = configs ]; then
  t "alerts: render without channels (amtool check-config)" test_alerts_render_without_channels
  t "alerts: Telegram and email, on-call window, quoting (amtool)" test_alerts_render_telegram_and_email
  t "alerts: refuse a non-numeric Telegram chat id" test_alerts_refuse_bad_chat_id
  t "alerts: email trusts a private CA only through OWLETLY_ALERT_SMTP_CA_FILE (amtool)" test_alerts_render_email_ca_file
  t "compose: config resolves; only Caddy publishes; runtime role; brain key toggle" test_compose_config
  t "Caddyfile: caddy fmt and adapt with the generated app bodies" test_caddyfile_valid
  t "gate: authelia validate-config" test_gate_config_valid
  t "VictoriaMetrics scrape, vmalert rules, blackbox modules" test_metrics_configs_valid
  t "Fluent Bit: --dry-run" test_logship_config_valid
  t "Fluent Bit: ships this project's records with their service and JSON fields, drops others" test_logship_ships_only_this_project
  t "Grafana dashboards: JSON, unique uids, datasource" test_dashboards_valid
  t "shellcheck (style) on every script" test_shellcheck
  t "provision.sh --dry-run on a throwaway Ubuntu 24.04" test_provision_dry_run
fi
echo "deploy/prod/tests: $pass passed, $fail failed"
[ "$fail" = 0 ]
