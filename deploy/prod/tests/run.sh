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
t() { # name command...  (OWLETLY_TEST_ONLY=<regex> runs only the matching names)
  local name="$1"; shift
  if [ -n "${OWLETLY_TEST_ONLY:-}" ] && ! [[ "$name" =~ $OWLETLY_TEST_ONLY ]]; then return 0; fi
  if out="$("$@" 2>&1)"; then pass=$((pass + 1)); printf 'ok    %s\n' "$name"
  else fail=$((fail + 1)); printf 'FAIL  %s\n' "$name"; printf "%s\n" "$out" | tail -n "${OWLETLY_TEST_TAIL:-25}" | sed "s/^/      /"; fi
}
get() { grep -E "^$1=" "$2" | tail -n 1 | cut -d= -f2-; }
# want_all <text> <fixed string>...: every string is in the text, or say which one is not
want_all() { local text="$1" w; shift; for w in "$@"; do grep -qF -- "$w" <<<"$text" || { echo "missing: $w"; echo "$text"; return 1; }; done; }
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

# ───────────────────────── deploy.sh ─────────────────────────
# deploy.sh against a fake compose.sh, docker and cosign (no containers): which release a rollback picks, the schema
# check, the signature check. Each case gets its own copy of the script beside the fakes (deploy.sh finds its siblings
# next to itself).
#   FAKE_UP_FAIL=1       `up` fails            FAKE_COSIGN_FAIL=1   cosign verify fails
#   FAKE_EMBEDDED        the target image's migrations, "module version" per line ("missing" ones are not embedded)
#   FAKE_APPLIED         platform.schema_migrations, "module version" per line
deploy_case() { # dir → a fresh deploy.sh copy with fakes and an env file at v0.7.0
  local d="$1"
  rm -rf "$d"; mkdir -p "$d/bin"
  cp "$prod/deploy.sh" "$d/deploy.sh"
  printf '#!/bin/sh\nexit 0\n' >"$d/gen-secrets.sh"
  printf '#!/bin/sh\nexit 0\n' >"$d/smoke.sh"
  cat >"$d/compose.sh" <<'FAKE'
#!/usr/bin/env bash
d="$(cd "$(dirname "$0")" && pwd)"
v="$(grep -E '^OWLETLY_VERSION=' "$d/.env" | tail -n 1 | cut -d= -f2-)"
echo "compose $* (version $v)" >>"$d/calls.log"
case "$*" in
  "config --images") printf 'ghcr.io/acme/owletly-core:%s\nghcr.io/acme/owletly-web:%s\npgvector/pgvector:pg17\n' "$v" "$v" ;;
  "run --rm -T --no-deps core-migrate migrate status --json")
    printf '[\n'
    printf '%s\n' "${FAKE_EMBEDDED:-}" | while read -r m n st; do
      [ -n "$m" ] || continue
      printf '  {\n    "module": "%s",\n    "version": %s,\n    "name": "x",\n    "state": "%s"\n  },\n' "$m" "$n" "${st:-applied}"
    done
    printf ']\n' ;;
  exec\ -T\ postgres\ psql*) printf '%s\n' "${FAKE_APPLIED:-}" ;;
  up\ *) [ -z "${FAKE_UP_FAIL:-}" ] || exit 1 ;;
esac
exit 0
FAKE
  cat >"$d/bin/docker" <<'FAKE'
#!/bin/sh
for a in "$@"; do case "$a" in *"${FAKE_MISSING:-no-such-image}"*) exit 1 ;; esac; done
img="$5"; echo "${img%:*}@sha256:$(printf '%s' "$img" | sha256sum | cut -c1-64)"
FAKE
  cat >"$d/bin/cosign" <<'FAKE'
#!/bin/sh
echo "cosign $*" >>"$(dirname "$0")/../calls.log"
[ -z "${FAKE_COSIGN_FAIL:-}" ]
FAKE
  chmod +x "$d"/*.sh "$d/bin/docker" "$d/bin/cosign"
  printf 'OWLETLY_DOMAIN=example.org\nOWLETLY_IMAGE_PREFIX=ghcr.io/acme\nOWLETLY_RELEASE_REPOSITORY=acme/owletly\nOWLETLY_VERSION=v0.7.0\n' >"$d/.env"
  chmod 600 "$d/.env"
}
dep() { local d="$1"; shift; PATH="$d/bin:$PATH" "$d/deploy.sh" "$@"; }
test_deploy_rollback_targets() {
  local d="$work/dep1" out
  deploy_case "$d"
  dep "$d" v0.7.0 >/dev/null 2>&1 || { cat "$d/calls.log"; return 1; }
  dep "$d" v0.7.1 >/dev/null 2>&1 || { cat "$d/calls.log"; return 1; }
  # review 2026-12-08: a failed deploy is not "the last" one: the rollback returns to the release that was running
  if FAKE_UP_FAIL=1 dep "$d" v0.7.2 >"$d/out" 2>&1; then echo "a failed up exited 0"; return 1; fi
  grep -q 'now names v0.7.2' "$d/out" || { echo "the failure does not say the env file names the failed release"; cat "$d/out"; return 1; }
  out="$(dep "$d" --rollback 2>&1)" || { echo "$out"; return 1; }
  grep -q 'rolling back to v0.7.1' <<<"$out" || { echo "after a failed v0.7.2 the rollback did not pick v0.7.1: $out"; return 1; }
  # deploy v0.7.2, roll back, roll back again: v0.7.1, then v0.7.0 — never forward again to v0.7.2
  dep "$d" v0.7.2 >/dev/null 2>&1 || return 1
  out="$(dep "$d" --rollback 2>&1)" || { echo "$out"; return 1; }
  grep -q 'rolling back to v0.7.1' <<<"$out" || { echo "first rollback: $out"; return 1; }
  out="$(dep "$d" --rollback 2>&1)" || { echo "$out"; return 1; }
  grep -q 'rolling back to v0.7.0' <<<"$out" || { echo "a second rollback did not walk back to v0.7.0: $out"; return 1; }
  [ "$(grep -E '^OWLETLY_VERSION=' "$d/.env" | cut -d= -f2)" = v0.7.0 ] || return 1
}
test_deploy_rollback_refuses_a_newer_schema() {
  local d="$work/dep2" out
  deploy_case "$d"
  dep "$d" v0.7.0 >/dev/null 2>&1 || return 1
  dep "$d" v0.7.1 >/dev/null 2>&1 || return 1
  : >"$d/calls.log"
  # v0.7.1 added books 42 (applied); v0.7.0 does not embed it: its owletly-core would refuse the schema and stop
  if out="$(FAKE_EMBEDDED=$'platform 1\nbooks 41\nbooks 42 missing' FAKE_APPLIED=$'platform 1\nbooks 41\nbooks 42' dep "$d" --rollback 2>&1)"; then
    echo "rolled back onto a newer schema: $out"; return 1
  fi
  grep -q 'books 42' <<<"$out" || { echo "the refusal does not name the migration: $out"; return 1; }
  if grep -q '^compose up' "$d/calls.log"; then echo "up ran"; return 1; fi
  [ "$(grep -E '^OWLETLY_VERSION=' "$d/.env" | cut -d= -f2)" = v0.7.1 ] || { echo "the env file does not name the running release again"; return 1; }
  # the same schema: the rollback goes ahead
  out="$(FAKE_EMBEDDED=$'platform 1\nbooks 41' FAKE_APPLIED=$'platform 1\nbooks 41' dep "$d" --rollback 2>&1)" || { echo "$out"; return 1; }
  grep -q 'v0.7.0 is live' <<<"$out" || { echo "$out"; return 1; }
}
test_deploy_verifies_signatures() {
  local d="$work/dep3" out
  deploy_case "$d"
  dep "$d" v0.7.0 >/dev/null 2>&1 || return 1
  # every owletly image by its digest, against this repository's release workflow; never a third-party image
  grep -q 'cosign verify --certificate-identity-regexp ^https://github\\.com/acme/owletly/\\.github/workflows/release\\.yml@refs/tags/v --certificate-oidc-issuer https://token.actions.githubusercontent.com ghcr.io/acme/owletly-core@sha256:' "$d/calls.log" \
    || { echo "no verification of owletly-core by digest"; cat "$d/calls.log"; return 1; }
  if grep -q 'cosign .*pgvector' "$d/calls.log"; then echo "verified a third-party image"; return 1; fi
  grep -q '^compose up -d --no-build --pull never ' "$d/calls.log" || { echo "up may pull again after the check"; return 1; }
  : >"$d/calls.log"
  if out="$(FAKE_COSIGN_FAIL=1 dep "$d" v0.7.1 2>&1)"; then echo "deployed unsigned images: $out"; return 1; fi
  if grep -q '^compose up' "$d/calls.log" || grep -q '^compose run --rm -T backup' "$d/calls.log"; then echo "went on after a failed check"; return 1; fi
  [ "$(grep -E '^OWLETLY_VERSION=' "$d/.env" | cut -d= -f2)" = v0.7.0 ] || return 1
  # no repository to verify against: refused, unless the deploy workflow passes it
  sed -i '/^OWLETLY_RELEASE_REPOSITORY=/d' "$d/.env"
  if dep "$d" v0.7.1 >/dev/null 2>&1; then echo "deployed without knowing the signing repository"; return 1; fi
  OWLETLY_RELEASE_REPOSITORY=acme/owletly dep "$d" v0.7.1 >/dev/null 2>&1 || { echo "the workflow's repository was not used"; return 1; }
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
# review 2026-12-08: the internet-facing mail server shares no network with the monitoring stack (Grafana, the
# unauthenticated VictoriaMetrics and VictoriaLogs): only backend (core) and mail (the gate, Alertmanager)
assert set(nets("mail")) == {"backend", "mail"}, f"the mail server is on {on}"
' || return 1
  # review 2026-12-08: Grafana trusts the Remote-User header (auth proxy) from Caddy only: its whitelist is Caddy's fixed
  # address on the one network Grafana is on, and nothing but Caddy and the monitoring UIs Caddy proxies joins it
  OWLETLY_ENV_FILE="$f" "$prod/compose.sh" --profile mail --profile tools config --format json | python3 -c '
import json, sys
c = json.load(sys.stdin)
d = c["services"]
nets = lambda s: d[s].get("networks") or {}
g = nets("grafana")
assert list(g) == ["monui"], f"grafana is on {sorted(g)}"
assert c["networks"]["monui"].get("internal") is True, "monui must be internal"
members = sorted(n for n in d if "monui" in nets(n))
assert members == ["alertmanager", "caddy", "grafana", "victorialogs", "victoriametrics"], f"monui members {members}"
env = d["grafana"]["environment"]
assert env.get("GF_AUTH_PROXY_ENABLED") == "true"
caddy_ip = (nets("caddy").get("monui") or {}).get("ipv4_address")
wl = env.get("GF_AUTH_PROXY_WHITELIST")
assert caddy_ip and wl == caddy_ip, f"whitelist {wl!r} vs caddy {caddy_ip!r}"
' || { echo "Grafana can be signed in to by another container (auth proxy without a whitelist)"; return 1; }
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
# every host that serves pages or an API over TLS sends HSTS (phase-1 review gap: auth. and mon. did not, 2026-12-07);
# the static apps get theirs from deploy/web/headers.ts, the others from the Caddyfile itself
test_caddyfile_hsts() {
  local host body
  # shellcheck disable=SC2016 # the literal Caddyfile placeholder, not a shell expansion
  for host in 'api.{$OWLETLY_DOMAIN}' 'auth.{$OWLETLY_DOMAIN}' 'mon.{$OWLETLY_DOMAIN}' 'mta-sts.{$OWLETLY_DOMAIN}'; do
    body="$(awk -v h="$host {" '$0 == h {c=1; next} c && /^}/ {exit} c' "$prod/caddy/Caddyfile")"
    [ -n "$body" ] || { echo "no site block $host"; return 1; }
    grep -qF 'header >Strict-Transport-Security "max-age=31536000; includeSubDomains"' <<<"$body" || { echo "$host sends no HSTS"; return 1; }
  done
}
# GitHub Actions are pinned by commit SHA (phase-1 review gap, 2026-12-07); a tag in any workflow fails
# owletly.com/pricing is the reviewed, COMMITTED snapshot of billing's public catalogue (never a live read at image build),
# and a release whose snapshot differs from production stops before any image is built (review gap 2026-12-11: the image
# could ship a stale or live-read pricing page without anything noticing)
test_pricing_page_from_committed_snapshot() {
  local df="$prod/web.Dockerfile" rel="$repo/.github/workflows/release.yml"
  grep -Eq '^[[:space:]]*(ARG|ENV)[[:space:]]+OWLETLY_PRICING_API' "$df" && { echo "web.Dockerfile takes OWLETLY_PRICING_API (the site would read a live API)"; return 1; }
  # shellcheck disable=SC2016 # the Dockerfile's literal text, not an expansion
  grep -q 'OWLETLY_PRICING_API= OWLETLY_EDGE_DOMAIN="${OWLETLY_DOMAIN}" npm run build -w @owletly/site' "$df" \
    || { echo "web.Dockerfile does not clear OWLETLY_PRICING_API for the site build"; return 1; }
  grep -q 'test -s apps/site/dist/pricing/index.html' "$df" || { echo "web.Dockerfile does not require the pricing page"; return 1; }
  [ -s "$repo/apps/site/src/pricing/catalog.snapshot.json" ] || { echo "no committed pricing snapshot"; return 1; }
  awk '/^  pricing:/{p=1;next} /^  [a-z]/{p=0} p && /npm run pricing:check -w @owletly\/site/{f=1} END{exit !f}' "$rel" \
    || { echo "release.yml has no pricing job running pricing:check"; return 1; }
  awk '/^  images:/{p=1;next} /^  [a-z]/{p=0} p && /^    needs:.*pricing/{f=1} END{exit !f}' "$rel" \
    || { echo "release.yml builds images without waiting for the pricing check"; return 1; }
}
# every workflow parses and passes actionlint (as CI's deploy job does): release.yml once failed to parse (2026-12-11:
# an unquoted ": " in a run line), which only shows when a tag is pushed
test_workflows_lint() {
  docker run --rm --network none -v "$repo:/repo:ro" -w /repo rhysd/actionlint:latest -color=false
}
test_actions_pinned_by_sha() {
  "$repo/.github/scripts/check-pinned-actions.sh" || return 1
  printf 'jobs:\n  x:\n    steps:\n      - uses: actions/checkout@v5\n' >"$work/unpinned.yml"
  if "$repo/.github/scripts/check-pinned-actions.sh" "$work/unpinned.yml" >/dev/null; then echo "a tag passed the check"; return 1; fi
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
  local slots
  for slots in "mail sms-gateway llm" "  "; do # every slot on, then every slot off
    # shellcheck disable=SC2086 # split on purpose: one word per slot
    set -- $slots
    docker run --rm --network none -e OWLETLY_DOMAIN=owletly.com -e OWLETLY_PROBE_MODULE=https_2xx \
      -e OWLETLY_PROBE_MAIL="${1:-}" -e OWLETLY_PROBE_SMS="${2:-}" -e OWLETLY_PROBE_AI="${3:-}" \
      -v "$prod/monitoring/victoriametrics/scrape.yml:/s.yml:ro" victoriametrics/victoria-metrics:v1.157.0 \
      -promscrape.config=/s.yml -promscrape.config.dryRun -promscrape.config.strictParse || return 1
  done
  docker run --rm --network none -v "$prod/monitoring/vmalert/rules:/rules:ro" victoriametrics/vmalert:v1.157.0 \
    -rule='/rules/*.yml' -dryRun
  docker run --rm --network none -v "$prod/monitoring/blackbox/blackbox.yml:/b.yml:ro" prom/blackbox-exporter:v0.30.0 \
    --config.file=/b.yml --config.check
}
# review 2026-12-08: the mail server, the SMS tunnel and the local model server are probed while traffic goes to them
# (core's SMTP URL, the Android route, the AI profile), or as OWLETLY_MONITOR_* says; the dead man's switch is routed
# to nobody
test_slot_probes_follow_settings() {
  local f="$work/slots.env" out
  "$gen" --env-file "$f" --domain owletly.com >/dev/null
  probe() { OWLETLY_ENV_FILE="$f" "$prod/compose.sh" config --format json | python3 -c '
import json, sys
e = json.load(sys.stdin)["services"]["victoriametrics"]["environment"]
print(" ".join(e.get(k) or "-" for k in ("OWLETLY_PROBE_MAIL", "OWLETLY_PROBE_SMS", "OWLETLY_PROBE_AI")))'; }
  out="$(probe)"; [ "$out" = "- - -" ] || { echo "slots probed with nothing configured: $out"; return 1; }
  set_kv OWLETLY_SMTP_URL 'smtp://no-reply%40owletly.com@mail.owletly.com:587' "$f"
  set_kv OWLETLY_SMS_ANDROID_URL http://sms-gateway:8085 "$f"; set_kv OWLETLY_AI_PROFILE vps-8gb "$f"
  out="$(probe)"; [ "$out" = "mail sms-gateway llm" ] || { echo "slots in use but not probed: $out"; return 1; }
  set_kv OWLETLY_MONITOR_MAIL '' "$f"
  out="$(probe)"; [ "$out" = "- sms-gateway llm" ] || { echo "OWLETLY_MONITOR_MAIL= did not turn the mail probes off: $out"; return 1; }
  grep -q 'alert: Watchdog' "$prod/monitoring/vmalert/rules/owletly.yml" || { echo "no Watchdog rule"; return 1; }
  out="$(render 2>&1)" || { echo "$out"; return 1; }
  grep -q 'receiver: watchdog' <<<"$(grep -A1 'alertname="Watchdog"' <<<"$out")" || { echo "the Watchdog is not routed to the silent receiver: $out"; return 1; }
  grep -q 'Watchdog' "$prod/monitoring/heartbeat.sh" || { echo "the heartbeat does not check the Watchdog"; return 1; }
}
# review 2026-12-08: the nightly backup and deploy.sh's pre-deploy backup share /backups and its staging directory: a
# second run waits for the first (and gives up clearly) instead of deleting the files under it
test_backup_runs_one_at_a_time() {
  local d="$work/bk" out
  mkdir -p "$d/.staging/current/db"; echo keep >"$d/.staging/current/db/owletly.dump"; : >"$d/.backup.lock"
  out="$(docker run --rm --network none -v "$d:/backups" -v "$prod/backup:/s:ro" -e RESTIC_PASSWORD=x -e OWLETLY_BACKUP_LOCK_WAIT=2 \
    --entrypoint bash pgvector/pgvector:pg17 -c 'exec 8>/backups/.backup.lock; flock 8; bash /s/backup.sh; echo "rc=$?"' 2>&1)"
  grep -q 'rc=1' <<<"$out" || { echo "$out"; return 1; }
  grep -q 'another backup still holds' <<<"$out" || { echo "$out"; return 1; }
  [ "$(cat "$d/.staging/current/db/owletly.dump" 2>/dev/null)" = keep ] || { echo "the waiting run deleted the running one's dump"; return 1; }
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

# ───────────────────────── server profiles (D-1122) ─────────────────────────
# the sum of the memory limits the stack can take (every service with its replicas, the mail and SMS slots included;
# one-shots and tools excluded), in MiB
limits_mib() { # env file → MiB
  OWLETLY_ENV_FILE="$1" "$prod/compose.sh" --profile mail --profile sms config --format json | python3 -c '
import json, sys
d = json.load(sys.stdin)["services"]
tot = 0
for n, s in d.items():
    if s.get("restart") == "no":
        continue
    dep = s.get("deploy") or {}
    lim = int(((dep.get("resources") or {}).get("limits") or {}).get("memory") or 0)
    assert lim, f"{n} has no memory limit"
    tot += lim * int(dep.get("replicas", 1))
print(tot // 1048576)'
}
ai_mib() { # deploy/ai/profiles/<name>.env → its model server limit in MiB (the AI engineer's file: read, never edited)
  local v; v="$(get OWLETLY_LLM_MEMORY "$repo/deploy/ai/profiles/$1.env")"
  case "$v" in *g) echo $(( ${v%g} * 1024 )) ;; *m) echo "${v%m}" ;; *) echo 0 ;; esac
}
test_profiles_fit_their_servers() {
  local f="$work/p.env" small large ai8 ai16
  "$gen" --env-file "$f" --domain owletly.com >/dev/null
  [ "$(get OWLETLY_SERVER_PROFILE "$f")" = small ] || { echo "gen-secrets does not default to the small profile"; return 1; }
  small="$(limits_mib "$f")" || return 1
  ai8="$(ai_mib vps-8gb)"
  # an 8 GB VPS reports about 7.75 GiB: the stack and the vps-8gb model at their limits leave >= 0.5 GiB for the kernel
  [ $((small + ai8)) -le 7424 ] || { echo "small profile: stack $small MiB + model $ai8 MiB > 7424 MiB (an 8 GB VPS would overcommit)"; return 1; }
  grep -q 'shared_buffers=512MB' <<<"$(OWLETLY_ENV_FILE="$f" "$prod/compose.sh" config)" || { echo "small profile Postgres settings not applied"; return 1; }
  set_kv OWLETLY_SERVER_PROFILE large "$f"; set_kv OWLETLY_INTEGRATIONS_MODE live "$f"; set_kv OWLETLY_ALPHA '' "$f"
  set_kv OWLETLY_CORE_API_ROLE api "$f"; set_kv OWLETLY_CORE_WORKER_REPLICAS 1 "$f"
  large="$(limits_mib "$f")" || return 1
  ai16="$(ai_mib vps-16gb)"
  [ $((large + ai16)) -le 20480 ] || { echo "large profile (live, separate worker): $large + $ai16 MiB > 20 GiB of a 24 GB server"; return 1; }
  grep -q 'shared_buffers=2GB' <<<"$(OWLETLY_ENV_FILE="$f" "$prod/compose.sh" config)" || { echo "large profile Postgres settings not applied"; return 1; }
  echo "small $small MiB (+ vps-8gb $ai8), large $large MiB (+ vps-16gb $ai16)" >&2
  # a value in .env always wins over the profile; an unknown profile is refused
  set_kv OWLETLY_PG_MEM 3g "$f"
  OWLETLY_ENV_FILE="$f" "$prod/compose.sh" config --format json | python3 -c '
import json, sys
assert json.load(sys.stdin)["services"]["postgres"]["deploy"]["resources"]["limits"]["memory"] == str(3 * 1024 ** 3)' \
    || { echo ".env did not win over the profile"; return 1; }
  set_kv OWLETLY_SERVER_PROFILE huge "$f"
  if OWLETLY_ENV_FILE="$f" "$prod/compose.sh" config >/dev/null 2>&1; then echo "an unknown profile was accepted"; return 1; fi
  if "$gen" --env-file "$f" --check >/dev/null 2>&1; then echo "gen-secrets --check accepted an unknown profile"; return 1; fi
  # Grafana's own alerting engine stays off: vmalert and Alertmanager alert (2026-12-11)
  grep -qF 'GF_UNIFIED_ALERTING_ENABLED: "false"' "$prod/compose.yml" || { echo "Grafana's alerting engine is on"; return 1; }
}
test_gen_check_images_and_android() {
  local f="$work/g7.env"
  "$gen" --env-file "$f" >/dev/null
  [ "$(get OWLETLY_IMAGES "$f")" = registry ] || { echo "OWLETLY_IMAGES does not default to registry"; return 1; }
  cp -p "$f" "$f.case"; set_kv OWLETLY_IMAGES local "$f.case"
  if "$gen" --env-file "$f.case" --check >/dev/null 2>&1; then echo "local images with signature checks on were accepted"; return 1; fi
  set_kv OWLETLY_VERIFY_SIGNATURES off "$f.case"
  "$gen" --env-file "$f.case" --check >/dev/null || { echo "local unsigned images refused in the alpha"; return 1; }
  set_kv OWLETLY_INTEGRATIONS_MODE live "$f.case"; set_kv OWLETLY_ALPHA '' "$f.case"
  if "$gen" --env-file "$f.case" --check >/dev/null 2>&1; then echo "local images accepted in live mode"; return 1; fi
  # D-1126: the Android phone route is alpha-only; a live server with it is refused before anything changes
  cp -p "$f" "$f.case"; set_kv OWLETLY_INTEGRATIONS_MODE live "$f.case"; set_kv OWLETLY_ALPHA '' "$f.case"
  set_kv OWLETLY_CORE_API_ROLE api "$f.case"; set_kv OWLETLY_CORE_WORKER_REPLICAS 1 "$f.case"
  "$gen" --env-file "$f.case" --check >/dev/null || { "$gen" --env-file "$f.case" --check; return 1; }
  set_kv OWLETLY_SMS_ANDROID_URL http://sms-gateway:8085 "$f.case"
  local out; out="$("$gen" --env-file "$f.case" --check 2>&1)" && { echo "the Android route was accepted in live mode"; return 1; }
  grep -q 'alpha-only' <<<"$out" || { echo "no plain reason: $out"; return 1; }
}
test_gen_check_platform_credentials() {
  # D-1676: .env.example §5.7 lists every platform credential, compose.yml passes each to core-api / core-worker and
  # --check knows each; a block is all or nothing; formats are checked; live mode refuses test keys and test-looking
  # secrets; a retired OWLETLY_CONNECT_* name is refused. Names appear in the output, values never.
  local f="$work/g8.env" n kv bad out names
  "$gen" --env-file "$f" >/dev/null
  names="$(sed -n '/^# 5.7 /,/^# ─/p' "$prod/.env.example" | grep -oE '^# OWLETLY_[A-Z0-9_]+=' | sed 's/^# //; s/=$//')"
  [ "$(wc -l <<<"$names")" -ge 40 ] || { echo "the template lists only $(wc -l <<<"$names") credential variables"; return 1; }
  for n in $names; do
    grep -qF "    $n: \${$n:-}" "$prod/compose.yml" || { echo "$n is not passed to core in compose.yml"; return 1; }
    grep -qF "$n" "$gen" || { echo "$n is unknown to gen-secrets.sh --check"; return 1; }
  done
  # a complete, well-formed set passes in the alpha (sandbox values are fine there); the SIP host may be a bracketed IPv6
  # address with a port, as the Go validator (config.PlatformCredentials) accepts it
  cp -p "$f" "$f.case"
  for kv in OWLETLY_META_APP_ID=123456789012 OWLETLY_META_APP_SECRET=test-app-secret-0001 OWLETLY_STRIPE_SECRET_KEY=sk_test_Qm9ndXNLZXlGb3JUZXN0cw \
    OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET=whsec_Qm9ndXNDb25uZWN0,whsec_Qm9ndXNPbGQ OWLETLY_SHOPIFY_CLIENT_ID=shp-id OWLETLY_SHOPIFY_CLIENT_SECRET=shpss-9f8e7d \
    "OWLETLY_SIP_HOST=[2001:db8::1]:5060" OWLETLY_SIP_USERNAME=owletly-sip OWLETLY_SIP_PASSWORD=sip-pass-9f8e7d \
    OWLETLY_WHOP_CLIENT_ID=app_9f8e7d OWLETLY_WHOP_CLIENT_SECRET=whop-9f8e7d OWLETLY_WHOP_WEBHOOK_SECRET=ws_Qm9ndXNXaG9wOWY4ZTdk; do
    set_kv "${kv%%=*}" "${kv#*=}" "$f.case"
  done
  chmod 600 "$f.case"
  "$gen" --env-file "$f.case" --check >/dev/null || { "$gen" --env-file "$f.case" --check; return 1; }
  # half a block, malformed keys, a retired name: refused, each naming the variable and never its value
  for bad in "OWLETLY_BKASH_APP_KEY=9z4k2m" "OWLETLY_STRIPE_SECRET_KEY=not-a-key" "OWLETLY_META_APP_ID=my-app" "OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET=nothing-signed" \
    "OWLETLY_BKASH_API_VERSION=v3" "OWLETLY_SIP_HOST=sip://x" "OWLETLY_SIP_HOST=2001:db8::1:5060" "OWLETLY_WHOP_WEBHOOK_SECRET=not-a-whop-secret" \
    "OWLETLY_CONNECT_META_APP_SECRET=sealed-flow-leftover"; do
    cp -p "$f.case" "$f.bad"; set_kv "${bad%%=*}" "${bad#*=}" "$f.bad"; chmod 600 "$f.bad"
    if out="$("$gen" --env-file "$f.bad" --check 2>&1)"; then echo "accepted $bad"; return 1; fi
    grep -qF -- "${bad%%=*}" <<<"$out" || { echo "does not name ${bad%%=*}: $out"; return 1; }
    if [ "${bad%%=*}" != OWLETLY_BKASH_API_VERSION ] && grep -qF -- "${bad#*=}" <<<"$out"; then echo "printed the value of ${bad%%=*}"; return 1; fi
  done
  cp -p "$f.case" "$f.bad"; set_kv OWLETLY_BKASH_APP_KEY 9z4k2m "$f.bad"; chmod 600 "$f.bad"
  out="$("$gen" --env-file "$f.bad" --check 2>&1)" || true
  want_all "$out" 'OWLETLY_BKASH_APP_SECRET' 'OWLETLY_BKASH_USERNAME' 'OWLETLY_BKASH_PASSWORD' 'all or nothing' || return 1
  # live mode: the Stripe test key and the test-looking app secret are refused; live-looking values pass
  set_kv OWLETLY_INTEGRATIONS_MODE live "$f.case"; set_kv OWLETLY_ALPHA '' "$f.case"
  set_kv OWLETLY_CORE_API_ROLE api "$f.case"; set_kv OWLETLY_CORE_WORKER_REPLICAS 1 "$f.case"; chmod 600 "$f.case"
  if out="$("$gen" --env-file "$f.case" --check 2>&1)"; then echo "live mode accepted test values"; return 1; fi
  want_all "$out" 'OWLETLY_STRIPE_SECRET_KEY is a test key' 'OWLETLY_META_APP_SECRET holds a test' || return 1
  set_kv OWLETLY_STRIPE_SECRET_KEY sk_live_Qm9ndXNLZXlGb3JUZXN0cw "$f.case"; set_kv OWLETLY_META_APP_SECRET a1b2c3d4e5f60718293a4b5c6d7e8f90 "$f.case"; chmod 600 "$f.case"
  "$gen" --env-file "$f.case" --check >/dev/null || { "$gen" --env-file "$f.case" --check; return 1; }
  # public identifiers are never judged as test values — the same list config/credentials.go marks `public`, so what
  # --check passes starts (the SSLCommerz sandbox store is literally "testbox"); the secret beside one still is
  for kv in OWLETLY_SSLCOMMERZ_STORE_ID=testbox OWLETLY_SSLCOMMERZ_STORE_PASSWD=owletlylive@ssl OWLETLY_SMS_TWILIO_ACCOUNT_SID=test-sid OWLETLY_SMS_TWILIO_AUTH_TOKEN=tw-9f8e7d; do
    set_kv "${kv%%=*}" "${kv#*=}" "$f.case"
  done
  chmod 600 "$f.case"
  "$gen" --env-file "$f.case" --check >/dev/null 2>&1 || { echo "live mode refused public identifiers:"; "$gen" --env-file "$f.case" --check 2>/dev/null; return 1; }
  set_kv OWLETLY_SSLCOMMERZ_STORE_PASSWD testbox@ssl "$f.case"; chmod 600 "$f.case"
  if out="$("$gen" --env-file "$f.case" --check 2>&1)"; then echo "live mode accepted the sandbox store password"; return 1; fi
  want_all "$out" 'OWLETLY_SSLCOMMERZ_STORE_PASSWD holds a test' || return 1
  if grep -q 'OWLETLY_SSLCOMMERZ_STORE_ID holds' <<<"$out"; then echo "judged the public store id"; return 1; fi
}
test_gen_check_staging_set() {
  # the staging set (deploy.md §7.3; D-1676, accounts-and-secrets.md §1.4): live mode on a domain with a `staging` label
  # or a reserved test domain is the mirror image of a live server — the TEST credentials a live server refuses pass,
  # the live Stripe keys it needs are refused, and images built on the machine are allowed. A look-alike domain
  # (owletly-staging.com) and the production names are live servers. Names appear in the output, values never.
  local f="$work/g9.env" kv out d
  "$gen" --env-file "$f" --domain staging.owletly.com >/dev/null
  for kv in OWLETLY_INTEGRATIONS_MODE=live OWLETLY_ALPHA= OWLETLY_CORE_API_ROLE=api OWLETLY_CORE_WORKER_REPLICAS=1 \
    OWLETLY_STRIPE_SECRET_KEY=sk_test_Qm9ndXNLZXlGb3JUZXN0cw OWLETLY_STRIPE_PUBLISHABLE_KEY=pk_test_Qm9ndXNLZXlGb3JUZXN0cw \
    OWLETLY_META_APP_ID=123456789012 OWLETLY_META_APP_SECRET=test-app-secret-0001 OWLETLY_BKASH_APP_KEY=sandbox-9z4k2m \
    OWLETLY_BKASH_APP_SECRET=sandbox-s3cr3t OWLETLY_BKASH_USERNAME=sandboxTokenizedUser02 OWLETLY_BKASH_PASSWORD=sandbox-pass; do
    set_kv "${kv%%=*}" "${kv#*=}" "$f"
  done
  chmod 600 "$f"
  "$gen" --env-file "$f" --check >/dev/null || { echo "the staging set refused TEST credentials:"; "$gen" --env-file "$f" --check; return 1; }
  # a workstation staging set: a reserved test domain, local unsigned images in live mode
  cp -p "$f" "$f.ws"; set_kv OWLETLY_DOMAIN staging.owletly.test "$f.ws"; set_kv OWLETLY_IMAGES local "$f.ws"; set_kv OWLETLY_VERIFY_SIGNATURES off "$f.ws"; chmod 600 "$f.ws"
  "$gen" --env-file "$f.ws" --check >/dev/null || { echo "the workstation staging set (local images) was refused:"; "$gen" --env-file "$f.ws" --check; return 1; }
  # a live key never reaches the staging set
  for kv in OWLETLY_STRIPE_SECRET_KEY=sk_live_Qm9ndXNLZXlGb3JUZXN0cw OWLETLY_STRIPE_PUBLISHABLE_KEY=pk_live_Qm9ndXNLZXlGb3JUZXN0cw; do
    cp -p "$f" "$f.bad"; set_kv "${kv%%=*}" "${kv#*=}" "$f.bad"; chmod 600 "$f.bad"
    if out="$("$gen" --env-file "$f.bad" --check 2>&1)"; then echo "the staging set accepted ${kv%%=*} live"; return 1; fi
    want_all "$out" "${kv%%=*} is a LIVE key on a staging domain" 'TEST credentials only' || return 1
    if grep -qF -- "${kv#*=}" <<<"$out"; then echo "printed the value of ${kv%%=*}"; return 1; fi
  done
  # formats and all-or-nothing still hold there
  cp -p "$f" "$f.bad"; set_kv OWLETLY_BKASH_PASSWORD '' "$f.bad"; chmod 600 "$f.bad"
  out="$("$gen" --env-file "$f.bad" --check 2>&1)" && { echo "half a bKash block accepted on the staging set"; return 1; }
  grep -q 'all or nothing' <<<"$out" || { echo "$out"; return 1; }
  # not a staging domain: a look-alike label and the production names are live servers — test values and local images refused
  for d in owletly-staging.com owletly.com; do
    cp -p "$f.ws" "$f.bad"; set_kv OWLETLY_DOMAIN "$d" "$f.bad"; chmod 600 "$f.bad"
    if out="$("$gen" --env-file "$f.bad" --check 2>&1)"; then echo "$d passed as a staging set"; return 1; fi
    want_all "$out" 'OWLETLY_STRIPE_SECRET_KEY is a test key' 'OWLETLY_META_APP_SECRET holds a test' 'OWLETLY_IMAGES=local in live mode' || return 1
  done
  # the alpha (simulator mode) on a staging domain is not the staging set: nothing of the live rules applies, sandbox values pass anyway
  cp -p "$f" "$f.sim"; set_kv OWLETLY_INTEGRATIONS_MODE simulator "$f.sim"; set_kv OWLETLY_ALPHA 1 "$f.sim"
  set_kv OWLETLY_CORE_API_ROLE all "$f.sim"; set_kv OWLETLY_CORE_WORKER_REPLICAS 0 "$f.sim"; set_kv OWLETLY_STRIPE_SECRET_KEY sk_live_Qm9ndXNLZXlGb3JUZXN0cw "$f.sim"; chmod 600 "$f.sim"
  "$gen" --env-file "$f.sim" --check >/dev/null || { "$gen" --env-file "$f.sim" --check; return 1; }
}
test_gen_check_nagad_keys_and_live_warnings() {
  # the Nagad keys are what the adapter parses (gen-secrets nagad_key = config.nagadPrivateKey / nagadPGPublicKey =
  # wallet keyDER + x509): the padded standard base64 of the key's DER on one line — the private key RSA as PKCS#8 or
  # PKCS#1, the public key RSA as X.509 SubjectPublicKeyInfo. Base64 of the PEM text (the old `base64 -w0 key.pem`
  # advice, which the adapter never read), a PEM on one line, the URL alphabet, unpadded base64, an inner space,
  # trailing bytes, an EC key, a PKCS#1 public key and the keys swapped are refused naming the variable and never its
  # value. Keys are generated here (openssl), never committed. In live mode — and on the staging set — every provider
  # with NOTHING set is a warning on stderr naming the provider, its variables and what stays off, while the file stays
  # valid; a half-set provider is still a problem; simulator mode (the alpha) warns of nothing.
  local f="$work/g10.env" out kv p priv pub pkcs1 pkcs1pub ec ecpub unpadded
  "$gen" --env-file "$f" >/dev/null
  openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048 -out "$work/g10.pem" 2>/dev/null
  openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -out "$work/g10-ec.pem" 2>/dev/null
  priv="$(openssl pkcs8 -topk8 -nocrypt -in "$work/g10.pem" -outform DER | base64 -w0)"                      # PKCS#8 (the documented command)
  pkcs1="$( { openssl rsa -in "$work/g10.pem" -traditional -outform DER || openssl rsa -in "$work/g10.pem" -outform DER; } 2>/dev/null | base64 -w0)" # PKCS#1 (openssl 3 / 1.1)
  openssl pkey -in "$work/g10.pem" -pubout -out "$work/g10-pub.pem"
  pub="$(openssl pkey -pubin -in "$work/g10-pub.pem" -outform DER | base64 -w0)"                              # SubjectPublicKeyInfo (the documented command)
  pkcs1pub="$(openssl rsa -in "$work/g10.pem" -pubout -RSAPublicKey_out -outform DER 2>/dev/null | base64 -w0)"
  ec="$(openssl pkcs8 -topk8 -nocrypt -in "$work/g10-ec.pem" -outform DER | base64 -w0)"; ecpub="$(openssl pkey -in "$work/g10-ec.pem" -pubout -outform DER | base64 -w0)"
  [[ "$priv" == MII*IBADANBgkqhkiG9w0BAQEFAASC* && "$pkcs1" == MII*IBAAKCAQ* && "$pub" == MII*ANBgkqhkiG9w0BAQEFAAOC* ]] || { echo "openssl wrote unexpected structures"; return 1; }
  unpadded="${priv%%=*}"; [ "$unpadded" != "$priv" ] || unpadded="$( { base64 -d <<<"$priv"; printf '\0'; } | base64 -w0 | tr -d =)" # a DER length divisible by three has no padding to drop
  for kv in OWLETLY_NAGAD_MERCHANT_ID=683002007104225 "OWLETLY_NAGAD_PRIVATE_KEY=$priv" "OWLETLY_NAGAD_PG_PUBLIC_KEY=$pub"; do set_kv "${kv%%=*}" "${kv#*=}" "$f"; done
  chmod 600 "$f"
  "$gen" --env-file "$f" --check >/dev/null 2>&1 || { "$gen" --env-file "$f" --check; return 1; }
  cp -p "$f" "$f.p1"; set_kv OWLETLY_NAGAD_PRIVATE_KEY "$pkcs1" "$f.p1"; chmod 600 "$f.p1"
  "$gen" --env-file "$f.p1" --check >/dev/null 2>&1 || { echo "PKCS#1 private key refused:"; "$gen" --env-file "$f.p1" --check; return 1; }
  for kv in "OWLETLY_NAGAD_PRIVATE_KEY=$(base64 -w0 "$work/g10.pem")" "OWLETLY_NAGAD_PG_PUBLIC_KEY=$(base64 -w0 "$work/g10-pub.pem")" \
    "OWLETLY_NAGAD_PRIVATE_KEY=$(tr -d '\n' <"$work/g10.pem")" "OWLETLY_NAGAD_PRIVATE_KEY=$(tr '+/' '-_' <<<"$priv")" "OWLETLY_NAGAD_PRIVATE_KEY=$unpadded" \
    "OWLETLY_NAGAD_PRIVATE_KEY=${priv:0:40} ${priv:40}" "OWLETLY_NAGAD_PRIVATE_KEY=$( { base64 -d <<<"$priv"; printf '\0'; } | base64 -w0)" \
    "OWLETLY_NAGAD_PRIVATE_KEY=$ec" "OWLETLY_NAGAD_PG_PUBLIC_KEY=$ecpub" "OWLETLY_NAGAD_PG_PUBLIC_KEY=$pkcs1pub" "OWLETLY_NAGAD_PG_PUBLIC_KEY=$priv" "OWLETLY_NAGAD_PRIVATE_KEY=$pub" \
    "OWLETLY_NAGAD_PRIVATE_KEY=not a key!" "OWLETLY_NAGAD_PG_PUBLIC_KEY=MIIB*broken" "OWLETLY_NAGAD_PRIVATE_KEY=QUJDREVG"; do
    cp -p "$f" "$f.bad"; set_kv "${kv%%=*}" "${kv#*=}" "$f.bad"; chmod 600 "$f.bad"
    if out="$("$gen" --env-file "$f.bad" --check 2>&1)"; then echo "accepted ${kv%%=*}=${kv#*=}"; return 1; fi
    want_all "$out" "${kv%%=*} must be the key as the base64 of its DER on one line" || return 1
    if grep -qF -- "${kv#*=}" <<<"$out"; then echo "printed the value of ${kv%%=*}"; return 1; fi
  done
  rm -f "$work/g10.pem" "$work/g10-pub.pem" "$work/g10-ec.pem"
  # live mode: Nagad is whole, every other provider is unset → one warning each on stderr; stdout carries only the verdict
  set_kv OWLETLY_INTEGRATIONS_MODE live "$f"; set_kv OWLETLY_ALPHA '' "$f"; set_kv OWLETLY_CORE_API_ROLE api "$f"; set_kv OWLETLY_CORE_WORKER_REPLICAS 1 "$f"; chmod 600 "$f"
  out="$("$gen" --env-file "$f" --check 2>"$work/g10.err")" || { echo "live mode with one whole provider was refused: $out"; cat "$work/g10.err"; return 1; }
  grep -q 'is valid' <<<"$out" || { echo "$out"; return 1; }
  if grep -q warning <<<"$out"; then echo "warnings went to stdout"; return 1; fi
  for p in meta stripe bkash sslcommerz shopify woocommerce daraz amazon whop google aliexpress sms_sslwireless sms_alphasms sms_twilio sip; do
    grep -q "warning: $p is not configured" "$work/g10.err" || { echo "no warning for $p:"; cat "$work/g10.err"; return 1; }
  done
  if grep -q 'warning: nagad' "$work/g10.err"; then echo "warned about the configured provider"; return 1; fi
  [ "$(grep -c 'warning: ' "$work/g10.err")" = 15 ] || { echo "$(grep -c 'warning: ' "$work/g10.err") warnings, want 15"; cat "$work/g10.err"; return 1; }
  want_all "$(cat "$work/g10.err")" 'OWLETLY_STRIPE_SECRET_KEY' 'Stripe Connect' 'OWLETLY_META_APP_ID, OWLETLY_META_APP_SECRET' 'stays off in live mode' \
    'connect.shopify.enabled' 'connect.google_merchant.enabled' || return 1
  if grep -q 'connect\.google\.enabled' "$work/g10.err"; then echo "named a flag that does not exist (connect's platform id is google_merchant)"; return 1; fi
  if grep -qF -- "$priv" "$work/g10.err"; then echo "printed a value"; return 1; fi
  # a half-set provider is a problem, not a warning
  cp -p "$f" "$f.half"; set_kv OWLETLY_STRIPE_SECRET_KEY '' "$f.half"; set_kv OWLETLY_STRIPE_PUBLISHABLE_KEY pk_live_Qm9ndXNLZXlGb3JUZXN0cw "$f.half"; chmod 600 "$f.half"
  if out="$("$gen" --env-file "$f.half" --check 2>&1)"; then echo "accepted half a Stripe block"; return 1; fi
  want_all "$out" 'stripe: set OWLETLY_STRIPE_SECRET_KEY too' || return 1
  if grep -q 'warning: stripe' <<<"$out"; then echo "a half-set provider was only a warning"; return 1; fi
  # the staging set warns the same way; simulator mode never
  cp -p "$f" "$f.stg"; set_kv OWLETLY_DOMAIN staging.owletly.com "$f.stg"; chmod 600 "$f.stg"
  "$gen" --env-file "$f.stg" --check >/dev/null 2>"$work/g10.stg" || { cat "$work/g10.stg"; return 1; }
  grep -q 'warning: stripe is not configured' "$work/g10.stg" || { echo "the staging set did not warn:"; cat "$work/g10.stg"; return 1; }
  set_kv OWLETLY_INTEGRATIONS_MODE simulator "$f"; set_kv OWLETLY_ALPHA 1 "$f"; set_kv OWLETLY_CORE_API_ROLE all "$f"; set_kv OWLETLY_CORE_WORKER_REPLICAS 0 "$f"; chmod 600 "$f"
  "$gen" --env-file "$f" --check >/dev/null 2>"$work/g10.sim" || { cat "$work/g10.sim"; return 1; }
  [ ! -s "$work/g10.sim" ] || { echo "simulator mode warned:"; cat "$work/g10.sim"; return 1; }
}
test_deploy_local_images() {
  local d="$work/dep4" out
  deploy_case "$d"
  printf 'OWLETLY_IMAGES=local\nOWLETLY_VERIFY_SIGNATURES=off\n' >>"$d/.env"
  dep "$d" v0.7.0 >/dev/null 2>&1 || { cat "$d/calls.log"; return 1; }
  if grep -qE '^compose pull|^cosign' "$d/calls.log"; then echo "local images were pulled or verified"; return 1; fi
  grep -q '^compose up -d --no-build --pull never ' "$d/calls.log" || { echo "up did not run"; return 1; }
  : >"$d/calls.log"
  if out="$(FAKE_MISSING=owletly-web dep "$d" v0.7.1 2>&1)"; then echo "deployed with an image missing: $out"; return 1; fi
  grep -q 'not on this server' <<<"$out" || { echo "$out"; return 1; }
  if grep -q '^compose up' "$d/calls.log"; then echo "up ran with an image missing"; return 1; fi
  [ "$(grep -E '^OWLETLY_VERSION=' "$d/.env" | cut -d= -f2)" = v0.7.0 ] || return 1
}

# ───────────────────────── staging.sh (the staging set, deploy.md §7.3) ─────────────────────────
stage() { OWLETLY_STAGING_DIR="$1" "$prod/staging.sh" "${@:2}"; }
test_staging_dry_run() {
  # --dry-run writes and checks the env file, prints the plan and runs nothing (no docker)
  local d="$work/staging" f="$work/staging/.env" out n kv jwt
  # registry images need the release tag; the production names are never a staging domain; a public host needs ACME
  if out="$(stage "$d" up --dry-run --domain staging.example.org --origin-port :28443 2>&1)"; then echo "accepted up without --version: $out"; return 1; fi
  grep -q -- '--version' <<<"$out" || { echo "$out"; return 1; }
  if out="$(stage "$d" up --dry-run --version v0.8.0 --domain owletly.com 2>&1)"; then echo "accepted the production domain"; return 1; fi
  grep -q 'never the production names' <<<"$out" || { echo "$out"; return 1; }
  # a look-alike label is not a staging domain (the rule owletly-core's config.StagingSet and gen-secrets.sh apply)
  if stage "$d" up --dry-run --version v0.8.0 --domain owletly-staging.com --origin-port :28443 >/dev/null 2>&1; then echo "accepted a look-alike staging domain"; return 1; fi
  if stage "$d" up --dry-run --version v0.8.0 --domain staging.example.org >/dev/null 2>&1; then echo "accepted a public host without --acme-email"; return 1; fi
  [ ! -f "$f" ] || { echo "a refused up wrote the env file"; return 1; }
  # a tunnel or workstation set: loopback binds and Caddy's CA; live mode, split roles, no alpha acknowledgement,
  # signed registry images, the campaign's credential slots written empty
  out="$(stage "$d" up --dry-run --version v0.8.0 --domain staging.example.org --origin-port :28443 --release-repository acme/owletly 2>&1)" || { echo "$out"; return 1; }
  [ "$(stat -c %a "$f")" = 600 ] || { echo "mode $(stat -c %a "$f")"; return 1; }
  for kv in OWLETLY_INTEGRATIONS_MODE=live OWLETLY_ALPHA= OWLETLY_CORE_API_ROLE=api OWLETLY_CORE_WORKER_REPLICAS=1 \
    OWLETLY_DOMAIN=staging.example.org OWLETLY_ORIGIN_PORT=:28443 OWLETLY_VERSION=v0.8.0 OWLETLY_IMAGES=registry \
    OWLETLY_VERIFY_SIGNATURES=on OWLETLY_HTTPS_BIND=127.0.0.1:28443 OWLETLY_HTTP_BIND=127.0.0.1:28080 OWLETLY_CADDY_GLOBAL=local_certs \
    OWLETLY_RELEASE_REPOSITORY=acme/owletly OWLETLY_SERVER_NAME=staging OWLETLY_NETWORK=owletly-staging OWLETLY_STRIPE_SECRET_KEY= OWLETLY_META_APP_SECRET=; do
    [ "$(get "${kv%%=*}" "$f")" = "${kv#*=}" ] || { echo "$kv: got '$(get "${kv%%=*}" "$f")'"; return 1; }
  done
  want_all "$out" 'DRY RUN' '+ deploy.sh v0.8.0' 'live mode, api + worker, registry images' || return 1
  "$gen" --env-file "$f" --check >/dev/null || return 1
  for n in "${secrets[@]}"; do if grep -qF -- "$(get "$n" "$f")" <<<"$out"; then echo "printed $n"; return 1; fi; done
  # the credential slots are exactly .env.example §5.7 (what owletly-core reads, D-1676): every name once, no other
  local names slots
  names="$(sed -n '/^# 5.7 /,/^# ─/p' "$prod/.env.example" | grep -oE '^# OWLETLY_[A-Z0-9_]+=' | sed 's/^# //; s/=$//' | sort)"
  slots="$(sed -n '/^# --- sandbox campaign TEST credentials/,$p' "$f" | grep -oE '^OWLETLY_[A-Z0-9_]+=' | sed 's/=$//' | sort)"
  [ "$(wc -l <<<"$names")" -ge 40 ] && [ "$names" = "$slots" ] || { echo "the credential slots differ from .env.example §5.7:"; diff <(echo "$names") <(echo "$slots"); return 1; }
  # the holders fill TEST credentials: the values a live server refuses pass here (gen-secrets.sh --check knows the
  # staging set by its domain; owletly-core's config.StagingSet does the same at start)
  for kv in OWLETLY_STRIPE_SECRET_KEY=sk_test_Qm9ndXNLZXlGb3JUZXN0cw OWLETLY_STRIPE_PUBLISHABLE_KEY=pk_test_Qm9ndXNLZXlGb3JUZXN0cw \
    OWLETLY_META_APP_ID=123456789012 OWLETLY_META_APP_SECRET=test-app-secret-0001; do set_kv "${kv%%=*}" "${kv#*=}" "$f"; done
  chmod 600 "$f"
  out="$(stage "$d" up --dry-run --version v0.8.0 2>&1)" || { echo "the staging set refused TEST credentials: $out"; return 1; }
  "$gen" --env-file "$f" --check >/dev/null || { "$gen" --env-file "$f" --check; return 1; }
  if grep -q 'sk_test_Qm9ndXNLZXlGb3JUZXN0cw\|test-app-secret-0001' <<<"$out"; then echo "printed a credential"; return 1; fi
  # a second up keeps the secret set and the slots (one gen-secrets set per staging set), moves the version
  jwt="$(get OWLETLY_JWT_SECRET "$f")"
  out="$(stage "$d" up --dry-run --version v0.8.1 2>&1)" || { echo "a second up (settings from the env file) failed: $out"; return 1; }
  [ "$(get OWLETLY_JWT_SECRET "$f")" = "$jwt" ] && [ "$(get OWLETLY_VERSION "$f")" = v0.8.1 ] || { echo "a second up rotated the secrets or lost the version"; return 1; }
  [ "$(grep -c '^OWLETLY_STRIPE_SECRET_KEY=' "$f")" = 1 ] || { echo "the credential slots were written twice"; return 1; }
  # the lab, status and destroy plans
  out="$(OWLETLY_STAGING_DRY_RUN=1 stage "$d" lab 2>&1)" || { echo "$out"; return 1; }
  want_all "$out" 'gate/user.sh add staging-admin ops@staging.example.org admins' 'cli admin create --email ops@staging.example.org' \
    'cli workspace create --name Owletly Lab --slug owletly-lab --owner-email lab@staging.example.org' '--profile team' || return 1
  out="$(OWLETLY_STAGING_DRY_RUN=1 stage "$d" status 2>&1)" || { echo "$out"; return 1; }
  want_all "$out" 'cli alpha status' '+ smoke.sh' || return 1
  out="$(OWLETLY_STAGING_DRY_RUN=1 stage "$d" destroy 2>&1)" || { echo "$out"; return 1; }
  want_all "$out" 'down -v --remove-orphans' 'gate/user.sh remove staging-admin' "+ rm -rf $d" || return 1
  [ -f "$f" ] || { echo "the dry run destroyed the env file"; return 1; }
  # TEST credentials only: a live Stripe key is refused before anything runs, and never printed — by staging.sh, and by
  # gen-secrets.sh --check alone (deploy.sh runs it again on the server)
  set_kv OWLETLY_STRIPE_SECRET_KEY sk_live_0000000000 "$f"; chmod 600 "$f"
  if out="$(stage "$d" up --dry-run --version v0.8.0 2>&1)"; then echo "accepted a live Stripe key"; return 1; fi
  grep -q 'LIVE Stripe key' <<<"$out" || { echo "$out"; return 1; }
  if grep -q 'sk_live_0000000000' <<<"$out"; then echo "printed the key"; return 1; fi
  if out="$("$gen" --env-file "$f" --check 2>&1)"; then echo "gen-secrets.sh --check accepted a live key on the staging set"; return 1; fi
  grep -q 'OWLETLY_STRIPE_SECRET_KEY is a LIVE key on a staging domain' <<<"$out" || { echo "$out"; return 1; }
  if grep -q 'sk_live_0000000000' <<<"$out"; then echo "gen-secrets.sh printed the key"; return 1; fi
  # local images (a workstation, rehearse.sh staging): built here, no deploy.sh; the env file passes the real check
  # (gen-secrets.sh allows local images on a staging domain), and the note says why
  out="$(stage "$work/staging-local" up --dry-run --images local --domain staging.owletly.test --origin-port :28443 2>&1)" || { echo "$out"; return 1; }
  want_all "$out" '+ compose.sh build core-api' '+ compose.sh up -d --no-build --wait' '+ smoke.sh' 'NOTE local, unsigned images' || return 1
  if grep -q 'deploy.sh' <<<"$out"; then echo "local images went through deploy.sh"; return 1; fi
  [ "$(get OWLETLY_IMAGES "$work/staging-local/.env")" = local ] && [ "$(get OWLETLY_IMAGE_PREFIX "$work/staging-local/.env")" = owletly-staging ] || { echo "local images: env file"; return 1; }
  "$gen" --env-file "$work/staging-local/.env" --check >/dev/null || { "$gen" --env-file "$work/staging-local/.env" --check; return 1; }
  # never on the production server: refused next to a deploy/prod/.env that names the production domain
  local copy="$work/prodhost"; mkdir -p "$copy"
  cp "$prod/staging.sh" "$prod/gen-secrets.sh" "$copy/"
  printf 'OWLETLY_DOMAIN=owletly.com\n' >"$copy/.env"; chmod 600 "$copy/.env"
  if out="$(OWLETLY_STAGING_DIR="$work/staging-p" "$copy/staging.sh" up --dry-run --version v0.8.0 --domain staging.example.org --origin-port :28443 2>&1)"; then
    echo "ran on a production host"; return 1
  fi
  grep -q 'this is a production server' <<<"$out" || { echo "$out"; return 1; }
  [ ! -d "$work/staging-p" ] || { echo "wrote a staging directory on a production host"; return 1; }
}
test_staging_compose_config() {
  # the staging env file through compose.sh exactly as staging.sh runs it: live mode, api + worker, the staging names,
  # and nothing published beyond 127.0.0.1 (a tunnel or a workstation reaches it)
  local d="$work/staging-cfg" f="$work/staging-cfg/.env"
  stage "$d" up --dry-run --version v0.8.0 --domain staging.example.org --origin-port :28443 >/dev/null 2>&1 || { echo "staging.sh up --dry-run failed"; return 1; }
  OWLETLY_ENV_FILE="$f" OWLETLY_COMPOSE_PROJECT=owletly-staging OWLETLY_COMPOSE_EXTRA=rehearse.compose.yml "$prod/compose.sh" config --format json | python3 -c '
import json, sys
c = json.load(sys.stdin)
d = c["services"]
env = d["core-api"]["environment"]
assert env["OWLETLY_INTEGRATIONS_MODE"] == "live", env["OWLETLY_INTEGRATIONS_MODE"]
assert env["OWLETLY_ALPHA"] == "", repr(env["OWLETLY_ALPHA"])
assert env["OWLETLY_PUBLIC_BASE_URL"] == "https://pay.staging.example.org:28443", env["OWLETLY_PUBLIC_BASE_URL"]
assert d["core-api"]["command"] == ["--role=api"], d["core-api"]["command"]
assert d["core-worker"]["deploy"]["replicas"] == 1, d["core-worker"]["deploy"]
for name, s in d.items():
    for p in s.get("ports") or []:
        assert p.get("host_ip") == "127.0.0.1", (name, p)
assert c.get("name") == "owletly-staging", c.get("name")
' || return 1
}

# ───────────────────────── dns.sh (Spaceship) ─────────────────────────
# a fake dig answering from a table: "TYPE name → answer" lines in $FAKE_DNS (missing = no answer)
fake_dig() {
  local d="$1"; mkdir -p "$d"
  cat >"$d/dig" <<'FAKE'
#!/usr/bin/env bash
type="" name="" rev=0
for a in "$@"; do
  case "$a" in +*|@*) ;; -x) rev=1 ;; A|AAAA|MX|TXT|CAA|PTR) type="$a" ;; *) name="$a" ;; esac
done
[ "$rev" = 1 ] && { type=PTR; name="$(echo "$name" | awk -F. '{print $4"."$3"."$2"."$1".in-addr.arpa"}')"; }
awk -v k="$type $name" -F ' → ' '$1 == k {print $2}' "$FAKE_DNS"
FAKE
  chmod +x "$d/dig"
}
dns_table() { # domain ip → a complete fake DNS table for dns.sh's records
  local h
  for h in "" www. app. ops. pay. api. auth. mon. mail. mta-sts.; do echo "A ${h}$1 → $2"; done
  printf 'CAA %s → 0 issue "letsencrypt.org"\nCAA %s → 0 issuewild ";"\nCAA %s → 0 iodef "mailto:security@%s"\n' "$1" "$1" "$1" "$1"
  echo "MX $1 → 10 mail.$1."
  echo "TXT $1 → \"v=spf1 mx -all\""
  echo "TXT mail.$1 → \"v=spf1 a -all\""
  echo "TXT _dmarc.$1 → \"v=DMARC1; p=none; rua=mailto:dmarc@$1\""
  echo "TXT _mta-sts.$1 → \"v=STSv1; id=2026121101\""
  echo "TXT _smtp._tls.$1 → \"v=TLSRPTv1; rua=mailto:tls-reports@$1\""
  echo "TXT owl1._domainkey.$1 → \"v=DKIM1; h=sha256; k=rsa; \" \"p=MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEAx1\" \"23rest\""
  echo "PTR 7.113.0.203.in-addr.arpa → mail.$1."
}
test_dns_records_for_spaceship() {
  local out dns="$prod/dns.sh" d="$work/dns"
  out="$("$dns" --domain shop.example --ipv4 203.0.113.7)" || return 1
  local want
  for want in 'Advanced DNS → DNS records → Custom records' 'WITHOUT quotes' '3600 (Spaceship' \
    'A      @                 203.0.113.7' 'A      mta-sts' 'CAA    @                 flag 0, tag issue, value letsencrypt.org' \
    'MX     @                 mail.shop.example  (priority 10)' 'TXT    @                 v=spf1 mx -all' \
    'v=DMARC1; p=none; rua=mailto:dmarc@shop.example' 'TXT    _smtp._tls' 'reverse DNS (PTR) of 203.0.113.7'; do
    grep -qF -- "$want" <<<"$out" || { echo "missing in the Spaceship table: $want"; echo "$out"; return 1; }
  done
  # the DKIM key from the mail server's file, one value without quotes; the zone and JSON forms carry the same records
  printf 'owl1._domainkey IN TXT ( "v=DKIM1; h=sha256; k=rsa; "\n  "p=MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEAx1"\n  "23rest" )\n' >"$work/owl1.txt"
  out="$("$dns" --domain shop.example --ipv4 203.0.113.7 --dkim-file "$work/owl1.txt")" || return 1
  grep -qF 'v=DKIM1; h=sha256; k=rsa; p=MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEAx123rest' <<<"$out" || { echo "DKIM value wrong: $out"; return 1; }
  out="$("$dns" --domain shop.example --ipv4 203.0.113.7 --ipv6 2001:db8::7 --format zone)" || return 1
  for want in '^@ +IN AAAA +2001:db8::7$' '^@ +IN CAA +0 issue "letsencrypt.org"$' '^@ +IN MX +10 mail.shop.example.$'; do
    grep -qE "$want" <<<"$out" || { echo "zone file lacks $want: $out"; return 1; }
  done
  "$dns" --domain shop.example --ipv4 203.0.113.7 --format json | python3 -c '
import json, sys
d = json.load(sys.stdin)
items = d["items"]
assert any(i["type"] == "CAA" and i["tag"] == "issue" and i["flag"] == 0 for i in items)
assert all(60 <= i["ttl"] <= 3600 for i in items)
assert {i["name"] for i in items if i["type"] == "A"} >= {"@", "www", "app", "ops", "pay", "api", "auth", "mon", "mail", "mta-sts"}' \
    || { echo "JSON payload"; return 1; }
  # --no-mail: no mail records; Spaceship's TTL range enforced; no --ipv4 on a machine without one is an error
  out="$("$dns" --domain shop.example --ipv4 203.0.113.7 --no-mail)"
  if grep -qE '^ *[0-9]+  (MX|TXT) ' <<<"$out"; then echo "--no-mail listed mail records"; return 1; fi
  if "$dns" --domain shop.example --ipv4 203.0.113.7 --ttl 7200 >/dev/null 2>&1; then echo "TTL 7200 accepted"; return 1; fi
  # --check against a fake resolver: everything present
  fake_dig "$d"
  dns_table shop.example 203.0.113.7 >"$work/dns.ok"
  out="$(FAKE_DNS="$work/dns.ok" OWLETLY_DIG="$d/dig" "$dns" --domain shop.example --ipv4 203.0.113.7 --dkim-file "$work/owl1.txt" --check)" \
    || { echo "a complete zone failed the check: $out"; return 1; }
  # www missing, a parking record left on the apex, the PTR not set: each named with its fix
  grep -v -e '^A www\.' -e '^PTR' "$work/dns.ok" >"$work/dns.bad"; echo "A shop.example → 198.51.100.1" >>"$work/dns.bad"
  if out="$(FAKE_DNS="$work/dns.bad" OWLETLY_DIG="$d/dig" "$dns" --domain shop.example --ipv4 203.0.113.7 --dkim-file "$work/owl1.txt" --check)"; then
    echo "an incomplete zone passed"; return 1; fi
  for want in 'add at Spaceship: A  Host "www"  Value 203.0.113.7' 'delete the other A record(s) of Host "@" (198.51.100.1)' \
    "set the reverse DNS of 203.0.113.7 to mail.shop.example in the VPS provider's panel" '3 missing'; do
    grep -qF -- "$want" <<<"$out" || { echo "missing: $want"; echo "$out"; return 1; }
  done
  # --web-only: only the A/AAAA records the certificates need (the installer waits for these)
  grep -q '^10 ok, 0 missing$' <<<"$(FAKE_DNS="$work/dns.ok" OWLETLY_DIG="$d/dig" "$dns" --domain shop.example --ipv4 203.0.113.7 --check --web-only)" \
    || { echo "--web-only did not check exactly the 10 A records"; return 1; }
}

# ───────────────────────── doctor.sh ─────────────────────────
doctor_case() { # dir → a stack copy with fake tools; prints nothing
  local d="$1"
  rm -rf "$d"; mkdir -p "$d/bin"
  cp "$prod/doctor.sh" "$prod/dns.sh" "$prod/gen-secrets.sh" "$d/"; mkdir -p "$d/profiles"; cp "$prod/profiles/"*.env "$d/profiles/"
  "$d/gen-secrets.sh" --env-file "$d/.env" --domain shop.example >/dev/null
  cat >"$d/bin/compose" <<'FAKE'
#!/usr/bin/env bash
case "$*" in
  "ps -a --format json") printf '{"Service":"core-api","State":"running","Health":"healthy"}\n{"Service":"caddy","State":"running","Health":""}\n{"Service":"core-migrate","State":"exited","Health":""}\n{"Service":"brain","State":"%s","Health":""}\n' "${FAKE_BRAIN:-running}" ;;
  "ps -q"*) echo abc123 ;;
  *victoriametrics*) # the newest sample of the asked series
    q="$*"; ts=""
    case "$q" in
      *restore_test*) ts="${FAKE_RESTORE_TS:-}" ;;
      *remote_last*) ts="${FAKE_REMOTE_TS:-}" ;;
      *backup_last_success*) ts="${FAKE_BACKUP_TS:-}" ;;
    esac
    if [ -n "$ts" ]; then printf '{"status":"success","data":{"result":[{"metric":{},"value":[1,"%s"]}]}}' "$ts"
    else printf '{"status":"success","data":{"result":[]}}'; fi ;;
  "logs --since 3m heartbeat") printf '%s\n' "${FAKE_HEARTBEAT_LOG:-}" ;;
esac
FAKE
  # shellcheck disable=SC2016 # the fakes' own code, expanded when they run
  printf '#!/bin/sh\ncase "$1" in inspect) echo "/owletly-core-api-1 false 0" ;; stats) echo "owletly-core-api-1 12.5%%" ;; esac\n' >"$d/bin/docker"
  # shellcheck disable=SC2016 # the fake's own code
  printf '#!/bin/sh\necho "Filesystem 1024-blocks Used Available Capacity Mounted"\necho "/dev/sda1 100000000 60000000 ${FAKE_DF_AVAIL:-40000000} 60%% /"\n' >"$d/bin/df"
  printf 'MemTotal:        %s kB\nMemAvailable:    %s kB\nSwapTotal:       2097148 kB\n' "${FAKE_MEM_TOTAL:-8130000}" "${FAKE_MEM_AVAIL:-5000000}" >"$d/meminfo"
  chmod +x "$d/bin/"*
}
doc() { # dir sections → doctor output (exit status kept)
  local d="$1"; shift
  OWLETLY_DOCTOR_COMPOSE="$d/bin/compose" OWLETLY_DOCTOR_DOCKER="$d/bin/docker" OWLETLY_DOCTOR_DF="$d/bin/df" \
    OWLETLY_DOCTOR_MEMINFO="$d/meminfo" "$d/doctor.sh" --env-file "$d/.env" --ipv4 203.0.113.7 --only "$@"
}
test_doctor_explains_problems() {
  local d="$work/doc" out now; now="$(date +%s)"
  doctor_case "$d"
  # healthy: settings, containers, memory, disk, recent backups → exit 0, plain words
  set_kv OWLETLY_BACKUP_REMOTE_REPO s3:https://s3.eu-central-003.backblazeb2.com/b/owletly "$d/.env"; chmod 600 "$d/.env"
  out="$(FAKE_BACKUP_TS=$((now - 3600)) FAKE_REMOTE_TS=$((now - 3600)) FAKE_RESTORE_TS=$((now - 86400)) doc "$d" settings,stack,memory,disk,backups,sms)" \
    || { echo "a healthy server failed: $out"; return 1; }
  for want in 'ok    every secret and setting is valid' 'ok    core-api healthy' 'ok    8 GB of memory for the small profile' \
    'ok    last backup 1 hours ago' 'ok    off-site copy 1 hours ago' 'ok    SMS go to the simulator'; do
    grep -qF -- "$want" <<<"$out" || { echo "missing: $want"; echo "$out"; return 1; }
  done
  # problems: a stopped container, memory almost gone, a full disk, no backup for two days, no off-site copy,
  # the Android route on, no heartbeat → FAIL/WARN each with a fix, exit 1
  set_kv OWLETLY_BACKUP_REMOTE_REPO '' "$d/.env"; set_kv OWLETLY_SMS_ANDROID_URL http://sms-gateway:8085 "$d/.env"; chmod 600 "$d/.env"
  doctor_case_mem() { printf 'MemTotal:        8130000 kB\nMemAvailable:    400000 kB\nSwapTotal:       0 kB\n' >"$d/meminfo"; }
  doctor_case_mem
  if out="$(FAKE_BRAIN=exited FAKE_DF_AVAIL=5000000 FAKE_BACKUP_TS=$((now - 2 * 86400)) doc "$d" stack,memory,disk,backups,watch,sms)"; then
    echo "a broken server passed: $out"; return 1; fi
  for want in 'FAIL  brain is exited' 'fix: deploy/prod/compose.sh logs --tail 50 brain' 'FAIL  only 4% of memory is available' \
    'WARN  no swap' 'FAIL  only 5% (4 GB) of the disk is free' 'FAIL  the last backup is 48 hours old' \
    'WARN  no off-site copy' 'fix: deploy/prod/setup.sh offsite' 'WARN  no outside heartbeat' 'fix: deploy/prod/setup.sh watch' \
    'WARN  the Android phone route is ON' 'deploy/prod/setup.sh sms-phone --remove'; do
    grep -qF -- "$want" <<<"$out" || { echo "missing: $want"; echo "$out"; return 1; }
  done
  # a 4 GB server under the small profile; a heartbeat that stopped pinging
  printf 'MemTotal:        4000000 kB\nMemAvailable:    3000000 kB\nSwapTotal:       0 kB\n' >"$d/meminfo"
  set_kv OWLETLY_HEARTBEAT_URL https://hc-ping.com/x "$d/.env"; chmod 600 "$d/.env"
  out="$(FAKE_HEARTBEAT_LOG='heartbeat-1  | heartbeat: https://api.shop.example/healthz does not answer through Caddy (stopped, certificate or routing): no ping' doc "$d" memory,watch)" && return 1
  for want in 'FAIL  4 GB of memory, less than the small profile needs' 'fix: resize the VPS to at least 8 GB' 'FAIL  the heartbeat is not pinging'; do
    grep -qF -- "$want" <<<"$out" || { echo "missing: $want"; echo "$out"; return 1; }
  done
  # the small profile is the minimum: its fix never says "switch to the small profile" (review 2026-12-11)
  if grep -qF 'setup.sh profile small' <<<"$out"; then echo "the small profile told to switch to itself: $out"; return 1; fi
  # an 8 GB server under the large profile: resize, or the small profile
  printf 'MemTotal:        8130000 kB\nMemAvailable:    6000000 kB\nSwapTotal:       2000000 kB\n' >"$d/meminfo"
  set_kv OWLETLY_SERVER_PROFILE large "$d/.env"; chmod 600 "$d/.env"
  out="$(doc "$d" memory)" && return 1
  want_all "$out" 'FAIL  8 GB of memory, less than the large profile needs' 'resize the VPS to 24 GB' 'deploy/prod/setup.sh profile small' || return 1
  set_kv OWLETLY_SERVER_PROFILE small "$d/.env"; chmod 600 "$d/.env"
  # DNS through dns.sh against a fake resolver
  fake_dig "$d/dnsbin"
  dns_table shop.example 203.0.113.7 | grep -v '^A app\.' >"$d/zone"
  out="$(FAKE_DNS="$d/zone" OWLETLY_DIG="$d/dnsbin/dig" doc "$d" dns)" && { echo "a missing app. record passed"; return 1; }
  for want in 'FAIL  A app.shop.example → nothing (want 203.0.113.7)' 'fix: add at Spaceship: A  Host "app"'; do
    grep -qF -- "$want" <<<"$out" || { echo "missing: $want"; echo "$out"; return 1; }
  done
}

# ───────────────────────── heartbeat.sh ─────────────────────────
test_heartbeat_checks_the_edge() {
  local d="$work/hb" out
  mkdir -p "$d"
  # a fake wget: core ready, the Watchdog held; the public URL answers unless FAKE_EDGE_DOWN; logs every URL
  cat >"$d/wget" <<'FAKE'
#!/bin/sh
for a in "$@"; do last="$a"; done
echo "$*" >>"$HB_LOG"
case "$last" in
  *readyz) exit 0 ;;
  *healthz) [ -z "${FAKE_EDGE_DOWN:-}" ] ;;
  *alerts*) echo '[{"labels":{"alertname":"Watchdog"}}]' | sed 's/"labels":{"alertname"/"alertname"/' ;;
  *) exit 0 ;;
esac
FAKE
  chmod +x "$d/wget"
  run_hb() { HB_LOG="$d/log" PATH="$d:$PATH" OWLETLY_HEARTBEAT_ONCE=1 OWLETLY_HEARTBEAT_URL=https://hc-ping.com/abc \
    OWLETLY_HEARTBEAT_PUBLIC_URL=https://api.shop.example/healthz "$@" sh "$prod/monitoring/heartbeat.sh"; }
  : >"$d/log"; out="$(run_hb env)"
  grep -q 'hc-ping.com/abc' "$d/log" || { echo "no ping with everything up: $out $(cat "$d/log")"; return 1; }
  grep -q -- '--no-check-certificate' "$d/log" && { echo "the certificate check was off on a server"; return 1; }
  : >"$d/log"; out="$(run_hb env FAKE_EDGE_DOWN=1)"
  if grep -q 'hc-ping.com' "$d/log"; then echo "pinged while Caddy was down"; return 1; fi
  grep -q 'does not answer through Caddy' <<<"$out" || { echo "$out"; return 1; }
  : >"$d/log"; run_hb env OWLETLY_HEARTBEAT_INSECURE=1 >/dev/null
  grep -q -- '--no-check-certificate .*healthz' "$d/log" || { echo "a rehearsal's local CA not trusted"; return 1; }
}

# ───────────────────────── setup.sh (the guided installer) ─────────────────────────
# A fake server layout: the real setup.sh, gen-secrets.sh, dns.sh and profiles; fakes for provision.sh, compose.sh,
# deploy.sh and gate/user.sh that log their calls. OWLETLY_SETUP_TEST=1 lets it run without root.
setup_case() { # dir
  local d="$1"
  rm -rf "$d"; mkdir -p "$d/deploy/prod/gate" "$d/deploy/mail" "$d/keys"
  cp "$prod/setup.sh" "$prod/gen-secrets.sh" "$prod/dns.sh" "$d/deploy/prod/"
  mkdir -p "$d/deploy/prod/profiles"; cp "$prod/profiles/"*.env "$d/deploy/prod/profiles/"
  # compose.sh: logs; a backup reports its off-site copy (FAKE_OFFSITE, default yes)
  # shellcheck disable=SC2016 # the fake's own code
  # (and whether the Android gateway's password reached its environment: never its command line)
  printf '#!/bin/sh\necho "compose.sh $*" >>"%s/calls.log"\n[ -z "${OWLETLY_SMS_ANDROID_PASSWORD:-}" ] || echo "env: sms password ${OWLETLY_SMS_ANDROID_PASSWORD}" >>"%s/calls.log"\ncase "$*" in *"backup backup"*) echo "backup done in 1s: off-site ${FAKE_OFFSITE:-yes}" ;; esac\n' "$d" "$d" >"$d/deploy/prod/compose.sh"
  # shellcheck disable=SC2016 # the fakes' own code, expanded when they run
  printf '#!/bin/sh\necho "deploy.sh $*" >>"%s/calls.log"\n[ -z "$FAKE_DEPLOY_FAIL" ] || { echo "deploy.sh: boom"; exit 1; }\necho "deploy.sh: $1 is live"\n' "$d" >"$d/deploy/prod/deploy.sh"
  printf '#!/bin/sh\necho "provision.sh $*" >>"%s/calls.log"\n' "$d" >"$d/provision"
  # docker: the loaded images are there unless FAKE_NO_IMAGES
  mkdir -p "$d/bin"
  # shellcheck disable=SC2016 # the fake's own code
  printf '#!/bin/sh\n[ -z "$FAKE_NO_IMAGES" ]\n' >"$d/bin/docker"
  # deploy/mail/setup.sh: core's SMTP settings into .env, the team mailboxes' passwords into .env.mail
  # shellcheck disable=SC2016 # the fake's own code
  printf '#!/bin/sh\necho "mail-setup.sh $*" >>"%s/calls.log"\nprintf "OWLETLY_SMTP_URL=smtp://no-reply%%%%40owletly.test@mail.owletly.test:587\\n" >>"$2"\nprintf "alerts@owletly.test=AlertsMailboxPw\\n" >"$2.mail"\n' "$d" >"$d/deploy/mail/setup.sh"
  cat >"$d/deploy/prod/gate/user.sh" <<FAKE
#!/bin/sh
echo "user.sh \$*" >>"$d/calls.log"
case "\$1" in
  add) echo "added \$2"; echo "one-time password (shown once, pass it privately): GatePw-\$2" ;;
  totp) echo "otpauth://totp/Owletly:\$2?secret=JBSWY3DPEHPK3PXP" ;;
  list) cat "$d/gate-users" 2>/dev/null ;;
esac
FAKE
  chmod +x "$d/deploy/prod/"*.sh "$d/provision" "$d/deploy/prod/gate/user.sh" "$d/deploy/mail/setup.sh" "$d/bin/docker"
  ssh-keygen -q -t ed25519 -N '' -C ana@lumetrix.example -f "$d/keys/ana" && ssh-keygen -q -t ed25519 -N '' -C rafi -f "$d/keys/rafi"
}
inst() { # dir args… → runs the installer non-interactively against the fake layout
  local d="$1"; shift
  PATH="$d/bin:$PATH" OWLETLY_DIR="$d" OWLETLY_SETUP_TEST=1 OWLETLY_SETUP_PROVISION="$d/provision" OWLETLY_SETUP_TELEGRAM_TOKEN=123:tg-secret-token \
    "$d/deploy/prod/setup.sh" --yes --domain owletly.test --local-certs --ipv4 203.0.113.7 \
    --holder "Ana.Admin@lumetrix.example=$d/keys/ana.pub" --holder "rafi@lumetrix.example=$d/keys/rafi.pub" \
    --images local --version t1 --alert-email oncall@lumetrix.example --alert-telegram-chat -1001 --skip-mail-checks "$@" </dev/null
}
test_setup_installs_and_resumes() {
  local d="$work/inst" out env
  setup_case "$d"; env="$d/deploy/prod/.env"
  out="$(inst "$d" 2>&1)" || { echo "$out"; return 1; }
  for want in 'provision.sh --deploy-keys' '--admin ana-admin --admin-keys' '--admin rafi --admin-keys' '--mail' \
    'deploy.sh t1' 'user.sh add ana-admin Ana.Admin@lumetrix.example admins Ana Admin' 'user.sh add rafi rafi@lumetrix.example admins Rafi' \
    'compose.sh run --rm -T cli admin create --email Ana.Admin@lumetrix.example --name Ana Admin' 'compose.sh run --rm -T cli admin create --email rafi@lumetrix.example'; do
    grep -qF -- "$want" "$d/calls.log" || { echo "not called: $want"; cat "$d/calls.log"; return 1; }
  done
  "$d/deploy/prod/gen-secrets.sh" --env-file "$env" --check >/dev/null || { echo "the installer wrote an invalid .env"; return 1; }
  [ "$(get OWLETLY_DOMAIN "$env")" = owletly.test ] && [ "$(get OWLETLY_SERVER_PROFILE "$env")" = small ] \
    && [ "$(get OWLETLY_IMAGES "$env")" = local ] && [ "$(get OWLETLY_VERIFY_SIGNATURES "$env")" = off ] \
    && [ "$(get OWLETLY_CADDY_GLOBAL "$env")" = local_certs ] && [ "$(get OWLETLY_ALERT_TELEGRAM_CHAT_ID "$env")" = -1001 ] \
    && [ "$(get OWLETLY_ALERT_TELEGRAM_BOT_TOKEN "$env")" = 123:tg-secret-token ] && [ "$(get OWLETLY_ACME_EMAIL "$env")" = Ana.Admin@lumetrix.example ] \
    && [ "$(get OWLETLY_GATE_SMTP_SENDER "$env")" = 'Owletly <alerts@owletly.test>' ] || { echo "settings"; cat "$env"; return 1; }
  # the own mail server: started, set up, the gate and Alertmanager mail through it as alerts@ (D-1126: email)
  grep -qF 'compose.sh --profile mail up -d mail' "$d/calls.log" && grep -qF 'mail-setup.sh --env-file' "$d/calls.log" \
    && [ "$(get OWLETLY_GATE_SMTP_ADDRESS "$env")" = submission://mail.owletly.test:587 ] \
    && [ "$(get OWLETLY_ALERT_SMTP_PASSWORD "$env")" = AlertsMailboxPw ] && [ "$(get OWLETLY_MAIL_CERT_ISSUER "$env")" = local ] \
    || { echo "mail step"; cat "$d/calls.log"; return 1; }
  if grep -q 'AlertsMailboxPw' <<<"$out"; then echo "printed a mailbox password"; return 1; fi
  # the passwords and TOTP of the first admins are shown (once); the Telegram token never is
  for want in 'gate one-time password: GatePw-ana-admin' 'otpauth://totp/Owletly:rafi'; do
    grep -qF -- "$want" <<<"$out" || { echo "missing: $want"; echo "$out"; return 1; }
  done
  if grep -q 'tg-secret-token' <<<"$out"; then echo "printed a secret"; return 1; fi
  [ "$(stat -c %a "$d/deploy/prod/.setup/answers")" = 600 ] || return 1
  if grep -q 'tg-secret-token' "$d/deploy/prod/.setup/answers"; then echo "a secret in the answers file"; return 1; fi
  [ "$(wc -l <"$d/deploy/prod/.setup/done")" = 8 ] || { cat "$d/deploy/prod/.setup/done"; return 1; }
  grep -qF 'deploy/prod/doctor.sh' <<<"$out" || { echo "no next steps"; return 1; }
  # a second run changes nothing: every step was done
  : >"$d/calls.log"
  out="$(inst "$d" 2>&1)" || { echo "$out"; return 1; }
  if grep -qE 'provision.sh|deploy.sh|user.sh add' "$d/calls.log"; then echo "a second run redid steps"; cat "$d/calls.log"; return 1; fi
  grep -qF '== start: done earlier' <<<"$out" || return 1
  # local images not loaded yet: the images step stops with what to do; a run after loading them goes on
  setup_case "$d"
  if out="$(FAKE_NO_IMAGES=1 inst "$d" 2>&1)"; then echo "went on without the images"; return 1; fi
  want_all "$out" 'not on this server: owletly-local/owletly-core:t1' 'docker load' || return 1
  if grep -q 'deploy.sh' "$d/calls.log"; then echo "deployed without the images"; return 1; fi
  inst "$d" >/dev/null 2>&1 || return 1
  grep -qF 'deploy.sh t1' "$d/calls.log" || return 1
  # a failed step stops there, and the next run resumes at it (never provisioning again)
  setup_case "$d"
  if out="$(FAKE_DEPLOY_FAIL=1 inst "$d" 2>&1)"; then echo "a failed deploy did not stop the installer"; return 1; fi
  grep -qF 'step start failed' <<<"$out" || { echo "$out"; return 1; }
  if grep -q 'user.sh add' "$d/calls.log"; then echo "went on after a failed start"; return 1; fi
  : >"$d/calls.log"
  out="$(inst "$d" 2>&1)" || { echo "$out"; return 1; }
  if grep -q 'provision.sh' "$d/calls.log"; then echo "provisioned again on resume"; return 1; fi
  for want in 'deploy.sh t1' 'user.sh add rafi'; do grep -qF -- "$want" "$d/calls.log" || { cat "$d/calls.log"; return 1; }; done
  # the own mail server waits (pending, not failed) while port 25 is closed or the reverse DNS is missing
  setup_case "$d"; fake_dig "$d/dnsbin"; : >"$d/zone"
  out="$(PATH="$d/bin:$PATH" FAKE_DNS="$d/zone" OWLETLY_DIG="$d/dnsbin/dig" OWLETLY_SETUP_SMTP_PROBE=127.0.0.1:9 OWLETLY_DIR="$d" OWLETLY_SETUP_TEST=1 \
    OWLETLY_SETUP_PROVISION="$d/provision" "$d/deploy/prod/setup.sh" --yes --domain shop.example --ipv4 203.0.113.7 \
    --holder "a@x.example=$d/keys/ana.pub" --holder "b@x.example=$d/keys/rafi.pub" --images local --version t1 \
    --image-prefix owletly-local </dev/null 2>&1)" || { echo "$out"; return 1; }
  for want in 'WAIT outbound port 25 is blocked' 'WAIT reverse DNS of 203.0.113.7' 'left pending' 'setup.sh mail'; do
    grep -qF -- "$want" <<<"$out" || { echo "missing: $want"; echo "$out"; return 1; }
  done
  if grep -q 'profile mail up' "$d/calls.log"; then echo "started the mail server without port 25"; return 1; fi
  if grep -qx mail "$d/deploy/prod/.setup/done"; then echo "the waiting mail step was marked done"; return 1; fi
  # --from admins redoes the admins (an existing gate account is kept, not re-added)
  : >"$d/calls.log"; echo "ana-admin  Ana.Admin@lumetrix.example  [admins]" >"$d/gate-users"
  inst "$d" --from admins >/dev/null 2>&1 || return 1
  if grep -q 'user.sh add ana-admin' "$d/calls.log"; then echo "re-added an existing gate account"; return 1; fi
  grep -qF 'user.sh add rafi' "$d/calls.log" || { cat "$d/calls.log"; return 1; }
  if grep -q 'deploy.sh' "$d/calls.log"; then echo "--from admins redeployed"; return 1; fi
}
# deploy/sms/tunnel.sh register-webhooks: the gateway's user name and password go to curl on its standard input (a
# config), never in its arguments, which any local user reads from the host's process list (review 2026-12-11)
test_sms_tunnel_keeps_the_password_off_the_command_line() {
  local d="$work/tunnel" out
  rm -rf "$d"; mkdir -p "$d/bin"
  # shellcheck disable=SC2016 # the fake's own code
  printf '#!/bin/sh\necho "curl $*" >>"%s/argv.log"\ncat >>"%s/stdin.log"\n' "$d" "$d" >"$d/bin/curl"; chmod +x "$d/bin/curl"
  out="$(PATH="$d/bin:$PATH" OWLETLY_SMS_ANDROID_USERNAME=sms OWLETLY_SMS_ANDROID_PASSWORD=gw-pass-42 sh "$prod/../sms/tunnel.sh" \
    register-webhooks https://api.shop.example/hooks/notify/sms/android 2>&1)" || { echo "$out"; return 1; }
  [ "$(grep -c '^curl ' "$d/argv.log")" = 4 ] || { echo "four webhooks: $(cat "$d/argv.log")"; return 1; }
  if grep -q 'gw-pass-42' "$d/argv.log"; then echo "the password in curl's arguments"; cat "$d/argv.log"; return 1; fi
  grep -qF 'user = "sms:gw-pass-42"' "$d/stdin.log" || { echo "the credentials did not reach curl"; cat "$d/stdin.log"; return 1; }
  # quotes and backslashes are escaped for curl's config, not refused
  : >"$d/stdin.log"
  PATH="$d/bin:$PATH" OWLETLY_SMS_ANDROID_USERNAME=sms OWLETLY_SMS_ANDROID_PASSWORD='a"b\c' sh "$prod/../sms/tunnel.sh" \
    register-webhooks https://api.shop.example/x >/dev/null 2>&1 || return 1
  grep -qF 'user = "sms:a\"b\\c"' "$d/stdin.log" || { echo "not escaped: $(cat "$d/stdin.log")"; return 1; }
}
test_setup_later_commands() {
  local d="$work/inst3" out env
  setup_case "$d"; env="$d/deploy/prod/.env"
  inst "$d" >/dev/null 2>&1 || { echo "install"; return 1; }
  sub() { PATH="$d/bin:$PATH" OWLETLY_DIR="$d" OWLETLY_SETUP_TEST=1 "$d/deploy/prod/setup.sh" "$@" </dev/null 2>&1; }
  # watch: the Healthchecks.io ping URL into .env, the heartbeat restarted; never plain http
  : >"$d/calls.log"
  out="$(sub watch --yes --heartbeat-url https://hc-ping.com/0f0e)" || { echo "$out"; return 1; }
  [ "$(get OWLETLY_HEARTBEAT_URL "$env")" = https://hc-ping.com/0f0e ] || { echo "watch: $out"; return 1; }
  want_all "$(cat "$d/calls.log")" 'compose.sh up -d heartbeat' || return 1
  grep -qF 'Period 1 minute, Grace 3' <<<"$out" || { echo "no Healthchecks.io guidance: $out"; return 1; }
  if sub watch --yes --heartbeat-url http://hc-ping.com/x >/dev/null; then echo "a plain-http ping URL was accepted"; return 1; fi
  # offsite: the bucket into .env (the secret only there), a first backup that must reach it
  out="$(OWLETLY_SETUP_OFFSITE_SECRET=K005-secret-key sub offsite --yes --offsite-endpoint s3.eu-central-003.backblazeb2.com \
    --offsite-bucket owletly-backups --offsite-key-id 005abc)" || { echo "$out"; return 1; }
  [ "$(get OWLETLY_BACKUP_REMOTE_REPO "$env")" = s3:https://s3.eu-central-003.backblazeb2.com/owletly-backups/owletly ] \
    && [ "$(get OWLETLY_BACKUP_S3_SECRET_ACCESS_KEY "$env")" = K005-secret-key ] || { echo "offsite settings"; return 1; }
  if grep -q 'K005-secret-key' <<<"$out"; then echo "printed the bucket secret"; return 1; fi
  if OWLETLY_SETUP_OFFSITE_SECRET=x FAKE_OFFSITE=no sub offsite --yes --offsite-endpoint s3.example.com --offsite-bucket b2b --offsite-key-id k >/dev/null; then
    echo "a failed off-site copy passed"; return 1; fi
  # sms-phone (D-1126): the four variables, the tunnel built, initialised and started, core restarted, the receipts
  # webhook on the public API; the gateway's secrets never printed; --remove takes everything away again
  : >"$d/calls.log"
  out="$(OWLETLY_SETUP_SMS_PASSWORD=gw-secret-pass OWLETLY_SETUP_SMS_WEBHOOK_KEY=gw-signing-key sub sms-phone --yes)" || { echo "$out"; return 1; }
  for want in 'compose.sh --profile sms build sms-gateway' 'compose.sh --profile sms run --rm sms-gateway init 203.0.113.7' \
    'compose.sh --profile sms up -d sms-gateway' 'compose.sh up -d core-api' 'register-webhooks https://api.owletly.test/hooks/notify/sms/android'; do
    grep -qF -- "$want" "$d/calls.log" || { echo "not called: $want"; cat "$d/calls.log"; return 1; }
  done
  [ "$(get OWLETLY_SMS_ANDROID_URL "$env")" = http://sms-gateway:8085 ] && [ "$(get OWLETLY_SMS_ANDROID_USERNAME "$env")" = sms ] \
    && [ "$(get OWLETLY_SMS_ANDROID_WEBHOOK_KEY "$env")" = gw-signing-key ] || { echo "sms settings"; return 1; }
  if grep -qE 'gw-secret-pass|gw-signing-key' <<<"$out"; then echo "printed a gateway secret"; return 1; fi
  # the gateway's credentials reach register-webhooks through the environment by name, never on a command line (any
  # local user reads a process's arguments: review 2026-12-11)
  grep -qF -- '-e OWLETLY_SMS_ANDROID_USERNAME -e OWLETLY_SMS_ANDROID_PASSWORD sms-gateway register-webhooks' <<<"$(grep -F 'register-webhooks' "$d/calls.log")" \
    || { echo "register-webhooks without the credentials by name"; cat "$d/calls.log"; return 1; }
  if grep -qE 'gw-secret-pass|gw-signing-key' <<<"$(grep '^compose.sh' "$d/calls.log")"; then echo "a gateway secret on a command line"; cat "$d/calls.log"; return 1; fi
  grep -qxF 'env: sms password gw-secret-pass' "$d/calls.log" || { echo "the password did not reach compose's environment"; return 1; }
  want_all "$out" 'ALPHA ONLY' 'sms-phone --remove' || return 1
  out="$(sub sms-phone --remove)" || { echo "$out"; return 1; }
  [ -z "$(get OWLETLY_SMS_ANDROID_URL "$env")" ] && [ -z "$(get OWLETLY_SMS_ANDROID_PASSWORD "$env")" ] || { echo "--remove left the route"; return 1; }
  "$d/deploy/prod/gen-secrets.sh" --env-file "$env" --check >/dev/null || return 1
  # profile: the large profile needs a 24 GB server
  printf 'MemTotal: 8130000 kB\n' >"$d/meminfo8"; printf 'MemTotal: 24500000 kB\n' >"$d/meminfo24"
  if OWLETLY_SETUP_MEMINFO="$d/meminfo8" sub profile large >/dev/null; then echo "large on an 8 GB server"; return 1; fi
  OWLETLY_SETUP_MEMINFO="$d/meminfo24" sub profile large >/dev/null || return 1
  [ "$(get OWLETLY_SERVER_PROFILE "$env")" = large ] || { echo "profile not switched"; return 1; }
  want_all "$(cat "$d/calls.log")" 'compose.sh up -d --no-build --pull never --wait' || return 1
}

test_setup_refuses_bad_answers() {
  local d="$work/inst2" out
  setup_case "$d"
  # --local-certs on a real domain, one person as both key holders, a private key, an unknown profile
  out="$(inst "$d" --domain owletly.com 2>&1)" && return 1; grep -q 'rehearsal on a .test domain only' <<<"$out" || { echo "$out"; return 1; }
  out="$(OWLETLY_DIR="$d" OWLETLY_SETUP_TEST=1 "$d/deploy/prod/setup.sh" --yes --domain owletly.test --local-certs --ipv4 203.0.113.7 \
    --holder "a@x.example=$d/keys/ana.pub" --holder "A@x.example=$d/keys/rafi.pub" 2>&1)" && return 1
  grep -q 'two different emails' <<<"$out" || { echo "$out"; return 1; }
  out="$(OWLETLY_DIR="$d" OWLETLY_SETUP_TEST=1 "$d/deploy/prod/setup.sh" --yes --domain owletly.test --local-certs --ipv4 203.0.113.7 \
    --holder "a@x.example=$d/keys/ana" --holder "b@x.example=$d/keys/rafi.pub" 2>&1)" && return 1
  grep -q 'PRIVATE key' <<<"$out" || { echo "$out"; return 1; }
  out="$(inst "$d" --profile huge 2>&1)" && return 1; grep -q 'profile small|large' <<<"$out" || { echo "$out"; return 1; }
  out="$(OWLETLY_DIR="$d" OWLETLY_SETUP_TEST=1 "$d/deploy/prod/setup.sh" --yes --domain owletly.test --local-certs --ipv4 203.0.113.7 \
    --holder "a@x.example=$d/keys/ana.pub" 2>&1)" && return 1
  grep -q 'two --holder' <<<"$out" || { echo "$out"; return 1; }
  [ ! -f "$d/calls.log" ] || { echo "a refused install changed something"; cat "$d/calls.log"; return 1; }
}
test_setup_dry_run_on_ubuntu() {
  # the real installer on a throwaway Ubuntu 24.04 (no network, the repository read-only): --dry-run runs end to end
  # and prints what it would do, including provision.sh's own dry run
  ssh-keygen -q -t ed25519 -N '' -C a -f "$work/dk1" && ssh-keygen -q -t ed25519 -N '' -C b -f "$work/dk2"
  local out
  out="$(docker run --rm --network none -v "$repo/deploy:/opt/src/deploy:ro" -v "$work/dk1.pub:/k1.pub:ro" -v "$work/dk2.pub:/k2.pub:ro" \
    -e OWLETLY_DIR=/opt/owletly -e OWLETLY_SETUP_SMTP_PASSWORD=relay-secret-pw ubuntu:24.04 bash /opt/src/deploy/prod/setup.sh --dry-run --yes --domain owletly.com \
    --ipv4 203.0.113.7 --holder ana@lumetrix.example=/k1.pub --holder rafi@lumetrix.example=/k2.pub --version v0.8.0 \
    --image-prefix ghcr.io/lumetrix --smtp-relay smtp.relay.example:587 --smtp-user owletly 2>&1)" \
    || { echo "$out" | tail -n 30; return 1; }
  local want
  for want in 'DRY RUN' '+ ufw allow 443/tcp' 'AllowUsers deploy ana rafi' '+ (as deploy) /opt/owletly/deploy/prod/gate/user.sh add ana ana@lumetrix.example admins' '+ (as deploy) /opt/owletly/deploy/prod/gen-secrets.sh' \
    '+ set OWLETLY_SMTP_URL' '+ set OWLETLY_GATE_SMTP_ADDRESS' 'Advanced DNS → DNS records → Custom records' \
    '+ (as deploy) /opt/owletly/deploy/prod/deploy.sh v0.8.0' 'cli admin create --email ana@lumetrix.example' \
    'email goes through the relay smtp.relay.example:587'; do
    grep -qF -- "$want" <<<"$out" || { echo "missing: $want"; echo "$out" | tail -n 60; return 1; }
  done
  # a relay: no mail ports opened, no mail records listed
  if grep -qE 'ufw allow 25/tcp|IN MX|MX +@' <<<"$out"; then echo "mail ports or records with a relay"; return 1; fi
  if grep -q 'relay-secret-pw' <<<"$out"; then echo "printed the relay password"; return 1; fi
}

what="${1:-all}"
if [ "$what" = all ] || [ "$what" = scripts ]; then
  t "gen-secrets: creates a complete mode-600 file and never prints a value" test_gen_creates_valid_private_file
  t "gen-secrets: formats owletly-core and the services accept" test_gen_formats
  t "gen-secrets: idempotent, fills only what is missing" test_gen_is_idempotent_and_fills_missing
  t "gen-secrets --check: refuses dev, short, malformed, equal and unsafe values" test_gen_check_refuses_bad_values
  t "gen-secrets --rotate: every secret new, settings kept, old file kept 600" test_gen_rotate_replaces_every_secret_keeps_settings
  t "gate/user.sh: add, refuse duplicates and a 4th admin, reset, disable, list without hashes, remove" test_gate_users_lifecycle
  t "GitHub Actions: every action pinned by commit SHA" test_actions_pinned_by_sha
  t "GitHub Actions: every workflow parses and passes actionlint" test_workflows_lint
  t "owletly-web: pricing page from the committed snapshot; the release checks it before building images" test_pricing_page_from_committed_snapshot
  t "deploy.sh --rollback: back to the running release after a failed deploy; two rollbacks walk back two" test_deploy_rollback_targets
  t "deploy.sh --rollback: refused when the database holds migrations the older release lacks" test_deploy_rollback_refuses_a_newer_schema
  t "deploy.sh: cosign-verifies every owletly image by digest, runs only those (--pull never)" test_deploy_verifies_signatures
  t "deploy.sh: OWLETLY_IMAGES=local skips pull and signatures, refuses a missing image" test_deploy_local_images
  t "gen-secrets --check: local images only unsigned and never live; the Android SMS route never live (D-1126)" test_gen_check_images_and_android
  t "gen-secrets --check: platform credentials (D-1676) — template, compose and check agree; blocks all or nothing; formats; live refuses test values" test_gen_check_platform_credentials
  t "gen-secrets --check: the staging set (live mode on a staging domain) takes TEST credentials, refuses a live key, may run local images" test_gen_check_staging_set
  t "gen-secrets --check: the Nagad keys parse as the adapter will (base64 of the DER); live mode and the staging set warn per unset provider on stderr, the alpha never" test_gen_check_nagad_keys_and_live_warnings
  t "dns.sh: Spaceship table, zone file and API payload; --check names each missing record and its fix" test_dns_records_for_spaceship
  t "doctor.sh: healthy server passes; each problem is a FAIL or WARN with a plain-English fix" test_doctor_explains_problems
  t "heartbeat.sh: pings only while the public API answers through Caddy; verifies the certificate" test_heartbeat_checks_the_edge
  t "setup.sh: installs end to end (fakes), never prints a secret, resumes after a failure, --from redoes" test_setup_installs_and_resumes
  t "setup.sh: refuses bad answers before changing anything" test_setup_refuses_bad_answers
  t "setup.sh watch, offsite, sms-phone (and --remove), profile: one command each, secrets never printed" test_setup_later_commands
  t "sms tunnel: register-webhooks keeps the gateway password off every command line" test_sms_tunnel_keeps_the_password_off_the_command_line
  t "staging.sh --dry-run: live mode, api + worker, own secret set, TEST credentials only, never the production names or host" test_staging_dry_run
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
  t "compose: the staging set resolves in live mode, api + worker, loopback only" test_staging_compose_config
  t "server profiles: small fits an 8 GB VPS with the vps-8gb model, large a 24 GB one; .env beats the profile" test_profiles_fit_their_servers
  t "Caddyfile: caddy fmt and adapt with the generated app bodies" test_caddyfile_valid
  t "Caddyfile: api., auth., mon. and mta-sts. send HSTS" test_caddyfile_hsts
  t "gate: authelia validate-config" test_gate_config_valid
  t "VictoriaMetrics scrape, vmalert rules, blackbox modules" test_metrics_configs_valid
  t "monitoring: mail, SMS and AI probes follow their settings; Watchdog silent and checked by the heartbeat" test_slot_probes_follow_settings
  t "backup.sh: one at a time (lock), a waiting run never touches the running one's files" test_backup_runs_one_at_a_time
  t "Fluent Bit: --dry-run" test_logship_config_valid
  t "Fluent Bit: ships this project's records with their service and JSON fields, drops others" test_logship_ships_only_this_project
  t "Grafana dashboards: JSON, unique uids, datasource" test_dashboards_valid
  t "shellcheck (style) on every script" test_shellcheck
  t "provision.sh --dry-run on a throwaway Ubuntu 24.04" test_provision_dry_run
  t "setup.sh --dry-run end to end on a throwaway Ubuntu 24.04 (relay mail)" test_setup_dry_run_on_ubuntu
fi
echo "deploy/prod/tests: $pass passed, $fail failed"
[ "$fail" = 0 ]
