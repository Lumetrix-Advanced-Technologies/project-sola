#!/usr/bin/env bash
# Tests of deploy/prod (kb/runbooks/deploy.md §8): the scripts' behaviour and every config checked by its own tool,
# in that tool's official image (docker required, nothing is served, containers run with --network none).
#
#   deploy/prod/tests/run.sh            everything
#   deploy/prod/tests/run.sh scripts    gen-secrets.sh, gate/user.sh, the alert renderer (no docker for the first two)
#   deploy/prod/tests/run.sh configs    compose, Caddyfile (with the owletly-web binary: builds web.Dockerfile's edge
#                                       stage once), Authelia, VictoriaMetrics, vmalert, blackbox, Fluent Bit,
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
  OWLETLY_GATE_STORAGE_KEY OWLETLY_GATE_RESET_SECRET OWLETLY_GRAFANA_SECRET_KEY OWLETLY_VOICE_ARI_PASSWORD RESTIC_PASSWORD)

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
# BUG-1510: the voice project's ARI password is generated like the other internal secrets (compose.voice.yml requires
# it) and --check holds it to what the Asterisk entrypoint takes, so a bad hand-typed value fails before `voice up`
test_gen_voice_ari_password() {
  local f="$work/g-ari.env" v out
  "$gen" --env-file "$f" >/dev/null
  [[ "$(get OWLETLY_VOICE_ARI_PASSWORD "$f")" =~ ^[0-9a-f]{64}$ ]] || { echo "OWLETLY_VOICE_ARI_PASSWORD not generated as 64 hex"; return 1; }
  grep -q '^OWLETLY_VOICE_ARI_PASSWORD=$' "$prod/.env.example" || { echo "not in .env.example"; return 1; }
  grep -q '^OWLETLY_VOICE_ARI_PASSWORD=$' <<<"$(sed -n '/^# 3\. /,/^# 4\. /p' "$prod/.env.example")" || { echo "not in .env.example §3"; return 1; }
  cp -p "$f" "$f.ok"; set_kv OWLETLY_VOICE_ARI_PASSWORD 'Ab.c_d~e-f0123456789' "$f.ok"
  "$gen" --env-file "$f.ok" --check >/dev/null || { "$gen" --env-file "$f.ok" --check; return 1; }
  for v in "short-1234" 'has space in it 0123' 'quote"d0123456789abcdef' "$(printf 'a%.0s' $(seq 129))"; do
    cp -p "$f" "$f.case"; set_kv OWLETLY_VOICE_ARI_PASSWORD "$v" "$f.case"
    if out="$("$gen" --env-file "$f.case" --check 2>&1)"; then echo "accepted ARI password '$v'"; return 1; fi
    grep -q 'OWLETLY_VOICE_ARI_PASSWORD must be 16-128' <<<"$out" || { echo "no reason given: $out"; return 1; }
  done
}
# beta D5: the training export's own pepper is optional (unset = no export); when set it is checked like a secret and
# must differ from the JWT secret, the PII pepper and the link secret; the template lists it and compose passes it
test_gen_check_training_export_pepper() {
  local f="$work/g-tr.env" v
  "$gen" --env-file "$f" >/dev/null
  "$gen" --env-file "$f" --check >/dev/null || { echo "a file without the pepper was refused"; return 1; }
  [ -z "$(get OWLETLY_TRAINING_EXPORT_PEPPER "$f")" ] || { echo "gen-secrets generated the optional pepper"; return 1; }
  for v in "short" "dev-only-training-pepper-0123456789abcdef0123" "$(get OWLETLY_PII_PEPPER "$f")"; do
    cp -p "$f" "$f.case"; set_kv OWLETLY_TRAINING_EXPORT_PEPPER "$v" "$f.case"
    if out="$("$gen" --env-file "$f.case" --check 2>&1)"; then echo "accepted a bad training pepper"; return 1; fi
    grep -q OWLETLY_TRAINING_EXPORT_PEPPER <<<"$out" || { echo "no reason given: $out"; return 1; }
    if [ "${#v}" -ge 32 ] && grep -qF -- "$v" <<<"$out"; then echo "printed the value"; return 1; fi
  done
  cp -p "$f" "$f.case"; set_kv OWLETLY_TRAINING_EXPORT_PEPPER "$(openssl rand -base64 48 | tr -d '\n')" "$f.case"
  "$gen" --env-file "$f.case" --check >/dev/null || { echo "refused an own pepper"; return 1; }
  grep -q '^# OWLETLY_TRAINING_EXPORT_PEPPER=$' "$prod/.env.example" || { echo "not in .env.example"; return 1; }
  # shellcheck disable=SC2016 # compose's literal line, not a shell expansion
  grep -qF 'OWLETLY_TRAINING_EXPORT_PEPPER: ${OWLETLY_TRAINING_EXPORT_PEPPER:-}' "$prod/compose.yml" || { echo "compose does not pass it"; return 1; }
}
# beta D5 (own model): the Hugging Face read token is for fetch-model.sh on the server only: documented commented in
# §5.6 of the template, generated by nothing, passed to no container, and fetch-model.sh reads it from .env
test_huggingface_token_is_fetch_only() {
  local f="$work/g-hf.env"
  grep -q '^# OWLETLY_HUGGINGFACE_TOKEN=$' "$prod/.env.example" || { echo "not in .env.example"; return 1; }
  grep -q '^# OWLETLY_HUGGINGFACE_TOKEN=$' <<<"$(sed -n '/^# 5.6 /,/^# 5.7 /p' "$prod/.env.example")" || { echo "not in §5.6"; return 1; }
  if grep -n 'OWLETLY_HUGGINGFACE_TOKEN' "$prod/compose.yml" "$repo/deploy/ai/compose.ai.yml"; then
    echo "a compose file passes the Hugging Face token to a container"; return 1; fi
  "$gen" --env-file "$f" >/dev/null
  [ -z "$(get OWLETLY_HUGGINGFACE_TOKEN "$f")" ] || { echo "gen-secrets generated a token"; return 1; }
  grep -q 'OWLETLY_HUGGINGFACE_TOKEN' "$repo/deploy/ai/fetch-model.sh" || { echo "fetch-model.sh does not read it"; return 1; }
}
test_gen_check_refuses_bad_values() {
  local f="$work/g4.env" bad out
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
  # behind a load balancer (EDGE-5, EDGE-11): the admin listener is a port of its own, the drain fits the stop grace
  for bad in OWLETLY_ADMIN_ADDR=9090 OWLETLY_ADMIN_ADDR=:8080 OWLETLY_ADMIN_ADDR=0.0.0.0:9090 OWLETLY_DRAIN_DELAY=10s \
             OWLETLY_DRAIN_DELAY=6000ms OWLETLY_DRAIN_DELAY=5 OWLETLY_DRAIN_DELAY=soon; do
    cp -p "$f" "$f.case"; set_kv "${bad%%=*}" "${bad#*=}" "$f.case"
    if "$gen" --env-file "$f.case" --check >/dev/null 2>&1; then echo "accepted $bad"; return 1; fi
  done
  for bad in OWLETLY_ADMIN_ADDR=:9090 OWLETLY_DRAIN_DELAY=5s OWLETLY_DRAIN_DELAY=2500ms OWLETLY_DRAIN_DELAY=0; do
    cp -p "$f" "$f.case"; set_kv "${bad%%=*}" "${bad#*=}" "$f.case"
    "$gen" --env-file "$f.case" --check >/dev/null 2>&1 || { echo "refused $bad"; return 1; }
  done
  # the web apps this edge serves (WEB-6, DEP-6): on, off or web; the console leaves the edge with the gate on only when
  # the web stack elsewhere asks this gate (OWLETLY_GATE_REMOTE, test_gen_check_split_settings; DEP-7)
  for bad in OWLETLY_EDGE_SITE=yes OWLETLY_EDGE_OPS=0 OWLETLY_EDGE_CHECKOUT=Off OWLETLY_EDGE_CONSOLE=off; do
    cp -p "$f" "$f.case"; set_kv "${bad%%=*}" "${bad#*=}" "$f.case"
    if "$gen" --env-file "$f.case" --check >/dev/null 2>&1; then echo "accepted $bad"; return 1; fi
  done
  cp -p "$f" "$f.case"; set_kv OWLETLY_EDGE_CONSOLE off "$f.case"
  out="$("$gen" --env-file "$f.case" --check 2>&1)" || true
  grep -q 'OWLETLY_EDGE_CONSOLE=off while OWLETLY_GATE_CONSOLE is on: .*set OWLETLY_GATE_REMOTE=on.*OWLETLY_GATE_CONSOLE=off is the founders' <<<"$out" || { echo "no reason given for the console off the edge with the gate on: $out"; return 1; }
  for bad in OWLETLY_EDGE_SITE=off OWLETLY_EDGE_OPS=on OWLETLY_EDGE_CHECKOUT=off; do
    cp -p "$f" "$f.case"; set_kv "${bad%%=*}" "${bad#*=}" "$f.case"
    "$gen" --env-file "$f.case" --check >/dev/null 2>&1 || { echo "refused $bad"; return 1; }
  done
  # ops off is allowed but warned about: ops is same-origin only (its API goes only through ops. on this edge, or the
  # gated ops-api. for the web stack: test_gen_check_split_settings)
  cp -p "$f" "$f.case"; set_kv OWLETLY_EDGE_OPS off "$f.case"
  out="$("$gen" --env-file "$f.case" --check 2>&1)" || { echo "refused OWLETLY_EDGE_OPS=off: $out"; return 1; }
  grep -q 'warning: OWLETLY_EDGE_OPS=off: this server has no ops console at all; ops is same-origin only' <<<"$out" \
    || { echo "no warning for ops off the edge: $out"; return 1; }
  out="$("$gen" --env-file "$f" --check 2>&1)"
  if grep -q 'OWLETLY_EDGE_OPS' <<<"$out"; then echo "warned about ops with OWLETLY_EDGE_OPS unset: $out"; return 1; fi
  return 0
}
test_gen_rotate_replaces_every_secret_keeps_settings() {
  local f="$work/g5.env" n old
  "$gen" --env-file "$f" --domain shop.example >/dev/null
  set_kv OWLETLY_ALERT_TELEGRAM_CHAT_ID -1001 "$f"
  # settings the template does not list: what setup.sh and the operator add by hand (core's SMTP with = and & in its
  # value, a workstation's bind, Postgres tuning, the escalation chain); the 2026-12-23 rehearsal lost them all
  set_kv OWLETLY_SMTP_URL 'smtp://no-reply%40shop.example@mail.shop.example:587?tls=starttls&ca_file=/srv/ca.crt' "$f"
  set_kv OWLETLY_HTTP_BIND 127.0.0.1:18080 "$f"
  set_kv OWLETLY_PG_MEM 1g "$f"
  set_kv OWLETLY_ALERT_BACKUP_EMAIL_TO backup@shop.example "$f"
  # a value with backslashes (an SMTP password, a platform credential): awk -v would read \n \t \\ as escapes and cut
  # the line in two (review 2026-12-23); it must come through byte for byte
  set_kv OWLETLY_ALERT_SMTP_PASSWORD 'ab\ncd\\ef\tgh' "$f"
  chmod 600 "$f"
  cp "$f" "$work/g5.before"
  "$gen" --env-file "$f" --rotate >/dev/null
  for n in "${secrets[@]}"; do
    old="$(get "$n" "$work/g5.before")"
    [ "$(get "$n" "$f")" != "$old" ] || { echo "$n not rotated"; return 1; }
  done
  if [ "$(get OWLETLY_DOMAIN "$f")" != shop.example ] || [ "$(get OWLETLY_ALERT_TELEGRAM_CHAT_ID "$f")" != -1001 ]; then echo "settings lost"; return 1; fi
  for kv in 'OWLETLY_SMTP_URL=smtp://no-reply%40shop.example@mail.shop.example:587?tls=starttls&ca_file=/srv/ca.crt' OWLETLY_HTTP_BIND=127.0.0.1:18080 OWLETLY_PG_MEM=1g OWLETLY_ALERT_BACKUP_EMAIL_TO=backup@shop.example \
    'OWLETLY_ALERT_SMTP_PASSWORD=ab\ncd\\ef\tgh'; do
    [ "$(get "${kv%%=*}" "$f")" = "${kv#*=}" ] || { echo "${kv%%=*} lost or changed by --rotate: '$(get "${kv%%=*}" "$f")'"; return 1; }
    [ "$(grep -c "^${kv%%=*}=" "$f")" = 1 ] || { echo "${kv%%=*} written twice"; return 1; }
    [ "$(grep -n "^${kv%%=*}=" "$f" | cut -d: -f1)" -lt "$(grep -n '^# --- generated secrets' "$f" | cut -d: -f1)" ] || { echo "${kv%%=*} landed in the secrets section"; return 1; }
  done
  # every key of the old file is in the new one, with no stray line
  diff <(grep -oE '^[A-Za-z_][A-Za-z0-9_]*=' "$work/g5.before" | sort) <(grep -oE '^[A-Za-z_][A-Za-z0-9_]*=' "$f" | sort) >/dev/null || { echo "the set of keys changed: $(diff <(grep -oE '^[A-Za-z_][A-Za-z0-9_]*=' "$work/g5.before" | sort) <(grep -oE '^[A-Za-z_][A-Za-z0-9_]*=' "$f" | sort))"; return 1; }
  local kept=("$f".rotated-*)
  [ -f "${kept[0]}" ] && [ "$(stat -c %a "${kept[0]}")" = 600 ] || { echo "old file not kept 600"; return 1; }
  [ "$(grep -cvE '^[[:space:]]*($|#)|^[A-Za-z_][A-Za-z0-9_]*=' "$f")" = 0 ] || { echo "a stray line after --rotate: $(grep -nvE '^[[:space:]]*($|#)|^[A-Za-z_][A-Za-z0-9_]*=' "$f")"; return 1; }
  "$gen" --env-file "$f" --check >/dev/null || { "$gen" --env-file "$f" --check; return 1; }
  # --check refuses a stray line (a value cut in two), naming the line number and never the text (it may be the rest
  # of a secret)
  cp -p "$f" "$f.stray"; printf 'rest-of-a-secret-xyz\n' >>"$f.stray"
  if out="$("$gen" --env-file "$f.stray" --check 2>&1)"; then echo "--check accepted a stray non-KEY line"; return 1; fi
  grep -q 'are not KEY=value or a comment' <<<"$out" || { echo "--check did not name the stray line: $out"; return 1; }
  if grep -q 'rest-of-a-secret-xyz' <<<"$out"; then echo "--check printed the stray line's text"; return 1; fi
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
# ───────────────────────── beta A13: the voice gateway (deploy/voice/compose.voice.yml) ─────────────────────────
# `compose.sh voice` runs it as its own project on the stack's backend network with the same env file; both
# containers are hardened and publish nothing; Asterisk alone reaches the trunk, the gateway alone reaches core, and
# the two meet on an internal network. The gateway gets exactly the key and secret core holds (D-1676). Without the
# ARI password or the gateway's credentials it does not start. The e2e override keeps the softphone on a private
# network and the gateway's API on loopback.
test_voice_compose_config() {
  local f="$work/v.env" out
  "$gen" --env-file "$f" --domain owletly.com >/dev/null
  if out="$(OWLETLY_ENV_FILE="$f" "$prod/compose.sh" voice config 2>&1)"; then echo "the voice slot started without its secrets"; return 1; fi
  # gen-secrets makes the ARI password (BUG-1510); the gateway's platform credentials are the operator's to set
  # compose names only the first missing required variable, in no fixed order (a CI flake, 2026-12-26): either is it
  grep -qE 'OWLETLY_VOICE_GATEWAY_(API_KEY|WEBHOOK_SECRET)' <<<"$out" || { echo "no missing gateway credential named: $out"; return 1; }
  [[ "$(get OWLETLY_VOICE_ARI_PASSWORD "$f")" =~ ^[0-9a-f]{64}$ ]] || { echo "gen-secrets made no ARI password"; return 1; }
  set_kv OWLETLY_VOICE_GATEWAY_URL http://voice-gateway:8070 "$f"
  set_kv OWLETLY_VOICE_GATEWAY_API_KEY "$(openssl rand -hex 32)" "$f"
  set_kv OWLETLY_VOICE_GATEWAY_WEBHOOK_SECRET "$(openssl rand -hex 32)" "$f"
  chmod 600 "$f"
  "$gen" --env-file "$f" --check >/dev/null || { "$gen" --env-file "$f" --check; return 1; }
  OWLETLY_ENV_FILE="$f" "$prod/compose.sh" voice config --format json >"$work/voice.json" 2>&1 || { cat "$work/voice.json"; return 1; }
  OWLETLY_ENV_FILE="$f" "$prod/compose.sh" config --format json >"$work/stack.json" 2>&1 || { cat "$work/stack.json"; return 1; }
  VOICE_KEY="$(get OWLETLY_VOICE_GATEWAY_API_KEY "$f")" python3 - "$work/voice.json" "$work/stack.json" <<'PY' || return 1
import json, os, sys
c = json.load(open(sys.argv[1])); stack = json.load(open(sys.argv[2]))["services"]
d = c["services"]
assert c["name"] == "owletly-voice", c["name"]
assert sorted(d) == ["voice-asterisk", "voice-gateway"], sorted(d)
for n, s in d.items():
    assert s.get("read_only") is True, f"{n}: root filesystem writable"
    assert s.get("cap_drop") == ["ALL"] and not s.get("cap_add"), f"{n}: capabilities {s.get('cap_add')}"
    assert "no-new-privileges:true" in (s.get("security_opt") or []), f"{n}: new privileges allowed"
    assert not s.get("ports"), f"{n} publishes {s.get('ports')}"
    assert s["image"].startswith("owletly-local/"), f"{n}: {s['image']} (built here, never pulled)"
    assert s.get("deploy", {}).get("resources", {}).get("limits", {}).get("memory"), f"{n}: no memory limit"
nets = lambda n: set(d[n].get("networks") or {})
assert nets("voice-asterisk") == {"voice_ctl", "voice_sip"}, nets("voice-asterisk")
assert nets("voice-gateway") == {"owletly", "voice_ctl"}, nets("voice-gateway")
assert c["networks"]["voice_ctl"].get("internal") is True, "voice_ctl must be internal"
assert c["networks"]["owletly"].get("external") is True and c["networks"]["owletly"]["name"] == "owletly", c["networks"]["owletly"]
assert "voice-gateway" in (d["voice-gateway"]["networks"]["owletly"] or {}).get("aliases", []), "core cannot reach voice-gateway"
ge, ae = d["voice-gateway"]["environment"], d["voice-asterisk"]["environment"]
key = os.environ["VOICE_KEY"]
assert ge["OWLETLY_VOICE_GATEWAY_API_KEY"] == key == stack["core-api"]["environment"]["OWLETLY_VOICE_GATEWAY_API_KEY"], "core and the gateway hold different keys"
assert ge["OWLETLY_VOICE_GATEWAY_WEBHOOK_SECRET"] == stack["core-worker"]["environment"]["OWLETLY_VOICE_GATEWAY_WEBHOOK_SECRET"], "different webhook secrets"
assert ge["OWLETLY_VOICE_ARI_PASSWORD"] == ae["OWLETLY_VOICE_ARI_PASSWORD"], "ARI passwords differ"
assert ae["OWLETLY_SIP_HOST"] == "" and ae["OWLETLY_VOICE_ROLE"] == "gateway", "a trunk out of nowhere"
assert ge["OWLETLY_VOICE_ALLOWED_PREFIXES"] == "+8801" and ge["OWLETLY_VOICE_QUIET_HOURS"] == "21:00-09:00", "the defaults"
# BUG-1511: results go to core's public API host only (shield's callback in prod), never to any host
assert ge["OWLETLY_VOICE_CALLBACK_HOSTS"] == "api.owletly.com", ge["OWLETLY_VOICE_CALLBACK_HOSTS"]
assert ge["OWLETLY_VOICE_TTS"] == "brain,espeak" and ge["OWLETLY_BRAIN_URL"] == "http://brain:8090", "the brain's voice first (A13 part 2)"
assert all(t.split(":")[0].startswith(("/run", "/tmp", "/var")) for t in d["voice-asterisk"]["tmpfs"]), d["voice-asterisk"]["tmpfs"]
# the prompts: a tmpfs volume the gateway writes and Asterisk only reads
media = lambda n: [v for v in d[n].get("volumes", []) if v.get("source") == "voice_media"]
assert media("voice-asterisk") and media("voice-asterisk")[0].get("read_only") is True, d["voice-asterisk"].get("volumes")
assert media("voice-gateway") and not media("voice-gateway")[0].get("read_only"), d["voice-gateway"].get("volumes")
assert c["volumes"]["voice_media"]["driver_opts"]["type"] == "tmpfs", c["volumes"]["voice_media"]
PY
  # the e2e override: a private SIP network, the softphone on it alone, the API on loopback only
  docker compose --project-name owletly-voice-cfg --env-file "$f" -f "$repo/deploy/voice/compose.voice.yml" \
    -f "$repo/deploy/voice/tests/compose.e2e.yml" config --format json 2>/dev/null | python3 -c '
import json, sys
c = json.load(sys.stdin); d = c["services"]
assert c["networks"]["voice_sip"].get("internal") is True, "voice_sip is not private in the test"
assert set(d["softphone"]["networks"]) == {"voice_sip"}, d["softphone"]["networks"]
ports = d["voice-gateway"]["ports"]
assert len(ports) == 1 and ports[0]["host_ip"] == "127.0.0.1", ports
assert not d["voice-asterisk"].get("ports") and not d["softphone"].get("ports")
assert d["voice-gateway"]["environment"]["OWLETLY_VOICE_TTS"] == "espeak", "the first e2e phase speaks with espeak-ng"
' || { echo "the e2e override exposes more than the API on loopback, or does not speak with espeak-ng first"; return 1; }
  # the API on another host (deploy §1.7): the allow-list follows OWLETLY_PUBLIC_API_URL (the gateway keeps its host)
  set_kv OWLETLY_PUBLIC_API_URL https://core.example.net "$f"
  out="$(OWLETLY_ENV_FILE="$f" "$prod/compose.sh" voice config --format json 2>&1 |
    python3 -c 'import json, sys; print(json.load(sys.stdin)["services"]["voice-gateway"]["environment"]["OWLETLY_VOICE_CALLBACK_HOSTS"])')"
  [[ "$out" == "https://core.example.net" ]] || { echo "the callback allow-list does not follow OWLETLY_PUBLIC_API_URL: $out"; return 1; }
  set_kv OWLETLY_VOICE_CALLBACK_HOSTS hooks.example.org "$f"
  out="$(OWLETLY_ENV_FILE="$f" "$prod/compose.sh" voice config --format json 2>&1 |
    python3 -c 'import json, sys; print(json.load(sys.stdin)["services"]["voice-gateway"]["environment"]["OWLETLY_VOICE_CALLBACK_HOSTS"])')"
  [[ "$out" == "hooks.example.org" ]] || { echo "OWLETLY_VOICE_CALLBACK_HOSTS does not win: $out"; return 1; }
}
# The voice gateway's Asterisk entrypoint (services/telephony-gateway/asterisk/entrypoint.sh) renders the trunk from
# the environment: a `;` in the password is escaped (it starts a comment in Asterisk's files), a host with a port is
# dialled as written, a value spanning lines or a malformed host is refused without echoing it, no host means no trunk
# section at all, and the gateway role demands its ARI password. Run in the stack's pinned Alpine with a stand-in for
# the asterisk binary that prints what it would load.
test_voice_asterisk_entrypoint() {
  local d="$work/voice-ep" out img="alpine:3.24.4@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf"
  mkdir -p "$d"
  printf '#!/bin/sh\ncat /run/asterisk/etc/pjsip_trunk.conf /run/asterisk/etc/pjsip_registration.conf /run/asterisk/etc/ari.conf\n' >"$d/asterisk"
  chmod 0755 "$d/asterisk"
  run_ep() { # env assignments...
    local args=() kv
    for kv in "$@"; do args+=(-e "$kv"); done
    docker run --rm --network none --read-only --tmpfs /run --tmpfs /var/lib/asterisk --tmpfs /var/spool/asterisk --tmpfs /var/log/asterisk \
      --tmpfs /var/cache/asterisk -v "$repo/services/telephony-gateway/asterisk/conf:/usr/share/owletly-voice/conf:ro" \
      -v "$repo/services/telephony-gateway/asterisk/entrypoint.sh:/ep.sh:ro" -v "$d/asterisk:/usr/local/bin/asterisk:ro" \
      "${args[@]}" "$img" sh /ep.sh 2>&1
  }
  local ari=OWLETLY_VOICE_ARI_PASSWORD=0123456789abcdef0123456789abcdef
  out="$(run_ep "$ari" OWLETLY_SIP_HOST=sip.iptsp.example:5070 OWLETLY_SIP_USERNAME=owletly-bd 'OWLETLY_SIP_PASSWORD=pa;ss' OWLETLY_SIP_REGISTER=1)" || { echo "$out"; return 1; }
  want_all "$out" 'password = pa\;ss' 'contact = sip:sip.iptsp.example:5070' 'from_domain = sip.iptsp.example' 'match = sip.iptsp.example' \
    'client_uri = sip:owletly-bd@sip.iptsp.example' 'qualify_frequency = 0' 'password = 0123456789abcdef0123456789abcdef' || return 1
  out="$(run_ep "$ari")" || { echo "$out"; return 1; }
  grep -q 'no trunk, every call will fail' <<<"$out" || { echo "$out"; return 1; }
  if grep -q 'type = endpoint' <<<"$out"; then echo "a trunk without OWLETLY_SIP_HOST"; return 1; fi
  if out="$(run_ep "$ari" OWLETLY_SIP_HOST=sip.iptsp.example OWLETLY_SIP_USERNAME=owletly-bd "$(printf 'OWLETLY_SIP_PASSWORD=x\n[evil]\ntype=endpoint')")"; then
    echo "a password spanning lines was rendered: $out"; return 1; fi
  grep -q 'OWLETLY_SIP_PASSWORD must be set, on one line' <<<"$out" || { echo "$out"; return 1; }
  if grep -q 'evil' <<<"$out"; then echo "the refused value was echoed"; return 1; fi
  if out="$(run_ep "$ari" 'OWLETLY_SIP_HOST=sip://x' OWLETLY_SIP_USERNAME=u OWLETLY_SIP_PASSWORD=p)"; then echo "a URL as the host"; return 1; fi
  if out="$(run_ep)"; then echo "the gateway role started without its ARI password"; return 1; fi
  grep -q 'OWLETLY_VOICE_ARI_PASSWORD must be' <<<"$out" || { echo "$out"; return 1; }
}
# The owletly-web Caddy binary: Caddy plus caddy-ratelimit (web.Dockerfile's `edge` stage). The Caddyfile's rate_limit
# is refused by the stock image, so every Caddyfile check runs the binary the server runs. Built once per run from the
# stage alone (the docker layer cache keeps it to seconds afterwards); OWLETLY_EDGE_IMAGE names a prebuilt one. A
# docker bridge without an IPv6 route (this workstation) fails the Go module download: the host network is the fallback.
edge_image() {
  local img="${OWLETLY_EDGE_IMAGE:-owletly-edge-test:local}"
  if [ -z "${OWLETLY_EDGE_IMAGE:-}" ]; then
    docker build -q --target edge -f "$prod/web.Dockerfile" -t "$img" "$repo" >/dev/null 2>&1 \
      || docker build -q --network host --target edge -f "$prod/web.Dockerfile" -t "$img" "$repo" >/dev/null \
      || { echo "could not build the edge stage of web.Dockerfile" >&2; return 1; }
  fi
  printf '%s' "$img"
}
caddy_apps() { # → a directory with the generated app bodies the Caddyfile imports
  local d="$work/caddy-apps"
  if [ ! -d "$d" ]; then
    for app in site console ops checkout; do mkdir -p "$d/$app"; cp "$repo/deploy/web/hosts/$app/site.caddy" "$d/$app/"; done
  fi
  printf '%s' "$d"
}
# adapt_caddyfile <image> [OWLETLY_GATE_CONSOLE] → the adapted JSON on stdout, with the variables exactly as compose
# passes them (an empty OWLETLY_CADDY_GLOBAL, the ACME email set; the gate switch as given, unset = compose's default)
adapt_caddyfile() {
  local img="$1" gate=("-e" "OWLETLY_GATE_CONSOLE=${2:-on}")
  [ $# -ge 2 ] || gate=()
  docker run --rm --network none -e OWLETLY_DOMAIN=owletly.com -e OWLETLY_ACME_EMAIL=ops@example.com -e OWLETLY_CADDY_GLOBAL= "${gate[@]}" \
    -v "$prod/caddy/Caddyfile:/etc/caddy/Caddyfile:ro" -v "$(caddy_apps):/etc/caddy/apps:ro" "${status_mount[@]}" "$img" caddy adapt --config /etc/caddy/Caddyfile 2>/dev/null
}
# the status page's site body, imported by the Caddyfile's status.<domain> block (web.Dockerfile ships it there)
status_mount=(-v "$prod/status/site.caddy:/etc/caddy/status/site.caddy:ro")
test_caddyfile_valid() {
  # owletly.com is apps/site (the landing and the legal pages the console's sign-in links to, with its generated
  # headers and real 404s), never a hand-written placeholder (2026-12-07)
  grep -qx $'\t\timport /etc/caddy/apps/site/site.caddy' "$prod/caddy/Caddyfile" || { echo "the apex does not serve apps/site"; return 1; }
  grep -q 'npm run build -w @owletly/site' "$prod/web.Dockerfile" || { echo "web.Dockerfile does not build apps/site"; return 1; }
  # with the variables exactly as compose passes them (an empty OWLETLY_CADDY_GLOBAL, the ACME email set)
  local email img
  email="$(OWLETLY_ENV_FILE="$work/caddy.env" bash -c '"$0" --env-file "$OWLETLY_ENV_FILE" >/dev/null && "$1" config' "$gen" "$prod/compose.sh" \
    | awk '/^  caddy:/{c=1} c && /OWLETLY_ACME_EMAIL:/{print $2; exit}')"
  [ -n "$email" ] || { echo "compose passes an empty OWLETLY_ACME_EMAIL to Caddy"; return 1; }
  img="$(edge_image)" || return 1
  docker run --rm --network none -e OWLETLY_DOMAIN=owletly.com -e OWLETLY_ACME_EMAIL="$email" -e OWLETLY_CADDY_GLOBAL= \
    -v "$prod/caddy/Caddyfile:/etc/caddy/Caddyfile:ro" "${status_mount[@]}" \
    -v "$(caddy_apps):/etc/caddy/apps:ro" "$img" sh -c 'caddy fmt --diff /etc/caddy/Caddyfile && caddy adapt --config /etc/caddy/Caddyfile >/dev/null'
}
# E3: OWLETLY_GATE_CONSOLE renders app.<domain> behind the gate (on, the alpha's default) or ungated (off, the public
# beta) while ops. and mon. stay gated in both; a value that is neither stops the edge rather than opening the console
test_caddyfile_console_gate() {
  local img; img="$(edge_image)" || return 1
  # shellcheck disable=SC2016 # compose's literal line, not a shell expansion
  # once in core-env (core refuses off while OWLETLY_ALPHA is set) and once in the caddy service (the rendering)
  [ "$(grep -c 'OWLETLY_GATE_CONSOLE: ${OWLETLY_GATE_CONSOLE:-on}' "$prod/compose.yml")" = 2 ] || { echo "compose does not pass OWLETLY_GATE_CONSOLE to both core and Caddy with the default on"; return 1; }
  local gate
  for gate in default on off; do
    if [ "$gate" = default ]; then adapt_caddyfile "$img"; else adapt_caddyfile "$img" "$gate"; fi >"$work/caddy-$gate.json" || { echo "adapt with OWLETLY_GATE_CONSOLE=$gate failed"; return 1; }
    python3 - "$gate" "$work/caddy-$gate.json" <<'PY' || return 1
import json, sys
gate, path = sys.argv[1], sys.argv[2]
cfg = json.load(open(path))
routes = [r for s in cfg["apps"]["http"]["servers"].values() for r in s["routes"]]
def handlers(x, acc):
    if isinstance(x, dict):
        if "handler" in x: acc.append(x)
        for v in x.values(): handlers(v, acc)
    elif isinstance(x, list):
        for v in x: handlers(v, acc)
    return acc
def gated(host):
    for r in routes:
        if any(host in m.get("host", []) for m in r.get("match", [])):
            return any(h["handler"] == "reverse_proxy" and any(u.get("dial") == "gate:9091" for u in h.get("upstreams", [])) for h in handlers(r, []))
    raise SystemExit(f"no site block for {host}")
want_app = gate != "off"
assert gated("app.owletly.com") == want_app, f"OWLETLY_GATE_CONSOLE={gate}: app. gated={gated('app.owletly.com')}, want {want_app}"
for host in ("ops.owletly.com", "mon.owletly.com"):
    assert gated(host), f"OWLETLY_GATE_CONSOLE={gate}: {host} is not gated"
for host in ("api.owletly.com", "pay.owletly.com", "owletly.com", "status.owletly.com"):
    assert not gated(host), f"OWLETLY_GATE_CONSOLE={gate}: {host} is gated"
PY
  done
  if adapt_caddyfile "$img" yes >/dev/null 2>&1; then echo "OWLETLY_GATE_CONSOLE=yes was accepted (the console would open on a typo)"; return 1; fi
}
# WEB-6, DEP-6 (hosting-topology.md): each static app's site block is optional (OWLETLY_EDGE_<APP>, default on), so the
# one image runs as the full edge, an API-only edge (all four off; no app body needed in the image) or an admin edge
# (ops only); every other host stays; a typo stops the edge; compose passes the four with the default on
test_caddyfile_optional_apps() {
  local img; img="$(edge_image)" || return 1
  local app
  for app in SITE CONSOLE OPS CHECKOUT; do
    # shellcheck disable=SC2016 # compose's literal line, not a shell expansion
    grep -qF "OWLETLY_EDGE_$app: \${OWLETLY_EDGE_$app:-on}" "$prod/compose.yml" || { echo "compose does not pass OWLETLY_EDGE_$app with the default on"; return 1; }
    grep -q "^# OWLETLY_EDGE_$app=on$" "$prod/.env.example" || { echo "OWLETLY_EDGE_$app not in .env.example §1.3"; return 1; }
  done
  # adapt_edge <name> <with app bodies: yes|no> VAR=value... → the hosts of the adapted config, one per line
  adapt_edge() {
    local name="$1" bodies="$2"; shift 2
    local envs=() kv mounts=("${status_mount[@]}")
    for kv in "$@"; do envs+=(-e "$kv"); done
    [ "$bodies" = no ] || mounts+=(-v "$(caddy_apps):/etc/caddy/apps:ro")
    docker run --rm --network none -e OWLETLY_DOMAIN=owletly.com -e OWLETLY_ACME_EMAIL=ops@example.com -e OWLETLY_CADDY_GLOBAL= "${envs[@]}" \
      -v "$prod/caddy/Caddyfile:/etc/caddy/Caddyfile:ro" "${mounts[@]}" "$img" caddy adapt --config /etc/caddy/Caddyfile >"$work/edge-$name.json" 2>"$work/edge-$name.err" \
      || { cat "$work/edge-$name.err"; return 1; }
    python3 -c '
import json, sys
cfg = json.load(open(sys.argv[1]))
print("\n".join(sorted({h for s in cfg["apps"]["http"]["servers"].values() for r in s["routes"] for m in r.get("match", []) for h in m.get("host", [])})))' "$work/edge-$name.json"
  }
  local always="api.owletly.com auth.owletly.com mon.owletly.com mail.owletly.com mta-sts.owletly.com status.owletly.com" hosts h
  check_hosts() { # <hosts> <present...> -- <absent...>
    local list="$1" want=1; shift
    for h in "$@"; do
      if [ "$h" = -- ]; then want=0; continue; fi
      if grep -qx "$h" <<<"$list"; then [ "$want" = 1 ] || { echo "$h is served but should not be"; echo "$list"; return 1; }
      else [ "$want" = 0 ] || { echo "$h is not served"; echo "$list"; return 1; }; fi
    done
  }
  # shellcheck disable=SC2086 # $always is a word list
  hosts="$(adapt_edge default yes)" && check_hosts "$hosts" $always owletly.com www.owletly.com app.owletly.com ops.owletly.com pay.owletly.com || return 1
  # shellcheck disable=SC2086
  hosts="$(adapt_edge on yes OWLETLY_EDGE_SITE=on OWLETLY_EDGE_CONSOLE=on OWLETLY_EDGE_OPS=on OWLETLY_EDGE_CHECKOUT=on)" && check_hosts "$hosts" $always owletly.com app.owletly.com ops.owletly.com pay.owletly.com || return 1
  # an API-only edge, from an image without any app body
  # shellcheck disable=SC2086
  hosts="$(adapt_edge api-only no OWLETLY_EDGE_SITE=off OWLETLY_EDGE_CONSOLE=off OWLETLY_EDGE_OPS=off OWLETLY_EDGE_CHECKOUT=off)" \
    && check_hosts "$hosts" $always -- owletly.com www.owletly.com app.owletly.com ops.owletly.com pay.owletly.com || return 1
  # the admin edge: ops (behind the gate) with the API
  # shellcheck disable=SC2086
  hosts="$(adapt_edge admin yes OWLETLY_EDGE_SITE=off OWLETLY_EDGE_CONSOLE=off OWLETLY_EDGE_CHECKOUT=off)" \
    && check_hosts "$hosts" $always ops.owletly.com -- owletly.com app.owletly.com pay.owletly.com || return 1
  python3 - "$work/edge-admin.json" <<'PY' || return 1
import json, sys
routes = [r for s in json.load(open(sys.argv[1]))["apps"]["http"]["servers"].values() for r in s["routes"]]
r = next(r for r in routes if any("ops.owletly.com" in m.get("host", []) for m in r.get("match", [])))
assert '"gate:9091"' in json.dumps(r), "ops. lost its gate on the admin edge"
PY
  # the console alone moved (its site and checkout stay)
  hosts="$(adapt_edge console-off yes OWLETLY_EDGE_CONSOLE=off OWLETLY_GATE_CONSOLE=off)" && check_hosts "$hosts" owletly.com ops.owletly.com pay.owletly.com -- app.owletly.com || return 1
  # a typo names a snippet that does not exist (an empty value too: compose never passes one, ${VAR:-on})
  local bad
  for bad in OWLETLY_EDGE_CONSOLE=yes OWLETLY_EDGE_SITE=OFF OWLETLY_EDGE_OPS=; do
    if adapt_edge typo yes "$bad" >/dev/null 2>&1; then echo "$bad was accepted"; return 1; fi
  done
  # the image proves the API-only rendering at build time
  grep -q 'OWLETLY_EDGE_SITE=off OWLETLY_EDGE_CONSOLE=off OWLETLY_EDGE_OPS=off OWLETLY_EDGE_CHECKOUT=off' "$prod/web.Dockerfile" || { echo "web.Dockerfile does not adapt the API-only edge"; return 1; }
}
# WEB-6, DEP-6: the web apps as release artefacts (deploy/web/release.sh with a fake docker whose "image" is a
# directory laid out as the owletly-web image): one archive per app with dist/, its host configs and configure.mjs
# (not the site's: no script reads a runtime file there), copied out of the image (the same bytes, never a second
# build), checksums; the NEW-15 guard of the image build holds for the archives; the release workflow packs the image
# it pushed, by digest, with a read-only token, then signs and attaches the archives
test_web_release_artefacts() {
  local fake="$work/fake-docker" out="$work/web-release" img="$work/fake-image"
  cat >"$fake" <<'SH'
#!/usr/bin/env bash
# fake docker: an image is $FAKE_IMAGES/<ref with / and : as _>/ (its files) plus labels/<name>; a container is a
# symlink to its image; the calls are logged
set -euo pipefail
echo "docker $*" >>"$FAKE_DOCKER_LOG"
key() { printf '%s' "$1" | tr '/:@' '___'; }
case "$1" in
  create) [ -d "$FAKE_IMAGES/$(key "$2")" ] || { echo "no such image $2" >&2; exit 1; }
    id="c$RANDOM$RANDOM"; ln -s "$FAKE_IMAGES/$(key "$2")" "$FAKE_IMAGES/$id"; echo "$id" ;;
  inspect) name="$(sed -n 's/.*Labels "\([^"]*\)".*/\1/p' <<<"$3")"
    if [ -f "$FAKE_IMAGES/$4/labels/$name" ]; then cat "$FAKE_IMAGES/$4/labels/$name"; else echo "<no value>"; fi ;;
  cp) src="${2#*:}"; c="${2%%:*}"; [ -e "$FAKE_IMAGES/$c/fs$src" ] || { echo "no such path $src" >&2; exit 1; }
    cp -R "$FAKE_IMAGES/$c/fs$src" "$3" ;;
  rm) rm -f "$FAKE_IMAGES/$3" ;;
  *) exit 1 ;;
esac
SH
  chmod +x "$fake"
  make_image() { # ref meta(on|off|-) [facebook] → the fake image
    local root app; root="$img/$(printf '%s' "$1" | tr '/:@' '___')"
    rm -rf "$root"; mkdir -p "$root/labels"
    echo v1.2.3 >"$root/labels/org.opencontainers.image.version"
    [ "$2" = - ] || echo "$2" >"$root/labels/org.owletly.web-meta"
    for app in site console ops checkout; do
      mkdir -p "$root/fs/srv/owletly/$app/assets" "$root/fs/etc/caddy/apps/$app"
      if [ "$app" = site ]; then echo "<!doctype html><title>$app</title>" >"$root/fs/srv/owletly/$app/index.html"
      else
        echo "<!doctype html><meta name=\"owletly-api-origin\" content=\"\"><title>$app</title>" >"$root/fs/srv/owletly/$app/index.html"
        printf '{\n  "apiUrl": ""\n}\n' >"$root/fs/srv/owletly/$app/owletly-config.json"
      fi
      echo "x $app" >"$root/fs/srv/owletly/$app/assets/index-abc.js"
      for f in _headers nginx.conf Caddyfile envoy.yaml site.caddy; do echo "$app $f connect-src 'self'" >"$root/fs/etc/caddy/apps/$app/$f"; done
    done
    [ -z "${3:-}" ] || echo "connect-src 'self' https://graph.facebook.com" >>"$root/fs/etc/caddy/apps/console/site.caddy"
  }
  local ref=ghcr.io/lumetrix/owletly-web@sha256:0123abcd
  make_image "$ref" off
  local -a run=(env FAKE_IMAGES="$img" FAKE_DOCKER_LOG="$work/fake-docker.log" OWLETLY_WEB_DOCKER="$fake" "$repo/deploy/web/release.sh")
  : >"$work/fake-docker.log"
  "${run[@]}" "$out" --image "$ref" >/dev/null || return 1
  # nothing is built or run: a container is created, files are copied out, the container is removed
  if grep -qE '^docker (run|build|start|exec)' "$work/fake-docker.log"; then echo "release.sh ran something:"; cat "$work/fake-docker.log"; return 1; fi
  grep -q '^docker rm -f ' "$work/fake-docker.log" || { echo "the container was not removed"; return 1; }
  local app list
  for app in site console ops checkout; do
    list="$(tar -tzf "$out/owletly-web-$app-v1.2.3.tar.gz")" || { echo "no archive for $app (the version comes from the image's label)"; return 1; }
    want_all "$list" "$app/dist/index.html" "$app/dist/assets/index-abc.js" "$app/hosts/_headers" "$app/hosts/nginx.conf" "$app/hosts/Caddyfile" "$app/hosts/envoy.yaml" "$app/hosts/site.caddy" || return 1
    # the image's own bytes
    [ "$(tar -xzOf "$out/owletly-web-$app-v1.2.3.tar.gz" "$app/dist/assets/index-abc.js")" = "x $app" ] || { echo "$app: not the image's file"; return 1; }
    if [ "$app" = site ]; then
      grep -q configure.mjs <<<"$list" && { echo "the site's archive carries configure.mjs"; return 1; }
    else
      want_all "$list" "$app/configure.mjs" "$app/dist/owletly-config.json" || return 1
      cmp -s <(tar -xzOf "$out/owletly-web-$app-v1.2.3.tar.gz" "$app/configure.mjs") "$repo/deploy/web/configure.mjs" || { echo "$app: not this release's configure.mjs"; return 1; }
    fi
  done
  (cd "$out" && sha256sum -c SHA256SUMS >/dev/null) || { echo "SHA256SUMS does not match"; return 1; }
  [ "$(wc -l <"$out/SHA256SUMS")" = 4 ] || { echo "SHA256SUMS lists $(wc -l <"$out/SHA256SUMS") files"; return 1; }
  # reproducible: the same image packs to the same bytes; --version names the archives
  local first; first="$(cat "$out/SHA256SUMS")"
  "${run[@]}" "$out" --image "$ref" >/dev/null || return 1
  [ "$(cat "$out/SHA256SUMS")" = "$first" ] || { echo "the archives are not reproducible"; return 1; }
  "${run[@]}" "$work/web-release-v9" --image "$ref" --version v9.0.0 >/dev/null && [ -s "$work/web-release-v9/owletly-web-console-v9.0.0.tar.gz" ] || { echo "--version ignored"; return 1; }
  # NEW-15: an image built with Meta off whose console still admits facebook origins is refused, naming the file; with
  # Meta on it is packed; an image that does not say its Meta policy is refused
  local bad=ghcr.io/lumetrix/owletly-web@sha256:badbad msg
  make_image "$bad" off facebook
  if msg="$("${run[@]}" "$work/web-release-bad" --image "$bad" 2>&1)"; then echo "packed a Meta-off console admitting facebook"; return 1; fi
  grep -q "OWLETLY_WEB_META=off but the console's policy still admits Meta's origins (console/hosts/site.caddy" <<<"$msg" || { echo "$msg"; return 1; }
  make_image "$bad" on facebook
  "${run[@]}" "$work/web-release-meta" --image "$bad" >/dev/null || { echo "refused a Meta-on image"; return 1; }
  make_image "$bad" -
  if msg="$("${run[@]}" "$work/web-release-old" --image "$bad" 2>&1)"; then echo "packed an image without its Meta label"; return 1; fi
  grep -q 'label org.owletly.web-meta' <<<"$msg" || { echo "$msg"; return 1; }
  # refused arguments
  if "${run[@]}" "$out" >/dev/null 2>&1; then echo "ran without --image"; return 1; fi
  if "${run[@]}" --image "$ref" >/dev/null 2>&1; then echo "ran without an output directory"; return 1; fi
  if "${run[@]}" "$out" --image 'ghcr.io/x;rm' >/dev/null 2>&1; then echo "accepted a bad image name"; return 1; fi
  if "${run[@]}" "$out" --image ghcr.io/lumetrix/owletly-web@sha256:missing >/dev/null 2>&1; then echo "packed a missing image"; return 1; fi
  # the image the archives come from is built with the release's version and records its Meta policy
  # shellcheck disable=SC2016 # the Dockerfile's literal lines
  want_all "$(cat "$prod/web.Dockerfile")" 'VITE_OWLETLY_BUILD=${VERSION}' 'org.owletly.web-meta="${OWLETLY_WEB_META}"' || return 1
  # the release workflow packs the image it pushed, by digest, signs every archive and attaches archives, bundles and
  # checksums
  local rel="$repo/.github/workflows/release.yml"
  # shellcheck disable=SC2016 # the workflow's literal lines, not shell expansions
  want_all "$(cat "$rel")" 'deploy/web/release.sh web-release --image "$ref" --version "$GITHUB_REF_NAME"' \
    'echo "${{ steps.name.outputs.ref }}@${{ steps.build.outputs.digest }}" > web-image.ref' \
    'cosign sign-blob --yes --bundle "$f.sigstore.json" "$f"' 'gh release upload "$GITHUB_REF_NAME" --clobber owletly-web-*.tar.gz owletly-web-*.tar.gz.sigstore.json SHA256SUMS' \
    "OWLETLY_WEB_META=\${{ vars.OWLETLY_WEB_META || 'off' }}" 'sha256sum --check --strict SHA256SUMS' || return 1
  # release.sh runs project code: its job holds a read-only token and builds nothing; the job that can write the
  # release and mint a signing token runs no project code (no checkout, no npm) and takes the files as an artifact
  local build_job publish_job
  build_job="$(awk '/^  web-build:$/{f=1;next} /^  [a-z][a-z-]*:$/{f=0} f' "$rel")"
  publish_job="$(awk '/^  web:$/{f=1;next} /^  [a-z][a-z-]*:$/{f=0} f' "$rel")"
  [ -n "$build_job" ] && [ -n "$publish_job" ] || { echo "release.yml has no web-build and web jobs"; return 1; }
  want_all "$build_job" 'needs: [images]' 'contents: read' 'packages: read' 'persist-credentials: false' 'name: web-image' 'deploy/web/release.sh' 'actions/upload-artifact@' || return 1
  if grep -qE 'contents: write|id-token: write|packages: write' <<<"$build_job"; then echo "the web build job can write:"; echo "$build_job"; return 1; fi
  if grep -qE 'npm |setup-node|docker build' <<<"$build_job"; then echo "the web archives are built a second time:"; echo "$build_job"; return 1; fi
  want_all "$publish_job" 'needs: [web-build]' 'contents: write' 'id-token: write' 'actions/download-artifact@' 'cosign sign-blob' 'gh release upload' || return 1
  if grep -qE 'npm |actions/checkout@|actions/setup-node@|release\.sh' <<<"$publish_job"; then echo "the job that can write runs project code:"; echo "$publish_job"; return 1; fi
}
# E5: the edge rate limits on sign-in, sign-up, password recovery, verification and checkout submit — per client
# address, on every host that proxies /public to core, before the gate and before core; and never on the static hosts
test_caddyfile_edge_limits() {
  local img; img="$(edge_image)" || return 1
  grep -Eq '^FROM caddy:[0-9.]+-builder-alpine@sha256:[0-9a-f]{64} AS edge$' "$prod/web.Dockerfile" || { echo "web.Dockerfile has no edge stage"; return 1; }
  grep -Eq '^ARG CADDY_RATELIMIT_VERSION=v[0-9]+\.[0-9]+\.[0-9]+$' "$prod/web.Dockerfile" || { echo "caddy-ratelimit is not pinned by version"; return 1; }
  grep -q 'COPY --from=edge /usr/bin/caddy /usr/bin/caddy' "$prod/web.Dockerfile" || { echo "the final image does not take the edge binary"; return 1; }
  # the stock image refuses the Caddyfile: the module is really needed, and really in the built binary
  if docker run --rm --network none -e OWLETLY_DOMAIN=owletly.com -e OWLETLY_ACME_EMAIL=ops@example.com -e OWLETLY_CADDY_GLOBAL= \
      -v "$prod/caddy/Caddyfile:/etc/caddy/Caddyfile:ro" -v "$(caddy_apps):/etc/caddy/apps:ro" "${status_mount[@]}" caddy:2.11-alpine caddy adapt --config /etc/caddy/Caddyfile >/dev/null 2>&1; then
    echo "the stock caddy image adapted the Caddyfile: rate_limit is not in it"; return 1
  fi
  adapt_caddyfile "$img" >"$work/caddy-limits.json" || return 1
  python3 - "$work/caddy-limits.json" <<'PY'
import json, sys
cfg = json.load(open(sys.argv[1]))
routes = [r for s in cfg["apps"]["http"]["servers"].values() for r in s["routes"]]
def handlers(x, acc):
    if isinstance(x, dict):
        if "handler" in x: acc.append(x)
        for v in x.values(): handlers(v, acc)
    elif isinstance(x, list):
        for v in x: handlers(v, acc)
    return acc
def site(host):
    for r in routes:
        if any(host in m.get("host", []) for m in r.get("match", [])):
            return r
    raise SystemExit(f"no site block for {host}")
want = {  # zone: (paths, max events, window seconds)
    "auth_login": ({"/public/v1/identity/auth/login", "/public/v1/identity/auth/mfa"}, 30, 60),
    "auth_signup": ({"/public/v1/identity/auth/signup"}, 10, 600),
    "auth_recovery": ({"/public/v1/identity/auth/forgot", "/public/v1/identity/auth/resend-verification"}, 10, 600),
    "auth_verify": ({"/public/v1/identity/auth/verify-email", "/public/v1/identity/auth/reset"}, 30, 600),
    "checkout_submit": ({"/public/v1/checkout/links/*/submit"}, 30, 600),
}
for host in ("api.owletly.com", "ops.owletly.com", "pay.owletly.com"):
    hs = handlers(site(host), [])
    rl = [h for h in hs if h["handler"] == "rate_limit"]
    assert len(rl) == 1, f"{host}: {len(rl)} rate_limit handlers"
    zones = rl[0]["rate_limits"]
    assert set(zones) == set(want), f"{host}: zones {sorted(zones)}"
    for name, (paths, events, window) in want.items():
        z = zones[name]
        assert z["key"] == "{http.vars.client_ip}", f"{host}/{name}: key {z['key']} (must be the client address, EDGE-1)"
        assert z["max_events"] == events and z["window"] == window * 10**9, f"{host}/{name}: {z['max_events']} per {z['window']} ns"
        m = z["match"]
        assert len(m) == 1 and m[0].get("method") == ["POST"] and set(m[0].get("path", [])) == paths, f"{host}/{name}: match {m}"
    # the limit runs before anything is proxied to core (the first, unconditional handler list of the site)
    first = handlers(site(host)["handle"][0]["routes"][0], [])
    assert any(h["handler"] == "rate_limit" for h in first), f"{host}: rate_limit is not in the site's leading handlers"
    core = [h for h in hs if h["handler"] == "reverse_proxy" and any(u.get("dial") == "core-api:8080" for u in h.get("upstreams", []))]
    assert core, f"{host}: nothing proxied to core"
for host in ("app.owletly.com", "owletly.com", "mon.owletly.com", "auth.owletly.com"):
    assert not [h for h in handlers(site(host), []) if h["handler"] == "rate_limit"], f"{host}: a rate_limit where nothing public is proxied"
# the status page has zones of its own (deploy/prod/status/site.caddy; test_status_page_renders checks them)
status_zones = [h for h in handlers(site("status.owletly.com"), []) if h["handler"] == "rate_limit"]
assert len(status_zones) == 1 and set(status_zones[0]["rate_limits"]) == {"status_page", "status_probes"}, status_zones
PY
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
  # the status page's body is imported from deploy/prod/status/site.caddy
  grep -qF 'header >Strict-Transport-Security "max-age=31536000; includeSubDomains"' "$prod/status/site.caddy" || { echo "status. sends no HSTS"; return 1; }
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
    docker run --rm --network none -e OWLETLY_DOMAIN=owletly.com -e OWLETLY_PROBE_MODULE=https_2xx -e OWLETLY_CORE_ADMIN_TARGET=core-api:8080 \
      -e OWLETLY_PROBE_MAIL="${1:-}" -e OWLETLY_PROBE_SMS="${2:-}" -e OWLETLY_PROBE_AI="${3:-}" -e OWLETLY_PROBE_EXTERNAL_APPS=off \
      -v "$prod/monitoring/victoriametrics/scrape.yml:/s.yml:ro" victoriametrics/victoria-metrics:v1.157.0 \
      -promscrape.config=/s.yml -promscrape.config.dryRun -promscrape.config.strictParse || return 1
  done
  docker run --rm --network none -v "$prod/monitoring/vmalert/rules:/rules:ro" victoriametrics/vmalert:v1.157.0 \
    -rule='/rules/*.yml' -dryRun
  docker run --rm --network none -v "$prod/monitoring/blackbox/blackbox.yml:/b.yml:ro" prom/blackbox-exporter:v0.30.0 \
    --config.file=/b.yml --config.check
}
# probe-public and Caddy's monitoring-network names follow OWLETLY_EDGE_<APP> (review of batch T4): an app this edge does
# not serve is neither probed (PublicEndpointDown, the status page) nor answered by this Caddy on the monitoring
# network; the full edge probes and aliases exactly today's names, with today's labels. VictoriaMetrics itself lists
# the targets it would scrape.
test_probes_follow_the_edge_switches() {
  local f="$work/edge-probes.env" out
  "$gen" --env-file "$f" --domain owletly.com >/dev/null
  aliases() { OWLETLY_ENV_FILE="$f" "$prod/compose.sh" config --format json | python3 -c '
import json, sys
d = json.load(sys.stdin)["services"]
e = d["victoriametrics"]["environment"]
print(" ".join(d["caddy"]["networks"]["monitoring"]["aliases"]), "|", " ".join(e[f"OWLETLY_EDGE_{a}"] for a in ("SITE", "CONSOLE", "OPS", "CHECKOUT")))'; }
  out="$(aliases)"
  [ "$out" = "owletly.com app.owletly.com ops.owletly.com pay.owletly.com api.owletly.com auth.owletly.com | on on on on" ] \
    || { echo "the full edge: $out"; return 1; }
  set_kv OWLETLY_EDGE_SITE off "$f"; set_kv OWLETLY_EDGE_CHECKOUT off "$f"
  # compose.sh sets the aliases itself: a value in .env cannot point the monitoring network elsewhere
  set_kv OWLETLY_CADDY_ALIAS_OPS evil.example "$f"
  out="$(aliases)"
  [ "$out" = "site.edge-off.invalid app.owletly.com ops.owletly.com checkout.edge-off.invalid api.owletly.com auth.owletly.com | off on on off" ] \
    || { echo "site and checkout off: $out"; return 1; }
  targets() { # EDGE_SITE EDGE_CONSOLE EDGE_OPS EDGE_CHECKOUT [PROBE_EXTERNAL_APPS] → probe-public's targets as VictoriaMetrics lists them
    local cid json i
    cid="$(docker run -d --rm --network none -e OWLETLY_DOMAIN=owletly.com -e OWLETLY_PROBE_MODULE=https_2xx -e OWLETLY_CORE_ADMIN_TARGET=core-api:8080 \
      -e OWLETLY_PROBE_MAIL= -e OWLETLY_PROBE_SMS= -e OWLETLY_PROBE_AI= -e OWLETLY_EDGE_SITE="$1" -e OWLETLY_EDGE_CONSOLE="$2" \
      -e OWLETLY_EDGE_OPS="$3" -e OWLETLY_EDGE_CHECKOUT="$4" -e OWLETLY_PROBE_EXTERNAL_APPS="${5:-off}" -v "$prod/monitoring/victoriametrics/scrape.yml:/s.yml:ro" \
      victoriametrics/victoria-metrics:v1.157.0 -promscrape.config=/s.yml -promscrape.config.strictParse)" || return 1
    for i in $(seq 1 40); do
      json="$(docker exec "$cid" wget -qO- 'http://127.0.0.1:8428/api/v1/targets?state=any' 2>/dev/null)" && [ -n "$json" ] && break
      sleep 0.25
    done
    docker rm -f "$cid" >/dev/null 2>&1
    python3 -c '
import json, sys
ts = [t["labels"] for t in json.loads(sys.argv[1])["data"]["activeTargets"] if t["labels"].get("job") == "probe-public"]
assert all(set(l) == {"instance", "job", "gated"} for l in ts), ts
print(" ".join(sorted(l["instance"] + "=" + l["gated"] for l in ts)))' "$json"
  }
  out="$(targets on on on on)" || return 1
  [ "$out" = "https://api.owletly.com/healthz=no https://app.owletly.com/=yes https://auth.owletly.com/=yes https://ops.owletly.com/=yes https://owletly.com/=no https://pay.owletly.com/=no" ] \
    || { echo "the full edge probes: $out"; return 1; }
  out="$(targets off on on off)" || return 1
  [ "$out" = "https://api.owletly.com/healthz=no https://app.owletly.com/=yes https://auth.owletly.com/=yes https://ops.owletly.com/=yes" ] \
    || { echo "site and checkout off: $out"; return 1; }
  out="$(targets off off off off)" || return 1
  [ "$out" = "https://api.owletly.com/healthz=no https://auth.owletly.com/=yes" ] || { echo "the API-only edge: $out"; return 1; }
  # DEP-8: OWLETLY_PROBE_EXTERNAL_APPS=on probes the apps hosted elsewhere too (their names resolve through public DNS on
  # the monitoring network: compose.sh moved Caddy's alias for them), with the same labels; web (the web stack behind
  # this Caddy) is probed like on
  out="$(targets off web on off on)" || return 1
  [ "$out" = "https://api.owletly.com/healthz=no https://app.owletly.com/=yes https://auth.owletly.com/=yes https://ops.owletly.com/=yes https://owletly.com/=no https://pay.owletly.com/=no" ] \
    || { echo "external probes on: $out"; return 1; }
  # shellcheck disable=SC2016 # compose's literal line
  grep -qF 'OWLETLY_PROBE_EXTERNAL_APPS: ${OWLETLY_PROBE_EXTERNAL_APPS:-off}' "$prod/compose.yml" || { echo "compose does not pass OWLETLY_PROBE_EXTERNAL_APPS (default off)"; return 1; }
  grep -q '^# OWLETLY_PROBE_EXTERNAL_APPS=off$' "$prod/.env.example" || { echo "OWLETLY_PROBE_EXTERNAL_APPS not in .env.example §1.4"; return 1; }
  # an app set to web keeps its monitoring alias (this Caddy still answers it)
  set_kv OWLETLY_EDGE_CONSOLE web "$f"
  out="$(aliases)"
  [[ "$out" == *"app.owletly.com"* ]] || { echo "console set to web lost its alias: $out"; return 1; }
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
# the k6 load scenarios (deploy/prod/load, deploy.md §4.2): every script compiles in the k6 image with no network —
# the init context runs (imports, options, the scenario table), so a remote import, a syntax error or a missing export
# fails here, not during a soak. The image tag is pinned (the one run.sh defaults to) so that a k6 release cannot
# break this job without a change in the repository; OWLETLY_K6_IMAGE tries another
test_load_scenarios_compile() {
  local s pinned="grafana/k6:2.4.0" image="${OWLETLY_K6_IMAGE:-grafana/k6:2.4.0}"
  grep -q "OWLETLY_LOAD_IMAGE:-$pinned}" "$prod/load/run.sh" || { echo "run.sh defaults to another k6 image than $pinned"; return 1; }
  for s in "$prod"/load/*.js; do
    case "$(basename "$s")" in lib.js) continue ;; esac
    docker run --rm --network none --user "$(id -u):$(id -g)" -v "$prod/load:/load:ro" "$image" inspect "/load/$(basename "$s")" >/dev/null ||
      { echo "k6 inspect failed: $(basename "$s")"; return 1; }
  done
  # the seven scenarios named in the runbook exist, and the runner knows them
  for s in login inbox quote assess checkout webhooks saturate; do
    [ -f "$prod/load/$s.js" ] || { echo "missing scenario $s.js"; return 1; }
  done
  # the lint reaches the scripts: deploy/eslint.config.js gives prod/load/*.js the recommended rules and k6's globals
  # (the first config matched them with no rules at all, so "eslint clean" meant nothing); the block is required, and
  # where the workspace's eslint is installed (a checkout after npm ci; CI lints deploy on its own) it is run too
  grep -q "files: \['prod/load/\*.js'\]" "$repo/deploy/eslint.config.js" || { echo "deploy/eslint.config.js has no block for prod/load/*.js"; return 1; }
  if [ -x "$repo/node_modules/.bin/eslint" ]; then
    (cd "$repo" && node_modules/.bin/eslint --print-config deploy/prod/load/lib.js | python3 -c '
import json, sys
c = json.load(sys.stdin)
assert c["rules"] and c["rules"]["no-undef"][0] in (2, "error"), ("no rules reach deploy/prod/load", sorted(c["rules"])[:5])
assert c["languageOptions"]["globals"]["__ENV"] == "readonly", "k6 globals missing"') || return 1
    (cd "$repo" && node_modules/.bin/eslint --max-warnings=0 deploy/prod/load) || { echo "eslint: deploy/prod/load"; return 1; }
  fi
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
  files="$(cd "$repo" && ls deploy/prod/*.sh deploy/prod/backup/*.sh deploy/prod/standby/*.sh deploy/prod/secrets/*.sh deploy/prod/gate/user.sh deploy/prod/tests/*.sh \
    deploy/prod/load/*.sh deploy/prod/monitoring/heartbeat.sh deploy/prod/monitoring/alertmanager/render.sh deploy/prod/postgres/grants.sh \
    deploy/prod/postgres/init/*.sh deploy/voice/tests/*.sh services/telephony-gateway/asterisk/entrypoint.sh deploy/web/release.sh \
    deploy/web/validate.sh deploy/web/stack/*.sh deploy/prod/targets.sh)"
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
    OWLETLY_VOICE_GATEWAY_URL=http://voice-gateway:8070 OWLETLY_VOICE_GATEWAY_API_KEY=a1b2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4 \
    OWLETLY_VOICE_GATEWAY_WEBHOOK_SECRET=f0e1d2c3b4a5968778695a4b3c2d1e0ff0e1d2c3 OWLETLY_VOICE_GATEWAY_CALLER_ID=+8809610000000 \
    OWLETLY_WHOP_CLIENT_ID=app_9f8e7d OWLETLY_WHOP_CLIENT_SECRET=whop-9f8e7d OWLETLY_WHOP_WEBHOOK_SECRET=ws_Qm9ndXNXaG9wOWY4ZTdk; do
    set_kv "${kv%%=*}" "${kv#*=}" "$f.case"
  done
  chmod 600 "$f.case"
  "$gen" --env-file "$f.case" --check >/dev/null || { "$gen" --env-file "$f.case" --check; return 1; }
  # half a block, malformed keys, a retired name: refused, each naming the variable and never its value
  for bad in "OWLETLY_BKASH_APP_KEY=9z4k2m" "OWLETLY_STRIPE_SECRET_KEY=not-a-key" "OWLETLY_META_APP_ID=my-app" "OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET=nothing-signed" \
    "OWLETLY_BKASH_API_VERSION=v3" "OWLETLY_SIP_HOST=sip://x" "OWLETLY_SIP_HOST=2001:db8::1:5060" "OWLETLY_WHOP_WEBHOOK_SECRET=not-a-whop-secret" \
    "OWLETLY_VOICE_GATEWAY_URL=voice-gateway:8070/calls" "OWLETLY_VOICE_GATEWAY_API_KEY=short-key-9f8e7d" "OWLETLY_VOICE_GATEWAY_CALLER_ID=Owletly" \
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
  for p in meta stripe bkash sslcommerz shopify woocommerce daraz amazon whop google aliexpress sms_sslwireless sms_alphasms sms_twilio sip voice_gateway; do
    grep -q "warning: $p is not configured" "$work/g10.err" || { echo "no warning for $p:"; cat "$work/g10.err"; return 1; }
  done
  if grep -q 'warning: nagad' "$work/g10.err"; then echo "warned about the configured provider"; return 1; fi
  [ "$(grep -c 'warning: ' "$work/g10.err")" = 16 ] || { echo "$(grep -c 'warning: ' "$work/g10.err") warnings, want 16"; cat "$work/g10.err"; return 1; }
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
# hosting-topology WEB-5, EDGE-10, DEP-12: every public origin and both CORS lists default to their label of
# OWLETLY_DOMAIN (today's single-host deployment, unchanged) and the env file overrides each; moving the console is one
# setting the CORS lists follow; .env.example §1.1 documents every one of them
test_compose_public_origins() {
  local f="$work/origins.env" json
  "$gen" --env-file "$f" --domain owletly.com >/dev/null
  origins() { OWLETLY_ENV_FILE="$1" "$prod/compose.sh" config --format json | python3 -c '
import json, sys
env = json.load(sys.stdin)["services"]["core-api"]["environment"]
for k in ("OWLETLY_PUBLIC_BASE_URL", "OWLETLY_PUBLIC_API_URL", "OWLETLY_CONSOLE_URL", "OWLETLY_OPS_URL", "OWLETLY_CORS_ORIGINS", "OWLETLY_CORS_CREDENTIAL_ORIGINS"):
    print(k + "=" + env.get(k, "<missing>"))'; }
  json="$(origins "$f")" || { echo "$json"; return 1; }
  want_all "$json" "OWLETLY_PUBLIC_BASE_URL=https://pay.owletly.com" "OWLETLY_PUBLIC_API_URL=https://api.owletly.com" \
    "OWLETLY_CONSOLE_URL=https://app.owletly.com" "OWLETLY_OPS_URL=https://ops.owletly.com" \
    "OWLETLY_CORS_ORIGINS=https://app.owletly.com,https://ops.owletly.com,https://pay.owletly.com" \
    "OWLETLY_CORS_CREDENTIAL_ORIGINS=https://app.owletly.com" || return 1
  # the rehearsal's port suffix reaches every derived origin
  set_kv OWLETLY_ORIGIN_PORT :18443 "$f"
  json="$(origins "$f")"
  want_all "$json" "OWLETLY_CONSOLE_URL=https://app.owletly.com:18443" "OWLETLY_PUBLIC_API_URL=https://api.owletly.com:18443" \
    "OWLETLY_CORS_ORIGINS=https://app.owletly.com:18443,https://ops.owletly.com:18443,https://pay.owletly.com:18443" || return 1
  set_kv OWLETLY_ORIGIN_PORT "" "$f"
  # the console on its own host: one line, and both CORS lists follow it
  set_kv OWLETLY_CONSOLE_URL https://console.example.net "$f"
  json="$(origins "$f")"
  want_all "$json" "OWLETLY_CONSOLE_URL=https://console.example.net" \
    "OWLETLY_CORS_ORIGINS=https://console.example.net,https://ops.owletly.com,https://pay.owletly.com" \
    "OWLETLY_CORS_CREDENTIAL_ORIGINS=https://console.example.net" || return 1
  # every variable on its own
  set_kv OWLETLY_PUBLIC_BASE_URL https://checkout.example.net "$f"
  set_kv OWLETLY_PUBLIC_API_URL https://core.example.net "$f"
  set_kv OWLETLY_OPS_URL https://admin.example.net "$f"
  set_kv OWLETLY_CORS_ORIGINS https://console.example.net,https://preview-1.example.net "$f"
  set_kv OWLETLY_CORS_CREDENTIAL_ORIGINS https://console.example.net,https://console-2.example.net "$f"
  json="$(origins "$f")"
  want_all "$json" "OWLETLY_PUBLIC_BASE_URL=https://checkout.example.net" "OWLETLY_PUBLIC_API_URL=https://core.example.net" \
    "OWLETLY_OPS_URL=https://admin.example.net" "OWLETLY_CORS_ORIGINS=https://console.example.net,https://preview-1.example.net" \
    "OWLETLY_CORS_CREDENTIAL_ORIGINS=https://console.example.net,https://console-2.example.net" || return 1
  # an empty line in the env file is the default, not an empty origin
  set_kv OWLETLY_CONSOLE_URL "" "$f"
  set_kv OWLETLY_CORS_CREDENTIAL_ORIGINS "" "$f"
  json="$(origins "$f")"
  want_all "$json" "OWLETLY_CONSOLE_URL=https://app.owletly.com" "OWLETLY_CORS_CREDENTIAL_ORIGINS=https://app.owletly.com" || return 1
  # the template documents each (commented: the defaults apply)
  local n
  for n in OWLETLY_PUBLIC_API_URL OWLETLY_PUBLIC_BASE_URL OWLETLY_CONSOLE_URL OWLETLY_OPS_URL OWLETLY_CORS_ORIGINS OWLETLY_CORS_CREDENTIAL_ORIGINS; do
    grep -q "^# $n=" <<<"$(sed -n '/^# 1.1 /,/^# ─/p' "$prod/.env.example")" || { echo "$n not in .env.example §1.1"; return 1; }
  done
}
# EDGE-1, EDGE-5, EDGE-11, DEP-14 (hosting-topology.md): behind a load balancer or a CDN. Unset, the settings are
# today's behaviour (core trusts its private peers' X-Forwarded-For, the probes stay on :8080, no drain, Caddy trusts no
# proxy); OWLETLY_ADMIN_ADDR moves the probes and the scrape job, the internal probe and the heartbeat follow it
test_compose_load_balancer_settings() {
  local f="$work/lb.env" out
  "$gen" --env-file "$f" --domain owletly.com >/dev/null
  lb() { OWLETLY_ENV_FILE="$1" "$prod/compose.sh" config --format json | python3 -c '
import json, sys
s = json.load(sys.stdin)["services"]
for svc in ("core-api", "core-worker"):
    e = s[svc]["environment"]
    for k in ("OWLETLY_TRUSTED_PROXIES", "OWLETLY_CLIENT_IP_HEADER", "OWLETLY_ADMIN_ADDR", "OWLETLY_DRAIN_DELAY"):
        print(svc + "." + k + "=" + e.get(k, "<missing>"))
for k in ("OWLETLY_EDGE_TRUSTED_PROXIES", "OWLETLY_EDGE_CLIENT_IP_HEADER"):
    print("caddy." + k + "=" + s["caddy"]["environment"].get(k, "<missing>"))
print("vm.OWLETLY_CORE_ADMIN_TARGET=" + s["victoriametrics"]["environment"].get("OWLETLY_CORE_ADMIN_TARGET", "<missing>"))
print("heartbeat.OWLETLY_HEARTBEAT_READY_URL=" + s["heartbeat"]["environment"].get("OWLETLY_HEARTBEAT_READY_URL", "<missing>"))'; }
  out="$(lb "$f")" || { echo "$out"; return 1; }
  want_all "$out" "core-api.OWLETLY_TRUSTED_PROXIES=" "core-api.OWLETLY_CLIENT_IP_HEADER=" "core-api.OWLETLY_ADMIN_ADDR=" \
    "core-api.OWLETLY_DRAIN_DELAY=0s" "core-worker.OWLETLY_ADMIN_ADDR=" "caddy.OWLETLY_EDGE_TRUSTED_PROXIES=" \
    "caddy.OWLETLY_EDGE_CLIENT_IP_HEADER=X-Forwarded-For" "vm.OWLETLY_CORE_ADMIN_TARGET=core-api:8080" \
    "heartbeat.OWLETLY_HEARTBEAT_READY_URL=http://core-api:8080/readyz" || return 1
  set_kv OWLETLY_ADMIN_ADDR :9090 "$f"; set_kv OWLETLY_DRAIN_DELAY 5s "$f"
  set_kv OWLETLY_TRUSTED_PROXIES 10.0.0.0/8 "$f"; set_kv OWLETLY_CLIENT_IP_HEADER X-Real-IP "$f"
  set_kv OWLETLY_EDGE_TRUSTED_PROXIES "173.245.48.0/20 103.21.244.0/22" "$f"; set_kv OWLETLY_EDGE_CLIENT_IP_HEADER CF-Connecting-IP "$f"
  "$gen" --env-file "$f" --check >/dev/null || { "$gen" --env-file "$f" --check; return 1; }
  out="$(lb "$f")" || { echo "$out"; return 1; }
  want_all "$out" "core-api.OWLETLY_TRUSTED_PROXIES=10.0.0.0/8" "core-api.OWLETLY_CLIENT_IP_HEADER=X-Real-IP" \
    "core-api.OWLETLY_ADMIN_ADDR=:9090" "core-api.OWLETLY_DRAIN_DELAY=5s" \
    "caddy.OWLETLY_EDGE_TRUSTED_PROXIES=173.245.48.0/20 103.21.244.0/22" "caddy.OWLETLY_EDGE_CLIENT_IP_HEADER=CF-Connecting-IP" \
    "vm.OWLETLY_CORE_ADMIN_TARGET=core-api:9090" "heartbeat.OWLETLY_HEARTBEAT_READY_URL=http://core-api:9090/readyz" || return 1
  # the scrape configuration with the moved target still parses, and names it
  docker run --rm --network none -e OWLETLY_DOMAIN=owletly.com -e OWLETLY_PROBE_MODULE=https_2xx -e OWLETLY_CORE_ADMIN_TARGET=core-api:9090 \
    -e OWLETLY_PROBE_MAIL= -e OWLETLY_PROBE_SMS= -e OWLETLY_PROBE_AI= -v "$prod/monitoring/victoriametrics/scrape.yml:/s.yml:ro" \
    victoriametrics/victoria-metrics:v1.157.0 -promscrape.config=/s.yml -promscrape.config.dryRun -promscrape.config.strictParse >/dev/null 2>&1 \
    || { echo "scrape.yml does not parse with OWLETLY_CORE_ADMIN_TARGET=core-api:9090"; return 1; }
  local scrape; scrape="$(grep -v '^[[:space:]]*#' "$prod/monitoring/victoriametrics/scrape.yml")"
  grep -q '"%{OWLETLY_CORE_ADMIN_TARGET}"' <<<"$scrape" || { echo "the owletly-core job does not follow OWLETLY_CORE_ADMIN_TARGET"; return 1; }
  grep -q 'http://%{OWLETLY_CORE_ADMIN_TARGET}/readyz' <<<"$scrape" || { echo "the internal probe does not follow OWLETLY_CORE_ADMIN_TARGET"; return 1; }
  if grep -q 'core-api:8080' <<<"$scrape"; then echo "scrape.yml still names core-api:8080"; return 1; fi
  # the template documents each (commented: the defaults apply)
  local n
  for n in OWLETLY_EDGE_TRUSTED_PROXIES OWLETLY_EDGE_CLIENT_IP_HEADER OWLETLY_TRUSTED_PROXIES OWLETLY_CLIENT_IP_HEADER OWLETLY_ADMIN_ADDR OWLETLY_DRAIN_DELAY; do
    grep -q "^# $n=" <<<"$(sed -n '/^# 1.2 /,/^# ─/p' "$prod/.env.example")" || { echo "$n not in .env.example §1.2"; return 1; }
  done
}
# EDGE-1, DEP-14: Caddy's client address. By default it trusts no proxy ({client_ip} is the TCP peer: today's
# behaviour); OWLETLY_EDGE_TRUSTED_PROXIES names a CDN's or a load balancer's ranges, read strictly from the right; core
# gets that one address in both X-Real-IP and X-Forwarded-For, replacing whatever the client sent
test_caddyfile_client_ip() {
  local img; img="$(edge_image)" || return 1
  adapt_caddyfile "$img" >"$work/caddy-ip-default.json" || { echo "adapt with the defaults failed"; return 1; }
  docker run --rm --network none -e OWLETLY_DOMAIN=owletly.com -e OWLETLY_ACME_EMAIL=ops@example.com -e OWLETLY_CADDY_GLOBAL= \
    -e "OWLETLY_EDGE_TRUSTED_PROXIES=173.245.48.0/20 2400:cb00::/32 private_ranges" -e OWLETLY_EDGE_CLIENT_IP_HEADER=CF-Connecting-IP \
    -v "$prod/caddy/Caddyfile:/etc/caddy/Caddyfile:ro" -v "$(caddy_apps):/etc/caddy/apps:ro" "${status_mount[@]}" "$img" \
    caddy adapt --config /etc/caddy/Caddyfile >"$work/caddy-ip-cdn.json" 2>/dev/null || { echo "adapt behind a CDN failed"; return 1; }
  python3 - "$work/caddy-ip-default.json" "$work/caddy-ip-cdn.json" <<'PY'
import json, sys
def handlers(x, acc):
    if isinstance(x, dict):
        if "handler" in x: acc.append(x)
        for v in x.values(): handlers(v, acc)
    elif isinstance(x, list):
        for v in x: handlers(v, acc)
    return acc
for path, ranges, hdr in ((sys.argv[1], None, ["X-Forwarded-For"]), (sys.argv[2], ["173.245.48.0/20", "2400:cb00::/32", "10.0.0.0/8"], ["CF-Connecting-IP"])):
    cfg = json.load(open(path))
    servers = cfg["apps"]["http"]["servers"]
    for name, srv in servers.items():
        if not srv.get("routes"):
            continue
        tp = srv.get("trusted_proxies")
        assert tp and tp.get("source") == "static", f"{path} {name}: trusted_proxies {tp}"
        if ranges is None:
            assert not tp.get("ranges"), f"{path} {name}: Caddy trusts {tp.get('ranges')} by default (it is the edge)"
        else:
            assert all(r in tp.get("ranges", []) for r in ranges), f"{path} {name}: ranges {tp.get('ranges')}"
        assert srv.get("trusted_proxies_strict"), f"{path} {name}: X-Forwarded-For is not read strictly from the right"
        assert srv.get("client_ip_headers") == hdr, f"{path} {name}: client_ip_headers {srv.get('client_ip_headers')}"
    core = [h for s in servers.values() for h in handlers(s.get("routes", []), [])
            if h["handler"] == "reverse_proxy" and any(u.get("dial") == "core-api:8080" for u in h.get("upstreams", []))]
    assert core, "nothing proxied to core"
    for h in core:
        st = h.get("headers", {}).get("request", {}).get("set", {})
        assert st.get("X-Real-Ip") == ["{http.vars.client_ip}"] and st.get("X-Forwarded-For") == ["{http.vars.client_ip}"], f"core headers {st}"
PY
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
  case "$a" in +*|@*) ;; -x) rev=1 ;; A|AAAA|MX|TXT|CAA|PTR|CNAME) type="$a" ;; *) name="$a" ;; esac
done
[ "$rev" = 1 ] && { type=PTR; name="$(echo "$name" | awk -F. '{print $4"."$3"."$2"."$1".in-addr.arpa"}')"; }
awk -v k="$type $name" -F ' → ' '$1 == k {print $2}' "$FAKE_DNS"
FAKE
  chmod +x "$d/dig"
}
dns_table() { # domain ip → a complete fake DNS table for dns.sh's records
  local h
  for h in "" www. app. ops. pay. api. auth. mon. status. mail. mta-sts.; do echo "A ${h}$1 → $2"; done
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
assert {i["name"] for i in items if i["type"] == "A"} >= {"@", "www", "app", "ops", "pay", "api", "auth", "mon", "status", "mail", "mta-sts"}' \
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
  grep -q '^11 ok, 0 missing$' <<<"$(FAKE_DNS="$work/dns.ok" OWLETLY_DIG="$d/dig" "$dns" --domain shop.example --ipv4 203.0.113.7 --check --web-only)" \
    || { echo "--web-only did not check exactly the 11 A records (the web hosts with status., mail, mta-sts)"; return 1; }
}

# ───────────────────────── doctor.sh ─────────────────────────
doctor_case() { # dir → a stack copy with fake tools; prints nothing
  local d="$1"
  rm -rf "$d"; mkdir -p "$d/bin"
  cp "$prod/doctor.sh" "$prod/dns.sh" "$prod/targets.sh" "$prod/gen-secrets.sh" "$d/"; mkdir -p "$d/profiles"; cp "$prod/profiles/"*.env "$d/profiles/"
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
  # core's readiness: :8080 by default, the admin listener when compose says so (OWLETLY_ADMIN_ADDR, EDGE-5)
  : >"$d/log"; run_hb env >/dev/null
  grep -q 'http://core-api:8080/readyz' "$d/log" || { echo "the default readiness URL was not checked: $(cat "$d/log")"; return 1; }
  : >"$d/log"; run_hb env OWLETLY_HEARTBEAT_READY_URL=http://core-api:9090/readyz >/dev/null
  grep -q 'http://core-api:9090/readyz' "$d/log" || { echo "OWLETLY_HEARTBEAT_READY_URL was ignored: $(cat "$d/log")"; return 1; }
}

# smoke.sh against a fake edge: a fake curl answers like Caddy for the hosts it serves and cannot connect (000) to the
# others (FAKE_UNSERVED: labels such as "apex www. app."). An app switched off with OWLETLY_EDGE_<APP>=off is served
# elsewhere, so the smoke test after a deploy of an API-only or admin edge must skip it, not fail on it (WEB-6, DEP-6).
# FAKE_GATE_OFF_OPEN: auth. still answers outside checks while OWLETLY_GATE_REMOTE is off (today's 403 missing);
# FAKE_APP_OPEN: app. serves the console to anonymous visitors; dir/bin/getent resolves only FAKE_PUBLIC_DNS's names
smoke_fake() { # dir → dir/bin/curl, a fake answering as the edge does (FAKE_UNSERVED, FAKE_CORS_REFUSED, FAKE_GATE_BYPASS, FAKE_CONFIG_API)
  local d="$1"
  rm -rf "$d"; mkdir -p "$d/bin"
  # shellcheck disable=SC2016 # the fake's own code
  printf '%s\n' '#!/usr/bin/env bash' '[ "$1" = hosts ] || exit 2' 'case " ${FAKE_PUBLIC_DNS:-} " in *" $2 "*) echo "192.0.2.80 $2" ;; *) exit 2 ;; esac' >"$d/bin/getent"
  chmod +x "$d/bin/getent"
  cat >"$d/bin/curl" <<'FAKE'
#!/usr/bin/env bash
out=/dev/null; hdr=/dev/null; method=GET; origin=""; xfh=""
while [ $# -gt 1 ]; do
  case "$1" in
    -o) out="$2"; shift ;; -D) hdr="$2"; shift ;; -X) method="$2"; shift ;;
    --resolve) echo "$2" >>"$SMOKE_LOG.resolve"; shift ;;
    -H) case "$2" in Origin:*) origin="${2#Origin: }" ;; X-Forwarded-Host:*) xfh="${2#X-Forwarded-Host: }" ;; esac; shift ;;
  esac
  shift
done
u="$1"; echo "$u" >>"$SMOKE_LOG"
rest="${u#https://}"; host="${rest%%/*}"; path="/${rest#*/}"; [ "$rest" = "$host" ] && path=/
label="${host%example.org}"; [ -n "$label" ] || label=apex
: >"$out"; : >"$hdr"
case " ${FAKE_UNSERVED:-} " in *" $label "*) printf 000; exit 7 ;; esac
reply() { printf '%s' "$2" >"$out"; printf '%b' "${3:-}" >"$hdr"; printf '%s' "$1"; }
if [ "$method" = OPTIONS ]; then
  echo "OPTIONS $u $origin" >>"$SMOKE_LOG"
  case " ${FAKE_CORS_REFUSED:-} " in *" $origin "*) reply 404 '' ;; *) reply 204 '' "access-control-allow-origin: $origin\n" ;; esac
  exit 0
fi
case "$label$path" in
  api./healthz) reply 200 '{"status":"ok"}' ;;
  auth./api/authz/forward-auth)
    if [ "$({ grep -E '^OWLETLY_GATE_REMOTE=' "$OWLETLY_ENV_FILE" || true; } | tail -n 1 | cut -d= -f2)" != on ] && [ -z "${FAKE_GATE_OFF_OPEN:-}" ]; then reply 403 ''
    elif [ "${xfh%%.*}" = app ] && [ -z "${FAKE_GATE_BYPASS:-}" ]; then reply 302 '' 'location: https://auth.example.org/?rd=x\n'; else reply 200 ''; fi ;;
  app./) if [ -n "${FAKE_APP_OPEN:-}" ]; then reply 200 '<div id="root">'; else reply 302 '' 'location: https://auth.example.org/?rd=x\n'; fi ;;
  ops-api./ops/v1/system) reply 302 '' 'location: https://auth.example.org/?rd=x\n' ;;
  */owletly-config.json) reply 200 "{\"apiUrl\": \"${FAKE_CONFIG_API:-https://api.example.org}\"}" ;;
  apex/ | apex/legal/alpha-tester-agreement/) reply 200 'Lumetrix' ;;
  pay./) reply 200 '<div id="root">' "content-security-policy: default-src 'self'; frame-ancestors 'none'\nstrict-transport-security: max-age=31536000; includeSubDomains\n" ;;
  pay./public/*) reply 404 '{"type":"about:blank"}' ;;
  auth./) reply 200 'Authelia' ;;
  mta-sts./*) reply 200 'mx: mail.example.org' ;;
  status./) reply 200 'Owletly status' 'cache-control: no-store\n' ;;
  ops./ | mon./ | ops./ops/v1/system) reply 302 '' 'location: https://auth.example.org/?rd=x\n' ;;
  *) reply 404 '' ;;
esac
FAKE
  chmod +x "$d/bin/curl"
}
test_smoke_skips_apps_off_the_edge() {
  local d="$work/smoke" out code
  smoke_fake "$d"
  run_smoke() { # env file lines...; FAKE_UNSERVED from the caller
    printf '%s\n' OWLETLY_DOMAIN=example.org OWLETLY_ORIGIN_PORT= "$@" >"$d/.env"
    : >"$d/log"; : >"$d/log.resolve"
    code=0; out="$(SMOKE_LOG="$d/log" PATH="$d/bin:$PATH" OWLETLY_ENV_FILE="$d/.env" bash "$prod/smoke.sh" 2>&1)" || code=$?
  }
  # the full edge (no switch in the file: every app on): every host checked, nothing skipped
  FAKE_UNSERVED='' run_smoke
  [ "$code" = 0 ] || { echo "full edge: exit $code"; echo "$out"; return 1; }
  if grep -q '^skip' <<<"$out"; then echo "full edge skipped something"; echo "$out"; return 1; fi
  for h in https://example.org/ https://pay.example.org/ https://app.example.org/ https://ops.example.org/; do grep -qxF "$h" "$d/log" || { echo "full edge never asked $h"; return 1; }; done
  # an app on (by default, or written on) whose host does not answer still fails the deploy
  FAKE_UNSERVED='pay.' run_smoke
  if ! { [ "$code" = 1 ] && grep -q '^FAIL  checkout' <<<"$out"; }; then echo "an unserved checkout passed with the switch on (default): exit $code"; echo "$out"; return 1; fi
  FAKE_UNSERVED='ops.' run_smoke OWLETLY_EDGE_OPS=on
  if ! { [ "$code" = 1 ] && grep -q '^FAIL  ops' <<<"$out"; }; then echo "an unserved ops. passed with OWLETLY_EDGE_OPS=on: exit $code"; echo "$out"; return 1; fi
  # the API-only edge: every app off and served elsewhere; the API, the gate, monitoring, MTA-STS and status still checked
  FAKE_UNSERVED='apex www. app. ops. pay.' run_smoke OWLETLY_EDGE_SITE=off OWLETLY_EDGE_CONSOLE=off OWLETLY_EDGE_OPS=off OWLETLY_EDGE_CHECKOUT=off OWLETLY_GATE_CONSOLE=off
  [ "$code" = 0 ] || { echo "API-only edge: exit $code"; echo "$out"; return 1; }
  want_all "$out" 'skip  the site (example.org, www.): OWLETLY_EDGE_SITE=off' 'skip  checkout (pay.): OWLETLY_EDGE_CHECKOUT=off' 'skip  ops console (ops.): OWLETLY_EDGE_OPS=off, no ops console on this server' \
    'skip  console (app.): OWLETLY_EDGE_CONSOLE=off' 'ok    API liveness' 'ok    mon is behind the gate' 'ok    status page' 'smoke.sh: every check passed' || return 1
  if grep -qE '^https://(app|ops|pay|www)\.example\.org|^https://example\.org' "$d/log"; then echo "asked a host this edge does not serve:"; cat "$d/log"; return 1; fi
  # the admin edge: ops only, still behind the gate
  FAKE_UNSERVED='apex www. app. pay.' run_smoke OWLETLY_EDGE_SITE=off OWLETLY_EDGE_CONSOLE=off OWLETLY_EDGE_CHECKOUT=off OWLETLY_GATE_CONSOLE=off
  [ "$code" = 0 ] || { echo "admin edge: exit $code"; echo "$out"; return 1; }
  want_all "$out" 'ok    ops is behind the gate' 'ok    ops API refuses anonymous visitors at the gate' || return 1
  if grep -q '^skip  ops' <<<"$out"; then echo "the admin edge skipped ops"; return 1; fi
  # the console off the edge with the gate on (another server applies it): unknown where (no OWLETLY_DNS_APP) and a name
  # public DNS does not know is skipped rather than tested through a Caddy with no site for it
  FAKE_UNSERVED='app.' run_smoke OWLETLY_EDGE_CONSOLE=off
  if ! { [ "$code" = 0 ] && grep -q 'skip  console (app.)' <<<"$out"; }; then echo "console off: exit $code"; echo "$out"; return 1; fi
  # a name public DNS knows is checked there: the gate is this server's setting, but the web stack's edge applies it with
  # its own OWLETLY_GATE_CONSOLE, which may disagree (review of batch T5)
  FAKE_PUBLIC_DNS='app.example.org' run_smoke OWLETLY_EDGE_CONSOLE=off OWLETLY_GATE_REMOTE=on
  [ "$code" = 0 ] || { echo "console through public DNS: exit $code"; echo "$out"; return 1; }
  want_all "$out" 'note  console (app.) is hosted elsewhere (public DNS; OWLETLY_DNS_APP unset)' 'ok    console (hosted elsewhere) is behind the gate (302 to auth.)' || return 1
  if grep -q '^app\.' "$d/log.resolve"; then echo "app. resolved by hand without a target:"; cat "$d/log.resolve"; return 1; fi
  FAKE_PUBLIC_DNS='app.example.org' FAKE_APP_OPEN=1 run_smoke OWLETLY_EDGE_CONSOLE=off OWLETLY_GATE_REMOTE=on
  { [ "$code" = 1 ] && grep -q '^FAIL  console (hosted elsewhere): anonymous visitor got 200' <<<"$out"; } || { echo "an ungated console elsewhere passed: $code"; echo "$out"; return 1; }
  # once the console is open on purpose (the public beta) it is not asked about
  FAKE_PUBLIC_DNS='app.example.org' FAKE_APP_OPEN=1 run_smoke OWLETLY_EDGE_CONSOLE=off OWLETLY_GATE_CONSOLE=off
  if ! { [ "$code" = 0 ] && grep -q 'skip  console (app.)' <<<"$out"; }; then echo "the open console: exit $code"; echo "$out"; return 1; fi
  # OWLETLY_GATE_REMOTE off (the default): auth. refuses other servers' checks (403), so a web edge set up to ask it fails
  # closed; one that still answers them is a failure
  FAKE_UNSERVED='' run_smoke
  grep -q "^ok    the gate refuses other servers' checks (OWLETLY_GATE_REMOTE=off) (403)" <<<"$out" || { echo "the 403 is not checked"; echo "$out"; return 1; }
  FAKE_UNSERVED='' FAKE_GATE_OFF_OPEN=1 run_smoke
  { [ "$code" = 1 ] && grep -q "^FAIL  the gate refuses other servers' checks (OWLETLY_GATE_REMOTE=off): .* answered 200, want 403" <<<"$out"; } \
    || { echo "an open authz path with the remote gate off passed: $code"; echo "$out"; return 1; }
}

# dns.sh and doctor.sh follow the same switches as Caddy and smoke.sh (review of batch T4): an app this edge does not
# serve gets no A record pointing here and no certificate check here; the full edge is today's set of names.
# DEP-13, DEP-5, DEP-7 (hosting-topology.md): an app hosted elsewhere is checked where OWLETLY_DNS_<NAME> says (an address:
# --resolve there; a CNAME: public DNS; unknown: skip): the page, the API its runtime file names, the gate in front of a
# gated console and ops; ops-api. and the remote gate check (OWLETLY_GATE_REMOTE) are checked here; the API's answer to a
# browser's preflight from the console's origin and from a checkout hosted elsewhere; each check bites
test_smoke_follows_the_dns_targets() {
  local d="$work/smoke-map" out code
  smoke_fake "$d"
  run_split() { # env lines...
    printf '%s\n' OWLETLY_DOMAIN=example.org OWLETLY_ORIGIN_PORT= OWLETLY_EDGE_SITE=off OWLETLY_EDGE_CONSOLE=off OWLETLY_EDGE_CHECKOUT=off \
      OWLETLY_EDGE_OPS=off OWLETLY_EDGE_OPS_API=on OWLETLY_GATE_REMOTE=on OWLETLY_DNS_APP=A:203.0.113.9 OWLETLY_DNS_OPS=A:203.0.113.9 \
      OWLETLY_DNS_PAY=CNAME:cname.vercel-dns.com "$@" >"$d/.env"
    : >"$d/log"; : >"$d/log.resolve"
    code=0; out="$(SMOKE_LOG="$d/log" PATH="$d/bin:$PATH" OWLETLY_ENV_FILE="$d/.env" bash "$prod/smoke.sh" 2>&1)" || code=$?
  }
  FAKE_UNSERVED='apex www.' run_split
  [ "$code" = 0 ] || { echo "the split: exit $code"; echo "$out"; return 1; }
  want_all "$out" 'ok    console (hosted elsewhere) is behind the gate (302 to auth.)' 'ok    ops (hosted elsewhere) is behind the gate' \
    "ok    checkout's owletly-config.json names the API (https://api.example.org)" 'ok    the API allows the checkout (https://pay.example.org) cross-origin' \
    'ok    the API allows the console (https://app.example.org) cross-origin' 'ok    ops-api. refuses anonymous visitors at the gate' \
    "ok    the gate answers a remote edge's check for app." 'skip  the site (example.org, www.)' 'note  console (app.) is hosted elsewhere (203.0.113.9)' \
    'note  checkout (pay.) is hosted elsewhere (CNAME, public DNS)' || return 1
  { grep -qx 'app.example.org:443:203.0.113.9' "$d/log.resolve" && grep -qx 'ops.example.org:443:203.0.113.9' "$d/log.resolve"; } \
    || { echo "app. and ops. not resolved to the web server:"; cat "$d/log.resolve"; return 1; }
  if grep -qE '^(pay\.|www\.)?example\.org:' "$d/log.resolve"; then echo "a CNAME or unknown name was resolved by hand:"; cat "$d/log.resolve"; return 1; fi
  grep -qxF 'OPTIONS https://api.example.org/public/v1/identity/auth/login https://pay.example.org' "$d/log" || { echo "no preflight from pay."; cat "$d/log"; return 1; }
  # each check bites: the gate asked about auth. itself (everyone passes), a refused origin, a runtime file naming another API
  FAKE_UNSERVED='apex www.' FAKE_GATE_BYPASS=1 run_split
  { [ "$code" = 1 ] && grep -q "^FAIL  auth./api/authz/forward-auth answered 200" <<<"$out"; } || { echo "a bypassing gate passed: $code"; echo "$out"; return 1; }
  FAKE_UNSERVED='apex www.' FAKE_CORS_REFUSED='https://pay.example.org' run_split
  { [ "$code" = 1 ] && grep -q '^FAIL  the API refused the preflight from the checkout' <<<"$out"; } || { echo "a refused preflight passed: $code"; echo "$out"; return 1; }
  FAKE_UNSERVED='apex www.' FAKE_CONFIG_API=https://api.other.example run_split
  { [ "$code" = 1 ] && grep -q "^FAIL  checkout's owletly-config.json (200) does not name the API" <<<"$out"; } || { echo "a checkout pointed at another API passed: $code"; echo "$out"; return 1; }
  # without a target the apps off the edge are skipped as before, and ops-api. is not asked while it is off
  FAKE_UNSERVED='apex www. app. ops. pay.' run_split OWLETLY_DNS_APP= OWLETLY_DNS_OPS= OWLETLY_DNS_PAY= OWLETLY_EDGE_OPS_API=off OWLETLY_GATE_REMOTE=off OWLETLY_GATE_CONSOLE=off
  [ "$code" = 0 ] || { echo "unknown targets: exit $code"; echo "$out"; return 1; }
  want_all "$out" 'skip  console (app.)' 'skip  checkout (pay.)' 'skip  ops console (ops.)' || return 1
  if grep -q 'ops-api\.' "$d/log"; then echo "asked ops-api. while it is off"; return 1; fi
}
# DEP-13: dns.sh, doctor.sh (and smoke.sh above) read one target map, OWLETLY_DNS_<NAME> (deploy/prod/targets.sh): another
# server's A and AAAA, a CNAME (an ALIAS at the apex: Spaceship's flattening; the zone file's CNAME; Spaceship's JSON),
# external (left out, said why); ops-api. listed once it is on; OWLETLY_CAA_ISSUERS widens the CAA record; --check reads
# CNAMEs and the apex's flattened answer; doctor checks each certificate where the name points
test_dns_and_doctor_follow_the_target_map() {
  local dns="$prod/dns.sh" d="$work/dns-map" out
  rm -rf "$d"; mkdir -p "$d"
  printf '%s\n' OWLETLY_DOMAIN=shop.example OWLETLY_EDGE_SITE=off OWLETLY_EDGE_CONSOLE=off OWLETLY_EDGE_CHECKOUT=off OWLETLY_EDGE_OPS_API=on \
    OWLETLY_DNS_APEX=CNAME:shop.netlify.app OWLETLY_DNS_WWW=CNAME:shop.netlify.app 'OWLETLY_DNS_APP=A:198.51.100.4,2001:db8::4' \
    OWLETLY_DNS_PAY=CNAME:cname.vercel-dns.com. OWLETLY_DNS_MON=external 'OWLETLY_CAA_ISSUERS=letsencrypt.org pki.goog' >"$d/map.env"
  out="$("$dns" --env-file "$d/map.env" --ipv4 203.0.113.7)" || return 1
  for row in 'ALIAS  @                 shop.netlify.app  (a CNAME at @, flattened)' 'CNAME  www               shop.netlify.app' \
    'A      app               198.51.100.4' 'AAAA   app               2001:db8::4' 'CNAME  pay               cname.vercel-dns.com' \
    'A      ops-api           203.0.113.7' 'A      ops               203.0.113.7' 'flag 0, tag issue, value pki.goog' 'flag 0, tag issue, value letsencrypt.org' \
    'Not listed: mon.shop.example (OWLETLY_DNS_MON=external)' 'only letsencrypt.org pki.goog may issue'; do
    grep -qF -- "$row" <<<"$out" || { echo "missing: $row"; echo "$out"; return 1; }
  done
  if grep -qE '^ *[0-9]+  A +(@|www|pay|mon) ' <<<"$out"; then echo "a name pointed elsewhere still has this server's A: $out"; return 1; fi
  out="$("$dns" --env-file "$d/map.env" --ipv4 203.0.113.7 --format zone)" || return 1
  want_all "$out" '@                        IN CNAME shop.netlify.app.' 'pay                      IN CNAME cname.vercel-dns.com.' \
    'app                      IN A     198.51.100.4' '@                        IN CAA   0 issue "pki.goog"' || return 1
  "$dns" --env-file "$d/map.env" --ipv4 203.0.113.7 --format json | python3 -c '
import json, sys
items = json.load(sys.stdin)["items"]
alias = [i for i in items if i["type"] == "ALIAS"]
cname = {i["name"]: i["cname"] for i in items if i["type"] == "CNAME"}
assert alias == [{"type": "ALIAS", "name": "@", "aliasName": "shop.netlify.app", "ttl": 300}], alias
assert cname == {"www": "shop.netlify.app", "pay": "cname.vercel-dns.com"}, cname
assert sorted(i["value"] for i in items if i["type"] == "CAA" and i["tag"] == "issue") == ["letsencrypt.org", "pki.goog"]' || { echo "JSON payload"; return 1; }
  # --check: the CNAMEs, the apex's flattened answer, the other server's addresses
  fake_dig "$d/bin"
  { echo "A shop.example → 75.2.60.5"; echo "CNAME www.shop.example → shop.netlify.app."; echo "A app.shop.example → 198.51.100.4"
    echo "AAAA app.shop.example → 2001:db8::4"; echo "CNAME pay.shop.example → cname.vercel-dns.com."
    for h in ops api auth status ops-api mail mta-sts; do echo "A $h.shop.example → 203.0.113.7"; done; } >"$d/zone"
  out="$(FAKE_DNS="$d/zone" OWLETLY_DIG="$d/bin/dig" "$dns" --env-file "$d/map.env" --ipv4 203.0.113.7 --check --web-only)" || { echo "the map's zone failed: $out"; return 1; }
  want_all "$out" 'ok    ALIAS shop.example → shop.netlify.app (answers 75.2.60.5)' 'ok    CNAME pay.shop.example → cname.vercel-dns.com' \
    'ok    AAAA app.shop.example → 2001:db8::4' 'skip  mon.shop.example: OWLETLY_DNS_MON=external' || return 1
  grep -v '^CNAME pay' "$d/zone" >"$d/zone2"
  if out="$(FAKE_DNS="$d/zone2" OWLETLY_DIG="$d/bin/dig" "$dns" --env-file "$d/map.env" --ipv4 203.0.113.7 --check --web-only)"; then echo "a missing CNAME passed"; return 1; fi
  want_all "$out" 'MISS  CNAME pay.shop.example → nothing (want cname.vercel-dns.com)' 'add at Spaceship: CNAME  Host "pay"  Value cname.vercel-dns.com' || return 1
  # doctor.sh: each certificate where its name points: this server, the web server's address, the CDN's name
  doctor_case "$d/doc"
  # shellcheck disable=SC2016 # the fake's own code
  printf '%s\n' '#!/usr/bin/env bash' \
    'case "$1" in' \
    '  s_client) n=""; c=""; p=""; for a in "$@"; do [ "$p" = -servername ] && n="$a"; [ "$p" = -connect ] && c="$a"; p="$a"; done; echo "$n@$c" >>"$FAKE_TLS_LOG"; echo "CERT $n" ;;' \
    '  x509) read -r _ || exit 1; case "$*" in *checkend*) exit 0 ;; esac; echo "issuer=C = US, O = Let'"'"'s Encrypt, CN = R11"; echo "notAfter=$(date -u -d "+60 days" "+%b %e %H:%M:%S %Y GMT")" ;;' \
    'esac' >"$d/doc/bin/openssl"
  chmod +x "$d/doc/bin/openssl"
  while IFS= read -r l; do set_kv "${l%%=*}" "${l#*=}" "$d/doc/.env"; done < <(grep -v '^OWLETLY_DOMAIN=' "$d/map.env")
  chmod 600 "$d/doc/.env"
  : >"$d/tls.log"
  out="$(FAKE_TLS_LOG="$d/tls.log" OWLETLY_DOCTOR_OPENSSL="$d/doc/bin/openssl" doc "$d/doc" tls)" || { echo "doctor failed: $out"; return 1; }
  for w in shop.example@shop.example:443 www.shop.example@www.shop.example:443 app.shop.example@198.51.100.4:443 pay.shop.example@pay.shop.example:443 \
    api.shop.example@127.0.0.1:443 ops-api.shop.example@127.0.0.1:443 mta-sts.shop.example@127.0.0.1:443; do
    grep -qxF "$w" "$d/tls.log" || { echo "doctor did not check $w:"; cat "$d/tls.log"; return 1; }
  done
  if grep -q '^mon\.' "$d/tls.log"; then echo "checked an external name"; return 1; fi
  want_all "$out" 'skip  mon.shop.example (OWLETLY_DNS_MON=external)' 'ok    app.shop.example: valid' || return 1
}
# The split's settings (gen-secrets.sh --check; ADR-0034): web for each app; the console off the edge with the gate on
# only when the web stack on another server gates it (OWLETLY_GATE_REMOTE=on); ops-api. needs the remote gate too; ops
# off without ops-api. still warns; the DNS map, the CAA list and the web upstream are checked; the template lists them
test_gen_check_split_settings() {
  local f="$work/split-check.env" out
  "$gen" --env-file "$f" --domain owletly.com >/dev/null
  ok_with() { local k; cp "$f" "$f.t"; for k in "$@"; do set_kv "${k%%=*}" "${k#*=}" "$f.t"; done; chmod 600 "$f.t"; out="$("$gen" --env-file "$f.t" --check 2>&1)"; }
  for kv in OWLETLY_EDGE_SITE=web OWLETLY_EDGE_CONSOLE=web OWLETLY_EDGE_OPS=web OWLETLY_EDGE_CHECKOUT=web OWLETLY_WEB_UPSTREAM=web-edge:8080 \
    OWLETLY_PROBE_EXTERNAL_APPS=on 'OWLETLY_DNS_APP=A:203.0.113.9,2001:db8::9' OWLETLY_DNS_PAY=CNAME:cname.vercel-dns.com OWLETLY_DNS_MON=external \
    'OWLETLY_CAA_ISSUERS=letsencrypt.org, pki.goog'; do
    ok_with "$kv" || { echo "$kv refused: $out"; return 1; }
  done
  ok_with OWLETLY_EDGE_CONSOLE=off OWLETLY_GATE_REMOTE=on || { echo "the remote-gated console refused: $out"; return 1; }
  if ok_with OWLETLY_EDGE_CONSOLE=off; then echo "the console off the edge, gated, without the remote gate passed"; return 1; fi
  grep -q 'set OWLETLY_GATE_REMOTE=on' <<<"$out" || { echo "$out"; return 1; }
  if ok_with OWLETLY_EDGE_OPS_API=on; then echo "ops-api. without the remote gate passed"; return 1; fi
  ok_with OWLETLY_EDGE_OPS=off OWLETLY_EDGE_OPS_API=on OWLETLY_GATE_REMOTE=on || { echo "ops on the web stack refused: $out"; return 1; }
  if grep -q 'no ops console at all' <<<"$out"; then echo "warned about ops served by the web stack"; return 1; fi
  ok_with OWLETLY_EDGE_OPS=off || { echo "$out"; return 1; }
  grep -q 'no ops console at all' <<<"$out" || { echo "ops off without ops-api. no longer warns: $out"; return 1; }
  local bad
  for bad in OWLETLY_EDGE_CONSOLE=webb OWLETLY_EDGE_OPS_API=yes OWLETLY_GATE_REMOTE=1 OWLETLY_PROBE_EXTERNAL_APPS=true OWLETLY_WEB_UPSTREAM=http://web-edge \
    OWLETLY_DNS_APP=B:1.2.3.4 OWLETLY_DNS_APP=A:1.2.3 OWLETLY_DNS_PAY=CNAME:https://x 'OWLETLY_CAA_ISSUERS=letsencrypt.org;x'; do
    if ok_with "$bad"; then echo "$bad was accepted"; return 1; fi
  done
  for k in OWLETLY_WEB_UPSTREAM OWLETLY_GATE_REMOTE OWLETLY_EDGE_OPS_API OWLETLY_PROBE_EXTERNAL_APPS OWLETLY_DNS_APP OWLETLY_CAA_ISSUERS; do
    grep -q "^# $k=" "$prod/.env.example" || { echo "$k not in .env.example §1.4"; return 1; }
  done
}
# ADR-0034: the web stack (deploy/web/stack/web.sh) with a fake docker, cosign and curl. The remote layout (a server of
# its own) and the local one (`compose.sh web`, the API stack's env file): what each derives (the apps served, the gate,
# the API each app is pointed at), the compose call (project, env file, layout file; the shell's values never win),
# Caddy reloaded after `up -d`; `deploy` writes the version, pulls, verifies the image's signature (or refuses), runs
# up without pulling, reloads and smoke-tests; each bad setting is named; the smoke test checks what a browser reaches
test_web_stack_script() {
  local d="$work/web-stack" w="$repo/deploy/web/stack/web.sh" out code
  rm -rf "$d"; mkdir -p "$d/bin"
  # shellcheck disable=SC2016 # the fakes' own code
  printf '%s\n' '#!/usr/bin/env bash' 'echo "docker $*" >>"$FAKE_LOG"' \
    'case " $* " in *" up "*|*" config "*) env | grep -E "^OWLETLY_WEB_[A-Z_]+=" | sort >"$FAKE_LOG.env" ;; esac' \
    'case "$*" in *"image inspect"*) echo "ghcr.io/lumetrix/owletly-web@sha256:$(printf "a%.0s" $(seq 64))" ;; esac' \
    'case "$*" in *" up "*) [ -z "${FAKE_UP_FAILS:-}" ] || exit 1 ;; esac' \
    'case "$*" in *"caddy reload"*) [ -z "${FAKE_RELOAD_FAILS:-}" ] || exit 1 ;; esac' >"$d/bin/docker"
  # shellcheck disable=SC2016 # the fake's own code
  printf '%s\n' '#!/bin/sh' 'echo "sleep $*" >>"$FAKE_LOG"' >"$d/bin/sleep" # the reload's back-off, without the wait
  # shellcheck disable=SC2016 # the fake's own code
  printf '%s\n' '#!/usr/bin/env bash' 'echo "cosign $*" >>"$FAKE_LOG"' '[ -z "${FAKE_COSIGN_FAILS:-}" ]' >"$d/bin/cosign"
  cat >"$d/bin/curl" <<'FAKE'
#!/usr/bin/env bash
out=/dev/null; hdr=/dev/null; method=GET; origin=""
while [ $# -gt 1 ]; do
  case "$1" in -o) out="$2"; shift ;; -D) hdr="$2"; shift ;; -X) method="$2"; shift ;; -H) case "$2" in Origin:*) origin="${2#Origin: }" ;; esac; shift ;; --resolve) echo "resolve $2" >>"$FAKE_LOG"; shift ;; esac
  shift
done
u="$1"; echo "curl $method $u" >>"$FAKE_LOG"
rest="${u#https://}"; host="${rest%%/*}"; path="/${rest#*/}"; [ "$rest" = "$host" ] && path=/
host="${host%:*}"
reply() { printf '%s' "$2" >"$out"; printf '%b' "${3:-}" >"$hdr"; printf '%s' "$1"; }
api="${FAKE_API:-https://api.shop.example}"
if [ "$method" = OPTIONS ]; then reply 204 '' "access-control-allow-origin: $origin\n"; exit 0; fi
case "$host$path" in
  shop.example/) reply 200 'Lumetrix' ;;
  pay.shop.example/) reply 200 "<meta name=\"owletly-api-origin\" content=\"$api\"><div id=\"root\">" "content-security-policy: default-src 'self'; frame-ancestors 'none'\n" ;;
  pay.shop.example/owletly-config.json) reply 200 "{\"apiUrl\": \"$api\"}" ;;
  app.shop.example/|ops.shop.example/|ops.shop.example/ops/v1/system) reply 302 '' 'location: https://auth.shop.example/?rd=x\n' ;;
  auth.shop.example/api/authz/forward-auth) reply "${FAKE_GATE_CODE:-302}" '' 'location: https://auth.shop.example/?rd=x\n' ;;
  *) reply 404 '' ;;
esac
FAKE
  chmod +x "$d/bin/"*
  printf '%s\n' OWLETLY_DOMAIN=shop.example OWLETLY_VERSION=v1.0.0 OWLETLY_IMAGE_PREFIX=ghcr.io/lumetrix OWLETLY_RELEASE_REPOSITORY=Lumetrix/project-sola >"$d/remote.env"
  chmod 600 "$d/remote.env"
  ws() { # env-file args... (FAKE_* from the caller)
    local f="$1"; shift
    : >"$d/log"
    code=0; out="$(PATH="$d/bin:$PATH" FAKE_LOG="$d/log" OWLETLY_PUBLIC_API_URL=https://evil.example OWLETLY_WEB_ENV_FILE="$f" bash "$w" "$@" 2>&1)" || code=$?
  }
  ws "$d/remote.env" check
  [ "$code" = 0 ] || { echo "remote check: $code $out"; return 1; }
  want_all "$out" 'web stack (remote layout, project owletly-web' 'console (app.)               on, gate remote' "the checkout's API           https://api.shop.example" \
    'gate (forward-auth)          https://auth.shop.example' 'ops (ops.)                   off' || return 1
  ws "$d/remote.env" up -d
  [ "$code" = 0 ] || { echo "up: $code $out"; return 1; }
  grep -qxF "docker compose --project-name owletly-web --project-directory $repo/deploy/web/stack --env-file $d/remote.env -f $repo/deploy/web/stack/compose.yml -f $repo/deploy/web/stack/compose.remote.yml up -d" "$d/log" \
    || { echo "the compose call:"; cat "$d/log"; return 1; }
  grep -q 'exec -T edge caddy reload --config /etc/caddy/Caddyfile --adapter caddyfile$' "$d/log" || { echo "no reload after up -d"; cat "$d/log"; return 1; }
  # a reload that keeps failing (review of batch T5): five tries, then exit 1 naming what is served and how to finish
  FAKE_RELOAD_FAILS=1 ws "$d/remote.env" up -d
  { [ "$code" = 1 ] && [ "$(grep -c 'caddy reload' "$d/log")" = 5 ]; } || { echo "a failed reload: $code $out"; cat "$d/log"; return 1; }
  want_all "$out" 'Caddy did not reload: the edge still serves the previous release (its files and its headers)' \
    'run deploy/web/stack/web.sh exec -T edge caddy reload --config /etc/caddy/Caddyfile --adapter caddyfile (or deploy/web/stack/web.sh up -d) and deploy/web/stack/web.sh smoke' || return 1
  ws "$d/remote.env" up -d
  want_all "$(cat "$d/log.env")" OWLETLY_WEB_API_URL=https://api.shop.example OWLETLY_WEB_CHECKOUT_API_URL=https://api.shop.example \
    OWLETLY_WEB_CONSOLE_GATE=remote OWLETLY_WEB_GATE_URL=https://auth.shop.example OWLETLY_WEB_OPS_MODE=off OWLETLY_WEB_SCHEME= OWLETLY_WEB_PORT= || return 1
  # deploy: the version written (still 600), pulled, the signature verified with the release workflow's identity, up without pulling, reload, smoke
  ws "$d/remote.env" deploy v1.2.3
  [ "$code" = 0 ] || { echo "deploy: $code $out"; return 1; }
  [ "$(get OWLETLY_VERSION "$d/remote.env")" = v1.2.3 ] && [ "$(stat -c %a "$d/remote.env")" = 600 ] || { echo "version or mode"; return 1; }
  grep -q '^cosign verify --certificate-identity-regexp \^https://github\\\.com/Lumetrix/project-sola/\\\.github/workflows/release\\\.yml@refs/tags/v --certificate-oidc-issuer https://token.actions.githubusercontent.com ghcr.io/lumetrix/owletly-web@sha256:a' "$d/log" \
    || { echo "cosign:"; cat "$d/log"; return 1; }
  { grep -q 'compose.remote.yml up -d --no-build --pull never --remove-orphans$' "$d/log" && grep -q 'compose.remote.yml pull --quiet$' "$d/log"; } || { cat "$d/log"; return 1; }
  [ "$(grep -n 'pull --quiet' "$d/log" | cut -d: -f1)" -lt "$(grep -n '^cosign' "$d/log" | cut -d: -f1)" ] \
    && [ "$(grep -n '^cosign' "$d/log" | cut -d: -f1)" -lt "$(grep -n ' up -d ' "$d/log" | cut -d: -f1)" ] || { echo "order: pull, verify, up"; cat "$d/log"; return 1; }
  want_all "$out" "ok    checkout's page names the API https://api.shop.example" "ok    checkout's owletly-config.json names the API" 'ok    console is behind the API server' \
    'ok    the API allows the checkout (https://pay.shop.example) cross-origin' 'ok    owletly.com site' 'web.sh smoke: every check passed' \
    "ok    the API server's gate answers this edge's checks (https://auth.shop.example, 302)" || return 1
  grep -qx 'resolve app.shop.example:443:127.0.0.1' "$d/log" || { echo "smoke did not resolve the served names here"; cat "$d/log"; return 1; }
  if grep -q 'resolve auth\.' "$d/log"; then echo "the gate resolved by hand without OWLETLY_WEB_SMOKE_API_ADDR"; cat "$d/log"; return 1; fi
  # the gate's own answer to this edge's check: refused while OWLETLY_GATE_REMOTE is off there (403), or let everyone in
  # (asked about auth. itself, 200); OWLETLY_WEB_SMOKE_API_ADDR sends the API's and the gate's names to the API server
  local gc
  for gc in 403 200; do
    FAKE_GATE_CODE="$gc" ws "$d/remote.env" smoke
    { [ "$code" = 1 ] && grep -q "^FAIL  the API server's gate .*($gc)" <<<"$out"; } || { echo "the gate answering $gc passed: $code $out"; return 1; }
  done
  OWLETLY_WEB_SMOKE_API_ADDR=198.51.100.20 ws "$d/remote.env" smoke
  { grep -qx 'resolve api.shop.example:443:198.51.100.20' "$d/log" && grep -qx 'resolve auth.shop.example:443:198.51.100.20' "$d/log"; } || { echo "the API server's names:"; cat "$d/log"; return 1; }
  # a signature that does not verify stops before up; a bad tag is refused
  FAKE_COSIGN_FAILS=1 ws "$d/remote.env" deploy v1.2.4
  { [ "$code" != 0 ] && ! grep -q ' up -d' "$d/log"; } || { echo "an unsigned image was deployed: $code"; cat "$d/log"; return 1; }
  ws "$d/remote.env" deploy latest
  [ "$code" = 2 ] || { echo "deploy latest: $code"; return 1; }
  # the smoke test bites: the checkout pointed at another API
  FAKE_API=https://api.other.example ws "$d/remote.env" smoke
  { [ "$code" = 1 ] && grep -q "^FAIL  checkout's page does not name the API" <<<"$out"; } || { echo "a misconfigured checkout passed: $code $out"; return 1; }
  # ops on this stack: gated, its API to ops-api.<domain>; the console open (the public beta)
  cp "$d/remote.env" "$d/ops.env"; printf '%s\n' OWLETLY_WEB_OPS=on OWLETLY_GATE_CONSOLE=off >>"$d/ops.env"
  ws "$d/ops.env" check
  { [ "$code" = 0 ] && want_all "$out" 'ops (ops.)                   remote' 'ops API                      https://ops-api.shop.example' 'console (app.)               on, gate off' \
    'note  the console is served without the gate (OWLETLY_GATE_CONSOLE=off): right only once the API server has OWLETLY_GATE_CONSOLE=off too'; } || { echo "$out"; return 1; }
  ws "$d/remote.env" check
  if grep -q 'served without the gate' <<<"$out"; then echo "the gated console's check notes an open console"; return 1; fi
  # each bad setting is named, and nothing runs
  local bad
  for bad in OWLETLY_WEB_LAYOUT=elsewhere OWLETLY_WEB_CONSOLE=yes OWLETLY_GATE_CONSOLE=maybe OWLETLY_PUBLIC_API_URL=https://api.shop.example/v1 \
    OWLETLY_PUBLIC_API_URL=http://api.shop.example OWLETLY_CONSOLE_URL=https://console.other.example OWLETLY_DOMAIN=Shop_Example OWLETLY_IMAGE_PREFIX=; do
    cp "$d/remote.env" "$d/bad.env"; echo "$bad" >>"$d/bad.env"
    ws "$d/bad.env" up -d
    { [ "$code" = 2 ] && ! grep -q compose "$d/log"; } || { echo "$bad: exit $code, ran: $(cat "$d/log")"; return 1; }
  done
  cp "$d/remote.env" "$d/bad.env"; echo OWLETLY_CONSOLE_URL=https://console.other.example >>"$d/bad.env"
  ws "$d/bad.env" check
  { [ "$code" = 1 ] && grep -q 'a gated console must be served as https://app.shop.example' <<<"$out"; } || { echo "the gated console elsewhere is not explained: $out"; return 1; }
  # nothing to serve: refused for up, fine for down
  cp "$d/remote.env" "$d/none.env"; printf '%s\n' OWLETLY_WEB_SITE=off OWLETLY_WEB_CONSOLE=off OWLETLY_WEB_CHECKOUT=off >>"$d/none.env"
  ws "$d/none.env" up -d; [ "$code" = 2 ] || { echo "up with no app: $code"; return 1; }
  ws "$d/none.env" down; [ "$code" = 0 ] || { echo "down with no app: $code $out"; return 1; }
  # the local layout, through the API stack: compose.sh web, its env file, project <project>-web, the apps set to web there
  local f="$d/api.env"
  "$gen" --env-file "$f" --domain shop.example >/dev/null
  printf '%s\n' OWLETLY_VERSION=v1.2.3 OWLETLY_EDGE_CONSOLE=web OWLETLY_EDGE_CHECKOUT=web OWLETLY_EDGE_OPS=web >>"$f"
  : >"$d/log"
  out="$(PATH="$d/bin:$PATH" FAKE_LOG="$d/log" OWLETLY_ENV_FILE="$f" "$prod/compose.sh" web up -d 2>&1)" || { echo "compose.sh web: $out"; return 1; }
  grep -qxF "docker compose --project-name owletly-web --project-directory $repo/deploy/web/stack --env-file $f -f $repo/deploy/web/stack/compose.yml -f $repo/deploy/web/stack/compose.local.yml up -d" "$d/log" \
    || { echo "compose.sh web:"; cat "$d/log"; return 1; }
  want_all "$(cat "$d/log.env")" OWLETLY_WEB_NETWORK=owletly-web OWLETLY_WEB_SITE=off OWLETLY_WEB_CONSOLE=on OWLETLY_WEB_CHECKOUT=on OWLETLY_WEB_OPS_MODE=static \
    OWLETLY_WEB_CONSOLE_GATE=off OWLETLY_WEB_CHECKOUT_API_URL= OWLETLY_WEB_SCHEME=http:// OWLETLY_WEB_PORT=:8080 'OWLETLY_WEB_GLOBAL=auto_https off' OWLETLY_WEB_TRUSTED_PROXIES=private_ranges || return 1
  out="$(PATH="$d/bin:$PATH" FAKE_LOG="$d/log" OWLETLY_ENV_FILE="$f" OWLETLY_COMPOSE_PROJECT=owletly-rehearsal "$prod/compose.sh" web ps 2>&1)" || { echo "$out"; return 1; }
  grep -q -- '--project-name owletly-rehearsal-web ' "$d/log" || { echo "the rehearsal's web project"; cat "$d/log"; return 1; }
  out="$(PATH="$d/bin:$PATH" FAKE_LOG="$d/log" FAKE_RELOAD_FAILS=1 OWLETLY_ENV_FILE="$f" "$prod/compose.sh" web up -d 2>&1)" && { echo "compose.sh web: a failed reload passed"; return 1; }
  want_all "$out" 'run deploy/prod/compose.sh web exec -T edge caddy reload --config /etc/caddy/Caddyfile --adapter caddyfile (or deploy/prod/compose.sh web up -d) and deploy/prod/smoke.sh' || return 1
  # the local layout runs through the API stack only, and is deployed by deploy.sh with each release
  OWLETLY_WEB_LAYOUT=local ws "$f" check
  { [ "$code" = 1 ] && grep -q 'deploy/prod/compose.sh web' <<<"$out"; } || { echo "local without compose.sh: $code $out"; return 1; }
  # shellcheck disable=SC2016 # deploy.sh's literal line
  grep -q '"$compose" web up -d --no-build --pull missing --remove-orphans' "$prod/deploy.sh" || { echo "deploy.sh does not bring up the web stack on this host"; return 1; }
}
# ADR-0034: the two stacks' compose files resolve. The web stack: remote publishes 80/443 from the edge only, local
# publishes nothing and joins the API stack's network as web-edge; stage and configure have no network; the edge serves
# the apps volume read-only, never the image's own unconfigured copy; the configure step's Node is the image build's,
# pinned. The API stack adds compose.web.yml (Caddy on <project>-web) only while an app is set to web.
test_web_stack_compose_config() {
  local f="$work/web-compose.env" j
  "$gen" --env-file "$f" --domain owletly.com >/dev/null
  printf '%s\n' OWLETLY_VERSION=v1.2.3 >>"$f"
  j="$(OWLETLY_ENV_FILE="$f" "$prod/compose.sh" config --format json)" || return 1
  python3 -c 'import json,sys; d=json.loads(sys.argv[1]); assert "web" not in d["services"]["caddy"]["networks"] and "web" not in d.get("networks", {}), "the default stack joined the web network"' "$j" || return 1
  set_kv OWLETLY_EDGE_CHECKOUT web "$f"
  j="$(OWLETLY_ENV_FILE="$f" "$prod/compose.sh" config --format json)" || return 1
  python3 -c '
import json, sys
d = json.loads(sys.argv[1])
c = d["services"]["caddy"]
assert "web" in c["networks"], c["networks"]
assert d["networks"]["web"]["name"] == "owletly-web", d["networks"]["web"]
e = c["environment"]
assert e["OWLETLY_EDGE_CHECKOUT"] == "web" and e["OWLETLY_WEB_UPSTREAM"] == "web-edge:8080" and e["OWLETLY_EDGE_OPS_API"] == "off" and e["OWLETLY_GATE_REMOTE"] == "off", e
assert "pay.owletly.com" in c["networks"]["monitoring"]["aliases"], "web keeps the monitoring alias"' "$j" || return 1
  j="$(OWLETLY_ENV_FILE="$f" "$prod/compose.sh" web config --format json)" || return 1
  python3 - "$j" "$prod/web.Dockerfile" <<'PY' || return 1
import json, re, sys
d = json.loads(sys.argv[1])
s = d["services"]
assert set(s) == {"stage", "configure", "edge"}, set(s)
assert d["networks"]["web"]["external"] is True and d["networks"]["web"]["name"] == "owletly-web", d["networks"]
for n in ("stage", "configure"):
    assert s[n]["network_mode"] == "none" and s[n]["read_only"] and s[n]["cap_drop"] == ["ALL"], (n, s[n])
assert "ports" not in s["edge"], "the local layout publishes nothing"
assert list(s["edge"]["networks"]) == ["web"] and s["edge"]["networks"]["web"]["aliases"] == ["web-edge"], s["edge"]["networks"]
apps = [v for v in s["edge"]["volumes"] if v["target"] == "/srv/owletly"][0]
assert apps["read_only"] and apps["volume"]["nocopy"] and apps["source"] == "apps", apps
assert s["stage"]["image"] == s["edge"]["image"] and s["edge"]["image"].endswith("/owletly-web:v1.2.3"), (s["stage"]["image"], s["edge"]["image"])
node = re.search(r"^FROM (node:\S+@sha256:[0-9a-f]{64}) AS build", open(sys.argv[2]).read(), re.M).group(1)
assert s["configure"]["image"] == node, (s["configure"]["image"], node)
assert s["configure"]["environment"]["OWLETLY_WEB_CHECKOUT_API_URL"] == "", s["configure"]["environment"]
assert s["edge"]["environment"]["OWLETLY_WEB_CHECKOUT"] == "on" and s["edge"]["environment"]["OWLETLY_WEB_CONSOLE"] == "off"
PY
  # the remote layout: its own env file
  printf '%s\n' OWLETLY_DOMAIN=owletly.com OWLETLY_VERSION=v1.2.3 OWLETLY_IMAGE_PREFIX=ghcr.io/lumetrix OWLETLY_WEB_HTTPS_BIND=127.0.0.1:18443 >"$work/web-remote.env"
  j="$(OWLETLY_WEB_ENV_FILE="$work/web-remote.env" "$repo/deploy/web/stack/web.sh" config --format json)" || return 1
  python3 -c '
import json, sys
d = json.loads(sys.argv[1]); s = d["services"]
assert "ports" not in s["stage"] and "ports" not in s["configure"]
ports = sorted((p["target"], p.get("published"), p.get("host_ip", ""), p.get("protocol")) for p in s["edge"]["ports"])
assert ports == [(80, "80", "", "tcp"), (443, "18443", "127.0.0.1", "tcp"), (443, "18443", "127.0.0.1", "udp")], ports
assert "web" not in d.get("networks", {}), d.get("networks")
e = s["configure"]["environment"]
assert e["OWLETLY_WEB_API_URL"] == e["OWLETLY_WEB_CHECKOUT_API_URL"] == "https://api.owletly.com", e
assert s["edge"]["environment"]["OWLETLY_WEB_CONSOLE_GATE"] == "remote" and s["edge"]["environment"]["OWLETLY_WEB_GATE_URL"] == "https://auth.owletly.com"' "$j" || return 1
  grep -qxF 'deploy/web/stack/.env' <<<"$(cd "$repo" && git check-ignore deploy/web/stack/.env)" || { echo "deploy/web/stack/.env is not git-ignored"; return 1; }
}
# ADR-0034: the API edge's split modes and the web stack's edge, adapted by Caddy. API edge: an app set to web keeps
# its host (the gate on app. as OWLETLY_GATE_CONSOLE says, always on ops.), forwards its files to web-edge:8080 and its
# API paths to core; ops-api. only when on, gated; auth.'s authz path passes the forwarded host only with
# OWLETLY_GATE_REMOTE=on. The web stack's edge: both layouts adapt and are formatted; remote gates app. and ops.
# through the gate's https origin and forwards ops' API to ops-api.; local serves plain http on :8080 with no gate; a
# typo stops either edge
test_caddyfile_web_modes() {
  local img; img="$(edge_image)" || return 1
  api_adapt() { # name VAR=value...
    local name="$1" kv envs=(); shift
    for kv in "$@"; do envs+=(-e "$kv"); done
    docker run --rm --network none -e OWLETLY_DOMAIN=owletly.com -e OWLETLY_ACME_EMAIL=ops@example.com -e OWLETLY_CADDY_GLOBAL= "${envs[@]}" \
      -v "$prod/caddy/Caddyfile:/etc/caddy/Caddyfile:ro" -v "$(caddy_apps):/etc/caddy/apps:ro" "${status_mount[@]}" "$img" \
      caddy adapt --config /etc/caddy/Caddyfile >"$work/web-$name.json" 2>"$work/web-$name.err" || { cat "$work/web-$name.err"; return 1; }
  }
  api_adapt web OWLETLY_EDGE_SITE=web OWLETLY_EDGE_CONSOLE=web OWLETLY_EDGE_OPS=web OWLETLY_EDGE_CHECKOUT=web || return 1
  api_adapt web-open OWLETLY_EDGE_CONSOLE=web OWLETLY_GATE_CONSOLE=off || return 1
  api_adapt remote OWLETLY_EDGE_OPS_API=on OWLETLY_GATE_REMOTE=on OWLETLY_EDGE_OPS=off || return 1
  api_adapt default || return 1
  python3 - "$work" <<'PY' || return 1
import json, sys
w = sys.argv[1]
def routes(name):
    return [r for s in json.load(open(f"{w}/web-{name}.json"))["apps"]["http"]["servers"].values() for r in s["routes"]]
def site(rs, host):
    for r in rs:
        if any(host in m.get("host", []) for m in r.get("match", [])):
            return r
    return None
def _ups(x, acc=None):
    acc = [] if acc is None else acc
    if isinstance(x, dict):
        for u in x.get("upstreams", []) if x.get("handler") == "reverse_proxy" else []:
            acc.append(u.get("dial"))
        for v in x.values(): _ups(v, acc)
    elif isinstance(x, list):
        for v in x: _ups(v, acc)
    return acc
web = routes("web")
for host in ("owletly.com", "app.owletly.com", "ops.owletly.com", "pay.owletly.com"):
    r = site(web, host)
    assert r, f"web: no site for {host}"
    ups = set(_ups(r))
    assert "web-edge:8080" in ups, f"{host} does not forward to the web stack: {ups}"
    assert ("gate:9091" in ups) == (host in ("app.owletly.com", "ops.owletly.com")), f"{host}: gated {'gate:9091' in ups}"
    assert ("core-api:8080" in ups) == (host in ("ops.owletly.com", "pay.owletly.com")), f"{host}: core routes {ups}"
    assert "/srv/owletly" not in json.dumps(r), f"{host} still serves the image's files"
r = site(routes("web-open"), "app.owletly.com")
assert "gate:9091" not in _ups(r) and "web-edge:8080" in _ups(r), "app. web with the gate off"
assert site(routes("web-open"), "pay.owletly.com") and "web-edge:8080" not in _ups(site(routes("web-open"), "pay.owletly.com")), "only the console was set to web"
rem = routes("remote")
r = site(rem, "ops-api.owletly.com")
assert r and "gate:9091" in _ups(r) and "core-api:8080" in _ups(r), "ops-api. is gated and reaches core"
assert site(rem, "ops.owletly.com") is None, "ops. off"
auth = json.dumps(site(rem, "auth.owletly.com"))
assert "/api/authz/*" in auth and "{http.request.header.X-Forwarded-Host}" in auth and "{http.request.header.X-Forwarded-Proto}" in auth, auth
dflt = routes("default")
assert site(dflt, "ops-api.owletly.com") is None, "ops-api. exists by default"
assert "X-Forwarded-Host" not in json.dumps(site(dflt, "auth.owletly.com")), "auth. passes forwarded headers by default"
assert "web-edge:8080" not in json.dumps(dflt), "the default edge forwards to a web stack"
# the remote gate off (the default): auth. refuses outside checks, so a web edge set up to ask it fails closed
def statics(x, acc=None):
    acc = [] if acc is None else acc
    if isinstance(x, dict):
        if x.get("handler") == "subroute":
            for r in x.get("routes", []):
                paths = [p for m in r.get("match", []) for p in m.get("path", [])]
                for h in r.get("handle", []):
                    for st in statics(h):
                        acc.append((paths or st[0], st[1]))
            return acc
        if x.get("handler") == "static_response": acc.append(([], x.get("status_code")))
        for v in x.values(): statics(v, acc)
    elif isinstance(x, list):
        for v in x: statics(v, acc)
    return acc
assert (["/api/authz/*"], 403) in statics(site(dflt, "auth.owletly.com")), statics(site(dflt, "auth.owletly.com"))
assert not [st for st in statics(site(rem, "auth.owletly.com")) if st[1] == 403], "auth. refuses the checks with the remote gate on"
# every forward-auth check names the visitor's own host and scheme, whatever a trusted proxy sent (review of batch T5)
def checks(x, acc=None):
    acc = [] if acc is None else acc
    if isinstance(x, dict):
        if x.get("handler") == "reverse_proxy" and x.get("rewrite", {}).get("uri") == "/api/authz/forward-auth": acc.append(x)
        for v in x.values(): checks(v, acc)
    elif isinstance(x, list):
        for v in x: checks(v, acc)
    return acc
PIN = [{"search_regexp": "^.*$", "replace": "{http.request.hostport}"}]
for name, hosts in (("web", ("app.owletly.com", "ops.owletly.com", "mon.owletly.com")), ("remote", ("ops-api.owletly.com", "mon.owletly.com")), ("default", ("app.owletly.com", "ops.owletly.com", "mon.owletly.com"))):
    for host in hosts:
        cs = checks(site(routes(name), host))
        assert cs, f"{name}: {host} has no gate check"
        for c in cs:
            req = c.get("headers", {}).get("request", {})
            assert req.get("replace", {}).get("X-Forwarded-Host") == PIN and req.get("set", {}).get("X-Forwarded-Proto") == ["https"], (name, host, req)
PY
  local bad
  for bad in OWLETLY_EDGE_CONSOLE=webs OWLETLY_EDGE_OPS_API=yes OWLETLY_GATE_REMOTE=true; do
    if api_adapt typo "$bad" >/dev/null 2>&1; then echo "$bad was accepted"; return 1; fi
  done
  # the web stack's own edge (the stock binary is enough; the image build's is what runs)
  local hosts="$work/web-hosts"
  rm -rf "$hosts"
  for app in site console ops checkout; do
    mkdir -p "$hosts/current/hosts/$app"; cp "$repo/deploy/web/hosts/$app/site.caddy" "$hosts/current/hosts/$app/"
    printf '\troot * /srv/owletly/releases/r1/srv/%s\n' "$app" >"$hosts/current/hosts/$app/root.caddy" # as activate.mjs writes it
  done
  # the gate's session cookie reaches every name this edge serves (security.md): neither edge may log credentials
  if grep -n 'log_credentials' "$repo/deploy/web/stack/Caddyfile" "$prod/caddy/Caddyfile"; then echo "an edge logs the visitors' cookies"; return 1; fi
  # and the operators are told that whatever serves a name under the domain sees the admins' sessions
  local doc
  for doc in 'kb/architecture/security.md:The web server is inside the admin trust boundary' 'kb/runbooks/deploy.md:Treat this server like the admin edge' \
    'kb/adr/0034-front-end-and-back-end-hosted-apart.md:joins the admin trust boundary' 'deploy/web/stack/.env.example:inside the admin trust boundary'; do
    grep -qF "${doc#*:}" "$repo/${doc%%:*}" || { echo "${doc%%:*} does not say the web server is inside the admin trust boundary ('${doc#*:}')"; return 1; }
  done
  docker run --rm --network none -v "$repo/deploy/web/stack/Caddyfile:/etc/caddy/Caddyfile:ro" "$img" caddy fmt --diff /etc/caddy/Caddyfile >"$work/web-fmt.txt" 2>&1 || { cat "$work/web-fmt.txt"; return 1; }
  if grep -qE '^[-+]' "$work/web-fmt.txt"; then echo "deploy/web/stack/Caddyfile is not formatted as caddy fmt writes it"; cat "$work/web-fmt.txt"; return 1; fi
  web_adapt() { # name VAR=value...
    local name="$1" kv envs=(); shift
    for kv in "$@"; do envs+=(-e "$kv"); done
    docker run --rm --network none -e OWLETLY_DOMAIN=owletly.com "${envs[@]}" -v "$repo/deploy/web/stack/Caddyfile:/etc/caddy/Caddyfile:ro" \
      -v "$hosts:/srv/owletly:ro" "$img" caddy adapt --config /etc/caddy/Caddyfile >"$work/stack-$name.json" 2>"$work/stack-$name.err" || { cat "$work/stack-$name.err"; return 1; }
  }
  web_adapt remote OWLETLY_WEB_SITE=on OWLETLY_WEB_CONSOLE=on OWLETLY_WEB_CHECKOUT=on OWLETLY_WEB_OPS_MODE=remote OWLETLY_WEB_CONSOLE_GATE=remote \
    OWLETLY_WEB_GATE_URL=https://auth.owletly.com OWLETLY_WEB_OPS_API_UPSTREAM=https://ops-api.owletly.com || return 1
  web_adapt local OWLETLY_WEB_SITE=off OWLETLY_WEB_CONSOLE=on OWLETLY_WEB_CHECKOUT=on OWLETLY_WEB_OPS_MODE=static OWLETLY_WEB_CONSOLE_GATE=off \
    OWLETLY_WEB_SCHEME=http:// OWLETLY_WEB_PORT=:8080 'OWLETLY_WEB_GLOBAL=auto_https off' OWLETLY_WEB_TRUSTED_PROXIES=private_ranges || return 1
  python3 - "$work" <<'PY' || return 1
import json, sys
w = sys.argv[1]
def load(n): return json.load(open(f"{w}/stack-{n}.json"))
def hosts(cfg): return sorted({h for s in cfg["apps"]["http"]["servers"].values() for r in s["routes"] for m in r.get("match", []) for h in m.get("host", [])})
def site(cfg, host):
    for s in cfg["apps"]["http"]["servers"].values():
        for r in s["routes"]:
            if any(host in m.get("host", []) for m in r.get("match", [])): return r
def ups(x, acc=None):
    acc = [] if acc is None else acc
    if isinstance(x, dict):
        if x.get("handler") == "reverse_proxy": acc += [u.get("dial") for u in x.get("upstreams", [])]
        for v in x.values(): ups(v, acc)
    elif isinstance(x, list):
        for v in x: ups(v, acc)
    return acc
rem = load("remote")
assert hosts(rem) == ["app.owletly.com", "ops.owletly.com", "owletly.com", "pay.owletly.com", "www.owletly.com"], hosts(rem)
for h, want in (("app.owletly.com", {"auth.owletly.com:443"}), ("ops.owletly.com", {"auth.owletly.com:443", "ops-api.owletly.com:443"}), ("pay.owletly.com", set()), ("owletly.com", set())):
    got = set(ups(site(rem, h)))
    assert got == want, (h, got)
gate = json.dumps(site(rem, "app.owletly.com"))
assert '"/api/authz/forward-auth"' in gate and "Remote-User" in gate, gate[:400]
# the gate check and the ops API name the visitor's own host and scheme, whatever a CDN in front sent (review of batch T5)
def proxies(x, acc=None):
    acc = [] if acc is None else acc
    if isinstance(x, dict):
        if x.get("handler") == "reverse_proxy": acc.append(x)
        for v in x.values(): proxies(v, acc)
    elif isinstance(x, list):
        for v in x: proxies(v, acc)
    return acc
PIN = [{"search_regexp": "^.*$", "replace": "{http.request.hostport}"}]
ps = proxies(site(rem, "app.owletly.com")) + proxies(site(rem, "ops.owletly.com"))
assert len(ps) == 5, len(ps)  # app.'s check; ops.'s check and its three API paths
for x in ps:
    req = x.get("headers", {}).get("request", {})
    assert req.get("replace", {}).get("X-Forwarded-Host") == PIN and req.get("set", {}).get("X-Forwarded-Proto") == ["https"], req
loc = load("local")
assert hosts(loc) == ["app.owletly.com", "ops.owletly.com", "pay.owletly.com"], hosts(loc)
# each site serves the release its headers came from: the last root set is root.caddy's pin (review of batch T5: the
# image's /srv/owletly/<app> follows `current` before Caddy reloads the new headers)
def roots(x, acc=None):
    acc = [] if acc is None else acc
    if isinstance(x, dict):
        if x.get("handler") == "vars" and "root" in x: acc.append(x["root"])
        for v in x.values(): roots(v, acc)
    elif isinstance(x, list):
        for v in x: roots(v, acc)
    return acc
for cfg, hs in ((rem, ("app.owletly.com", "ops.owletly.com", "owletly.com", "pay.owletly.com")), (loc, ("app.owletly.com", "ops.owletly.com", "pay.owletly.com"))):
    for h in hs:
        app = {"app": "console", "ops": "ops", "pay": "checkout", "owletly": "site"}[h.split(".")[0]]
        rs = roots(site(cfg, h))
        assert rs and rs[-1] == f"/srv/owletly/releases/r1/srv/{app}", (h, rs)
servers = loc["apps"]["http"]["servers"]
assert [s["listen"] for s in servers.values()] == [[":8080"]], [s["listen"] for s in servers.values()]
assert not ups(loc), "the local layout forwards nothing (the API's edge gates and routes)"
assert loc["apps"]["http"]["servers"][list(servers)[0]].get("automatic_https", {}).get("disable") is True or "tls" not in loc.get("apps", {}), "local: no TLS"
PY
  for bad in OWLETLY_WEB_SITE=yes OWLETLY_WEB_CONSOLE_GATE=on OWLETLY_WEB_OPS_MODE=on; do
    if web_adapt typo OWLETLY_WEB_SITE=on OWLETLY_WEB_CONSOLE=on OWLETLY_WEB_CHECKOUT=on OWLETLY_WEB_OPS_MODE=off OWLETLY_WEB_CONSOLE_GATE=off "$bad" >/dev/null 2>&1; then
      echo "the web stack's edge accepted $bad"; return 1; fi
  done
}
# web_fixture_image <dir> <ref>: an owletly-web look-alike (caddy:2.11-alpine, the apps at the image's paths, its domain
# in ENV) with a tiny build of each app as vite writes them: the page's CSP and API tags, owletly-config.json, _headers,
# a hashed asset; the reference site.caddy of each app as its host config
web_fixture_image() {
  local d="$1" ref="$2" app csp api
  rm -rf "$d"; mkdir -p "$d/srv" "$d/apps"
  for app in site console ops checkout; do
    mkdir -p "$d/srv/$app/assets" "$d/apps/$app"
    cp "$repo/deploy/web/hosts/$app/site.caddy" "$d/apps/$app/"
    cp "$repo/deploy/web/hosts/$app/_headers" "$d/srv/$app/_headers"
    printf 'console.log(1)\n' >"$d/srv/$app/assets/index-B7q2xZ9c.js"
    if [ "$app" = site ]; then
      printf '<!doctype html><title>Owletly</title><p>Lumetrix</p>\n' >"$d/srv/site/index.html"
      printf '<!doctype html><title>Not found</title>\n' >"$d/srv/site/404.html"
      continue
    fi
    csp="$(grep -m1 'Content-Security-Policy:' "$repo/deploy/web/hosts/$app/_headers" | sed 's/^ *Content-Security-Policy: //; s/; frame-ancestors .*//')"
    api=""; [ "$app" = console ] && api=https://api.owletly.com
    printf '<!doctype html><html><head><meta name="owletly-api-origin" content="%s"><meta http-equiv="Content-Security-Policy" content="%s"></head><body><div id="root"></div></body></html>\n' \
      "$api" "$(sed "s/&/\\&amp;/g; s/'/\\&#39;/g; s/\"/\\&quot;/g" <<<"$csp")" >"$d/srv/$app/index.html"
    printf '{\n  "apiUrl": "%s",\n  "consoleUrl": "https://app.owletly.com",\n  "siteUrl": "https://owletly.com",\n  "checkoutUrl": "https://pay.owletly.com"\n}\n' "$api" >"$d/srv/$app/owletly-config.json"
  done
  printf 'FROM caddy:2.11-alpine\nCOPY srv /srv/owletly\nCOPY apps /etc/caddy/apps\nENV OWLETLY_DOMAIN=owletly.com\n' >"$d/Dockerfile"
  docker build -q -t "$ref" "$d" >/dev/null
}
# ADR-0034, served for real: the two stacks on ONE host as two compose projects (the local layout, through web.sh and
# docker compose) behind the API's edge in its web mode, with a stub core and a stub gate; then the same release on the
# web stack's remote edge. Checks what a browser gets: the files from the web stack, configured for the API at deploy
# time (page, runtime file, the header policy after the reload), the API paths from core on the same origin, the
# console behind the gate, the remote gate check through auth., ops-api.; a new release switches in one step; on its
# own server the edge asks the gate over the network with the visitor's host and cookie and forwards ops' API
test_web_stack_serves_both_layouts() {
  local rc=0
  web_stack_live || rc=$?
  docker rm -f "owletly-t5-core-$$" "owletly-t5-api-$$" "owletly-t5-api-off-$$" "owletly-t5-remote-$$" >/dev/null 2>&1 || true
  OWLETLY_WEB_ENV_FILE="$work/web-live.env" OWLETLY_WEB_LAYOUT=local OWLETLY_WEB_PROJECT="owletly-t5-$$" OWLETLY_WEB_NETWORK="owletly-t5w-$$" \
    "$repo/deploy/web/stack/web.sh" down -v >/dev/null 2>&1 || true
  docker network rm "owletly-t5w-$$" "owletly-t5a-$$" >/dev/null 2>&1 || true
  docker image rm "owletly-t5test/owletly-web:fixture-$$" >/dev/null 2>&1 || true
  return "$rc"
}
web_stack_live() {
  local img proj="owletly-t5-$$" netw="owletly-t5w-$$" neta="owletly-t5a-$$" env="$work/web-live.env" port out i
  img="$(edge_image)" || return 1
  web_fixture_image "$work/web-fixture" "owletly-t5test/owletly-web:fixture-$$" || return 1
  docker network create "$netw" >/dev/null && docker network create "$neta" >/dev/null || return 1
  printf '%s\n' OWLETLY_DOMAIN=owletly.com "OWLETLY_VERSION=fixture-$$" OWLETLY_IMAGE_PREFIX=owletly-t5test OWLETLY_EDGE_SITE=web OWLETLY_EDGE_CONSOLE=web \
    OWLETLY_EDGE_CHECKOUT=web OWLETLY_PUBLIC_API_URL=https://api.example.net >"$env"
  stack() { OWLETLY_WEB_ENV_FILE="$env" OWLETLY_WEB_LAYOUT=local OWLETLY_WEB_PROJECT="$proj" OWLETLY_WEB_NETWORK="$netw" "$repo/deploy/web/stack/web.sh" "$@"; }
  out="$(stack up -d 2>&1)" || { echo "web.sh up: $out"; return 1; }
  # a stub core (answers with its host and path) and a stub gate (lets the cookie owletly_gate=good in; otherwise names
  # the host, Host, path and method it was asked about; refuses any scheme but https, as the gate does)
  cat >"$work/web-stub.Caddyfile" <<'EOF'
{
	admin off
	auto_https off
}
http://:8080 {
	respond "core {http.request.host} {path}" 200
}
http://:9091 {
	@proto not header X-Forwarded-Proto https
	handle @proto {
		respond "scheme {http.request.header.X-Forwarded-Proto}" 400
	}
	@ok header Cookie *owletly_gate=good*
	handle @ok {
		respond "" 200
	}
	handle {
		respond "denied {http.request.header.X-Forwarded-Host} {http.request.host} {http.request.header.X-Forwarded-Uri} {http.request.header.X-Forwarded-Method}" 401
	}
}
EOF
  docker run -d --name "owletly-t5-core-$$" --network "$neta" --network-alias core-api --network-alias gate \
    -v "$work/web-stub.Caddyfile:/etc/caddy/Caddyfile:ro" caddy:2.11-alpine >/dev/null || return 1
  api_edge() { # name VAR=value... | --docker-arg...: the API's Caddyfile, its own CA, on both networks, 443 published on loopback
    local name="$1" kv envs=(); shift
    for kv in "$@"; do if [[ "$kv" == --* ]]; then envs+=("$kv"); else envs+=(-e "$kv"); fi; done
    docker run -d --name "$name" --network "$neta" -p 127.0.0.1::443 -e OWLETLY_DOMAIN=owletly.com -e OWLETLY_ACME_EMAIL=ops@example.com \
      -e OWLETLY_CADDY_GLOBAL=local_certs "${envs[@]}" -v "$prod/caddy/Caddyfile:/etc/caddy/Caddyfile:ro" -v "$(caddy_apps):/etc/caddy/apps:ro" \
      "${status_mount[@]}" "$img" caddy run --config /etc/caddy/Caddyfile >/dev/null && docker network connect "$netw" "$name"
  }
  # it trusts the proxies on private ranges (a CDN, a load balancer or the web stack's server in front, deploy.md §1.8,
  # §1.10), and is auth.<domain> and ops-api.<domain> on the network the web stack's own server reaches it by
  api_edge "owletly-t5-api-$$" OWLETLY_EDGE_SITE=web OWLETLY_EDGE_CONSOLE=web OWLETLY_EDGE_CHECKOUT=web OWLETLY_GATE_REMOTE=on OWLETLY_EDGE_OPS_API=on \
    OWLETLY_EDGE_TRUSTED_PROXIES=private_ranges --network-alias=auth.owletly.com --network-alias=ops-api.owletly.com || return 1
  port="$(docker port "owletly-t5-api-$$" 443/tcp | head -n 1 | cut -d: -f2)"
  # c <host> [curl args] <path>: through that edge with SNI and Host <host>
  c() { local h="$1" p="${*: -1}"; curl -sk -m 10 --resolve "$h:$port:127.0.0.1" "${@:2:$#-2}" "https://$h:$port$p"; }
  for i in $(seq 1 40); do [ "$(c owletly.com -o /dev/null -w '%{http_code}' /)" = 200 ] && break; sleep 0.5; done
  out="$(c owletly.com /)"; [[ "$out" == *Lumetrix* ]] || { echo "the site through the API edge: $out"; docker logs "owletly-t5-api-$$" 2>&1 | tail -5; return 1; }
  [ "$(c owletly.com -o /dev/null -w '%{http_code}' /no-such-page/)" = 404 ] || { echo "the site's 404"; return 1; }
  [ "$(c www.owletly.com -o /dev/null -w '%{http_code} %{redirect_url}' /x)" = "301 https://owletly.com/x" ] || { echo "www."; return 1; }
  # the console: behind the gate (the stub names the host it was asked about), then the web stack's configured files
  out="$(c app.owletly.com -w ' %{http_code}' /pos)"
  [[ "$out" == "denied app.owletly.com:$port "*"/pos GET 401" ]] || { echo "the console without the gate's cookie: $out"; return 1; }
  c app.owletly.com -D "$work/web-h" -o "$work/web-b" -H 'Cookie: owletly_gate=good' /pos >/dev/null
  grep -q 'name="owletly-api-origin" content="https://api.example.net"' "$work/web-b" || { echo "the console's page is not pointed at the API: $(cat "$work/web-b")"; return 1; }
  { grep -qi '^content-security-policy:.*connect-src [^;]*https://api.example.net' "$work/web-h" && ! grep -qi '^content-security-policy:.*api\.owletly\.com' "$work/web-h"; } \
    || { echo "the header policy does not name the configured API (no reload?):"; cat "$work/web-h"; return 1; }
  { grep -qi '^strict-transport-security: max-age=31536000; includeSubDomains' "$work/web-h" && ! grep -qi '^server:' "$work/web-h"; } || { echo "HSTS or Server:"; cat "$work/web-h"; return 1; }
  [[ "$(c app.owletly.com -H 'Cookie: owletly_gate=good' /owletly-config.json)" == *'"apiUrl": "https://api.example.net"'* ]] || { echo "the console's runtime file"; return 1; }
  # the checkout: same-origin (its page names no API), its API paths from core on pay. itself
  [[ "$(c pay.owletly.com /)" == *'name="owletly-api-origin" content=""'* ]] || { echo "the checkout is not same-origin"; return 1; }
  [ "$(c pay.owletly.com /public/v1/x)" = "core pay.owletly.com /public/v1/x" ] && [ "$(c pay.owletly.com /hooks/x)" = "core pay.owletly.com /hooks/x" ] \
    || { echo "pay.'s API paths do not reach core"; return 1; }
  # the remote gate check: auth. asks the gate about the host the web edge names (on), and about itself otherwise
  out="$(c auth.owletly.com -H 'X-Forwarded-Host: app.owletly.com' -H 'X-Forwarded-Proto: https' -H 'X-Forwarded-Uri: /pos' -H 'X-Forwarded-Method: GET' /api/authz/forward-auth)"
  [ "$out" = "denied app.owletly.com auth.owletly.com /pos GET" ] || { echo "auth. with OWLETLY_GATE_REMOTE=on: $out"; return 1; }
  [[ "$(c auth.owletly.com /)" == "denied auth.owletly.com:$port "* ]] || { echo "auth.'s own pages lost their host"; return 1; }
  # ops-api.: gated, its three paths to core, nothing else
  [[ "$(c ops-api.owletly.com -w ' %{http_code}' /ops/v1/system)" == *" 401" ]] || { echo "ops-api. without the cookie"; return 1; }
  [ "$(c ops-api.owletly.com -H 'Cookie: owletly_gate=good' /ops/v1/system)" = "core ops-api.owletly.com /ops/v1/system" ] || { echo "ops-api. to core"; return 1; }
  [ "$(c ops-api.owletly.com -H 'Cookie: owletly_gate=good' -o /dev/null -w '%{http_code}' /)" = 404 ] || { echo "ops-api. serves more than the API"; return 1; }
  # a forged X-Forwarded-Host through a trusted proxy (review of batch T5): the peer is trusted (auth.'s own pages show the
  # forged value), yet every gate check names the visitor's own host, never auth., which everyone may open
  [[ "$(c auth.owletly.com -H 'X-Forwarded-Host: forged.example' /)" == "denied forged.example "* ]] || { echo "the test's peer is not a trusted proxy: the checks below would prove nothing"; return 1; }
  local h
  for h in app.owletly.com ops-api.owletly.com; do
    out="$(c "$h" -H 'X-Forwarded-Host: auth.owletly.com' -H 'X-Forwarded-Proto: http' -w ' %{http_code}' /ops/v1/system)"
    [[ "$out" == "denied $h:$port "*" 401" ]] || { echo "$h with a forged X-Forwarded-Host: $out"; return 1; }
  done
  # without OWLETLY_GATE_REMOTE auth.'s own pages are today's, and no other server may ask the gate: 403, so a web edge
  # set up to ask it serves nothing behind the gate (fails closed)
  api_edge "owletly-t5-api-off-$$" || return 1
  local port_on="$port"; port="$(docker port "owletly-t5-api-off-$$" 443/tcp | head -n 1 | cut -d: -f2)"
  for i in $(seq 1 40); do [ "$(c auth.owletly.com -o /dev/null -w '%{http_code}' /)" = 401 ] && break; sleep 0.5; done
  [[ "$(c auth.owletly.com /)" == "denied auth.owletly.com:$port "* ]] || { echo "auth.'s own pages with the remote gate off"; return 1; }
  out="$(c auth.owletly.com -H 'X-Forwarded-Host: app.owletly.com' -H 'X-Forwarded-Proto: https' -w '%{http_code}' /api/authz/forward-auth)"
  [ "$out" = 403 ] || { echo "auth. with the remote gate off answered the check: $out"; return 1; }
  # smoke.sh's own request for it (a bare GET, no forwarded headers)
  [ "$(c auth.owletly.com -o /dev/null -w '%{http_code}' /api/authz/forward-auth)" = 403 ] || { echo "auth. with the remote gate off answered smoke.sh's check"; return 1; }
  [[ "$(c app.owletly.com -w ' %{http_code}' /)" == *" 401" ]] || { echo "this edge's own gate check went through auth."; return 1; }
  port="$port_on"
  # a new release: staged, configured for the new API, current in one rename, Caddy reloaded; three old ones kept
  set_kv OWLETLY_PUBLIC_API_URL https://api2.example.net "$env"
  out="$(stack up -d 2>&1)" || { echo "web.sh up (second release): $out"; return 1; }
  c app.owletly.com -D "$work/web-h" -o "$work/web-b" -H 'Cookie: owletly_gate=good' / >/dev/null
  { grep -q 'content="https://api2.example.net"' "$work/web-b" && grep -qi '^content-security-policy:.*https://api2.example.net' "$work/web-h"; } \
    || { echo "the second release is not served (page or header):"; cat "$work/web-h"; return 1; }
  out="$(docker run --rm -v "${proj}_apps:/a:ro" --entrypoint sh "owletly-t5test/owletly-web:fixture-$$" -c 'readlink /a/current; readlink /a/console; ls /a/releases | wc -l; test ! -e /a/staged && echo unstaged')"
  [[ "$(sed -n 1p <<<"$out")" == releases/*-fixture-$$ ]] && [ "$(sed -n 2p <<<"$out")" = current/srv/console ] && [ "$(sed -n 3p <<<"$out")" = 2 ] && [ "$(sed -n 4p <<<"$out")" = unstaged ] \
    || { echo "the apps volume: $out"; return 1; }
  # a release made current but not yet loaded (a reload that failed; review of batch T5): the edge still serves the
  # previous release whole, its page, its runtime file and its header policy alike, until the reload switches all three
  set_kv OWLETLY_PUBLIC_API_URL https://api3.example.net "$env"
  out="$({ stack run --rm --no-deps stage && stack run --rm --no-deps configure; } 2>&1)" || { echo "a release without a reload: $out"; return 1; }
  served() { # want-api: what app. serves, page, runtime file and header policy
    c app.owletly.com -D "$work/web-h" -o "$work/web-b" -H 'Cookie: owletly_gate=good' / >/dev/null
    grep -q "content=\"$1\"" "$work/web-b" && grep -qi "^content-security-policy:.*connect-src [^;]*$1" "$work/web-h" \
      && [[ "$(c app.owletly.com -H 'Cookie: owletly_gate=good' /owletly-config.json)" == *"\"apiUrl\": \"$1\""* ]]
  }
  served https://api2.example.net || { echo "before the reload the previous release is not served whole:"; cat "$work/web-h" "$work/web-b"; return 1; }
  out="$(stack exec -T edge caddy reload --config /etc/caddy/Caddyfile --adapter caddyfile 2>&1)" || { echo "reload: $out"; return 1; }
  served https://api3.example.net || { echo "after the reload the new release is not served whole:"; cat "$work/web-h" "$work/web-b"; return 1; }
  # the same release on the web stack's own server (the remote layout's edge), behind a trusted proxy (a CDN's ranges in
  # OWLETLY_WEB_TRUSTED_PROXIES; the test's peer is on a private range): the gate asked over https at auth.<domain>, the
  # API server's edge above, which trusts this server too (the reviewer's worst case), with the visitor's host, path and
  # cookie, a forged X-Forwarded-Host replaced; ops gated and its API forwarded to ops-api.<domain> there, over https
  # shellcheck disable=SC2016 # expanded in the container
  docker exec "owletly-t5-api-$$" sh -c 'cat "${XDG_DATA_HOME:-$HOME/.local/share}/caddy/pki/authorities/local/root.crt"' >"$work/web-api-root.crt" || return 1
  docker run -d --name "owletly-t5-remote-$$" --network "$neta" -p 127.0.0.1::443 -e OWLETLY_DOMAIN=owletly.com -e OWLETLY_WEB_GLOBAL=local_certs \
    -e OWLETLY_WEB_SITE=on -e OWLETLY_WEB_CONSOLE=on -e OWLETLY_WEB_CHECKOUT=on -e OWLETLY_WEB_OPS_MODE=remote -e OWLETLY_WEB_CONSOLE_GATE=remote \
    -e OWLETLY_WEB_GATE_URL=https://auth.owletly.com -e OWLETLY_WEB_OPS_API_UPSTREAM=https://ops-api.owletly.com -e OWLETLY_WEB_TRUSTED_PROXIES=private_ranges \
    -e SSL_CERT_FILE=/etc/owletly-api-root.crt -v "$work/web-api-root.crt:/etc/owletly-api-root.crt:ro" \
    -v "$repo/deploy/web/stack/Caddyfile:/etc/caddy/Caddyfile:ro" --mount "type=volume,source=${proj}_apps,target=/srv/owletly,readonly,volume-nocopy" \
    "owletly-t5test/owletly-web:fixture-$$" >/dev/null || return 1
  port="$(docker port "owletly-t5-remote-$$" 443/tcp | head -n 1 | cut -d: -f2)"
  for i in $(seq 1 40); do [ "$(c pay.owletly.com -o /dev/null -w '%{http_code}' /)" = 200 ] && break; sleep 0.5; done
  out="$(c app.owletly.com -H 'X-Forwarded-Host: auth.owletly.com' -H 'X-Forwarded-Proto: http' -H 'Cookie: other=1' '/pos?x=1')"
  [ "$out" = "denied app.owletly.com:$port auth.owletly.com /pos?x=1 GET" ] || { echo "the remote edge's gate check: $out"; docker logs "owletly-t5-remote-$$" 2>&1 | tail -5; return 1; }
  [ "$(c app.owletly.com -H 'Cookie: owletly_gate=good' -o /dev/null -w '%{http_code}' /pos)" = 200 ] || { echo "the remote console with the cookie"; return 1; }
  [[ "$(c ops.owletly.com -H 'X-Forwarded-Host: auth.owletly.com' /)" == "denied ops.owletly.com:$port auth.owletly.com / GET" ]] || { echo "ops. on the remote edge is not gated"; return 1; }
  [ "$(c ops.owletly.com -H 'Cookie: owletly_gate=good' /ops/v1/system)" = "core ops-api.owletly.com /ops/v1/system" ] || { echo "ops' API is not forwarded to ops-api."; return 1; }
  [[ "$(c pay.owletly.com /)" == *'<div id="root">'* ]] || { echo "the remote checkout"; return 1; }
}
test_dns_and_doctor_follow_the_edge_switches() {
  local dns="$prod/dns.sh" d="$work/edge-names" out
  rm -rf "$d"; mkdir -p "$d"
  printf 'OWLETLY_DOMAIN=shop.example\nOWLETLY_EDGE_SITE=off\nOWLETLY_EDGE_CONSOLE=off\n' >"$d/split.env"
  : >"$d/full.env"
  # the full edge (no switch set): every web name, no note
  out="$("$dns" --env-file "$d/full.env" --domain shop.example --ipv4 203.0.113.7)" || return 1
  for h in @ www app ops pay api; do grep -qE "^ *[0-9]+  A +$h +203\.0\.113\.7" <<<"$out" || { echo "the full edge lacks A $h"; echo "$out"; return 1; }; done
  if grep -q 'Not listed' <<<"$out"; then echo "the full edge left a name out: $out"; return 1; fi
  # the site and the console elsewhere: no A record for shop.example, www. and app.; said with what to do instead
  out="$("$dns" --env-file "$d/split.env" --ipv4 203.0.113.7)" || return 1
  if grep -qE '^ *[0-9]+  A +(@|www|app) ' <<<"$out"; then echo "an app served elsewhere still points here: $out"; return 1; fi
  for h in ops pay api auth mon status mail mta-sts; do grep -qE "^ *[0-9]+  A +$h +203\.0\.113\.7" <<<"$out" || { echo "A $h missing"; echo "$out"; return 1; }; done
  want_all "$out" 'Not listed: shop.example (OWLETLY_EDGE_SITE=off)' 'Not listed: www.shop.example (OWLETLY_EDGE_SITE=off)' \
    'Not listed: app.shop.example (OWLETLY_EDGE_CONSOLE=off)' 'needs its CA added' 'MX     @                 mail.shop.example' || return 1
  "$dns" --env-file "$d/split.env" --ipv4 203.0.113.7 --format json | python3 -c '
import json, sys
a = {i["name"] for i in json.load(sys.stdin)["items"] if i["type"] == "A"}
assert a == {"ops", "pay", "api", "auth", "mon", "status", "mail", "mta-sts"}, a' || { echo "JSON payload"; return 1; }
  out="$("$dns" --env-file "$d/split.env" --ipv4 203.0.113.7 --format zone)" || return 1
  grep -q '^; Not listed: app.shop.example' <<<"$out" || { echo "the zone file does not say app. is elsewhere: $out"; return 1; }
  if grep -qE '^(@|www|app) +IN A ' <<<"$out"; then echo "the zone file points an app served elsewhere here"; return 1; fi
  # --check: the CDN's records for those names are not this server's business (a zone without them passes)
  fake_dig "$d/bin"
  dns_table shop.example 203.0.113.7 | grep -v -e '^A shop\.example ' -e '^A www\.' -e '^A app\.' >"$d/zone"
  out="$(FAKE_DNS="$d/zone" OWLETLY_DIG="$d/bin/dig" "$dns" --env-file "$d/split.env" --ipv4 203.0.113.7 --check --web-only)" \
    || { echo "the split zone failed: $out"; return 1; }
  want_all "$out" 'skip  app.shop.example: OWLETLY_EDGE_CONSOLE=off, served by another host' '8 ok, 0 missing' || return 1
  # doctor.sh: a certificate is asked for each name this Caddy serves, never for the apps hosted elsewhere
  doctor_case "$d/doc"
  # shellcheck disable=SC2016 # the fake's own code
  printf '%s\n' '#!/usr/bin/env bash' \
    'case "$1" in' \
    '  s_client) n=""; p=""; for a in "$@"; do [ "$p" = -servername ] && n="$a"; p="$a"; done; echo "$n" >>"$FAKE_TLS_LOG"; echo "CERT $n" ;;' \
    '  x509) read -r _ || exit 1; case "$*" in *checkend*) exit 0 ;; esac; echo "issuer=C = US, O = Let'"'"'s Encrypt, CN = R11"; echo "notAfter=$(date -u -d "+60 days" "+%b %e %H:%M:%S %Y GMT")" ;;' \
    'esac' >"$d/doc/bin/openssl"
  chmod +x "$d/doc/bin/openssl"
  : >"$d/tls.log"
  out="$(FAKE_TLS_LOG="$d/tls.log" OWLETLY_DOCTOR_OPENSSL="$d/doc/bin/openssl" doc "$d/doc" tls)" || { echo "the full edge: $out"; return 1; }
  [ "$(sort "$d/tls.log" | tr '\n' ' ')" = "api.shop.example app.shop.example auth.shop.example mon.shop.example mta-sts.shop.example ops.shop.example pay.shop.example shop.example status.shop.example www.shop.example " ] \
    || { echo "the full edge checked $(tr '\n' ' ' <"$d/tls.log")"; return 1; }
  set_kv OWLETLY_EDGE_SITE off "$d/doc/.env"; set_kv OWLETLY_EDGE_CHECKOUT off "$d/doc/.env"; chmod 600 "$d/doc/.env"
  : >"$d/tls.log"
  out="$(FAKE_TLS_LOG="$d/tls.log" OWLETLY_DOCTOR_OPENSSL="$d/doc/bin/openssl" doc "$d/doc" tls)" || { echo "the split edge failed: $out"; return 1; }
  if grep -qxE '(www\.|pay\.)?shop\.example' "$d/tls.log"; then echo "asked for a certificate of an app served elsewhere: $(tr '\n' ' ' <"$d/tls.log")"; return 1; fi
  want_all "$out" 'skip  shop.example (OWLETLY_EDGE_SITE=off)' 'skip  www.shop.example (OWLETLY_EDGE_SITE=off)' \
    'skip  pay.shop.example (OWLETLY_EDGE_CHECKOUT=off)' 'ok    app.shop.example: valid' 'ok    api.shop.example: valid' || return 1
}

# ───────────────────────── setup.sh (the guided installer) ─────────────────────────
# A fake server layout: the real setup.sh, gen-secrets.sh, dns.sh and profiles; fakes for provision.sh, compose.sh,
# deploy.sh and gate/user.sh that log their calls. OWLETLY_SETUP_TEST=1 lets it run without root.
setup_case() { # dir
  local d="$1"
  rm -rf "$d"; mkdir -p "$d/deploy/prod/gate" "$d/deploy/mail" "$d/keys"
  cp "$prod/setup.sh" "$prod/gen-secrets.sh" "$prod/dns.sh" "$prod/targets.sh" "$d/deploy/prod/"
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

# ───────────────────────── E8: point-in-time recovery and the warm standby (backups.md §6-§9) ─────────────────────────
# pitr.sh is pure bash until pgBackRest is called: the WAL arithmetic the standby uses to measure how far behind it is,
# the setting that must refuse a typo (a silently stopped archiver is the worst outcome), and the option mapping
test_pitr_helpers() {
  local out
  out="$(RESTIC_PASSWORD=x bash -c '. "$1"
    wal_segment_name 1 0/3000000; wal_segment_name 2 1/FF000000; wal_segment_name 1 0/3FFFFFF
    wal_segment_number 000000010000000000000003; wal_segment_number 0000000200000001000000FF
    pitr_mode; OWLETLY_PITR=on pitr_mode; echo; OWLETLY_PITR=on pitr_on && echo on-is-on; pitr_on || echo default-is-off
    OWLETLY_PITR=maybe pitr_mode 2>/dev/null && echo "typo accepted"
    OWLETLY_PITR=maybe pitr_on 2>/dev/null && echo "typo is on"; true' _ "$prod/backup/pitr.sh" 2>&1)" || { echo "$out"; return 1; }
  [ "$out" = $'000000010000000000000003\n0000000200000001000000FF\n000000010000000000000003\n3\n511\noffon\non-is-on\ndefault-is-off' ] \
    || { echo "unexpected: $out"; return 1; }
  # a posix repository (an empty endpoint: the pitr_local volume) carries no S3 option; B2 reads its region from the
  # endpoint, R2 and the others default to auto; the bucket and the key must be there; the cipher is the restic root key
  out="$(RESTIC_PASSWORD=root-key bash -c '. "$1"
    pitr_env; echo "$PGBACKREST_REPO1_TYPE $PGBACKREST_REPO1_PATH ${PGBACKREST_REPO1_S3_BUCKET-unset} $PGBACKREST_REPO1_CIPHER_TYPE $PGBACKREST_REPO1_RETENTION_FULL $PGBACKREST_STANZA"
    [ "$PGBACKREST_REPO1_CIPHER_PASS" = root-key ] && echo cipher-is-restic
    OWLETLY_PITR_S3_ENDPOINT=s3.eu-central-003.backblazeb2.com OWLETLY_PITR_S3_BUCKET=owletly-backups OWLETLY_BACKUP_S3_ACCESS_KEY_ID=k1 OWLETLY_BACKUP_S3_SECRET_ACCESS_KEY=s1 OWLETLY_PITR_KEEP_FULL=9 pitr_env
    echo "$PGBACKREST_REPO1_TYPE $PGBACKREST_REPO1_PATH $PGBACKREST_REPO1_S3_BUCKET $PGBACKREST_REPO1_S3_REGION $PGBACKREST_REPO1_S3_KEY $PGBACKREST_REPO1_S3_URI_STYLE $PGBACKREST_REPO1_RETENTION_FULL"
    OWLETLY_PITR_S3_ENDPOINT=abc.r2.cloudflarestorage.com OWLETLY_PITR_S3_BUCKET=b OWLETLY_BACKUP_S3_ACCESS_KEY_ID=k OWLETLY_BACKUP_S3_SECRET_ACCESS_KEY=s pitr_env; echo "$PGBACKREST_REPO1_S3_REGION"
    OWLETLY_PITR_S3_ENDPOINT=abc.r2.cloudflarestorage.com OWLETLY_PITR_S3_BUCKET=b OWLETLY_PITR_S3_REGION=apac OWLETLY_BACKUP_S3_ACCESS_KEY_ID=k OWLETLY_BACKUP_S3_SECRET_ACCESS_KEY=s pitr_env; echo "$PGBACKREST_REPO1_S3_REGION"
    (OWLETLY_PITR_S3_ENDPOINT=abc.r2.cloudflarestorage.com OWLETLY_BACKUP_S3_ACCESS_KEY_ID=k OWLETLY_BACKUP_S3_SECRET_ACCESS_KEY=s pitr_env 2>/dev/null) && echo "no bucket accepted"
    (OWLETLY_PITR_S3_ENDPOINT=abc.r2.cloudflarestorage.com OWLETLY_PITR_S3_BUCKET=b pitr_env 2>/dev/null) && echo "no key accepted"
    pitr_env; echo "${PGBACKREST_REPO1_S3_ENDPOINT-unset}"; true' _ "$prod/backup/pitr.sh" 2>&1)" || { echo "$out"; return 1; }
  [ "$out" = $'posix /pitr unset aes-256-cbc 7 owletly\ncipher-is-restic\ns3 /pitr owletly-backups eu-central-003 k1 path 9\nauto\napac\nunset' ] \
    || { echo "unexpected: $out"; return 1; }
  if (unset RESTIC_PASSWORD; bash -c '. "$1"; pitr_env' _ "$prod/backup/pitr.sh" >/dev/null 2>&1); then echo "pitr_env without RESTIC_PASSWORD"; return 1; fi
  # archive_command while PITR is off: the segment is accepted and nothing runs; a typo makes PostgreSQL retry forever
  # (exit 2) rather than recycle the segment
  RESTIC_PASSWORD=x OWLETLY_PITR=off "$prod/backup/pgbackrest-archive-push.sh" /nonexistent/000000010000000000000001 || { echo "archive-push with PITR off did not accept the segment"; return 1; }
  RESTIC_PASSWORD=x "$prod/backup/pgbackrest-archive-push.sh" /nonexistent/000000010000000000000001 || { echo "archive-push with the default did not accept the segment"; return 1; }
  RESTIC_PASSWORD=x OWLETLY_PITR=maybe "$prod/backup/pgbackrest-archive-push.sh" /x 2>/dev/null; [ $? = 2 ] || { echo "archive-push accepted OWLETLY_PITR=maybe"; return 1; }
  # the database's archive_command names the wrapper (pgBackRest's check insists the command mentions pgbackrest) and
  # the scheduler refuses the typo too (a crash-looping backup container is seen; a silent one is not)
  grep -q 'archive_command=/usr/local/lib/owletly-backup/pgbackrest-archive-push.sh %p' "$prod/compose.yml" || { echo "compose does not set archive_command to the wrapper"; return 1; }
  if RESTIC_PASSWORD=x OWLETLY_PITR=maybe OWLETLY_BACKUP_AT=02:30 timeout 5 "$prod/backup/schedule.sh" >/dev/null 2>&1; then echo "schedule.sh ran with OWLETLY_PITR=maybe"; return 1; fi
}

# The warm standby's standby.sh against fakes (no second server, no docker): compose.sh, docker, cosign, curl, systemctl,
# smoke.sh and dns.sh log their calls; the fake database's state (running, in recovery) lives in two files.
#   FAKE_LSN / FAKE_TLI / FAKE_LAG     what the standby's psql answers (replayed LSN, timeline, replay lag)
#   FAKE_ARCHIVE_MAX                  the archive's newest segment (pitr_info in the database container)
#   FAKE_PRIMARY_VERSION              the primary's /healthz version   FAKE_PRIMARY_DOWN=1  the primary does not answer
#   FAKE_COSIGN_FAIL=1  FAKE_PULL_FAIL=1  FAKE_RESTIC_FAIL=1  FAKE_RESTORE_FAIL=1  FAKE_SMOKE_FAIL=1
standby_case() { # dir
  local d="$1"
  rm -rf "$d"; mkdir -p "$d/prod/standby" "$d/prod/backup" "$d/bin" "$d/systemd"
  cp "$prod/standby/standby.sh" "$d/prod/standby/"; cp "$prod/backup/pitr.sh" "$d/prod/backup/"
  cat >"$d/prod/compose.sh" <<'FAKE'
#!/usr/bin/env bash
d="$(cd "$(dirname "$0")/.." && pwd)"
get() { grep -E "^$1=" "$d/prod/.env" | tail -n 1 | cut -d= -f2-; }
case "$*" in
  up\ -d*) echo "compose $* (pitr=$(get OWLETLY_PITR) remote=$(get OWLETLY_BACKUP_REMOTE_REPO) heartbeat=$(get OWLETLY_HEARTBEAT_URL) role=$(get OWLETLY_CORE_API_ROLE) workers=$(get OWLETLY_CORE_WORKER_REPLICAS) telegram=$([ -n "$(get OWLETLY_ALERT_TELEGRAM_BOT_TOKEN)" ] && echo set || echo none) email=$(get OWLETLY_ALERT_EMAIL_TO))" >>"$d/calls.log" ;;
  *) echo "compose $*" >>"$d/calls.log" ;;
esac
case "$*" in
  "ps -q postgres") [ -f "$d/pg.running" ] && echo c0ffee ;;
  "exec -T postgres psql -U postgres -d postgres -XAtc "*)
    [ -f "$d/pg.running" ] || exit 1
    printf '%s|%s|%s|%s\n' "$(cat "$d/pg.recovery")" "${FAKE_LAG:-12}" "${FAKE_LSN:-0/5000000}" "${FAKE_TLI:-1}" ;;
  "exec -T postgres bash -c "*pitr_info*) printf '0 0 0 %s\n' "${FAKE_ARCHIVE_MAX:-000000010000000000000005}" ;;
  "exec -T postgres gosu postgres pg_ctl promote"*) [ -f "$d/pg.running" ] || exit 1; echo f >"$d/pg.recovery" ;;
  "run --rm --no-deps -T --entrypoint /usr/local/lib/owletly-backup/entrypoint.sh postgres standby-restore"*)
    [ -z "${FAKE_RESTORE_FAIL:-}" ] || exit 1; echo t >"$d/pg.recovery"; echo "standby-restore${*##*standby-restore}" >>"$d/restores.log" ;;
  up\ -d*)
    # a failed restart leaves postgres down, as it does for real (the drill's pre-promotion abort must then KEEP the standby)
    [ -z "${FAKE_UP_FAIL:-}" ] || { rm -f "$d/pg.running"; exit 1; }
    case "$*" in *" postgres") ;; *) # the whole stack: Alertmanager's render.sh runs, with its refusals
      [ -z "${FAKE_STACK_UP_FAIL:-}" ] || { echo "container owletly-core-api-1 is unhealthy" >&2; exit 1; }
      if [ -n "$(get OWLETLY_ALERT_BACKUP_TELEGRAM_CHAT_ID)$(get OWLETLY_ALERT_SPONSOR_TELEGRAM_CHAT_ID)" ] && [ -z "$(get OWLETLY_ALERT_TELEGRAM_BOT_TOKEN)" ]; then
        echo "alertmanager: render.sh: OWLETLY_ALERT_SPONSOR_TELEGRAM_CHAT_ID without OWLETLY_ALERT_TELEGRAM_BOT_TOKEN" >&2; exit 1; fi
      if [ -n "$(get OWLETLY_ALERT_BACKUP_EMAIL_TO)$(get OWLETLY_ALERT_SPONSOR_EMAIL_TO)" ] && [ -z "$(get OWLETLY_ALERT_SMTP_SMARTHOST)" ]; then
        echo "alertmanager: render.sh: OWLETLY_ALERT_BACKUP_EMAIL_TO without OWLETLY_ALERT_SMTP_SMARTHOST" >&2; exit 1; fi ;;
    esac
    touch "$d/pg.running"; [ -f "$d/pg.recovery" ] || echo t >"$d/pg.recovery" ;;
  "pull --quiet") [ -z "${FAKE_PULL_FAIL:-}" ] || exit 1 ;;
  "config --images") v="$(get OWLETLY_VERSION)"; printf 'ghcr.io/acme/owletly-core:%s\nghcr.io/acme/owletly-backup:%s\nredis:7-alpine\n' "$v" "$v" ;;
  "run --rm --no-deps -T -v "*" backup restic -r "*) [ -z "${FAKE_RESTIC_FAIL:-}" ] || exit 1; echo "$*" >>"$d/reports.log" ;;
  "run --rm --no-deps -T -e OWLETLY_RESTORE_REPO="*" backup restore-files") echo "$*" >>"$d/restores.log" ;;
  down) rm -f "$d/pg.running" ;;
esac
exit 0
FAKE
  cat >"$d/bin/docker" <<'FAKE'
#!/bin/sh
d="$(cd "$(dirname "$0")/.." && pwd)"
echo "docker $*" >>"$d/calls.log"
case "$1" in
  image) img="$5"; echo "${img%:*}@sha256:$(printf '%s' "$img" | sha256sum | cut -c1-64)" ;;
esac
exit 0
FAKE
  cat >"$d/bin/cosign" <<'FAKE'
#!/bin/sh
echo "cosign $*" >>"$(dirname "$0")/../calls.log"
[ -z "${FAKE_COSIGN_FAIL:-}" ]
FAKE
  cat >"$d/bin/curl" <<'FAKE'
#!/bin/sh
d="$(cd "$(dirname "$0")/.." && pwd)"
echo "curl $*" >>"$d/calls.log"
for a in "$@"; do url="$a"; done
case "$url" in
  */healthz) [ -z "${FAKE_PRIMARY_DOWN:-}" ] || exit 7; printf '{"status":"ok","version":"%s"}\n' "${FAKE_PRIMARY_VERSION:-v0.8.0}" ;;
esac
exit 0
FAKE
  cat >"$d/bin/systemctl" <<'FAKE'
#!/bin/sh
d="$(cd "$(dirname "$0")/.." && pwd)"
echo "systemctl $*" >>"$d/calls.log"
case "$1" in
  stop) [ -z "${FAKE_SYSTEMCTL_STOP_FAIL:-}" ] || { echo "Failed to stop owletly-standby-refresh.timer: Access denied" >&2; exit 1; } ;;
  is-active) [ "${FAKE_TIMER_ACTIVE:-}" = 1 ] || exit 3 ;;
esac
exit 0
FAKE
  # shellcheck disable=SC2016 # the fake's own code
  printf '#!/bin/sh\necho "smoke.sh $*" >>"%s/calls.log"\n[ -z "${FAKE_SMOKE_FAIL:-}" ] || { echo "smoke: boom"; exit 1; }\necho "smoke: every check passed"\n' "$d" >"$d/prod/smoke.sh"
  printf '#!/bin/sh\necho "dns.sh $*" >>"%s/calls.log"\necho "A  app  203.0.113.9  300"\n' "$d" >"$d/prod/dns.sh"
  chmod +x "$d/prod/compose.sh" "$d/prod/smoke.sh" "$d/prod/dns.sh" "$d/prod/standby/standby.sh" "$d/bin/"*
  cat >"$d/prod/.env" <<'ENV'
OWLETLY_DOMAIN=owletly.test
OWLETLY_SERVER_NAME=sb1
OWLETLY_VERSION=v0.8.0
OWLETLY_IMAGES=registry
OWLETLY_IMAGE_PREFIX=ghcr.io/acme
OWLETLY_RELEASE_REPOSITORY=acme/owletly
OWLETLY_PITR=on
OWLETLY_PITR_S3_ENDPOINT=s3.eu-central-003.backblazeb2.com
OWLETLY_PITR_S3_BUCKET=owletly-backups
OWLETLY_BACKUP_REMOTE_REPO=s3:https://s3.eu-central-003.backblazeb2.com/owletly-backups/owletly
OWLETLY_BACKUP_S3_ACCESS_KEY_ID=005abc
OWLETLY_BACKUP_S3_SECRET_ACCESS_KEY=K005-bucket-secret
RESTIC_PASSWORD=sb-restic-root-secret
OWLETLY_STANDBY=on
OWLETLY_HEARTBEAT_URL=https://hc.example/ping/production
OWLETLY_STANDBY_HEARTBEAT_URL=https://hc.example/ping/standby
OWLETLY_CORE_API_ROLE=api
OWLETLY_CORE_WORKER_REPLICAS=1
OWLETLY_ALERT_TELEGRAM_BOT_TOKEN=123456:tg-bot-secret
OWLETLY_ALERT_TELEGRAM_CHAT_ID=-1001
ENV
  chmod 600 "$d/prod/.env"
}
sb() { local d="$1"; shift; PATH="$d/bin:$PATH" OWLETLY_STANDBY_POLL=0 "$d/prod/standby/standby.sh" "$@"; }
no_secret() { # text: the escrowed set's values never reach a log or a terminal
  if grep -qE 'sb-restic-root-secret|K005-bucket-secret|tg-bot-secret' <<<"$1"; then echo "printed a secret: $1"; return 1; fi
}
test_standby_init_and_refresh() {
  local d="$work/sb1" out env; standby_case "$d"; env="$d/prod/.env"
  # a standby replays the archive: without PITR there is nothing to build it from
  set_kv OWLETLY_PITR off "$env"
  if out="$(sb "$d" init 2>&1)"; then echo "init ran with OWLETLY_PITR=off: $out"; return 1; fi
  grep -q 'OWLETLY_PITR is not on' <<<"$out" || { echo "$out"; return 1; }
  set_kv OWLETLY_PITR on "$env"
  out="$(sb "$d" init 2>&1)" || { echo "$out"; cat "$d/calls.log"; return 1; }
  no_secret "$out" || return 1
  # the release's images first (pulled, every owletly image verified by digest, never redis), then the archive restore
  # into the stopped volume, then the database in recovery
  want_all "$(cat "$d/calls.log")" 'compose pull --quiet' \
    'cosign verify --certificate-identity-regexp ^https://github\.com/acme/owletly/\.github/workflows/release\.yml@refs/tags/v --certificate-oidc-issuer https://token.actions.githubusercontent.com ghcr.io/acme/owletly-core@sha256:' \
    'ghcr.io/acme/owletly-backup@sha256:' 'postgres standby-restore' 'compose up -d --no-build --pull never postgres' || return 1
  if grep -q 'cosign .*redis' "$d/calls.log"; then echo "verified a third-party image"; return 1; fi
  [ "$(grep -n -E 'compose pull|standby-restore|compose up' "$d/calls.log" | cut -d: -f2 | awk '{print $2}' | paste -sd' ')" = "pull run up" ] || { echo "wrong order:"; cat "$d/calls.log"; return 1; }
  grep -q 'recovery yes, 0 segments behind' <<<"$out" || { echo "$out"; return 1; }
  grep -q $'\tinit\t' "$d/prod/.standby/history" || { echo "no history line"; return 1; }
  # a second init must not overwrite a running standby; status alone says how it is
  if sb "$d" init >/dev/null 2>&1; then echo "init ran onto a running database"; return 1; fi
  out="$(sb "$d" status 2>&1)" || { echo "status failed: $out"; return 1; }
  grep -q 'recovery yes' <<<"$out" || { echo "$out"; return 1; }
  # refresh: the report to the primary through the off-site repository (tags carry the state), the own dead man's
  # switch pinged (healthy: no /fail), a history line
  : >"$d/calls.log"
  out="$(sb "$d" refresh 2>&1)" || { echo "$out"; cat "$d/calls.log"; return 1; }
  no_secret "$out" || return 1
  want_all "$(tail -n 1 "$d/reports.log")" '--host owletly-standby-sb1' '--tag standby' '--tag host=sb1' '--tag recovery=yes' '--tag behind=0' '--tag lag=12' '--tag version=v0.8.0' '--tag images=ok' \
    'restic -r s3:https://s3.eu-central-003.backblazeb2.com/owletly-backups/owletly backup' || return 1
  grep -q 'curl .*https://hc.example/ping/standby$' "$d/calls.log" || { echo "the standby's own switch was not pinged"; cat "$d/calls.log"; return 1; }
  if grep -q 'ping/standby/fail' "$d/calls.log"; then echo "a healthy standby pinged /fail"; return 1; fi
  if grep -q 'ping/production' "$d/calls.log"; then echo "the standby pinged the PRODUCTION switch"; return 1; fi
  grep -q $'\trefresh\t' "$d/prod/.standby/history" || return 1
  # behind the archive: the report says so and the switch gets /fail
  : >"$d/calls.log"
  FAKE_LSN=0/3000000 sb "$d" refresh >/dev/null 2>&1 || { cat "$d/calls.log"; return 1; }
  grep -q -- '--tag behind=2' <<<"$(tail -n 1 "$d/reports.log")" || { echo "behind not measured:"; tail -n 1 "$d/reports.log"; return 1; }
  grep -q 'ping/standby/fail' "$d/calls.log" || { echo "a standby 2 segments behind did not report a failure"; return 1; }
  # the primary released v0.8.1: the standby follows (pulls and verifies the new images) so it could take over
  out="$(FAKE_PRIMARY_VERSION=v0.8.1 sb "$d" refresh 2>&1)" || { echo "$out"; return 1; }
  grep -q 'the primary runs v0.8.1, this server had v0.8.0: following it' <<<"$out" || { echo "$out"; return 1; }
  [ "$(get OWLETLY_VERSION "$env")" = v0.8.1 ] || { echo "OWLETLY_VERSION not followed"; return 1; }
  grep -q 'ghcr.io/acme/owletly-core@sha256:' <<<"$(grep 'cosign' "$d/calls.log" | tail -n 2)" || return 1
  grep -q -- '--tag version=v0.8.1' <<<"$(tail -n 1 "$d/reports.log")" || return 1
  # images that do not verify: back to the release that did, reported as bad, the switch told
  : >"$d/calls.log"
  out="$(FAKE_PRIMARY_VERSION=v0.8.2 FAKE_COSIGN_FAIL=1 sb "$d" refresh 2>&1)" || { echo "$out"; return 1; }
  [ "$(get OWLETLY_VERSION "$env")" = v0.8.1 ] || { echo "kept an unverified release: $(get OWLETLY_VERSION "$env")"; return 1; }
  grep -q -- '--tag images=bad' <<<"$(tail -n 1 "$d/reports.log")" || { tail -n 1 "$d/reports.log"; return 1; }
  grep -q 'ping/standby/fail' "$d/calls.log" || return 1
  # the primary down (the very case the standby is for): nothing changes, the report still goes out — and an optional
  # setting that is not in the file (the standby's own switch) is simply empty (set -e with pipefail killed refresh here)
  sed -i '/^OWLETLY_STANDBY_HEARTBEAT_URL=/d' "$env"
  out="$(FAKE_PRIMARY_DOWN=1 sb "$d" refresh 2>&1)" || { echo "refresh died with the primary down: $out"; return 1; }
  set_kv OWLETLY_STANDBY_HEARTBEAT_URL https://hc.example/ping/standby "$env"
  if ! { [ "$(get OWLETLY_VERSION "$env")" = v0.8.1 ] && grep -q 'primary unreachable' <<<"$out"; }; then echo "$out"; return 1; fi
  grep -q -- '--tag images=ok' <<<"$(tail -n 1 "$d/reports.log")" || return 1
  # following can be pinned off
  set_kv OWLETLY_STANDBY_FOLLOW_VERSION off "$env"
  FAKE_PRIMARY_VERSION=v0.9.0 sb "$d" refresh >/dev/null 2>&1 || return 1
  [ "$(get OWLETLY_VERSION "$env")" = v0.8.1 ] || { echo "followed with OWLETLY_STANDBY_FOLLOW_VERSION=off"; return 1; }
  # the report could not be written (a prune holds the repository): exit 1 so systemd shows it; the switch still pinged
  : >"$d/calls.log"
  if FAKE_RESTIC_FAIL=1 sb "$d" refresh >/dev/null 2>&1; then echo "refresh exited 0 without a report"; return 1; fi
  grep -q 'ping/standby' "$d/calls.log" || return 1
  [ "$(stat -c %a "$env")" = 600 ] || { echo "the env file lost its mode: $(stat -c %a "$env")"; return 1; }
}
test_standby_promote_and_drill() {
  local d="$work/sb2" out env; standby_case "$d"; env="$d/prod/.env"
  sb "$d" init >/dev/null 2>&1 || { cat "$d/calls.log"; return 1; }
  # promotion is irreversible for the old server: refused without --confirm, with the fencing instruction
  if out="$(sb "$d" promote 2>&1)"; then echo "promoted without --confirm"; return 1; fi
  grep -q 'fence the old one' <<<"$out" || { echo "$out"; return 1; }
  : >"$d/calls.log"
  out="$(sb "$d" promote --confirm --ipv4 203.0.113.9 2>&1)" || { echo "$out"; cat "$d/calls.log"; return 1; }
  no_secret "$out" || return 1
  # the order: stop the refresh timer, promote the database, Caddy's certificates and the gate's devices from the newest
  # off-site snapshot, the whole stack from the pre-pulled images, the smoke test, then the DNS records to change
  [ "$(grep -oE 'systemctl stop owletly-standby-refresh.timer|pg_ctl promote|backup restore-files|--remove-orphans --wait|smoke.sh|dns.sh' "$d/calls.log" | paste -sd' ')" = \
    'systemctl stop owletly-standby-refresh.timer pg_ctl promote backup restore-files --remove-orphans --wait smoke.sh dns.sh' ] || { echo "wrong order:"; cat "$d/calls.log"; return 1; }
  want_all "$(cat "$d/calls.log")" '-e OWLETLY_RESTORE_REPO=s3:https://s3.eu-central-003.backblazeb2.com/owletly-backups/owletly -v owletly_caddy_data:/restore/caddy -v owletly_gate_data:/restore/gate backup restore-files' \
    'compose up -d --no-build --pull never --remove-orphans --wait --wait-timeout 300 (pitr=on remote=s3:https://s3.eu-central-003.backblazeb2.com/owletly-backups/owletly heartbeat=https://hc.example/ping/production role=api workers=1 telegram=set email=)' \
    'dns.sh --env-file '"$env"' --ipv4 203.0.113.9 --ttl 300 --no-mail' || return 1
  # a refresh that is running at that moment would follow the primary's version mid-promotion: the service stops too
  grep -q 'systemctl stop owletly-standby-refresh.timer owletly-standby-refresh.service' "$d/calls.log" || { echo "the running refresh was not stopped:"; grep systemctl "$d/calls.log"; return 1; }
  want_all "$out" 'promoted: the database is the primary now' 'DNS TTL 300 s' 'change DNS at Spaceship' '203.0.113.9' 'build a new standby' 'smoke: passed' || return 1
  if ! { grep -q '^promote .* on sb1$' "$d/prod/.standby/history" && grep -q 'promote database: .*files restore: .*stack up: .*smoke: passed' "$d/prod/.standby/history"; }; then cat "$d/prod/.standby/history"; return 1; fi
  [ "$(get OWLETLY_PITR "$env")" = on ] || { echo "a real promotion turned archiving off"; return 1; }
  [ "$(cat "$d/pg.recovery")" = f ] || return 1
  # already the primary: nothing to promote
  if out="$(sb "$d" promote --confirm 2>&1)"; then echo "promoted a primary"; return 1; fi
  grep -q 'not in recovery' <<<"$out" || { echo "$out"; return 1; }
  # a failed smoke test is said loudly before anyone changes DNS, and the command still prints the records
  standby_case "$d"; sb "$d" init >/dev/null 2>&1 || return 1
  out="$(FAKE_SMOKE_FAIL=1 sb "$d" promote --confirm --ipv4 203.0.113.9 2>&1)" || { echo "$out"; return 1; }
  if ! { grep -q 'WARNING: the smoke test failed' <<<"$out" && grep -q 'change DNS' <<<"$out"; }; then echo "$out"; return 1; fi

  # the drill: catch up, promote with archiving OFF (the real archive never sees the drill's timeline), no production
  # switch, no off-site writes, no DNS; then back to a standby from the archive with the env file as it was
  standby_case "$d"; sb "$d" init >/dev/null 2>&1 || return 1
  : >"$d/calls.log"; : >"$d/restores.log"; sort "$env" >"$d/env.before"
  out="$(sb "$d" drill --ipv4 203.0.113.9 2>&1)" || { echo "$out"; cat "$d/calls.log"; return 1; }
  no_secret "$out" || return 1
  grep -q 'compose up -d --no-build --pull never --wait --wait-timeout 300 postgres (pitr=off remote= heartbeat= role=api workers=0 telegram=none email=)' "$d/calls.log" \
    || { echo "the drill promoted with archiving, the off-site repository or the production switch still on:"; grep 'compose up' "$d/calls.log"; return 1; }
  # the whole stack, but WITHOUT a worker (the outbox relay, the job workers, the event consumers and the module starters
  # are where every mail, SMS, webhook and provider call is made: the restored queues must not be sent twice from a
  # drill) and without alert channels (the drill stack's Alertmanager pages nobody)
  grep -q 'remove-orphans --wait --wait-timeout 300 (pitr=off remote= heartbeat= role=api workers=0 telegram=none email=)' "$d/calls.log" \
    || { echo "the drill's stack came up with a worker or with alert channels:"; grep 'compose up' "$d/calls.log"; return 1; }
  if grep -q 'dns.sh' "$d/calls.log"; then echo "a drill printed DNS changes"; return 1; fi
  want_all "$(cat "$d/calls.log")" 'pg_ctl promote' 'compose down' 'docker volume rm owletly_pg_data' 'systemctl start owletly-standby-refresh.timer' 'smoke.sh' || return 1
  [ "$(grep -c '^standby-restore' "$d/restores.log")" = 1 ] || { echo "the drill did not rebuild the standby once:"; cat "$d/restores.log"; return 1; }
  [ "$(get OWLETLY_PITR "$env")" = on ] && [ "$(get OWLETLY_HEARTBEAT_URL "$env")" = https://hc.example/ping/production ] \
    && [ "$(get OWLETLY_BACKUP_REMOTE_REPO "$env")" = s3:https://s3.eu-central-003.backblazeb2.com/owletly-backups/owletly ] && [ "$(get OWLETLY_STANDBY "$env")" = on ] \
    && [ "$(get OWLETLY_CORE_WORKER_REPLICAS "$env")" = 1 ] && [ "$(get OWLETLY_ALERT_TELEGRAM_BOT_TOKEN "$env")" = 123456:tg-bot-secret ] \
    || { echo "the env file was not put back:"; cat "$env"; return 1; }
  # exactly as escrowed: a key the set did not have (OWLETLY_ALERT_EMAIL_TO, blanked for the drill) is not left behind
  diff <(sort "$env") "$d/env.before" >/dev/null || { echo "the env file differs from the escrowed set after the drill:"; diff <(sort "$env") "$d/env.before"; return 1; }
  [ "$(cat "$d/pg.recovery")" = t ] || { echo "not a standby again"; return 1; }
  # the alpha's shape (core-api role all, no worker) is forced to api as well: role all IS the worker
  standby_case "$d"; set_kv OWLETLY_CORE_API_ROLE all "$env"; set_kv OWLETLY_CORE_WORKER_REPLICAS 0 "$env"; sb "$d" init >/dev/null 2>&1 || return 1
  : >"$d/calls.log"
  sb "$d" drill --ipv4 203.0.113.9 >/dev/null 2>&1 || { cat "$d/calls.log"; return 1; }
  grep -q 'remove-orphans --wait --wait-timeout 300 (pitr=off remote= heartbeat= role=api workers=0 ' "$d/calls.log" || { grep 'compose up' "$d/calls.log"; return 1; }
  [ "$(get OWLETLY_CORE_API_ROLE "$env")" = all ] && [ "$(get OWLETLY_CORE_WORKER_REPLICAS "$env")" = 0 ] || { echo "role all / 0 workers not put back"; cat "$env"; return 1; }
  want_all "$(cat "$d/prod/.standby/history")" 'drill ' 'caught up in' '(DRILL: archiving off)' 'promote database:' 'back to a standby from the archive in' || return 1
  want_all "$out" 'caught up in' 'promoted: the database is the primary now' 'back to a standby from the archive' || return 1
  # --keep leaves the promoted copy to look at, and says what the env file lacks until the next init
  standby_case "$d"; sb "$d" init >/dev/null 2>&1 || return 1; : >"$d/restores.log"
  out="$(sb "$d" drill --keep --ipv4 203.0.113.9 2>&1)" || { echo "$out"; return 1; }
  grep -q 'kept promoted (--keep)' <<<"$out" && ! grep -q '^standby-restore' "$d/restores.log" && [ "$(get OWLETLY_PITR "$env")" = off ] && [ "$(cat "$d/pg.recovery")" = f ] || { echo "$out"; cat "$d/restores.log"; return 1; }
  if ! { [ "$(get OWLETLY_CORE_WORKER_REPLICAS "$env")" = 0 ] && grep -q 'OWLETLY_CORE_WORKER_REPLICAS=0' <<<"$out"; }; then echo "--keep did not say what the env file carries: $out"; return 1; fi
  # a standby that is not current is not drilled (the drill would prove the wrong thing)
  standby_case "$d"; sb "$d" init >/dev/null 2>&1 || return 1
  if out="$(FAKE_LSN=0/1000000 OWLETLY_STANDBY_CATCHUP_WAIT=1 sb "$d" drill 2>&1)"; then echo "drilled 4 segments behind: $out"; return 1; fi
  grep -q 'not drilling on a standby that is not current' <<<"$out" && [ "$(cat "$d/pg.recovery")" = t ] || { echo "$out"; return 1; }
  # and never on a database that is not in recovery
  echo f >"$d/pg.recovery"
  if sb "$d" drill >/dev/null 2>&1; then echo "drilled a primary"; return 1; fi

  # a beta production env with the escalation chain (on-call.md §4): the drill blanks the backup's and the sponsor's
  # addresses with the channels — Alertmanager's render.sh refuses an address whose channel is blank, and a
  # crash-looping Alertmanager would fail `up --wait` — and puts every one of them back exactly
  standby_case "$d"
  set_kv OWLETLY_ALERT_EMAIL_TO oncall@owletly.test "$env"; set_kv OWLETLY_ALERT_SMTP_SMARTHOST mail.owletly.test:587 "$env"
  set_kv OWLETLY_ALERT_BACKUP_EMAIL_TO backup@owletly.test "$env"; set_kv OWLETLY_ALERT_SPONSOR_TELEGRAM_CHAT_ID -1002 "$env"
  set_kv OWLETLY_ALERT_ESCALATE_SPONSOR_AFTER 45m "$env"
  sb "$d" init >/dev/null 2>&1 || return 1
  : >"$d/calls.log"; sort "$env" >"$d/env.before"
  out="$(sb "$d" drill --ipv4 203.0.113.9 2>&1)" || { echo "the drill failed with the escalation chain configured: $out"; cat "$d/calls.log"; return 1; }
  grep -q 'remove-orphans --wait --wait-timeout 300 (pitr=off remote= heartbeat= role=api workers=0 telegram=none email=)' "$d/calls.log" || { grep 'compose up' "$d/calls.log"; return 1; }
  diff <(sort "$env") "$d/env.before" >/dev/null || { echo "the escalation keys were not put back:"; diff <(sort "$env") "$d/env.before"; return 1; }
  [ "$(get OWLETLY_ALERT_SPONSOR_TELEGRAM_CHAT_ID "$env")" = -1002 ] && [ "$(get OWLETLY_ALERT_BACKUP_EMAIL_TO "$env")" = backup@owletly.test ] || { cat "$env"; return 1; }
  [ "$(cat "$d/pg.recovery")" = t ] || { echo "not a standby again"; return 1; }
  # the drill's stack does not come up (anything: an unhealthy container, a renderer refusing): the env file is back
  # as escrowed, the timer restarted, and the promoted copy — which must never start with OWLETLY_PITR=on — is torn
  # down with its volume; the command says to init
  standby_case "$d"; sb "$d" init >/dev/null 2>&1 || return 1
  : >"$d/calls.log"; : >"$d/restores.log"; sort "$env" >"$d/env.before"
  if out="$(FAKE_STACK_UP_FAIL=1 sb "$d" drill --ipv4 203.0.113.9 2>&1)"; then echo "a drill whose stack did not come up passed: $out"; return 1; fi
  no_secret "$out" || return 1
  want_all "$out" 'the stack did not come up healthy' 'drill ABORTED (exit 1)' 'env file is back as escrowed' 'volume dropped' 'run standby.sh init' || return 1
  diff <(sort "$env") "$d/env.before" >/dev/null || { echo "the env file was left with the drill's settings after the failure:"; diff <(sort "$env") "$d/env.before"; return 1; }
  [ "$(get OWLETLY_PITR "$env")" = on ] && [ "$(get OWLETLY_CORE_WORKER_REPLICAS "$env")" = 1 ] || { cat "$env"; return 1; }
  want_all "$(cat "$d/calls.log")" 'pg_ctl promote' 'compose down' 'docker volume rm owletly_pg_data' 'systemctl start owletly-standby-refresh.timer' || return 1
  if grep -q '^standby-restore' "$d/restores.log"; then echo "the abort tried to rebuild the standby itself"; return 1; fi
  [ ! -f "$d/pg.running" ] || { echo "the promoted copy was left running"; return 1; }
  # a failure before the promotion (postgres does not restart with archiving off): the env file back, the standby kept
  standby_case "$d"; sb "$d" init >/dev/null 2>&1 || return 1
  : >"$d/calls.log"; sort "$env" >"$d/env.before"
  if out="$(FAKE_UP_FAIL=1 sb "$d" drill 2>&1)"; then echo "passed without a database restart: $out"; return 1; fi
  # postgres is DOWN after the failed restart (as for real), was never promoted, so the standby and its volume are kept
  want_all "$out" 'postgres did not restart with archiving off' 'drill ABORTED' 'never promoted' 'KEPT' || return 1
  diff <(sort "$env") "$d/env.before" >/dev/null || { diff <(sort "$env") "$d/env.before"; return 1; }
  if grep -q 'compose down\|docker volume rm' "$d/calls.log"; then echo "a pre-promotion abort tore the standby down"; return 1; fi
  [ "$(cat "$d/pg.recovery")" = t ] || { echo "a pre-promotion abort changed the recovery state"; return 1; }
  # a direct \`promote --confirm --drill\` keeps the promoted copy: a clean exit is not an abort
  standby_case "$d"; sb "$d" init >/dev/null 2>&1 || return 1
  if ! out="$(sb "$d" promote --confirm --drill 2>&1)"; then echo "direct drill promote failed: $out"; return 1; fi
  grep -q 'drill ABORTED' <<<"$out" && { echo "a clean direct drill promote reported an abort: $out"; return 1; }
  [ -f "$d/pg.running" ] || { echo "the directly promoted copy was torn down"; return 1; }
  # the refresh timer cannot be stopped (not root) while it is active: refused before anything is promoted — a
  # refresh mid-promotion would follow the primary's release and pull images; a stop that fails with no active timer
  # (never installed) is only noted
  standby_case "$d"; sb "$d" init >/dev/null 2>&1 || return 1; : >"$d/calls.log"
  if out="$(FAKE_SYSTEMCTL_STOP_FAIL=1 FAKE_TIMER_ACTIVE=1 sb "$d" promote --confirm 2>&1)"; then echo "promoted with the refresh timer still active: $out"; return 1; fi
  want_all "$out" 'could not stop owletly-standby-refresh.timer and it is active' 'sudo' || return 1
  if grep -q 'pg_ctl promote' "$d/calls.log"; then echo "promoted anyway"; return 1; fi
  [ "$(cat "$d/pg.recovery")" = t ] || return 1
  out="$(FAKE_SYSTEMCTL_STOP_FAIL=1 sb "$d" promote --confirm --ipv4 203.0.113.9 2>&1)" || { echo "$out"; return 1; }
  want_all "$out" 'no active refresh timer to stop' 'promoted: the database is the primary now' || return 1
}
test_standby_install_timer() {
  local d="$work/sb3"; standby_case "$d"
  OWLETLY_STANDBY_SYSTEMD_DIR="$d/systemd" sb "$d" install-timer >/dev/null 2>&1 || { cat "$d/calls.log"; return 1; }
  grep -q '^OnCalendar=\*:0/15$' "$d/systemd/owletly-standby-refresh.timer" || { cat "$d/systemd/owletly-standby-refresh.timer"; return 1; }
  grep -q '^Persistent=true$' "$d/systemd/owletly-standby-refresh.timer" || return 1
  grep -q "^ExecStart=$d/prod/standby/standby.sh refresh$" "$d/systemd/owletly-standby-refresh.service" || { cat "$d/systemd/owletly-standby-refresh.service"; return 1; }
  grep -q '^Requires=docker.service$' "$d/systemd/owletly-standby-refresh.service" || return 1
  want_all "$(cat "$d/calls.log")" 'systemctl daemon-reload' 'systemctl enable --now owletly-standby-refresh.timer' || return 1
}

# the compose wiring of PITR: the database runs the owletly-backup image (one pgBackRest for the archiver and the
# restore tools), archives through the wrapper, and shares its socket, its settings and the local repository volume
# with the backup service; the throwaway restore-test container has none of it (it notes a skip, by design)
test_compose_pitr_wiring() {
  local f="$work/pitr.env"
  "$gen" --env-file "$f" --domain owletly.com >/dev/null
  OWLETLY_ENV_FILE="$f" "$prod/compose.sh" --profile tools config --format json >"$work/pitr-compose.json" || return 1
  python3 - "$work/pitr-compose.json" "$(get OWLETLY_IMAGE_PREFIX "$f")" "$(get OWLETLY_VERSION "$f")" <<'PY' || return 1
import json, sys
prefix, version = sys.argv[2], sys.argv[3]
d = json.load(open(sys.argv[1]))["services"]
pg, bk, rt = d["postgres"], d["backup"], d["restore-test"]
assert pg["image"] == f"{prefix}/owletly-backup:{version}", pg["image"]
assert bk["image"] == pg["image"], (bk["image"], pg["image"])
assert pg["entrypoint"] == ["docker-entrypoint.sh"], pg.get("entrypoint")
cmd = pg["command"]
assert cmd[0] == "postgres" and "archive_mode=on" in cmd and "archive_command=/usr/local/lib/owletly-backup/pgbackrest-archive-push.sh %p" in cmd, cmd
assert "archive_timeout=900" in cmd, cmd
for svc in (pg, bk):
    env = svc["environment"]
    assert env["OWLETLY_PITR"] == "off", env.get("OWLETLY_PITR")
    for k in ("OWLETLY_PITR_S3_ENDPOINT", "OWLETLY_PITR_S3_BUCKET", "OWLETLY_PITR_S3_REGION", "OWLETLY_PITR_KEEP_FULL", "OWLETLY_PITR_QUEUE_MAX",
              "OWLETLY_BACKUP_S3_ACCESS_KEY_ID", "OWLETLY_BACKUP_S3_SECRET_ACCESS_KEY", "RESTIC_PASSWORD"):
        assert k in env, k
assert pg["environment"]["RESTIC_PASSWORD"] == bk["environment"]["RESTIC_PASSWORD"] and len(bk["environment"]["RESTIC_PASSWORD"]) > 20
assert pg["environment"]["OWLETLY_PITR_KEEP_FULL"] == "7" and pg["environment"]["OWLETLY_PITR_QUEUE_MAX"] == "4GiB"
assert bk["environment"]["OWLETLY_STANDBY"] == "off" and bk["environment"]["OWLETLY_VERSION"] == version
def mounts(svc):
    return {v["target"]: v for v in svc.get("volumes", [])}
pm, bm = mounts(pg), mounts(bk)
assert pm["/var/run/postgresql"]["source"].endswith("pg_socket") and bm["/var/run/postgresql"]["source"] == pm["/var/run/postgresql"]["source"], "the socket directory is not shared"
assert pm["/pitr"]["source"].endswith("pitr_local") and bm["/pitr"]["source"] == pm["/pitr"]["source"], "the local repository is not shared"
assert bm["/var/lib/postgresql/data"]["source"] == pm["/var/lib/postgresql/data"]["source"] and bm["/var/lib/postgresql/data"].get("read_only") is True, "the backup service must see the data directory read-only"
spool = [t for t in pg.get("tmpfs", []) if t.startswith("/var/spool/pgbackrest:")]
assert spool and spool[0].endswith("size=96m"), ("the spool tmpfs must leave the 64 MiB archive-get queue room", pg.get("tmpfs"))
assert rt.get("network_mode") == "none" and "/var/run/postgresql" not in mounts(rt), "restore-test must stay a throwaway without the socket"
PY
  grep -q 'PGBACKREST_ARCHIVE_GET_QUEUE_MAX=64MiB' "$prod/backup/pitr.sh" || { echo "the archive-get queue is not 64MiB any more: resize the spool tmpfs with it"; return 1; }
  # one exact pgBackRest build, resolvable after PGDG's live suite has moved on (the archive suite, the same key)
  grep -qE '^ARG PGBACKREST_VERSION=[0-9]+\.[0-9]+\.[0-9]+-[0-9]+\.pgdg[0-9]+\+[0-9]+$' "$prod/backup/Dockerfile" || { echo "pgBackRest is not pinned to one PGDG build"; return 1; }
  grep -q 'signed-by=/usr/local/share/keyrings/postgres.gpg.asc \] https://apt-archive.postgresql.org/pub/repos/apt bookworm-pgdg-archive main' "$prod/backup/Dockerfile" \
    || { echo "the Dockerfile does not add apt-archive.postgresql.org: the pin breaks at the next pgBackRest release"; return 1; }
  # PITR on with a bucket: both containers get the same endpoint; OWLETLY_PG_IMAGE_VERSION pins the database's image
  set_kv OWLETLY_PITR on "$f"; set_kv OWLETLY_PITR_S3_ENDPOINT s3.eu-central-003.backblazeb2.com "$f"; set_kv OWLETLY_PITR_S3_BUCKET owletly-backups "$f"
  set_kv OWLETLY_BACKUP_S3_ACCESS_KEY_ID 005abc "$f"; set_kv OWLETLY_BACKUP_S3_SECRET_ACCESS_KEY K005secret "$f"; set_kv OWLETLY_PG_IMAGE_VERSION v0.7.9 "$f"; set_kv OWLETLY_STANDBY on "$f"
  OWLETLY_ENV_FILE="$f" "$prod/compose.sh" config --format json >"$work/pitr-compose.json" || return 1
  python3 - "$work/pitr-compose.json" "$(get OWLETLY_IMAGE_PREFIX "$f")" "$(get OWLETLY_VERSION "$f")" <<'PY' || return 1
import json, sys
prefix, version = sys.argv[2], sys.argv[3]
d = json.load(open(sys.argv[1]))["services"]
pg, bk = d["postgres"], d["backup"]
assert pg["image"] == f"{prefix}/owletly-backup:v0.7.9", pg["image"]
assert bk["image"] == f"{prefix}/owletly-backup:{version}", bk["image"]
for svc in (pg, bk):
    e = svc["environment"]
    assert e["OWLETLY_PITR"] == "on" and e["OWLETLY_PITR_S3_ENDPOINT"] == "s3.eu-central-003.backblazeb2.com" and e["OWLETLY_PITR_S3_BUCKET"] == "owletly-backups"
    assert e["OWLETLY_BACKUP_S3_ACCESS_KEY_ID"] == "005abc" and e["OWLETLY_BACKUP_S3_SECRET_ACCESS_KEY"] == "K005secret"
assert bk["environment"]["OWLETLY_STANDBY"] == "on"
PY
}
# the PITR and standby alert rules: the two archive rules stand alone (a failing archiver is always a fault, and a
# typo in OWLETLY_PITR stops the scheduler that would say what is configured), the others are gated on the scheduler's
# owletly_*_configured; the measured series comes first so {{ $value }} is a count or an age; every runbook link
# points at a heading that exists in backups.md, and monitoring.md names every rule
test_pitr_alert_rules() {
  python3 - "$prod/monitoring/vmalert/rules/owletly.yml" "$prod/monitoring/postgres-exporter/queries.yml" "$repo/kb/runbooks/backups.md" "$repo/kb/runbooks/monitoring.md" <<'PY'
import re, sys, yaml
rules, queries, backups, monitoring = sys.argv[1:]
groups = {g["name"]: g for g in yaml.safe_load(open(rules))["groups"]}
pitr = {r["alert"]: r for r in groups["pitr"]["rules"]}
want = {"PITRArchiveFailing", "PITRArchiveLag", "PITRBackupMissing", "PITRRestoreTestStale", "StandbyStale", "StandbyBehind", "StandbyNotReady"}
assert set(pitr) == want, sorted(pitr)
ungated = {"PITRArchiveFailing", "PITRArchiveLag"}
for name, r in pitr.items():
    expr = " ".join(r["expr"].split())
    gate = "owletly_pitr_configured" if name.startswith("PITR") else "owletly_standby_configured"
    if name in ungated:
        assert "configured" not in expr, f"{name} is gated: {expr}"
    else:
        assert f"last_over_time({gate}[2d]) == 1" in expr, f"{name} is not gated on {gate}: {expr}"
        assert not expr.startswith("last_over_time(owletly_pitr_configured") and not expr.startswith("last_over_time(owletly_standby_configured"), f"{name}: the gate comes first, $value would be 1: {expr}"
    assert r["labels"]["severity"] in ("critical", "warning"), name
    assert r["annotations"]["runbook"].startswith("kb/runbooks/backups.md#"), name
assert pitr["PITRArchiveFailing"]["labels"]["severity"] == "critical"
assert pitr["PITRArchiveFailing"]["expr"].strip().startswith("owletly_wal_archive_pending_segments"), pitr["PITRArchiveFailing"]["expr"]
assert pitr["StandbyBehind"]["expr"].strip().startswith("last_over_time(owletly_standby_behind_segments"), pitr["StandbyBehind"]["expr"]
# the archive counters the rules read are the exporter's, as pg_monitor may read them
q = yaml.safe_load(open(queries))["owletly_wal_archive"]
cols = {list(m)[0] for m in q["metrics"]}
assert cols == {"pending_segments", "last_archived_age_seconds", "last_failed_age_seconds", "archived_count", "failed_count"}, cols
assert "pg_ls_archive_statusdir()" in q["query"] and "pg_stat_archiver" in q["query"]
for name in ("PITRArchiveFailing", "PITRArchiveLag"):
    for m in re.findall(r"owletly_wal_archive_(\w+)", pitr[name]["expr"]):
        assert m in cols, (name, m)
# every runbook anchor is a heading of backups.md (GitHub's anchor: lower case, punctuation dropped, spaces to hyphens)
def anchor(h):
    h = h.strip().lower()
    h = re.sub(r"[^\w\s-]", "", h)
    return re.sub(r"\s+", "-", h.strip())
anchors = {anchor(l.lstrip("#")) for l in open(backups) if l.startswith("#")}
for group in groups.values():
    for r in group["rules"]:
        link = r.get("annotations", {}).get("runbook", "")
        if link.startswith("kb/runbooks/backups.md#"):
            a = link.split("#", 1)[1]
            assert a in anchors, f"{r['alert']}: no heading for #{a} in backups.md (have {sorted(anchors)})"
mon = open(monitoring).read()
for name in want:
    assert name in mon, f"monitoring.md does not mention {name}"
PY
}

# The owletly-backup image (pgvector/pgvector:pg17 plus pgBackRest and restic): the database AND the backup service run
# it (compose.yml). Built once per run from deploy/prod/backup; OWLETLY_BACKUP_IMAGE names a prebuilt one. The host
# network is the fallback for a docker bridge without a route to the package mirrors (this workstation).
backup_image() {
  local img="${OWLETLY_BACKUP_IMAGE:-owletly-backup-test:local}"
  if [ -z "${OWLETLY_BACKUP_IMAGE:-}" ]; then
    docker build -q -t "$img" "$prod/backup" >/dev/null 2>&1 \
      || docker build -q --network host -t "$img" "$prod/backup" >/dev/null \
      || { echo "could not build deploy/prod/backup" >&2; return 1; }
  fi
  printf '%s' "$img"
}
# PITR end to end in ONE throwaway container with no network (the database, the archiver and the backup tools of the
# same image; in the stack they are two containers sharing the socket and the volumes, test_compose_pitr_wiring): the
# production roles from postgres/init, archive_mode on through the wrapper, backup.sh (the dump, the local restic
# repository, the pgBackRest full with the stanza created on first use), the exporter's archive query as owletly_monitor,
# then restore-test.sh with the point-in-time restore REQUIRED: it must restore the archive to a second between two
# marker rows and write the PITR line into restore-test-last.txt (the E8 acceptance). Then restore-files (the standby's
# promotion) brings Caddy's data and the gate's devices back from the snapshot, and a restore test that cannot run
# the PITR part skips it (auto) or fails (required), never silently passes.
test_pitr_end_to_end() {
  local img sql out
  img="$(backup_image)" || return 1
  sql="$(python3 -c 'import sys, yaml; print(yaml.safe_load(open(sys.argv[1]))["owletly_wal_archive"]["query"].strip())' "$prod/monitoring/postgres-exporter/queries.yml")"
  out="$(docker run --rm --network none -v "$prod/postgres/init:/docker-entrypoint-initdb.d:ro" \
    -e POSTGRES_USER=postgres -e POSTGRES_DB=postgres -e POSTGRES_PASSWORD=pg-test -e OWLETLY_DB_OWNER_PASSWORD=owner-test \
    -e OWLETLY_DB_APP_PASSWORD=app-test -e OWLETLY_DB_BACKUP_PASSWORD=backup-test -e OWLETLY_DB_MONITOR_PASSWORD=monitor-test \
    -e OWLETLY_PITR=on -e RESTIC_PASSWORD=restic-test -e OWLETLY_SERVER_NAME=e2e -e TZ=UTC \
    -e PGHOST=/var/run/postgresql -e PGUSER=owletly_backup -e PGPASSWORD=backup-test -e PGDATABASE=owletly \
    -e OWLETLY_RESTORE_PITR=required -e OWLETLY_RESTORE_PITR_ARCHIVE_WAIT=120 -e EXPORTER_SQL="$sql" \
    --entrypoint bash "$img" -c '
set -u
lib=/usr/local/lib/owletly-backup
install -d -o postgres -g postgres -m 750 /var/spool/pgbackrest /tmp/pgbackrest; mkdir -p /backups
# the database as compose starts it (archive_mode on, the wrapper as archive_command), in the background
docker-entrypoint.sh postgres -c archive_mode=on -c "archive_command=$lib/pgbackrest-archive-push.sh %p" -c archive_timeout=60 \
  -c "listen_addresses=" >/tmp/pg.log 2>&1 &
# pg_isready answers the temporary init server of the entrypoint before the init scripts have created owletly (a CI
# flake, 2026-12-23): wait for the init to finish and for a real query on owletly, on the final server
ready() { grep -q "PostgreSQL init process complete" /tmp/pg.log && psql -X -At -U postgres -d owletly -c "SELECT 1" >/dev/null 2>&1; }
for _ in $(seq 120); do ready && break; sleep 1; done
ready || { echo "postgres did not start"; tail -n 30 /tmp/pg.log; exit 1; }
psql -X -q -v ON_ERROR_STOP=1 -U postgres -d owletly -c "CREATE TABLE public.orders (id serial PRIMARY KEY, note text); INSERT INTO public.orders (note) SELECT '"'"'order '"'"' || g FROM generate_series(1, 50) g; ALTER TABLE public.orders OWNER TO owletly_owner;" || exit 1
mkdir -p /files/gate /files/caddy/caddy/certificates
sqlite3 /files/gate/db.sqlite3 "CREATE TABLE totp_configurations (id int); INSERT INTO totp_configurations VALUES (1), (2);"
echo cert >/files/caddy/caddy/certificates/app.crt
echo "== backup"; $lib/backup.sh || { echo "BACKUP FAILED"; exit 1; }
echo "== snapshots"; $lib/entrypoint.sh snapshots
echo "== exporter"; psql -X -At -U owletly_monitor -d owletly -c "$EXPORTER_SQL" || exit 1
echo "== restore-test (PITR required)"; $lib/restore-test.sh || { echo "RESTORE TEST FAILED"; cat /backups/restore-test-last.txt; exit 1; }
echo "== result"; cat /backups/restore-test-last.txt; cat /backups/restore-test-last.prom
echo "== restore-files"; mkdir -p /restore/caddy /restore/gate; $lib/entrypoint.sh restore-files || exit 1
ls /restore/caddy/caddy/certificates/; echo "gate rows: $(sqlite3 /restore/gate/db.sqlite3 "SELECT count(*) FROM totp_configurations")"
echo "== standby (backups.md 7): the newest full as a standby in a second data directory, fed by the archive"
install -d -o postgres -g postgres -m 755 /tmp/standby-sock
OWLETLY_PITR_PG_PATH=/tmp/standby OWLETLY_PITR_LOCK_PATH=/tmp/standby-lock OWLETLY_PITR_SPOOL_PATH=/tmp/standby-spool $lib/entrypoint.sh standby-restore || { echo "STANDBY-RESTORE FAILED"; exit 1; }
[ -f /tmp/standby/standby.signal ] && echo "standby.signal present"
echo "recovery settings: $(grep -c "pgbackrest-archive-get.sh %f\|wal_retrieve_retry_interval = '"'"'60s'"'"'\|hot_standby = on" /tmp/standby/postgresql.auto.conf)"
# started as the postgres service starts on the standby server (its own port and socket here); the restore_command
# wrapper inherits the server process'"'"'s OWLETLY_PITR_*; the one-minute fetch retry is shortened for the test
OWLETLY_PITR_PG_PATH=/tmp/standby OWLETLY_PITR_LOCK_PATH=/tmp/standby-lock OWLETLY_PITR_SPOOL_PATH=/tmp/standby-spool \
  gosu postgres postgres -D /tmp/standby -p 5433 -k /tmp/standby-sock -c listen_addresses= -c wal_retrieve_retry_interval=2s >/tmp/standby.log 2>&1 &
sq() { psql -X -At -h /tmp/standby-sock -p 5433 -U postgres -d "$1" -c "$2" 2>/dev/null; }
for _ in $(seq 120); do [ "$(sq postgres "SELECT pg_is_in_recovery()")" = t ] && break; sleep 1; done
[ "$(sq postgres "SELECT pg_is_in_recovery()")" = t ] || { echo "the standby did not reach a consistent state"; tail -n 30 /tmp/standby.log; exit 1; }
echo "standby in recovery: yes"
if sq owletly "INSERT INTO public.orders (note) VALUES ('"'"'x'"'"')" >/dev/null; then echo "A STANDBY ACCEPTED A WRITE"; fi
# the primary writes and switches a segment, the archiver pushes it, the standby fetches and replays it: 0 behind
psql -X -q -v ON_ERROR_STOP=1 -U postgres -d owletly -c "INSERT INTO public.orders (note) SELECT '"'"'standby '"'"' || g FROM generate_series(1, 25) g" || exit 1
switched="$(psql -X -At -U postgres -d postgres -c "SELECT pg_walfile_name(pg_switch_wal())")"
for _ in $(seq 60); do last="$(psql -X -At -U postgres -d postgres -c "SELECT coalesce(last_archived_wal, '"'"''"'"') FROM pg_stat_archiver")"; [[ -n "$last" && ! "$last" < "$switched" ]] && break; sleep 1; done
for _ in $(seq 90); do [ "$(sq owletly "SELECT count(*) FROM public.orders")" = 75 ] && break; sleep 1; done
echo "orders on the standby: $(sq owletly "SELECT count(*) FROM public.orders")"
( . $lib/pitr.sh; pitr_env
  read -r _ _ _ archive_max <<<"$(pitr_info)"
  IFS="|" read -r rec lag lsn tli <<<"$(sq postgres "$(standby_state_query)")"
  seg="$(wal_segment_name "$tli" "$lsn")"; behind=$(( $(wal_segment_number "$archive_max") - $(wal_segment_number "$seg") )); [ "$behind" -ge 0 ] || behind=0
  echo "standby state: recovery=$rec lag=$lag at=$seg archive_max=$archive_max behind=$behind" )
# the promotion as standby.sh promote does it: out of recovery, writable, a new timeline
gosu postgres pg_ctl promote -D /tmp/standby -w -t 60 >/dev/null || { echo "PROMOTE FAILED"; tail -n 20 /tmp/standby.log; exit 1; }
for _ in $(seq 30); do [ "$(sq postgres "SELECT pg_is_in_recovery()")" = f ] && break; sleep 1; done
sq owletly "INSERT INTO public.orders (note) VALUES ('"'"'after promote'"'"') RETURNING note"
# promotion writes an end-of-recovery record, not a checkpoint: the control file names the new timeline after the first one
sq postgres "CHECKPOINT" >/dev/null
echo "promoted standby: recovery=$(sq postgres "SELECT pg_is_in_recovery()") timeline=$(sq postgres "SELECT timeline_id FROM pg_control_checkpoint()")"
gosu postgres pg_ctl -D /tmp/standby -m fast -w stop >/dev/null
echo "== restore-to (the production database to a second, backups.md 6.2)"
psql -X -q -v ON_ERROR_STOP=1 -U postgres -d owletly -c "INSERT INTO public.orders (note) SELECT '"'"'late '"'"' || g FROM generate_series(1, 50) g" || exit 1
sleep 1; target="$(psql -X -At -U postgres -d postgres -c "SELECT clock_timestamp()")"; sleep 1
psql -X -q -v ON_ERROR_STOP=1 -U postgres -d owletly -c "INSERT INTO public.orders (note) SELECT '"'"'lost '"'"' || g FROM generate_series(1, 100) g" || exit 1
switched="$(psql -X -At -U postgres -d postgres -c "SELECT pg_walfile_name(pg_switch_wal())")"
for _ in $(seq 60); do last="$(psql -X -At -U postgres -d postgres -c "SELECT coalesce(last_archived_wal, '"'"''"'"') FROM pg_stat_archiver")"; [[ -n "$last" && ! "$last" < "$switched" ]] && break; sleep 1; done
[[ -n "$last" && ! "$last" < "$switched" ]] || { echo "WAL $switched never archived (last $last)"; exit 1; }
if $lib/entrypoint.sh restore-to "$target" >/dev/null 2>&1; then echo "RESTORE-TO RAN ON A RUNNING DATABASE"; exit 1; fi
gosu postgres pg_ctl -D /var/lib/postgresql/data -m fast -w stop >/dev/null
$lib/entrypoint.sh restore-to "$target" || { echo "RESTORE-TO FAILED"; exit 1; }
grep -c "restore_command" /var/lib/postgresql/data/postgresql.auto.conf
docker-entrypoint.sh postgres -c archive_mode=on -c "archive_command=$lib/pgbackrest-archive-push.sh %p" -c "listen_addresses=" >/tmp/pg2.log 2>&1 &
for _ in $(seq 120); do [ "$(psql -X -At -U postgres -d postgres -c "SELECT pg_is_in_recovery()" 2>/dev/null)" = f ] && break; sleep 1; done
echo "orders after restore-to: $(psql -X -At -U postgres -d owletly -c "SELECT count(*) FROM public.orders")"
echo "timeline after restore-to: $(psql -X -At -U postgres -d postgres -c "SELECT timeline_id FROM pg_control_checkpoint()")"
echo "== restore-test with PITR off (auto skips)"; OWLETLY_PITR=off OWLETLY_RESTORE_PITR=auto $lib/restore-test.sh >/dev/null 2>&1 && grep "PITR:" /backups/restore-test-last.txt
echo "== restore-test with PITR off (required fails)"; if OWLETLY_PITR=off OWLETLY_RESTORE_PITR=required $lib/restore-test.sh >/dev/null 2>&1; then echo "REQUIRED PASSED WITHOUT PITR"; else echo "required: failed as it should"; grep "PITR is required" /backups/restore-test-last.txt; fi
gosu postgres pg_ctl -D /var/lib/postgresql/data -m fast stop >/dev/null 2>&1 || true
' 2>&1)" || { echo "$out" | tail -n 60; return 1; }
  want_all "$out" 'PITR full yes' 'point-in-time archive (posix /pitr)' 'full backup:' \
    'ok   PITR: the marker before the target is there, nothing after it' "ok   PITR: the owletly database holds the dump's" 'PITR: restored to' 'restore test passed' \
    'owletly_pitr_restore_test_last_success_timestamp_seconds' \
    "Caddy's certificates and ACME account restored" "the gate's devices database restored" 'app.crt' 'gate rows: 2' \
    'standby.signal present' 'recovery settings: 3' 'standby in recovery: yes' 'orders on the standby: 75' 'standby state: recovery=t' 'behind=0' \
    'after promote' 'promoted standby: recovery=f timeline=2' \
    'restored to ' 'orders after restore-to: 125' 'timeline after restore-to: 2' \
    'PITR: skipped (OWLETLY_PITR=off' 'required: failed as it should' 'FAIL PITR is required' || { echo "$out" | tail -n 80; return 1; }
  if grep -q 'RESTORE-TO RAN ON A RUNNING DATABASE' <<<"$out"; then echo "restore-to did not refuse a running database"; return 1; fi
  if grep -q 'A STANDBY ACCEPTED A WRITE' <<<"$out"; then echo "the standby was not read-only"; return 1; fi
  grep -qE '^restore test .*: PASSED in [0-9]+s$' <<<"$out" || { grep 'restore test' <<<"$out"; return 1; }
  # the exporter row (pending|archived age|failed age|archived|failed): nothing waiting, segments archived, and the last
  # outcome a success — the segments switched before backup.sh created the stanza were failures, as in production in
  # the minute between `up -d` and the first backup, so failed_count may be above 0 while last_failed is older
  local row; row="$(sed -n '/^== exporter/{n;p}' <<<"$out")"
  [[ "$row" =~ ^0\|([0-9]+)\|(-?[0-9]+)\|[1-9][0-9]*\|[0-9]+$ ]] || { echo "unexpected archiver row: $row"; return 1; }
  [ "${BASH_REMATCH[2]}" = -1 ] || [ "${BASH_REMATCH[2]}" -gt "${BASH_REMATCH[1]}" ] || { echo "the last archive outcome was a failure: $row"; return 1; }
  # a REQUIRED restore test that could not run the PITR part is a failure, never a pass
  if grep -q 'REQUIRED PASSED WITHOUT PITR' <<<"$out"; then echo "OWLETLY_RESTORE_PITR=required passed without the archive"; return 1; fi
}
# the primary's watcher reads the standby's report (a restic snapshot tagged with its state) from the off-site repository
# and pushes it as metrics; the newest report wins; the hourly forget keeps the newest 8 of one host
test_standby_watch_reads_reports() {
  local img out; img="$(backup_image)" || return 1
  out="$(docker run --rm --network none -e RESTIC_PASSWORD=restic-test -e OWLETLY_BACKUP_REMOTE_REPO=/repo -e OWLETLY_VERSION=v0.8.0 \
    -e OWLETLY_METRICS_URL=http://victoriametrics.invalid/import -e OWLETLY_STANDBY=on --entrypoint bash "$img" -c '
set -eu
mkdir -p /fake /report /repo /backups; printf "#!/bin/sh\ncat >>/tmp/metrics.txt\n" >/fake/curl; chmod +x /fake/curl; export PATH=/fake:$PATH
lib=/usr/local/lib/owletly-backup
restic -r /repo init -q; echo "{}" >/report/status.json
echo "== no report yet"; $lib/standby-watch.sh --once; [ ! -s /tmp/metrics.txt ] || { echo "metrics without a report"; exit 1; }
restic -r /repo backup -q --host owletly-standby-sb1 --tag standby --tag host=sb1 --tag recovery=yes --tag behind=1 --tag lag=42 --tag version=v0.8.0 --tag images=ok /report/status.json
echo "== first"; $lib/standby-watch.sh --once; cat /tmp/metrics.txt; echo "now $(date +%s)"
sleep 1
restic -r /repo backup -q --host owletly-standby-sb1 --tag standby --tag host=sb1 --tag recovery=no --tag behind=0 --tag lag=0 --tag version=v0.7.0 --tag images=bad /report/status.json
: >/tmp/metrics.txt; echo "== second"; $lib/standby-watch.sh --once; cat /tmp/metrics.txt
for i in 3 4 5 6 7 8 9 10 11; do restic -r /repo backup -q --host owletly-standby-sb1 --tag standby --tag host=sb1 --tag behind=$i /report/status.json; done
$lib/standby-watch.sh --once >/dev/null 2>&1
echo "== kept $(restic -r /repo snapshots --tag standby --json | jq length)"
' 2>&1)" || { echo "$out" | tail -n 40; return 1; }
  grep -q 'no standby report in the repository yet' <<<"$out" || { echo "$out"; return 1; }
  local first second now reported
  first="$(sed -n '/^== first/,/^== second/p' <<<"$out")"; second="$(sed -n '/^== second/,/^== kept/p' <<<"$out")"
  want_all "$first" 'owletly_standby_configured 1' 'owletly_standby_behind_segments 1' 'owletly_standby_replay_lag_seconds 42' \
    'owletly_standby_images_ready 1' 'owletly_standby_in_recovery 1' 'owletly_standby_version_matches 1' 'standby sb1: reported' || return 1
  now="$(sed -n 's/^now //p' <<<"$first")"; reported="$(sed -n 's/^owletly_standby_reported_timestamp_seconds //p' <<<"$first")"
  [ -n "$reported" ] && [ $(( now - reported )) -ge 0 ] && [ $(( now - reported )) -lt 120 ] || { echo "reported time $reported vs now $now"; return 1; }
  want_all "$second" 'owletly_standby_behind_segments 0' 'owletly_standby_images_ready 0' 'owletly_standby_in_recovery 0' 'owletly_standby_version_matches 0' || return 1
  grep -q '^== kept 8$' <<<"$out" || { echo "forget did not keep 8:"; grep '== kept' <<<"$out"; return 1; }
}

# ───────────────────────── E12: the escalation chain (on-call.md §4) ─────────────────────────
# a critical alert nobody acknowledged reaches the backup after 15 minutes and the founder sponsor after 30: sibling
# routes with `continue` and a group_wait each (a silence or a resolution before the wait ends stops the step); each
# step is rendered only with its own address, the delays are validated, and amtool's route test walks the chain
render_routes() { # env pairs... alert labels... → the receivers amtool's route test names for those labels
  local envs=() labels=()
  while [ $# -gt 0 ]; do case "$1" in -e) envs+=(-e "$2"); shift 2 ;; *) labels+=("$1"); shift ;; esac; done
  docker run --rm --network none --entrypoint /bin/sh -e OWLETLY_RENDER_ONLY=1 "${envs[@]}" \
    -v "$prod/monitoring/alertmanager/render.sh:/render.sh:ro" prom/alertmanager:v0.35.1 \
    -c "sh /render.sh >/dev/null 2>&1 && amtool config routes test --config.file=/tmp/alertmanager.yml ${labels[*]}"
}
test_alerts_render_escalation() {
  local out chain=(-e OWLETLY_ALERT_EMAIL_TO=oncall@example.com -e OWLETLY_ALERT_SMTP_SMARTHOST=mail.example.com:587
    -e OWLETLY_ALERT_TELEGRAM_BOT_TOKEN=123:abc -e OWLETLY_ALERT_TELEGRAM_CHAT_ID=-100
    -e OWLETLY_ALERT_BACKUP_EMAIL_TO=backup@example.com -e OWLETLY_ALERT_SPONSOR_EMAIL_TO=founder@example.com -e OWLETLY_ALERT_SPONSOR_TELEGRAM_CHAT_ID=-200)
  out="$(render "${chain[@]}" 2>&1)" || { echo "$out"; return 1; }
  want_all "$out" 'critical alerts escalate: backup after 15m (email), sponsor after 30m (telegram email)' \
    'receiver: backup' 'group_wait: 15m' 'receiver: sponsor' 'group_wait: 30m' 'to: "backup@example.com"' 'to: "founder@example.com"' 'chat_id: -200' || return 1
  # the on-duty critical route and the backup route carry `continue`; the sponsor's (the last) does not need it
  [ "$(grep -c 'continue: true' <<<"$out")" = 2 ] || { echo "continue on $(grep -c 'continue: true' <<<"$out") routes, want 2"; echo "$out"; return 1; }
  # the routes in order: on-duty, backup, sponsor for a critical alert; on-duty alone for a warning; nobody for the Watchdog
  [ "$(render_routes "${chain[@]}" severity=critical alertname=CoreAPIDown)" = "on-duty,backup,sponsor" ] || { echo "critical routes: $(render_routes "${chain[@]}" severity=critical alertname=CoreAPIDown)"; return 1; }
  [ "$(render_routes "${chain[@]}" severity=warning alertname=APISlow)" = "on-duty" ] || { echo "warning routes: $(render_routes "${chain[@]}" severity=warning alertname=APISlow)"; return 1; }
  [ "$(render_routes "${chain[@]}" severity=none alertname=Watchdog)" = "watchdog" ] || { echo "Watchdog routes: $(render_routes "${chain[@]}" severity=none alertname=Watchdog)"; return 1; }
  # the delays are settings (the game day shortens them on a rehearsal); a typo stops the container
  out="$(render "${chain[@]}" -e OWLETLY_ALERT_ESCALATE_BACKUP_AFTER=1m -e OWLETLY_ALERT_ESCALATE_SPONSOR_AFTER=90s 2>&1)" || { echo "$out"; return 1; }
  want_all "$out" 'group_wait: 1m' 'group_wait: 90s' 'backup after 1m' || return 1
  if render "${chain[@]}" -e OWLETLY_ALERT_ESCALATE_BACKUP_AFTER=15min >/dev/null 2>&1; then echo "accepted the delay 15min"; return 1; fi
  # a step needs its channel's transport: a Telegram chat without the bot, an email without the smarthost
  if render -e OWLETLY_ALERT_BACKUP_TELEGRAM_CHAT_ID=-300 >/dev/null 2>&1; then echo "accepted a backup chat id without the bot token"; return 1; fi
  if render -e OWLETLY_ALERT_SPONSOR_EMAIL_TO=founder@example.com >/dev/null 2>&1; then echo "accepted a sponsor email without a smarthost"; return 1; fi
  if render -e OWLETLY_ALERT_TELEGRAM_BOT_TOKEN=x -e OWLETLY_ALERT_TELEGRAM_CHAT_ID=-1 -e OWLETLY_ALERT_BACKUP_TELEGRAM_CHAT_ID=@founders >/dev/null 2>&1; then echo "accepted a non-numeric backup chat id"; return 1; fi
  # only the backup: the on-duty route continues, the backup route is the last (no continue), no sponsor receiver
  out="$(render -e OWLETLY_ALERT_EMAIL_TO=oncall@example.com -e OWLETLY_ALERT_SMTP_SMARTHOST=mail.example.com:587 -e OWLETLY_ALERT_BACKUP_EMAIL_TO=backup@example.com 2>&1)" || { echo "$out"; return 1; }
  if ! { [ "$(grep -c 'continue: true' <<<"$out")" = 1 ] && ! grep -q 'receiver: sponsor' <<<"$out"; }; then echo "$out"; return 1; fi
  # nothing configured: the plain routing of before, and a warning that nobody else is told
  out="$(render -e OWLETLY_ALERT_EMAIL_TO=oncall@example.com -e OWLETLY_ALERT_SMTP_SMARTHOST=mail.example.com:587 2>&1)" || { echo "$out"; return 1; }
  if ! { grep -q 'WARNING no escalation chain' <<<"$out" && ! grep -q 'continue: true' <<<"$out" && ! grep -q 'receiver: backup' <<<"$out"; }; then echo "$out"; return 1; fi
  # compose passes every variable of the chain to Alertmanager; the template documents them
  local v
  for v in OWLETLY_ALERT_BACKUP_EMAIL_TO OWLETLY_ALERT_BACKUP_TELEGRAM_CHAT_ID OWLETLY_ALERT_SPONSOR_EMAIL_TO OWLETLY_ALERT_SPONSOR_TELEGRAM_CHAT_ID OWLETLY_ALERT_ESCALATE_BACKUP_AFTER OWLETLY_ALERT_ESCALATE_SPONSOR_AFTER; do
    grep -q "^      $v: \${$v:-" "$prod/compose.yml" || { echo "compose does not pass $v to Alertmanager"; return 1; }
    grep -q "^# $v=" "$prod/.env.example" || { echo ".env.example does not document $v"; return 1; }
  done
}

# ───────────────────────── E12: the status page (deploy/prod/status, on-call.md §5) ─────────────────────────
# Caddy renders status.<domain> itself from one fixed VictoriaMetrics query (the public probes) and the on-duty notice:
# served here with the owletly-web binary and a fake VictoriaMetrics on the loopback (the only upstream), no network
test_status_page_renders() {
  local img d="$work/status" out; img="$(edge_image)" || return 1
  mkdir -p "$d"
  # the Caddyfile's block imports the body, the image ships the files, and the fixed query is the public probes
  grep -qx $'\timport /etc/caddy/status/site.caddy' "$prod/caddy/Caddyfile" || { echo "the Caddyfile has no status. block importing deploy/prod/status/site.caddy"; return 1; }
  if ! { grep -q 'COPY deploy/prod/status/site.caddy /etc/caddy/status/site.caddy' "$prod/web.Dockerfile" && grep -q '^!deploy/prod/status/' "$prod/web.Dockerfile.dockerignore"; }; then echo "web.Dockerfile does not ship the status page"; return 1; fi
  adapt_caddyfile "$img" >"$d/adapted.json" || return 1
  python3 - "$d/adapted.json" <<'PYS' || return 1
import json, sys
cfg = json.load(open(sys.argv[1]))
routes = [r for s in cfg["apps"]["http"]["servers"].values() for r in s["routes"]]
def handlers(x, acc):
    if isinstance(x, dict):
        if "handler" in x: acc.append(x)
        for v in x.values(): handlers(v, acc)
    elif isinstance(x, list):
        for v in x: handlers(v, acc)
    return acc
site = next(r for r in routes if any("status.owletly.com" in m.get("host", []) for m in r.get("match", [])))
hs = handlers(site, [])
rw = [h for h in hs if h["handler"] == "rewrite"]
assert any(h.get("uri") == '/vm/api/v1/query?query=probe_success%7Bjob%3D%22probe-public%22%7D' for h in rw), [h.get("uri") for h in rw]
ups = {u.get("dial") for h in hs if h["handler"] == "reverse_proxy" for u in h.get("upstreams", [])}
assert ups == {"victoriametrics:8428"}, ups
assert not any(h["handler"] == "reverse_proxy" and any(u.get("dial") == "gate:9091" for u in h.get("upstreams", [])) for h in hs), "status. is gated"
assert any(h["handler"] == "templates" for h in hs), "no templates handler"
# the probe route matches GET and HEAD only; the site has an error route answering 200 for /api/probes
def routes_in(x, acc):
    if isinstance(x, dict):
        if "match" in x and "handle" in x: acc.append(x)
        for v in x.values(): routes_in(v, acc)
    elif isinstance(x, list):
        for v in x: routes_in(v, acc)
    return acc
probe_routes = [r for r in routes_in(site, []) if any(m.get("path") == ["/api/probes"] for m in r["match"])]
proxied = [r for r in probe_routes if any(h["handler"] == "reverse_proxy" for h in handlers(r["handle"], []))]
assert proxied and all(any(set(m.get("method", [])) == {"GET", "HEAD"} for m in r["match"]) for r in proxied), [r["match"] for r in probe_routes]
err_routes = [r for s in cfg["apps"]["http"]["servers"].values() for r in s.get("errors", {}).get("routes", []) if any("status.owletly.com" in m.get("host", []) for m in r.get("match", []))]
err_handlers = handlers(err_routes, [])
assert any(h["handler"] == "static_response" and h.get("status_code") in (200, "200") and '"status":"error"' in h.get("body", "") for h in err_handlers), err_handlers
# the error document stands in for a failing upstream only (5xx): a rate-limited probe stays a 429 with Retry-After
def expr(m):
    e = m.get("expression", "")
    return e if isinstance(e, str) else e.get("expr", "")
err_matchers = [m for r in routes_in(err_routes, []) for m in r["match"] if m.get("path") == ["/api/probes"]]
assert err_matchers and all("{http.error.status_code} >= 500" in expr(m) for m in err_matchers), err_matchers
# rate limited per client like every public endpoint: the page and the direct probe each 120 a minute per address, the
# probes zone leaving out the loopback the page's own sub-request comes from; the limit runs before anything else
rl = [h for h in hs if h["handler"] == "rate_limit"]
assert len(rl) == 1, f"{len(rl)} rate_limit handlers on status."
zones = rl[0]["rate_limits"]
assert set(zones) == {"status_page", "status_probes"}, sorted(zones)
for name, paths in (("status_page", {"/", "/index.html"}), ("status_probes", {"/api/probes"})):
    z = zones[name]
    assert z["key"] == "{http.vars.client_ip}" and z["max_events"] == 120 and z["window"] == 60 * 10**9, f"{name}: {z}"
    assert len(z["match"]) == 1 and set(z["match"][0]["path"]) == paths, f"{name}: {z['match']}"
nots = zones["status_probes"]["match"][0].get("not", [])
assert any("127.0.0.1" in m.get("remote_ip", {}).get("ranges", []) for m in nots), f"the probes zone does not leave out the loopback: {zones['status_probes']['match']}"
assert "not" not in zones["status_page"]["match"][0], "the page zone leaves an address out"
first = handlers(site["handle"][0]["routes"][0], [])
assert any(h["handler"] == "rate_limit" for h in first), "rate_limit is not among the leading handlers of status."
PYS
  cat >"$d/Caddyfile" <<'CADDY'
{
	auto_https off
	admin off
	order rate_limit before basic_auth
}
http://status.owletly.test:8080 {
	import /etc/caddy/status/site.caddy
}
CADDY
  # the fake VictoriaMetrics, a second Caddy started only once the page was seen without it: answers any host (as
  # the real one does) and only the query path; tells which URI it received, and echoes a POST body so a form
  # `query=` that reached it would show in the answer
  cat >"$d/vm.Caddyfile" <<'CADDY'
{
	auto_https off
	admin off
}
http://:8428 {
	@post method POST
	respond @post "POSTED {http.request.uri} {http.request.body}" 200
	handle /vm/api/v1/query {
		header Content-Type application/json
		header X-Upstream-Uri {http.request.uri}
		respond `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"__name__":"probe_success","instance":"https://api.owletly.test/healthz","job":"probe-public","gated":"no"},"value":[1766000000,"1"]},{"metric":{"__name__":"probe_success","instance":"https://owletly.test/","job":"probe-public","gated":"no"},"value":[1766000000,"1"]},{"metric":{"__name__":"probe_success","instance":"https://pay.owletly.test/","job":"probe-public"},"value":[1766000000,"0"]},{"metric":{"__name__":"probe_success","instance":"https://app.owletly.test/","job":"probe-public","gated":"yes"},"value":[1766000000,"1"]}]}}` 200
	}
	respond 404
}
CADDY
  out="$(docker run --rm --network none --add-host victoriametrics:127.0.0.1 -v "$d/Caddyfile:/etc/caddy/Caddyfile:ro" -v "$d/vm.Caddyfile:/etc/caddy/vm.Caddyfile:ro" "${status_mount[@]}" \
    -v "$prod/status:/srv/owletly/status:ro" "$img" sh -c '
caddy run --config /etc/caddy/Caddyfile >/tmp/caddy.log 2>&1 &
for i in $(seq 100); do wget -q -S --spider http://127.0.0.1:8080/status.css --header "Host: status.owletly.test" 2>/dev/null && break; sleep 0.1; done
get() { wget -q -S -O - --header "Host: status.owletly.test" "http://127.0.0.1:8080$1" 2>&1; }
body() { wget -q -O - --header "Host: status.owletly.test" "http://127.0.0.1:8080$1" 2>/dev/null; }
echo "== down page"; get /
echo "== down api"; get /api/probes | head -n 1; body /api/probes; echo
n="$(wc -l </tmp/caddy.log)"
caddy run --config /etc/caddy/vm.Caddyfile >/tmp/vm.log 2>&1 &
for i in $(seq 100); do wget -q -O /dev/null http://127.0.0.1:8428/vm/api/v1/query 2>/dev/null && break; sleep 0.1; done
echo "== page"; get /
echo "== notice"; mkdir -p /data/status; printf "<h2>Checkout slow</h2><p>We are on it.</p>" >/data/status/notice.html; get / | sed -n "/<section class=\"notice\"/,/<\/section>/p"
echo "== cleared"; rm /data/status/notice.html; get / | grep -c "class=\"notice\"" || true
echo "== api"; get /api/probes | grep -E "Content-Type|Access-Control"; body /api/probes | head -c 120; echo
echo "== api query"; get "/api/probes?query=up" | grep -i "X-Upstream-Uri"
echo "== api head"; wget -q -S --spider --header "Host: status.owletly.test" http://127.0.0.1:8080/api/probes 2>&1 | head -n 1
echo "== api post"; curl -s -i -H "Host: status.owletly.test" --data "query=count({__name__!=\"\"})" http://127.0.0.1:8080/api/probes; echo
echo "== api put"; curl -s -i -X PUT -H "Host: status.owletly.test" --data "query=up" http://127.0.0.1:8080/api/probes | head -n 1
echo "== vm path"; get "/vm/api/v1/query?query=up" | head -n 1
echo "== css"; get /status.css | head -n 1
# the rate limits, each client a loopback source address of its own (curl --interface): 120 pages from one address
# render (the 120th with rows, not unknown), the 121st is a 429 with Retry-After; another address is untouched; 120
# direct probes from one address, then 429; the loopback (the page'"'"'s own sub-requests) is never limited on /api/probes
page() { curl -s --interface "$1" -H "Host: status.owletly.test" http://127.0.0.1:8080/ | grep -o "data-state=\"[a-z]*\"" | head -n 1; }
echo "== limit page"; for i in $(seq 119); do curl -s -o /dev/null --interface 127.0.0.4 -H "Host: status.owletly.test" http://127.0.0.1:8080/; done
page 127.0.0.4; curl -s -i --interface 127.0.0.4 -H "Host: status.owletly.test" http://127.0.0.1:8080/ | grep -iE "^HTTP|^Retry-After" | tr -d "\r"
echo "== other client"; page 127.0.0.3
echo "== limit probes"; for i in $(seq 120); do curl -s -o /dev/null --interface 127.0.0.2 -H "Host: status.owletly.test" http://127.0.0.1:8080/api/probes; done
curl -s -i --interface 127.0.0.2 -H "Host: status.owletly.test" http://127.0.0.1:8080/api/probes | grep -iE "^HTTP|^Retry-After|status" | tr -d "\r"
echo "== loopback probes"; for i in $(seq 121); do curl -s -o /dev/null -w "%{http_code}\n" -H "Host: status.owletly.test" http://127.0.0.1:8080/api/probes; done | sort -u
echo "== after"; page 127.0.0.5
echo "== log"; tail -n +$((n + 1)) /tmp/caddy.log | grep -ci error || true
' 2>&1)" || { echo "$out" | tail -n 30; return 1; }
  # VictoriaMetrics unreachable: the page still renders (200, unknown), the probe sub-request is an error document
  local down; down="$(sed -n '/^== down page/,/^== down api/p' <<<"$out")"
  want_all "$down" 'HTTP/1.1 200 OK' 'data-state="unknown"' 'Status unknown: monitoring is not reporting' 'No probe results' 'Cache-Control: no-store' || { echo "with VictoriaMetrics down: $down"; return 1; }
  if ! { grep -q 'HTTP/1.1 200' <<<"$(sed -n '/^== down api/{n;p}' <<<"$out")" && grep -q '"status":"error"' <<<"$(sed -n '/^== down api/,/^== page/p' <<<"$out")"; }; then
    echo "/api/probes with VictoriaMetrics down is not a 200 error document: $(sed -n '/^== down api/,/^== page/p' <<<"$out")"; return 1; fi
  local page; page="$(sed -n '/^== page/,/^== notice/p' <<<"$out")"
  want_all "$page" 'HTTP/1.1 200 OK' 'Cache-Control: no-store' "Content-Security-Policy: default-src 'none'; style-src 'self'" 'Strict-Transport-Security: max-age=31536000; includeSubDomains' \
    '<title>Owletly status</title>' 'data-state="down"' '1 of 4 public services down' \
    '<td>API<span class="host">api.owletly.test</span></td><td class="state ok">Operational</td>' \
    '<td>Website<span class="host">owletly.test</span></td><td class="state ok">Operational</td>' \
    '<td>Checkout (shopper pages)<span class="host">pay.owletly.test</span></td><td class="state down">Down</td>' \
    '<td>Merchant console<span class="host">app.owletly.test</span></td><td class="state ok">Operational</td>' \
    'content="60"' 'Owletly is a business name of Lumetrix' || return 1
  if grep -qE 'ETag|Last-Modified' <<<"$page"; then echo "a validator header on a dynamic page: $page"; return 1; fi
  if grep -q '<script' <<<"$page"; then echo "the status page carries script"; return 1; fi
  grep -q '<h2>Checkout slow</h2><p>We are on it.</p>' <<<"$(sed -n '/^== notice/,/^== cleared/p' <<<"$out")" || { echo "the notice was not rendered: $out"; return 1; }
  [ "$(sed -n '/^== cleared/{n;p}' <<<"$out")" = 0 ] || { echo "the notice stayed after it was cleared: $out"; return 1; }
  grep -q '"status":"success"' <<<"$(sed -n '/^== api/,/^== api query/p' <<<"$out")" || { echo "/api/probes did not proxy the fixed query: $out"; return 1; }
  # only the fixed query reaches VictoriaMetrics: a visitor's query string is replaced, a body never gets there
  # (GET and HEAD only; VictoriaMetrics would read `query` from a POST form before the URL)
  grep -qi 'X-Upstream-Uri: /vm/api/v1/query?query=probe_success%7Bjob%3D%22probe-public%22%7D$' <<<"$(sed -n '/^== api query/{n;p}' <<<"$out" | tr -d '\r')" \
    || { echo "a visitor's query string reached VictoriaMetrics: $(sed -n '/^== api query/{n;p}' <<<"$out")"; return 1; }
  grep -q 'HTTP/1.1 200' <<<"$(sed -n '/^== api head/{n;p}' <<<"$out")" || { echo "HEAD /api/probes: $(sed -n '/^== api head/{n;p}' <<<"$out")"; return 1; }
  local post; post="$(sed -n '/^== api post/,/^== api put/p' <<<"$out")"
  want_all "$post" 'HTTP/1.1 405' 'Allow: GET, HEAD' || { echo "POST /api/probes was not refused: $post"; return 1; }
  if grep -q 'POSTED' <<<"$post"; then echo "a POST body reached VictoriaMetrics through the status page: $post"; return 1; fi
  grep -q 'HTTP/1.1 405' <<<"$(sed -n '/^== api put/{n;p}' <<<"$out")" || { echo "PUT /api/probes was not refused: $out"; return 1; }
  grep -q 'HTTP/1.1 404' <<<"$(sed -n '/^== vm path/{n;p}' <<<"$out")" || { echo "another VictoriaMetrics path was reachable through status.: $out"; return 1; }
  grep -q 'HTTP/1.1 200' <<<"$(sed -n '/^== css/{n;p}' <<<"$out")" || { echo "the stylesheet is not served: $out"; return 1; }
  # the rate limits: the 120th page of one address still renders with rows, the 121st is a 429 with Retry-After,
  # another address and the page's own sub-requests are untouched (no page turns "unknown"), a direct probe flood is
  # a 429 too (not the 200 error document), the loopback never limited on the probes
  local lim; lim="$(sed -n '/^== limit page/,/^== other client/p' <<<"$out")"
  want_all "$lim" 'data-state="down"' 'HTTP/1.1 429' 'Retry-After:' || { echo "the page limit: $lim"; return 1; }
  [ "$(sed -n '/^== other client/{n;p}' <<<"$out")" = 'data-state="down"' ] || { echo "another client was limited or read unknown: $(sed -n '/^== other client/{n;p}' <<<"$out")"; return 1; }
  lim="$(sed -n '/^== limit probes/,/^== loopback probes/p' <<<"$out")"
  want_all "$lim" 'HTTP/1.1 429' 'Retry-After:' || { echo "the direct probe limit: $lim"; return 1; }
  if grep -q '"status":"error"' <<<"$lim"; then echo "a rate-limited probe got the 200 error document instead of a 429: $lim"; return 1; fi
  if ! { [ "$(sed -n '/^== loopback probes/,/^== after/p' <<<"$out" | grep -cE '^[0-9]{3}$')" = 1 ] && grep -qx 200 <<<"$(sed -n '/^== loopback probes/{n;p}' <<<"$out")"; }; then
    echo "the loopback (the page's sub-requests) was limited on /api/probes: $(sed -n '/^== loopback probes/,/^== after/p' <<<"$out")"; return 1; fi
  [ "$(sed -n '/^== after/{n;p}' <<<"$out")" = 'data-state="down"' ] || { echo "after the floods the page read: $(sed -n '/^== after/{n;p}' <<<"$out")"; return 1; }
  [ "$(sed -n '/^== log/{n;p}' <<<"$out")" = 0 ] || { echo "Caddy logged errors with VictoriaMetrics up: $out"; return 1; }
  # the notice helper escapes markup and goes through compose.sh exec caddy
  if ! { grep -q "sed 's/&/\\\\&amp;/g" "$prod/status/notice.sh" && grep -q 'exec -T caddy' "$prod/status/notice.sh"; }; then echo "notice.sh does not escape or does not write through Caddy"; return 1; fi
  # the probes' instances the page names are the public probes of scrape.yml (the same names, nothing internal)
  for h in api pay app ops auth; do grep -q "https://$h.%{OWLETLY_DOMAIN}/" "$prod/monitoring/victoriametrics/scrape.yml" || { echo "scrape.yml probes no $h."; return 1; }; done
  # smoke.sh loads it, dns.sh and doctor.sh know the name
  # (their public names come from one list, targets.sh, since the DNS target map: hosting-topology DEP-13)
  # shellcheck disable=SC2016 # the scripts' literal lines
  if ! { grep -q 'status page (public, rendered by Caddy from the probes)' "$prod/smoke.sh" && grep -q '^owletly_names=(.* STATUS .*)$' "$prod/targets.sh" \
    && grep -q '^\. "$here/targets.sh"$' "$prod/dns.sh" && grep -q '^\. "$here/targets.sh"$' "$prod/doctor.sh" && grep -q '^\. "$here/targets.sh"$' "$prod/smoke.sh"; }; then
    echo "smoke.sh, dns.sh or doctor.sh does not know status."; return 1; fi
}

# ───────────────────────── D7: no AI backend that may train on prompts (.env.brain) ─────────────────────────
# OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN stays unset (D-746, D-1685): never written in the brain's env template, the
# compose file or the server env template, nor in deploy/prod/.env.brain when this checkout has one (the server's), and
# doctor.sh fails a server whose .env.brain turns it on (graduation's brain.no_training_backends refuses it too).
test_env_brain_never_allows_training() {
  local d="$work/maytrain" out f assign='^[[:space:]#]*(export[[:space:]]+)?OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN[[:space:]]*='
  for f in "$repo/services/brain/.env.example" "$prod/.env.example"; do
    if grep -nE "$assign" "$f"; then echo "$f writes OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN (even commented): it stays unset"; return 1; fi
  done
  if grep -nE 'OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN[[:space:]]*:' "$prod/compose.yml" "$repo/deploy/ai/compose.ai.yml"; then
    echo "a compose file passes OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN to the brain"; return 1; fi
  if [ -f "$prod/.env.brain" ] && grep -nE '^[[:space:]]*(export[[:space:]]+)?OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN=' "$prod/.env.brain" | cut -d= -f1; then
    echo "deploy/prod/.env.brain sets OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN: delete the line"; return 1; fi
  # doctor.sh on the server: unset passes, a true value fails, false is a warning (the line goes), no file says nothing
  doctor_case "$d"
  out="$(doc "$d" settings)" || { echo "$out"; return 1; }
  if grep -q 'ALLOW_MAY_TRAIN' <<<"$out"; then echo "a server without .env.brain was told about it: $out"; return 1; fi
  printf 'OWLETLY_BRAIN_SELFHOSTED_BASE_URL=http://llm:8080/v1\n' >"$d/.env.brain"
  out="$(doc "$d" settings)" || { echo "$out"; return 1; }
  want_all "$out" 'ok    the brain allows no AI backend that trains on prompts' || return 1
  printf 'OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN="True"\n' >>"$d/.env.brain"
  if out="$(doc "$d" settings)"; then echo "a brain allowed to train passed: $out"; return 1; fi
  want_all "$out" 'FAIL  the brain may use AI backends that train on prompts (OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN=true in .env.brain)' \
    'delete that line from' 'D-1685' || return 1
  # compose's env_file strips an inline comment, so the brain gets true: a FAIL, not a warning about "true#..."
  sed -i 's/^OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN=.*/OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN=true  # pilot only/' "$d/.env.brain"
  if out="$(doc "$d" settings)"; then echo "a brain allowed to train (inline comment) passed: $out"; return 1; fi
  want_all "$out" 'FAIL  the brain may use AI backends that train on prompts (OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN=true in .env.brain)' || return 1
  sed -i 's/^OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN=.*/OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN=false # off/' "$d/.env.brain"
  out="$(doc "$d" settings)" || { echo "$out"; return 1; }
  want_all "$out" 'WARN  OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN is written in .env.brain (=false)' || return 1
  sed -i 's/^OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN=.*/OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN=false/' "$d/.env.brain"
  out="$(doc "$d" settings)" || { echo "$out"; return 1; }
  want_all "$out" 'WARN  OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN is written in .env.brain (=false)' 'stays unset' || return 1
}

# ───────────────────────── E14: third-party images pinned by digest (images.sh) ─────────────────────────
# A fake registry answers `images.sh` from a map file ("<repository>:<tag> sha256:<digest>" per line).
test_images_pinned_by_digest() {
  local d="$work/images" list where repository tag digest out
  mkdir -p "$d/bin" "$d/tree"
  cat >"$d/bin/resolve" <<'EOF'
#!/usr/bin/env bash
set -eu
awk -v r="$1:$2" '$1==r{print $2; exit}' "$FAKE_DIGESTS"
EOF
  chmod +x "$d/bin/resolve"
  # every reference of the real files: an exact version (never a bare major such as 7-alpine or 17) and a digest
  list="$("$prod/images.sh" list)" || return 1
  [ "$(wc -l <<<"$list")" -ge 15 ] || { echo "too few references:"; echo "$list"; return 1; }
  while read -r where repository tag digest; do
    [[ "$digest" =~ ^[0-9a-f]{64}$ ]] || { echo "$where: $repository:$tag is not pinned by digest"; return 1; }
    [[ "$tag" =~ [0-9]+\.[0-9]+ ]] || { echo "$where: $repository:$tag is not an exact version"; return 1; }
    case "$repository" in */owletly-*|owletly-local/*) echo "$where: an owletly image listed as third-party"; return 1 ;; esac
  done <<<"$list"
  if ! { grep -q '^deploy/prod/compose.yml:' <<<"$list" && grep -q '^deploy/prod/mail/compose.yml:' <<<"$list" \
    && grep -q '^deploy/prod/rehearse.compose.yml:' <<<"$list" && grep -q '^deploy/prod/backup/Dockerfile:' <<<"$list" \
    && grep -q '^deploy/web/stack/compose.yml:[0-9]* node 24\.' <<<"$list" \
    && grep -q '^services/brain/Dockerfile:.* python ' <<<"$list" \
    && grep -q '^services/core/Dockerfile:[0-9]* golang 1.27.5-alpine ' <<<"$list" && grep -q '^services/core/Dockerfile:[0-9]* alpine ' <<<"$list" \
    && grep -q '^services/telephony-gateway/Dockerfile:[0-9]* golang ' <<<"$list" && grep -q '^services/telephony-gateway/asterisk/Dockerfile:[0-9]* alpine ' <<<"$list" \
    && grep -q '^deploy/ai/compose.ai.yml:[0-9]* ghcr.io/ggml-org/llama.cpp server-v' <<<"$list"; }; then echo "a file is missing from the list"; echo "$list"; return 1; fi
  # the llama.cpp server is pinned literally (beta D4): no variable lets an env file swap the image that answers shoppers
  if grep -nE '^[[:space:]]*image:.*\$\{[^}]*llama' "$repo/deploy/ai/compose.ai.yml"; then echo "the llama.cpp image goes through a variable"; return 1; fi
  # the registry serves exactly the pinned digests: check passes
  awk '{print $2":"$3" sha256:"$4}' <<<"$list" >"$d/map"
  out="$(OWLETLY_IMAGES_RESOLVER="$d/bin/resolve" FAKE_DIGESTS="$d/map" "$prod/images.sh" check 2>&1)" || { echo "$out"; return 1; }
  grep -q 'every digest matches its tag' <<<"$out" || { echo "$out"; return 1; }
  # a tag that moved is named with both digests, and the check fails; an image the registry cannot resolve fails too
  local moved; moved="$(printf 'b%.0s' $(seq 64))"
  sed -i "s|^redis:7.4.12-alpine sha256:.*|redis:7.4.12-alpine sha256:$moved|; /^grafana\/grafana:/d" "$d/map"
  if out="$(OWLETLY_IMAGES_RESOLVER="$d/bin/resolve" FAKE_DIGESTS="$d/map" "$prod/images.sh" check 2>&1)"; then echo "a moved tag passed:"; echo "$out"; return 1; fi
  grep -q "redis:7.4.12-alpine moved: pinned sha256:7f7d.*the registry now serves sha256:$moved" <<<"$out" || { echo "$out"; return 1; }
  grep -q 'grafana/grafana:13.3.2 could not be resolved' <<<"$out" || { echo "$out"; return 1; }
  # a tree with an unpinned image, a quoted pinned image with a comment, own images, a variable default and a Dockerfile:
  # list and check see only the third-party references; bump pins what it can, rewrites exactly the digest and leaves
  # a variable default (which an env file could un-pin) alone with a message
  cat >"$d/tree/compose.yml" <<'EOF'
services:
  redis:
    image: redis:7.4.12-alpine
  nats:
    image: "nats:2.15.4-alpine@sha256:1111111111111111111111111111111111111111111111111111111111111111" # the bus
  core:
    image: ${OWLETLY_IMAGE_PREFIX:?run gen-secrets.sh}/owletly-core:${OWLETLY_VERSION:?set OWLETLY_VERSION}
  mail:
    image: ghcr.io/docker-mailserver/docker-mailserver:${OWLETLY_MAIL_VERSION:-17.0.0}
  sms:
    image: owletly-local/owletly-sms-tunnel:1
  llm-fake:
    image: ${OWLETLY_BRAIN_IMAGE:-owletly-brain:latest}
EOF
  cat >"$d/tree/Dockerfile" <<'EOF'
ARG PYTHON_IMAGE=python:3.12.16-slim
ARG GO_VERSION=1.27.5
FROM ${PYTHON_IMAGE} AS build
FROM alpine:3.24.4@sha256:2222222222222222222222222222222222222222222222222222222222222222
EOF
  local files="$d/tree/compose.yml $d/tree/Dockerfile"
  list="$(OWLETLY_IMAGES_FILES="$files" "$prod/images.sh" list)" || return 1
  [ "$(wc -l <<<"$list")" = 5 ] || { echo "list of the tree:"; echo "$list"; return 1; }
  if ! { grep -q ' redis 7.4.12-alpine -$' <<<"$list" && grep -q ' nats 2.15.4-alpine 1111' <<<"$list" \
    && grep -q ' ghcr.io/docker-mailserver/docker-mailserver 17.0.0 -$' <<<"$list" && grep -q ' python 3.12.16-slim -$' <<<"$list" \
    && grep -q ' alpine 3.24.4 2222' <<<"$list"; }; then echo "$list"; return 1; fi
  if grep -q 'owletly' <<<"$list"; then echo "an owletly image in the list"; return 1; fi
  printf 'redis:7.4.12-alpine sha256:%s\nnats:2.15.4-alpine sha256:%s\nghcr.io/docker-mailserver/docker-mailserver:17.0.0 sha256:%s\npython:3.12.16-slim sha256:%s\nalpine:3.24.4 sha256:%s\n' \
    "$(printf 'a%.0s' $(seq 64))" "$(printf 'c%.0s' $(seq 64))" "$(printf 'd%.0s' $(seq 64))" "$(printf 'e%.0s' $(seq 64))" \
    "2222222222222222222222222222222222222222222222222222222222222222" >"$d/map2"
  if out="$(OWLETLY_IMAGES_FILES="$files" OWLETLY_IMAGES_RESOLVER="$d/bin/resolve" FAKE_DIGESTS="$d/map2" "$prod/images.sh" check 2>&1)"; then echo "unpinned images passed"; return 1; fi
  [ "$(grep -c 'is not pinned by digest' <<<"$out")" = 3 ] || { echo "$out"; return 1; }
  if ! { grep -q 'compose.yml:3: redis:7.4.12-alpine is not pinned' <<<"$out" && grep -q 'Dockerfile:1: python:3.12.16-slim is not pinned' <<<"$out"; }; then echo "$out"; return 1; fi
  out="$(OWLETLY_IMAGES_FILES="$files" OWLETLY_IMAGES_RESOLVER="$d/bin/resolve" FAKE_DIGESTS="$d/map2" "$prod/images.sh" bump 2>&1)" || { echo "$out"; return 1; }
  grep -q '3 reference(s) changed' <<<"$out" || { echo "$out"; return 1; }
  grep -q "docker-mailserver:17.0.0 is a variable's default: write the reference literally" <<<"$out" || { echo "$out"; return 1; }
  cat >"$d/want.yml" <<EOF
services:
  redis:
    image: redis:7.4.12-alpine@sha256:$(printf 'a%.0s' $(seq 64))
  nats:
    image: "nats:2.15.4-alpine@sha256:$(printf 'c%.0s' $(seq 64))" # the bus
  core:
    image: \${OWLETLY_IMAGE_PREFIX:?run gen-secrets.sh}/owletly-core:\${OWLETLY_VERSION:?set OWLETLY_VERSION}
  mail:
    image: ghcr.io/docker-mailserver/docker-mailserver:\${OWLETLY_MAIL_VERSION:-17.0.0}
  sms:
    image: owletly-local/owletly-sms-tunnel:1
  llm-fake:
    image: \${OWLETLY_BRAIN_IMAGE:-owletly-brain:latest}
EOF
  diff -u "$d/want.yml" "$d/tree/compose.yml" || return 1
  printf "ARG PYTHON_IMAGE=python:3.12.16-slim@sha256:%s\nARG GO_VERSION=1.27.5\nFROM \${PYTHON_IMAGE} AS build\nFROM alpine:3.24.4@sha256:2222222222222222222222222222222222222222222222222222222222222222\n" \
    "$(printf 'e%.0s' $(seq 64))" >"$d/want.Dockerfile"
  diff -u "$d/want.Dockerfile" "$d/tree/Dockerfile" || return 1
  # a second bump changes nothing; the check now fails on the variable default alone
  out="$(OWLETLY_IMAGES_FILES="$files" OWLETLY_IMAGES_RESOLVER="$d/bin/resolve" FAKE_DIGESTS="$d/map2" "$prod/images.sh" bump 2>/dev/null)" || return 1
  grep -q '0 reference(s) changed' <<<"$out" || { echo "$out"; return 1; }
  if out="$(OWLETLY_IMAGES_FILES="$files" OWLETLY_IMAGES_RESOLVER="$d/bin/resolve" FAKE_DIGESTS="$d/map2" "$prod/images.sh" check 2>&1)"; then echo "the variable default passed"; return 1; fi
  if ! { [ "$(grep -c 'is not pinned by digest' <<<"$out")" = 1 ] && grep -q 'docker-mailserver:17.0.0 is not pinned' <<<"$out"; }; then echo "$out"; return 1; fi
  # bump of one image only touches that image
  sed -i "s|^redis:7.4.12-alpine sha256:.*|redis:7.4.12-alpine sha256:$moved|; s|^nats:2.15.4-alpine sha256:.*|nats:2.15.4-alpine sha256:$moved|" "$d/map2"
  out="$(OWLETLY_IMAGES_FILES="$files" OWLETLY_IMAGES_RESOLVER="$d/bin/resolve" FAKE_DIGESTS="$d/map2" "$prod/images.sh" bump redis 2>/dev/null)" || return 1
  if ! { grep -q '1 reference(s) changed' <<<"$out" && grep -q "redis:7.4.12-alpine@sha256:$moved" "$d/tree/compose.yml" \
    && grep -q "nats:2.15.4-alpine@sha256:$(printf 'c%.0s' $(seq 64))" "$d/tree/compose.yml"; }; then echo "$out"; return 1; fi
  # the brain image installs from its hashed lock (the brain's own suite checks the lock's content)
  if ! { [ -f "$repo/services/brain/requirements.lock" ] && grep -q -- '--require-hashes --no-deps -r requirements.lock' "$repo/services/brain/Dockerfile"; }; then
    echo "the brain image does not install from a hashed lock"; return 1
  fi
}

# ───────────────────────── E10: the secrets at rest (secrets.sh, sops + age against fakes) ─────────────────────────
# A fake `sops` encodes values as ENC[…data:<base64>…] and lists the recipients of .sops.yaml as sops metadata (the
# shape of the real dotenv output); it decrypts only with an identity file whose public key is a recipient. A fake
# `age-keygen` writes an identity in age's format. Nothing real is encrypted here: the recipe, the refusals, the file
# modes and "never a value on a terminal" are what is tested.
write_secret_fakes() { # dir
  cat >"$1/age-keygen" <<'EOF'
#!/usr/bin/env bash
set -eu
[ "${1:-}" = -o ] || { echo "fake age-keygen: want -o FILE" >&2; exit 2; }
pub="age1$(head -c 4000 /dev/urandom | tr -dc '0-9a-z' | head -c 58)"
printf '# created: 2026-12-23T10:00:00+06:00\n# public key: %s\nAGE-SECRET-KEY-1%s\n' "$pub" "$(head -c 4000 /dev/urandom | tr -dc 'A-Z0-9' | head -c 58)" >"$2"
echo "Public key: $pub" >&2
EOF
  cat >"$1/sops" <<'EOF'
#!/usr/bin/env bash
# fake sops: --version | [--config Y] --encrypt … FILE | --decrypt … FILE | [--config Y] updatekeys --yes … FILE
set -eu
cfg=""; mode=""; file=""
while [ $# -gt 0 ]; do
  case "$1" in
    --version) echo "sops 3.13.3"; exit 0 ;;
    --config) cfg="$2"; shift 2 ;;
    --encrypt|-e) mode=encrypt; shift ;;
    --decrypt|-d) mode=decrypt; shift ;;
    updatekeys) mode=updatekeys; shift ;;
    --yes|-y) shift ;;
    --input-type|--output-type|--filename-override) shift 2 ;;
    *) file="$1"; shift ;;
  esac
done
recipients() { grep -Eo 'age1[0-9a-z]{58}' "$1" | sort -u; }
meta() { local i=0 r; while read -r r; do printf 'sops_age__list_%d__map_enc=-----BEGIN AGE ENCRYPTED FILE-----\\nfake\\n-----END AGE ENCRYPTED FILE-----\\n\n' "$i"; printf 'sops_age__list_%d__map_recipient=%s\n' "$i" "$r"; i=$((i+1)); done; printf 'sops_lastmodified=2026-12-23T04:00:00Z\nsops_mac=ENC[AES256_GCM,data:bWFj,iv:aXY=,tag:dGFn,type:str]\nsops_unencrypted_suffix=_unencrypted\nsops_version=3.13.3\n'; }
case "$mode" in
  encrypt)
    [ -n "$cfg" ] && [ -f "$cfg" ] || { echo "fake sops: no config" >&2; exit 1; }
    [ "$(recipients "$cfg" | wc -l)" -gt 0 ] || { echo "fake sops: no recipients" >&2; exit 1; }
    while IFS= read -r line || [ -n "$line" ]; do
      case "$line" in
        '') echo ;;
        '#'*) printf '#ENC[AES256_GCM,data:%s,type:comment]\n' "$(printf '%s' "${line#\#}" | base64 -w0)" ;;
        *) k="${line%%=*}"; v="${line#*=}"
           if [ -z "$v" ]; then echo "$k="; else printf '%s=ENC[AES256_GCM,data:%s,iv:aXY=,tag:dGFn,type:str]\n' "$k" "$(printf '%s' "$v" | base64 -w0)"; fi ;;
      esac
    done <"$file"
    recipients "$cfg" | meta ;;
  decrypt)
    [ -n "${SOPS_AGE_KEY_FILE:-}" ] && [ -f "$SOPS_AGE_KEY_FILE" ] || { echo "fake sops: no age key file" >&2; exit 1; }
    pub="$(grep -Eo 'age1[0-9a-z]{58}' "$SOPS_AGE_KEY_FILE" | head -n 1)"
    grep -q "^sops_age__list_[0-9]*__map_recipient=$pub$" "$file" || { echo "fake sops: no key could decrypt the data" >&2; exit 1; }
    while IFS= read -r line || [ -n "$line" ]; do
      case "$line" in
        sops_*) ;;
        '') echo ;;
        '#ENC['*) d="${line#*data:}"; d="${d%%,*}"; printf '#%s\n' "$(printf '%s' "$d" | base64 -d)" ;;
        *'=ENC['*) k="${line%%=*}"; d="${line#*data:}"; d="${d%%,*}"; printf '%s=%s\n' "$k" "$(printf '%s' "$d" | base64 -d)" ;;
        *) echo "$line" ;;
      esac
    done <"$file" ;;
  updatekeys)
    [ -n "$cfg" ] && [ -f "$cfg" ] || { echo "fake sops: no config" >&2; exit 1; }
    tmp="$(mktemp)"; grep -v '^sops_' "$file" >"$tmp" || true; recipients "$cfg" | meta >>"$tmp"; cat "$tmp" >"$file"; rm -f "$tmp" ;;
  *) echo "fake sops: unknown invocation" >&2; exit 2 ;;
esac
EOF
  chmod +x "$1/age-keygen" "$1/sops"
}
test_secrets_sops_age() {
  local d="$work/secrets" out f enc secrets pub1 pub2 pubs k v
  mkdir -p "$d/bin" "$d/repo" "$d/keys" "$d/prod"
  write_secret_fakes "$d/bin"
  sec() { PATH="$d/bin:$PATH" OWLETLY_SECRETS_TEST=1 "$prod/secrets/secrets.sh" "$@"; }
  # keygen: a 600 identity, the public key and the escrow note on stdout, never the secret key; never overwrites
  out="$(sec keygen c1 --out "$d/keys/c1.txt")" || { echo "$out"; return 1; }
  [ "$(stat -c %a "$d/keys/c1.txt")" = 600 ] || { echo "identity mode $(stat -c %a "$d/keys/c1.txt")"; return 1; }
  pub1="$(grep -Eo 'age1[0-9a-z]{58}' "$d/keys/c1.txt")"
  if ! { grep -q "public key .*: $pub1" <<<"$out" && grep -q 'Bitwarden' <<<"$out"; }; then echo "$out"; return 1; fi
  if grep -q 'AGE-SECRET-KEY' <<<"$out"; then echo "keygen printed the secret key"; return 1; fi
  if sec keygen c1 --out "$d/keys/c1.txt" >/dev/null 2>&1; then echo "keygen overwrote an identity"; return 1; fi
  if sec keygen 'C 1' --out "$d/keys/x.txt" >/dev/null 2>&1; then echo "keygen took a bad name"; return 1; fi
  sec keygen c2 --out "$d/keys/c2.txt" >/dev/null; pub2="$(grep -Eo 'age1[0-9a-z]{58}' "$d/keys/c2.txt")"
  OWLETLY_AGE_KEY_FILE="$d/keys/core-sg1.txt" sec keygen core-sg1 >/dev/null; pubs="$(grep -Eo 'age1[0-9a-z]{58}' "$d/keys/core-sg1.txt")"
  # recipe: .sops.yaml from recipients.txt; fewer than the two custodians, or a bad key, refused
  printf 'c1 %s\n' "$pub1" >"$d/repo/recipients.txt"
  if sec recipe --dir "$d/repo" >/dev/null 2>&1; then echo "one recipient accepted"; return 1; fi
  printf '# custodians, then servers\nc1 %s\nc2 %s\ncore-sg1 %s\n' "$pub1" "$pub2" "$pubs" >"$d/repo/recipients.txt"
  sec recipe --dir "$d/repo" >/dev/null || return 1
  for k in "$pub1" "$pub2" "$pubs"; do grep -q "$k" "$d/repo/.sops.yaml" || { echo "recipient missing from .sops.yaml"; return 1; }; done
  grep -q 'path_regex: \\.env\\.sops\$' "$d/repo/.sops.yaml" || { cat "$d/repo/.sops.yaml"; return 1; }
  mkdir -p "$d/badrepo"; printf 'c1 %s\nc2 not-a-key\n' "$pub1" >"$d/badrepo/recipients.txt"
  if sec recipe --dir "$d/badrepo" >/dev/null 2>&1 || [ -e "$d/badrepo/.sops.yaml" ]; then echo "a bad key reached .sops.yaml"; return 1; fi
  # encrypt: the server's env file (from gen-secrets.sh) → <server>.env.sops with every key and no readable value
  f="$d/prod/.env"; "$gen" --env-file "$f" --domain owletly.com >/dev/null
  chmod 644 "$f"
  if sec encrypt --env-file "$f" --dir "$d/repo" >/dev/null 2>&1; then echo "a world-readable env file was encrypted"; return 1; fi
  chmod 600 "$f"
  out="$(sec encrypt --env-file "$f" --dir "$d/repo" 2>&1)" || { echo "$out"; return 1; }
  enc="$d/repo/core-sg1.env.sops"
  [ -f "$enc" ] && [ "$(stat -c %a "$enc")" = 644 ] || { echo "no $enc (mode $(stat -c %a "$enc" 2>/dev/null))"; return 1; }
  secrets="$(grep -E '^(OWLETLY_JWT_SECRET|OWLETLY_PII_PEPPER|OWLETLY_LINK_SECRET|OWLETLY_VAULT_KEY|RESTIC_PASSWORD|OWLETLY_PG_SUPERUSER_PASSWORD)=' "$f" | cut -d= -f2-)"
  while IFS= read -r v; do
    if grep -qF -- "$v" "$enc"; then echo "a secret is readable in $enc"; return 1; fi
    if grep -qF -- "$v" <<<"$out"; then echo "encrypt printed a secret"; return 1; fi
  done <<<"$secrets"
  while IFS= read -r line; do
    case "$line" in ''|'#'*) continue ;; esac
    grep -q "^${line%%=*}=" "$enc" || { echo "${line%%=*} missing from $enc"; return 1; }
  done <"$f"
  [ "$(grep -c '^sops_age__list_[0-9]*__map_recipient=' "$enc")" = 3 ] || { grep sops_age "$enc"; return 1; }
  grep -q 'encrypted [0-9]* keys .* for 3 recipients' <<<"$out" || { echo "$out"; return 1; }
  # check: passes; a plaintext value, or recipients other than .sops.yaml's, fail; updatekeys re-wraps for the recipe
  sec check "$enc" --dir "$d/repo" >/dev/null || { sec check "$enc" --dir "$d/repo"; return 1; }
  cp "$enc" "$d/tampered.env.sops"; echo 'OWLETLY_JWT_SECRET=plain-text-value-here' >>"$d/tampered.env.sops"
  if out="$(sec check "$d/tampered.env.sops" --dir "$d/repo" 2>&1)"; then echo "a plaintext value passed check"; return 1; fi
  grep -q 'OWLETLY_JWT_SECRET holds a plaintext value' <<<"$out" || { echo "$out"; return 1; }
  if sec check "$f" --dir "$d/repo" >/dev/null 2>&1; then echo "the plaintext env file passed check"; return 1; fi
  printf 'c1 %s\nc2 %s\n' "$pub1" "$pub2" >"$d/repo/recipients.txt"; sec recipe --dir "$d/repo" >/dev/null # the server rebuilt: its key gone
  if out="$(sec check "$enc" --dir "$d/repo" 2>&1)"; then echo "stale recipients passed check"; return 1; fi
  grep -q 'recipients of .* differ from .*(secrets.sh updatekeys core-sg1.env.sops)' <<<"$out" || { echo "$out"; return 1; }
  SOPS_AGE_KEY_FILE="$d/keys/c1.txt" sec updatekeys "$enc" --dir "$d/repo" >/dev/null || return 1
  [ "$(grep -c '^sops_age__list_[0-9]*__map_recipient=' "$enc")" = 2 ] || return 1
  sec check "$enc" --dir "$d/repo" >/dev/null || { sec check "$enc" --dir "$d/repo"; return 1; }
  # decrypt: with a recipient's identity the env file comes back byte for byte, mode 600, and passes gen-secrets.sh
  # --check; a second run changes nothing; a changed file is replaced and kept as .env.previous; a stranger's identity
  # and a world-readable identity are refused and the existing file is left alone
  out="$(sec decrypt --in "$enc" --env-file "$d/prod/restored.env" --dir "$d/repo" --key-file "$d/keys/c1.txt" 2>&1)" || { echo "$out"; return 1; }
  cmp -s "$f" "$d/prod/restored.env" || { echo "the decrypted file differs"; diff "$f" "$d/prod/restored.env" | head -5; return 1; }
  [ "$(stat -c %a "$d/prod/restored.env")" = 600 ] || { echo "decrypted mode $(stat -c %a "$d/prod/restored.env")"; return 1; }
  while IFS= read -r v; do if grep -qF -- "$v" <<<"$out"; then echo "decrypt printed a secret"; return 1; fi; done <<<"$secrets"
  out="$(sec decrypt --in "$enc" --env-file "$d/prod/restored.env" --dir "$d/repo" --key-file "$d/keys/c1.txt" 2>&1)" || { echo "$out"; return 1; }
  grep -q 'already matches' <<<"$out" || { echo "$out"; return 1; }
  set_kv OWLETLY_LOG_LEVEL debug "$d/prod/restored.env"
  sec decrypt --in "$enc" --env-file "$d/prod/restored.env" --dir "$d/repo" --key-file "$d/keys/c1.txt" >/dev/null || return 1
  cmp -s "$f" "$d/prod/restored.env" && grep -q '^OWLETLY_LOG_LEVEL=debug' "$d/prod/restored.env.previous" && [ "$(stat -c %a "$d/prod/restored.env.previous")" = 600 ] || { echo "the previous file was not kept"; return 1; }
  sec keygen stranger --out "$d/keys/stranger.txt" >/dev/null
  if out="$(sec decrypt --in "$enc" --env-file "$d/prod/restored.env" --dir "$d/repo" --key-file "$d/keys/stranger.txt" 2>&1)"; then echo "a stranger decrypted"; return 1; fi
  if ! { grep -q 'could not decrypt' <<<"$out" && cmp -s "$f" "$d/prod/restored.env"; }; then echo "$out"; return 1; fi
  chmod 644 "$d/keys/c1.txt"
  if sec decrypt --in "$enc" --env-file "$d/prod/restored.env" --dir "$d/repo" --key-file "$d/keys/c1.txt" >/dev/null 2>&1; then echo "a world-readable identity was used"; return 1; fi
  chmod 600 "$d/keys/c1.txt"
  # a decrypted file that fails gen-secrets.sh --check is not installed
  cp "$f" "$d/prod/bad.env"; chmod 600 "$d/prod/bad.env"; set_kv OWLETLY_JWT_SECRET short "$d/prod/bad.env"
  OWLETLY_SECRETS_DIR="$d/repo" sec encrypt --env-file "$d/prod/bad.env" --dir "$d/repo" --out "$d/repo/bad.env.sops" >/dev/null
  if sec decrypt --in "$d/repo/bad.env.sops" --env-file "$d/prod/restored.env" --dir "$d/repo" --key-file "$d/keys/c1.txt" >/dev/null 2>&1; then echo "a failing file was installed"; return 1; fi
  cmp -s "$f" "$d/prod/restored.env" || { echo "the failing file replaced the env file"; return 1; }
  # rotate / retire: the rings owletly-core reads, new secret first; the file still passes gen-secrets.sh --check;
  # a second rotation waits for the retirement; nothing printed is a secret
  local jwt0 jwt1 pep0 pep1
  jwt0="$(get OWLETLY_JWT_SECRET "$f")"; pep0="$(get OWLETLY_PII_PEPPER "$f")"
  out="$(sec rotate jwt --env-file "$f" 2>&1)" || { echo "$out"; return 1; }
  jwt1="$(get OWLETLY_JWT_SECRET "$f")"
  [[ "$jwt1" =~ ^k2:[A-Za-z0-9+/=]{64},k1:${jwt0//+/\\+}$ ]] || { echo "jwt ring shape: ${jwt1//[A-Za-z0-9+\/=]/x}"; return 1; }
  if grep -qF -- "${jwt1%%,*}" <<<"$out" || grep -qF -- "$jwt0" <<<"$out"; then echo "rotate printed a secret"; return 1; fi
  grep -q 'after 12 h.*secrets.sh retire jwt' <<<"$out" || { echo "$out"; return 1; }
  "$gen" --env-file "$f" --check >/dev/null || { echo "gen-secrets --check refuses the JWT ring:"; "$gen" --env-file "$f" --check; return 1; }
  if sec rotate jwt --env-file "$f" >/dev/null 2>&1; then echo "a second rotation before the retirement"; return 1; fi
  sec retire jwt --env-file "$f" >/dev/null || return 1
  [ "$(get OWLETLY_JWT_SECRET "$f")" = "${jwt1%%,*}" ] || { echo "retire kept the wrong key"; return 1; }
  out="$(sec rotate jwt --env-file "$f" 2>&1)" && [[ "$(get OWLETLY_JWT_SECRET "$f")" =~ ^k3:[A-Za-z0-9+/=]{64},k2: ]] || { echo "the key id did not advance: $out"; return 1; }
  out="$(sec rotate pepper --env-file "$f" 2>&1)" || { echo "$out"; return 1; }
  pep1="$(get OWLETLY_PII_PEPPER "$f")"
  [[ "$pep1" =~ ^2:[A-Za-z0-9+/=]{64},1:${pep0//+/\\+}$ ]] || { echo "pepper ring shape: ${pep1//[A-Za-z0-9+\/=]/x}"; return 1; }
  grep -q 'crm.rewrap_pepper.*remaining 0.*secrets.sh retire pepper' <<<"$out" || { echo "$out"; return 1; }
  "$gen" --env-file "$f" --check >/dev/null || { echo "gen-secrets --check refuses the pepper ring"; return 1; }
  if sec retire jwt --env-file "$f" >/dev/null 2>&1 && sec retire jwt --env-file "$f" >/dev/null 2>&1; then echo "retire with one key did not refuse"; return 1; fi
  sec retire pepper --env-file "$f" >/dev/null && [ "$(get OWLETLY_PII_PEPPER "$f")" = "${pep1%%,*}" ] || { echo "retire pepper"; return 1; }
  if sec rotate nats --env-file "$f" >/dev/null 2>&1; then echo "rotate of an unknown ring"; return 1; fi
  chmod 644 "$f"
  if sec rotate pepper --env-file "$f" >/dev/null 2>&1; then echo "rotate on a world-readable file"; return 1; fi
}

# ───────────────────────── web.Dockerfile.dockerignore ─────────────────────────
# The web image's context is the repository root with everything ignored but an allow-list; a file one of the web apps
# imports from outside its own directory (brand/legal-entity.json from apps/site, found by the 2026-12-23 rehearsal
# build) must be on that list AND copied into the build stage by web.Dockerfile, or the image build fails on the server only.
test_web_dockerignore_covers_imports() {
  python3 - "$repo" "$prod/web.Dockerfile.dockerignore" "$prod/web.Dockerfile" <<'PYS' || return 1
import os, re, sys
repo, ignore, dockerfile = sys.argv[1], sys.argv[2], sys.argv[3]
allowed = [l[1:] for l in open(ignore).read().splitlines() if l.startswith("!")]
# the build stage's COPY sources (not --from=): what the npm build can see
copied = []
for line in open(dockerfile).read().splitlines():
    m = re.match(r"COPY\s+(?!--from)(.+)", line.strip())
    if m:
        copied += [p.rstrip("/") + ("/" if os.path.isdir(os.path.join(repo, p)) else "") for p in m.group(1).split()[:-1]]
def let_through(rel):
    return any(rel == a or (a.endswith("/") and rel.startswith(a)) for a in allowed) \
        and any(rel == c or (c.endswith("/") and rel.startswith(c)) for c in copied)
imp = re.compile(r"""(?:from|import)\s*\(?\s*['"](\.\.?/[^'"]+)['"]""")
missing = []
for ws in ["apps", "packages"]:
    for name in sorted(os.listdir(os.path.join(repo, ws))):
        root = os.path.join(repo, ws, name)
        for dirpath, dirs, files in os.walk(root):
            dirs[:] = [d for d in dirs if d not in ("node_modules", "dist", "coverage", ".vite")]
            for f in files:
                if not f.endswith((".ts", ".tsx", ".js", ".mjs")): continue
                path = os.path.join(dirpath, f)
                for m in imp.finditer(open(path, encoding="utf-8", errors="replace").read()):
                    target = os.path.normpath(os.path.join(dirpath, m.group(1)))
                    if target.startswith(root + os.sep): continue
                    rel = os.path.relpath(target, repo)
                    cands = [rel] + [rel[:-3] + e for e in (".ts", ".tsx") if rel.endswith(".js")] + [rel + e for e in (".ts", ".tsx", ".js", "/index.ts")]
                    if not any(os.path.exists(os.path.join(repo, c)) for c in cands): continue  # not this test's business
                    if not let_through(rel) and not any(let_through(c) for c in cands):
                        missing.append(f"{os.path.relpath(path, repo)} imports {rel}")
if missing:
    print("web.Dockerfile.dockerignore or web.Dockerfile's COPY lines keep out of the build stage:\n  " + "\n  ".join(sorted(set(missing))))
    sys.exit(1)
print("out-of-directory imports of the web apps are all in the context")
PYS
  # and the Dockerfile copies what the allow-list lets through (the 2026-12-23 build had the first without the second)
  grep -q '^COPY brand/legal-entity.json brand/$' "$prod/web.Dockerfile" || { echo "web.Dockerfile does not COPY brand/legal-entity.json"; return 1; }
  grep -q "import legalEntity from '../../../brand/legal-entity.json'" "$repo/apps/site/src/content.ts" || echo "note: apps/site no longer imports brand/legal-entity.json; the allow line may go"
}

# ───────────────────────── E9: the graduation rehearsal (rehearse.sh graduate) and E12: the game day ─────────────────────────
# rehearse.sh beside fakes (no stack, no docker): compose.sh answers the CLI, the backup, the restore test and amtool
# from a small state directory, curl answers the public names (the TEST tools 404 once the env file says live, the
# console ungated once the gate switch says off, the status page from the state, the mail catcher's searches), and
# gate/user.sh keeps its accounts in a file. gen-secrets.sh is the real one.
#   FAKE_SIM_OPEN=1          the simulator webhooks keep answering 401 in live mode   FAKE_GATE_STUCK=1  app. keeps redirecting
#   FAKE_SIM_CLOSED=1        the simulator webhooks answer 404 even with their routing header before graduation (the
#                            before-check must FAIL: such a probe would prove nothing afterwards)
#   FAKE_WORKSPACES_LEFT=1   alpha status lists a workspace after graduation       FAKE_GATE_FAIL=<key>  that live gate fails
#   FAKE_NO_ESCALATION=1     the backup and sponsor mails never come (the game day must fail)
#   FAKE_UP_FAIL=1           `up --wait` of the fresh data plane fails (graduate must abort with a FAILED record)
rehearse_case() { # dir
  local d="$1"
  rm -rf "$d"; mkdir -p "$d/prod/gate" "$d/prod/monitoring" "$d/prod/profiles" "$d/bin" "$d/state"
  cp "$prod/rehearse.sh" "$prod/gen-secrets.sh" "$d/prod/"; cp "$prod/monitoring/gameday.sh" "$d/prod/monitoring/"; cp "$prod/profiles/"*.env "$d/prod/profiles/"
  for v in pg_data nats_data sim_state gate_data caddy_data; do touch "$d/state/vol.owletly-rehearsal_$v"; done
  cat >"$d/prod/compose.sh" <<'FAKE'
#!/usr/bin/env bash
d="$(cd "$(dirname "$0")/.." && pwd)"; st="$d/state"
get() { grep -E "^$1=" "$OWLETLY_ENV_FILE" 2>/dev/null | tail -n 1 | cut -d= -f2-; }
echo "compose $*" >>"$d/calls.log"
live() { [ "$(get OWLETLY_INTEGRATIONS_MODE)" = live ]; }
# the alerts of the stopped services, as amtool prints them (active unless silenced; --silenced shows those too)
alerts() {
  local names=() n first=1 state
  [ -f "$st/stopped.brain" ] && names+=(InternalServiceDown)
  [ -f "$st/stopped.core-api" ] && names+=(CoreAPIDown InternalServiceDown PublicEndpointDown)
  printf '['
  for n in "${names[@]}"; do
    state=active; [ -f "$st/silenced.$n" ] && state=suppressed
    [ "$state" = suppressed ] && [ "$1" != silenced ] && continue
    [ $first = 1 ] || printf ','; first=0
    printf '{"labels":{"alertname":"%s"},"status":{"state":"%s"}}' "$n" "$state"
  done
  printf ']\n'
}
case "$*" in
  "exec -T caddy cat /data/caddy/pki/authorities/local/root.crt") echo "-----BEGIN CERTIFICATE-----fake" ;;
  "run --rm -T cli alpha status") echo "configuration: OWLETLY_ENV=prod, integrations simulator, OWLETLY_ALPHA=true"; echo "alpha workspaces to purge: 2" ;;
  "run --rm -T cli alpha graduate") echo "  BLOCKS  env.live_mode"; echo "alpha workspaces to purge: 2"; echo "REFUSED:"; echo "  - env.live_mode"; exit 1 ;;
  "run --rm -T cli alpha status --json")
    ws='[]'; [ -z "${FAKE_WORKSPACES_LEFT:-}" ] || ws='[{"slug":"left-over","name":"Left over"}]'
    gates=""
    for k in env.prod env.live_mode env.alpha_unset env.operator_mfa db.runtime_role identity.operators_two_step db.epoch platform.not_graduated payments.no_simulated_accounts brain.no_training_backends \
      pilot.policies_all_off_at_graduation pilot.redteam_actions_green pilot.owner_phone_verified_for_money_out shield.network_notice_recorded; do
      ok=true; live || ok=false; [ "$k" = "${FAKE_GATE_FAIL:-}" ] && ok=false
      gates="$gates{\"key\":\"$k\",\"ok\":$ok,\"blocking\":true,\"detail\":\"\"},"
    done
    gates="$gates{\"key\":\"billing.live_mode\",\"ok\":false,\"blocking\":true,\"detail\":\"after the sandbox run\"}"
    mode=simulator; live && mode=live
    printf '{"dry_run":true,"gates":[%s],"workspaces":%s,"epoch":{"mode":"%s"}}\n' "$gates" "$ws" "$mode" ;;
  "run --rm -T cli admin create --email grad-ops@owletly.test --name Graduation operator")
    echo "operator Graduation operator <grad-ops@owletly.test>: created (1 operator(s) now)"; echo "one-time password (shown once, pass it on privately): Otp-123456" ;;
  "run --rm -T backup backup") echo "backup done in 3s: 40 tables, dump 1000 bytes, off-site no, PITR full off" ;;
  "run --rm -T restore-test") echo "restore test 2026-12-23T00:00:00Z: PASSED in 9s" ;;
  "up -d --no-build --wait --wait-timeout 300") [ -z "${FAKE_UP_FAIL:-}" ] || { echo "container owletly-rehearsal-core-migrate-1 exited (1)"; exit 1; }; touch "$st/up" ;;
  "--profile tools --profile mail --profile sms down --remove-orphans") rm -f "$st/up" ;;
  stop\ *) touch "$st/stopped.${2}"; date +%s >"$st/stopped-at.${2}" ;;
  start\ *) rm -f "$st/stopped.${2}" "$st/silenced."*; touch "$st/resolved" ;;
  *"amtool"*"alert query -o json --silenced") alerts silenced ;;
  *"amtool"*"alert query -o json") alerts active ;;
  *"amtool"*"silence add"*) touch "$st/silenced.InternalServiceDown"; echo "a1b2c3d4-silence" ;;
  *"amtool"*"silence expire"*) rm -f "$st/silenced."* ;;
esac
exit 0
FAKE
  cat >"$d/bin/docker" <<'FAKE'
#!/bin/sh
d="$(cd "$(dirname "$0")/.." && pwd)"; st="$d/state"
echo "docker $*" >>"$d/calls.log"
case "$1 $2" in
  "volume rm") shift 2; for v in "$@"; do rm -f "$st/vol.$v"; done ;;
  "volume inspect") [ -f "$st/vol.$3" ] ;;
  *) exit 0 ;;
esac
FAKE
  cat >"$d/bin/curl" <<'FAKE'
#!/usr/bin/env bash
# the public names through Caddy, the mail catcher's API: answers from the env file's mode and the state directory
d="$(cd "$(dirname "$0")/.." && pwd)"; st="$d/state"
get() { grep -E "^$1=" "$OWLETLY_ENV_FILE" 2>/dev/null | tail -n 1 | cut -d= -f2-; }
out="" hdrs="" want_code="" url="" method=GET hdr=""
while [ $# -gt 0 ]; do
  case "$1" in
    -o) out="$2"; shift 2 ;; -D) hdrs="$2"; shift 2 ;; -w) want_code=1; shift 2 ;; -X) method="$2"; shift 2 ;;
    -d|--data) method=POST; shift 2 ;; # as curl: a body makes a POST
    -H) case "$2" in X-Owletly-*) hdr="$hdr${hdr:+ }$2" ;; esac; shift 2 ;; # the simulator hooks' routing headers
    --resolve|--cacert|-m) shift 2 ;;
    http*) url="$1"; shift ;; *) shift ;;
  esac
done
echo "curl $method $url${hdr:+ [$hdr]}" >>"$d/calls.log"
code=200 body="" loc=""
live() { [ "$(get OWLETLY_INTEGRATIONS_MODE)" = live ]; }
now_iso() { date -u +%FT%TZ; }
msg() { printf '{"ID":"m%s","Subject":"%s","Created":"%s"}' "$RANDOM" "$1" "$(now_iso)"; }
stopped_unsilenced() { # alertname… → 0 when one of them is firing and not silenced
  local n
  for n in "$@"; do
    case "$n" in InternalServiceDown) [ -f "$st/stopped.brain" ] || [ -f "$st/stopped.core-api" ] || continue ;; *) [ -f "$st/stopped.core-api" ] || continue ;; esac
    [ -f "$st/silenced.$n" ] || return 0
  done
  return 1
}
case "$url" in
  */healthz) body='{"status":"ok"}' ;;
  */public/v1/identity/auth/login) body='{"access_token":"tok"}' ;;
  */v1/identity/auth/change-password|*/v1/identity/mfa/totp/enable) body='{}' ;;
  */v1/identity/mfa/totp/setup) body='{"secret":"JBSWY3DPEHPK3PXP"}' ;;
  */public/v1/payments/sim/*) code=404; body='{"type":"x"}' ;; # an unknown token: 404 in BOTH epochs, as core answers
  */hooks/billing/simulator|*/hooks/connect/simulator)
    # as core: with the routing header (X-Owletly-Simulator / X-Owletly-Platform) simulator mode verifies the body's
    # signature (401) and live mode has no such hook (404); without it "not found" in both modes
    case "$hdr" in
      *X-Owletly-Simulator:*|*X-Owletly-Platform:*) if { live && [ -z "${FAKE_SIM_OPEN:-}" ]; } || [ -n "${FAKE_SIM_CLOSED:-}" ]; then code=404; else code=401; fi ;;
      *) code=404 ;;
    esac ;;
  https://app.*) if live && [ "$(get OWLETLY_GATE_CONSOLE)" = off ] && [ -z "${FAKE_GATE_STUCK:-}" ]; then body='<div id="root"></div>'; else code=302; loc="https://auth.$(get OWLETLY_DOMAIN)$(get OWLETLY_ORIGIN_PORT)/?rd=x"; fi ;;
  https://ops.*|https://mon.*) code=302; loc="https://auth.$(get OWLETLY_DOMAIN)$(get OWLETLY_ORIGIN_PORT)/?rd=x" ;;
  https://status.*) s=ok; [ -f "$st/stopped.core-api" ] && s=down; body="<title>Owletly status</title><p class=\"overall $s\" data-state=\"$s\">x</p>" ;;
  *api/v1/search?query=*)
    q="${url#*query=}"; msgs=()
    case "$q" in
      *alerts%40*)
        if [ -f "$st/stopped.brain" ]; then msgs+=("$(msg '[FIRING:1] InternalServiceDown (brain)')"); fi
        if [ -f "$st/stopped.core-api" ]; then msgs+=("$(msg '[FIRING:1] CoreAPIDown')"); fi
        if [ -f "$st/resolved" ]; then msgs+=("$(msg '[RESOLVED] CoreAPIDown')"); fi ;;
      *backup%40*|*sponsor%40*)
        who=backup; case "$q" in *sponsor*) who=sponsor ;; esac
        n=0; [ -f "$st/count.$who" ] && n="$(cat "$st/count.$who")"
        if stopped_unsilenced CoreAPIDown InternalServiceDown PublicEndpointDown && [ -z "${FAKE_NO_ESCALATION:-}" ]; then
          n=$((n + 1)); echo "$n" >"$st/count.$who"
          limit=2; [ $who = sponsor ] && limit=3
          [ "$n" -ge "$limit" ] && msgs+=("$(msg '[FIRING:1] CoreAPIDown')")
        fi ;;
    esac
    body="{\"messages\":[$(IFS=,; echo "${msgs[*]-}")]}" ;;
  *api/v1/message/*) body='{"Text":"x"}' ;;
esac
[ -z "$hdrs" ] || { printf 'HTTP/2 %s\r\n' "$code" >"$hdrs"; [ -z "$loc" ] || printf 'location: %s\r\n' "$loc" >>"$hdrs"; }
if [ -n "$out" ]; then printf '%s' "$body" >"$out"; else printf '%s' "$body"; fi
[ -z "$want_code" ] || printf '%s' "$code"
exit 0
FAKE
  cat >"$d/prod/gate/user.sh" <<'FAKE'
#!/usr/bin/env bash
d="$(cd "$(dirname "$0")/../.." && pwd)"; f="$d/state/gate-users"; touch "$f"
echo "gate/user.sh $*" >>"$d/calls.log"
case "$1" in
  add) echo "$2 $3 $4" >>"$f"; echo "added $2 ($3) to $4."; echo "one-time password (shown once, pass it privately): Gate-pw-$RANDOM" ;;
  remove) grep -v "^$2 " "$f" >"$f.tmp" || true; mv "$f.tmp" "$f" ;;
  list) awk '{print $1"  "$2"  "$3}' "$f" ;;
  reset) echo "new one-time password for $2 (shown once, pass it privately): Gate-pw-$RANDOM" ;;
  totp) echo "otpauth://totp/Owletly:$2?secret=JBSWY3DPEHPK3PXP&issuer=Owletly" ;;
esac
FAKE
  # shellcheck disable=SC2016 # the fake's own code
  printf '#!/bin/sh\nd="$(cd "$(dirname "$0")/.." && pwd)"\necho "smoke.sh gate=$OWLETLY_SMOKE_GATE_USER totp=${OWLETLY_SMOKE_GATE_TOTP_SECRET:+set}" >>"$d/calls.log"\n[ -z "${FAKE_SMOKE_FAIL:-}" ] || { echo "FAIL  console: boom"; exit 1; }\necho "smoke.sh: every check passed"\n' >"$d/prod/smoke.sh"
  chmod +x "$d/prod/compose.sh" "$d/prod/smoke.sh" "$d/prod/gate/user.sh" "$d/prod/rehearse.sh" "$d/prod/monitoring/gameday.sh" "$d/bin/"*
}
reh() { local d="$1"; shift; PATH="$d/bin:$PATH" OWLETLY_REHEARSAL_DIR="$d/rehearsal" "$d/prod/rehearse.sh" "$@"; }
test_rehearse_graduate() {
  local d="$work/reh" f="$work/reh/rehearsal/.env" out jwt n case h
  rehearse_case "$d"
  out="$(reh "$d" up 2>&1)" || { echo "up: $out"; return 1; }
  [ "$(get OWLETLY_INTEGRATIONS_MODE "$f")" = simulator ] && [ "$(get OWLETLY_ALERT_BACKUP_EMAIL_TO "$f")" = backup@owletly.test ] \
    && [ "$(get OWLETLY_ALERT_SPONSOR_EMAIL_TO "$f")" = sponsor@owletly.test ] || { echo "up did not write the simulator env file with the escalation mailboxes"; return 1; }
  printf 'rehearsal-admin admin@owletly.test admins\nrehearsal-tester tester@owletly.test testers\nrehearsal-shop mina@owletly.test testers\n' >"$d/state/gate-users"
  jwt="$(get OWLETLY_JWT_SECRET "$f")"
  out="$(reh "$d" graduate 2>&1)" || { echo "$out" | tail -n 40; return 1; }
  grep -q 'GRADUATION REHEARSAL PASSED' <<<"$out" || { echo "$out" | tail -n 20; return 1; }
  # the record: every assertion of checklist §10 steps 9-10 as an ok line
  local rec; rec="$(cat "$d/rehearsal/graduate.txt")"
  want_all "$rec" 'alpha graduate (dry run) refused on the live gates' \
    "ok    before graduation billing's simulator webhook is served (401 invalid signature, not 404)" "ok    before graduation connect's simulator webhook is served (401 invalid signature, not 404)" \
    'note  the TEST payment page answers 404 to an unknown token in the alpha, as it will in the live epoch: it is not an epoch assertion' \
    'gate accounts: admins only' 'the data plane is gone' 'secrets rotated' 'gen-secrets --check passes the live configuration' \
    'operator grad-ops created, own password, two-step login enrolled' 'live gate env.live_mode passes' 'live gate identity.operators_two_step passes' 'live gate db.epoch passes' \
    'live gate shield.network_notice_recorded passes' \
    'blocking gates that pass only after their own sandbox run (ADR-0021): billing.live_mode' 'database epoch: live' 'smoke.sh passed' \
    "ok    billing's simulator webhook answers 404 in the live epoch (401 before) (404)" "ok    connect's simulator webhook answers 404 in the live epoch (401 before) (404)" \
    'note  the TEST payment page answers 404 to an unknown token (the same as before graduation; the live epoch is proven by env.live_mode and the webhooks above)' \
    'no alpha workspace exists' 'app. is served ungated (200, the console)' 'ops still redirects to the gate' 'mon still redirects to the gate' \
    'status page is rendered' 'backup of the new epoch' 'restore test of the new epoch passed' 'GRADUATION REHEARSAL PASSED' || return 1
  if grep -q '^FAIL' <<<"$rec"; then echo "$rec"; return 1; fi
  # the TEST page's 404 is the same in both epochs (an unknown token): never an `ok` assertion of the live epoch
  if grep -q '^ok .*TEST payment page' <<<"$rec"; then echo "the TEST payment page's 404 is counted as an epoch assertion: $(grep 'TEST payment page' <<<"$rec")"; return 1; fi
  # the env file after step 7: live, no alpha acknowledgement, api + worker, the console gate off, new backup
  # repositories, every secret new, the old file kept
  for kv in OWLETLY_INTEGRATIONS_MODE=live OWLETLY_ALPHA= OWLETLY_CORE_API_ROLE=api OWLETLY_CORE_WORKER_REPLICAS=1 OWLETLY_GATE_CONSOLE=off "OWLETLY_BACKUP_DIR=$d/rehearsal/backups-live"; do
    [ "$(get "${kv%%=*}" "$f")" = "${kv#*=}" ] || { echo "$kv: got '$(get "${kv%%=*}" "$f")'"; return 1; }
  done
  [ "$(get OWLETLY_JWT_SECRET "$f")" != "$jwt" ] || { echo "the JWT secret was not rotated"; return 1; }
  ls "$d/rehearsal/".env.rotated-* >/dev/null 2>&1 || { echo "no .env.rotated-* kept"; return 1; }
  "$prod/gen-secrets.sh" --env-file "$f" --check >/dev/null 2>&1 || { "$prod/gen-secrets.sh" --env-file "$f" --check; return 1; }
  # the order of the steps, and what each one called
  local calls; calls="$(cat "$d/calls.log")"
  want_all "$calls" 'compose run --rm -T cli alpha status' 'compose run --rm -T cli alpha graduate' 'compose run --rm -T backup backup' \
    'gate/user.sh remove rehearsal-tester' 'gate/user.sh remove rehearsal-shop' 'compose --profile tools --profile mail --profile sms down --remove-orphans' \
    'docker volume rm owletly-rehearsal_pg_data owletly-rehearsal_nats_data owletly-rehearsal_sim_state owletly-rehearsal_gate_data' \
    'compose up -d --no-build --wait --wait-timeout 300' 'compose run --rm -T cli admin create --email grad-ops@owletly.test --name Graduation operator' \
    'curl POST http://127.0.0.1:18081/v1/identity/mfa/totp/enable' 'compose run --rm -T cli alpha status --json' 'gate/user.sh reset rehearsal-admin' 'gate/user.sh totp rehearsal-admin --force' \
    'smoke.sh gate=rehearsal-admin totp=set' 'curl GET https://status.owletly.test:18443/' 'compose run --rm -T restore-test' || return 1
  # both simulator webhooks probed with their routing header, before and after graduation (a bare probe is a 404 in
  # both epochs and would prove nothing)
  for h in 'billing/simulator [X-Owletly-Simulator: bkash]' 'connect/simulator [X-Owletly-Platform: shopify]'; do
    [ "$(grep -cF "curl POST https://pay.owletly.test:18443/hooks/$h" <<<"$calls")" = 2 ] || { echo "$h probed $(grep -cF "hooks/$h" <<<"$calls") times with its header, want 2 (before and after)"; return 1; }
  done
  if grep -E 'hooks/(billing|connect)/simulator$' <<<"$calls"; then echo "a simulator webhook was probed without its routing header"; return 1; fi
  n="$(grep -n 'cli alpha graduate' <<<"$calls" | cut -d: -f1 | head -n 1)"
  [ "$n" -lt "$(grep -n 'down --remove-orphans' <<<"$calls" | cut -d: -f1)" ] || { echo "the inventory did not come before the data plane was dropped"; return 1; }
  [ "$(grep -c 'compose run --rm -T backup backup' <<<"$calls")" = 2 ] || { echo "want the final alpha backup and the new epoch's: $(grep -c 'backup backup' <<<"$calls")"; return 1; }
  if ! { grep -q '^rehearsal-admin ' "$d/state/gate-users" && ! grep -q testers "$d/state/gate-users"; }; then echo "gate accounts after: $(cat "$d/state/gate-users")"; return 1; fi
  for v in pg_data nats_data sim_state gate_data; do [ ! -f "$d/state/vol.owletly-rehearsal_$v" ] || { echo "volume $v kept"; return 1; }; done
  [ -f "$d/state/vol.owletly-rehearsal_caddy_data" ] || { echo "caddy_data removed"; return 1; }
  # OWLETLY_REHEARSAL_BUILD_NETWORK=host adds a build-only override for the four images, absent otherwise
  [ ! -f "$d/rehearsal/build-network.compose.yml" ] || { echo "a build network override without the variable"; return 1; }
  OWLETLY_REHEARSAL_BUILD_NETWORK=host reh "$d" up >/dev/null 2>&1 || { echo "up with OWLETLY_REHEARSAL_BUILD_NETWORK failed"; return 1; }
  want_all "$(cat "$d/rehearsal/build-network.compose.yml")" 'caddy: { build: { network: host } }' 'core-api: { build: { network: host } }' 'brain: { build: { network: host } }' 'backup: { build: { network: host } }' || return 1
  [ "$(grep -c . "$d/rehearsal/build-network.compose.yml")" = 5 ] || { echo "the override touches more than the four builds: $(cat "$d/rehearsal/build-network.compose.yml")"; return 1; }
  # a second graduate on the live file refuses (one graduation per rehearsal) and leaves the record alone
  if reh "$d" graduate >/dev/null 2>&1; then echo "graduate ran twice"; return 1; fi
  [ "$(cat "$d/rehearsal/graduate.txt")" = "$rec" ] || { echo "the refused second graduate rewrote graduate.txt"; return 1; }
  # a step's command failing under set -e (here `up --wait` of the fresh data plane) still ends the record with the
  # step, the command and the FAILED line, exit 1
  rehearse_case "$d"; reh "$d" up >/dev/null 2>&1
  if out="$(FAKE_UP_FAIL=1 reh "$d" graduate 2>&1)"; then echo "graduate passed although up --wait failed"; return 1; fi
  rec="$(cat "$d/rehearsal/graduate.txt")"
  want_all "$rec" 'FAIL  aborted during "§10 step 9: deploy the fresh data plane' 'up -d --no-build --wait --wait-timeout 300` exited 1' 'GRADUATION REHEARSAL FAILED' || { echo "$rec" | tail -n 5; return 1; }
  [ "$(grep -c 'GRADUATION REHEARSAL' <<<"$rec")" = 1 ] || { echo "the abort wrote the verdict twice: $rec"; return 1; }
  # the assertions bite: a simulator webhook still served in live mode, one not served BEFORE graduation (the probe
  # would prove nothing: a hard FAIL, not a note), the console still gated, a workspace left, a live gate failing
  for case in FAKE_SIM_OPEN=1:"billing's simulator webhook answers 404 in the live epoch (401 before): answered 401, want 404" \
    FAKE_SIM_CLOSED=1:"before graduation billing's simulator webhook answered 404, want 401: the probe would prove nothing in the live epoch" FAKE_GATE_STUCK=1:"app. answered 302" \
    FAKE_WORKSPACES_LEFT=1:"1 alpha workspace(s) exist" FAKE_GATE_FAIL=identity.operators_two_step:"live gate identity.operators_two_step does not pass" FAKE_SMOKE_FAIL=1:"smoke.sh failed"; do
    rehearse_case "$d"; reh "$d" up >/dev/null 2>&1
    if out="$(env "${case%%:*}" PATH="$d/bin:$PATH" OWLETLY_REHEARSAL_DIR="$d/rehearsal" "$d/prod/rehearse.sh" graduate 2>&1)"; then echo "${case%%:*}: graduate passed"; return 1; fi
    if ! { grep -qF -- "${case#*:}" <<<"$out" && grep -q 'GRADUATION REHEARSAL FAILED' <<<"$out"; }; then echo "${case%%:*}: $(grep -E 'FAIL|REHEARSAL' <<<"$out")"; return 1; fi
  done
}
test_gameday() {
  local d="$work/gd" f="$work/gd/rehearsal/.env" out rec
  rehearse_case "$d"
  reh "$d" up >/dev/null 2>&1 || return 1
  # the delays this file held before the day (not the renderer's defaults) must be what comes back afterwards
  set_kv OWLETLY_ALERT_ESCALATE_BACKUP_AFTER 20m "$f"; set_kv OWLETLY_ALERT_ESCALATE_SPONSOR_AFTER 45m "$f"; chmod 600 "$f"
  out="$(OWLETLY_GAMEDAY_FAST=1 reh "$d" gameday 2>&1)" || { echo "$out" | tail -n 30; return 1; }
  rec="$(cat "$d/rehearsal/gameday.txt")"
  want_all "$rec" 'escalation delays for the day: backup 2m, sponsor 3m' 'brain stopped' 'InternalServiceDown active in Alertmanager' 'the person on duty was emailed (alerts@owletly.test)' \
    'acknowledged: silence a1b2c3d4-silence' 'the backup was NOT paged: acknowledged alerts escalate to nobody' 'brain back, the alert resolved' \
    'core-api stopped' 'first critical alert active' 'status.owletly.test shows the API down' 'the backup was emailed (backup@owletly.test), unacknowledged for 2m' \
    'the founder sponsor was emailed (sponsor@owletly.test), unacknowledged for 3m' 'core-api back, every critical alert resolved' 'status page: all systems operational' \
    'the resolved notice reached the person on duty' '## Game-day record' '| A brain down, acknowledged |' '| B core-api down, nobody answers |' 'GAME DAY PASSED' || return 1
  if grep -q '^FAIL' <<<"$rec"; then echo "$rec"; return 1; fi
  # Alertmanager was rendered with the day's delays and put back to the server defaults
  local calls; calls="$(cat "$d/calls.log")"
  want_all "$calls" 'compose up -d alertmanager' 'compose stop brain' 'silence add alertname=InternalServiceDown --author on-duty (game day)' 'silence expire a1b2c3d4-silence' \
    'compose start brain' 'compose stop core-api' 'compose start core-api' 'curl GET https://status.owletly.test:18443/' || return 1
  [ "$(get OWLETLY_ALERT_ESCALATE_BACKUP_AFTER "$f")" = 20m ] && [ "$(get OWLETLY_ALERT_ESCALATE_SPONSOR_AFTER "$f")" = 45m ] || { echo "the delays were not put back to what the file held (20m / 45m): $(get OWLETLY_ALERT_ESCALATE_BACKUP_AFTER "$f") $(get OWLETLY_ALERT_ESCALATE_SPONSOR_AFTER "$f")"; return 1; }
  [ "$(grep -c 'compose up -d alertmanager' <<<"$calls")" = 2 ] || { echo "Alertmanager rendered $(grep -c 'compose up -d alertmanager' <<<"$calls") times, want 2 (the day's delays, then the defaults)"; return 1; }
  # the chain not reaching the backup is a failed promise; the delays go back on a failure too (the renderer's
  # defaults when the file had none)
  rehearse_case "$d"; reh "$d" up >/dev/null 2>&1
  if out="$(FAKE_NO_ESCALATION=1 OWLETLY_GAMEDAY_FAST=1 reh "$d" gameday 2>&1)"; then echo "a chain that paged nobody passed"; return 1; fi
  if ! { grep -q 'FAIL  the backup (backup@owletly.test) was not emailed' <<<"$out" && grep -q 'GAME DAY FAILED' <<<"$out"; }; then echo "$out" | tail -n 10; return 1; fi
  [ "$(get OWLETLY_ALERT_ESCALATE_BACKUP_AFTER "$f")" = 15m ] && [ "$(get OWLETLY_ALERT_ESCALATE_SPONSOR_AFTER "$f")" = 30m ] || { echo "the delays were not restored after a failed day: $(get OWLETLY_ALERT_ESCALATE_BACKUP_AFTER "$f") $(get OWLETLY_ALERT_ESCALATE_SPONSOR_AFTER "$f")"; return 1; }
  # never on a server: a production domain in the env file is refused before anything is stopped
  set_kv OWLETLY_DOMAIN owletly.com "$f"; chmod 600 "$f"
  if OWLETLY_GAMEDAY_FAST=1 reh "$d" gameday >/dev/null 2>&1; then echo "the game day ran on a production domain"; return 1; fi
}

what="${1:-all}"
if [ "$what" = all ] || [ "$what" = scripts ]; then
  t "gen-secrets: creates a complete mode-600 file and never prints a value" test_gen_creates_valid_private_file
  t "gen-secrets: formats owletly-core and the services accept" test_gen_formats
  t "gen-secrets: idempotent, fills only what is missing" test_gen_is_idempotent_and_fills_missing
  t "gen-secrets --check: refuses dev, short, malformed, equal and unsafe values" test_gen_check_refuses_bad_values
  t "gen-secrets: OWLETLY_VOICE_ARI_PASSWORD is generated (64 hex), listed in .env.example §3 and checked against the Asterisk entrypoint's 16-128 of A-Z a-z 0-9 . _ ~ -" test_gen_voice_ari_password
  t "gen-secrets --check: the optional training-export pepper (beta D5) is its own secret; template and compose carry it" test_gen_check_training_export_pepper
  t "the Hugging Face read token (beta D5, own model) is fetch-model.sh's only: in the template, generated by nothing, in no container" test_huggingface_token_is_fetch_only
  t "gen-secrets --rotate: every secret new, every setting kept (the template's and the hand-added, a backslash value byte for byte), old file kept 600; --check refuses a stray line without printing it" test_gen_rotate_replaces_every_secret_keeps_settings
  t "gate/user.sh: add, refuse duplicates and a 4th admin, reset, disable, list without hashes, remove" test_gate_users_lifecycle
  t "secrets.sh (fake sops, age-keygen): keygen 600 and never the secret key; recipe needs both custodians; encrypt keeps every key and no readable value, refuses a world-readable file; check catches a plaintext value and stale recipients, updatekeys re-wraps; decrypt byte for byte to a 600 file passing gen-secrets --check, keeps .env.previous, refuses a stranger, a 644 identity and a failing file; rotate/retire write the JWT kid and pepper version rings" test_secrets_sops_age
  t "GitHub Actions: every action pinned by commit SHA" test_actions_pinned_by_sha
  t "D7: OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN stays unset — not in the brain's env template, the server template, a compose file or this checkout's .env.brain; doctor.sh fails a .env.brain that turns it on and warns on a written false" test_env_brain_never_allows_training
  t "images.sh: every third-party image (compose, the slots, the llama.cpp server written literally, the rehearsal, the backup, core, brain and voice gateway Dockerfiles) pinned to an exact tag and a digest; check against a fake registry passes, names a moved tag with both digests and an unresolvable one; bump pins, rewrites exactly the digest, leaves a variable default alone, one image on request" test_images_pinned_by_digest
  t "web.Dockerfile.dockerignore: every file the web apps import from outside their own directory is in the build context" test_web_dockerignore_covers_imports
  t "GitHub Actions: every workflow parses and passes actionlint" test_workflows_lint
  t "owletly-web: pricing page from the committed snapshot; the release checks it before building images" test_pricing_page_from_committed_snapshot
  t "web release artefacts (deploy/web/release.sh, fake docker): one reproducible archive per app with dist/, its host configs and configure.mjs, copied out of the owletly-web image (nothing rebuilt), SHA256SUMS; the NEW-15 guard holds; the release packs the image it pushed, by digest, read-only, then signs and attaches them (WEB-6, DEP-6)" test_web_release_artefacts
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
  t "dns.sh and doctor.sh follow OWLETLY_EDGE_<APP>: an app served elsewhere gets no A record here (table, zone, JSON; --check skips it) and no certificate check; the full edge is today's names" test_dns_and_doctor_follow_the_edge_switches
  t "smoke.sh (fake curl): an app hosted elsewhere is checked where OWLETLY_DNS_<NAME> points (an address, a CNAME; unknown: skip): its page, the API its runtime file names, the gate in front of a gated console and ops; ops-api. and the remote gate check; the API's preflight from the console's and a remote checkout's origin; each check bites (DEP-13, DEP-5, DEP-7)" test_smoke_follows_the_dns_targets
  t "dns.sh and doctor.sh follow OWLETLY_DNS_<NAME> (another server's A/AAAA, a CNAME, an ALIAS at the apex, external) and OWLETLY_CAA_ISSUERS: table, zone, JSON, --check (CNAME, flattened apex); doctor checks each certificate where its name points (DEP-13)" test_dns_and_doctor_follow_the_target_map
  t "gen-secrets --check: the split's settings — web per app, the gated console off the edge only with OWLETLY_GATE_REMOTE, ops-api. needs it too, ops off still warns without ops-api.; the DNS map, the CAA list and the web upstream; the template lists them (ADR-0034)" test_gen_check_split_settings
  t "web stack (deploy/web/stack/web.sh; fake docker, cosign, curl): remote and local layouts derive the apps, the gate and each app's API; the compose call (project, env file, layout; the shell never wins); Caddy reloads after up -d; deploy writes the version, pulls, verifies the signature (or stops), up --pull never, smoke; bad settings named; compose.sh web; deploy.sh brings it up (ADR-0034)" test_web_stack_script
  t "smoke.sh (fake curl): an app switched off the edge (OWLETLY_EDGE_<APP>=off: the API-only and admin edges) is skipped, never asked; an app on that does not answer still fails; the full edge checks every host (WEB-6, DEP-6)" test_smoke_skips_apps_off_the_edge
  t "setup.sh: installs end to end (fakes), never prints a secret, resumes after a failure, --from redoes" test_setup_installs_and_resumes
  t "setup.sh: refuses bad answers before changing anything" test_setup_refuses_bad_answers
  t "setup.sh watch, offsite, sms-phone (and --remove), profile: one command each, secrets never printed" test_setup_later_commands
  t "sms tunnel: register-webhooks keeps the gateway password off every command line" test_sms_tunnel_keeps_the_password_off_the_command_line
  t "staging.sh --dry-run: live mode, api + worker, own secret set, TEST credentials only, never the production names or host" test_staging_dry_run
  t "pitr.sh: WAL segment arithmetic, OWLETLY_PITR refuses a typo, pgBackRest options for a posix, B2 and R2 repository; archive-push is a no-op while off" test_pitr_helpers
  t "standby.sh init and refresh (fakes): pulls and verifies the release's images, restores a standby from the archive, reports through the off-site repository, follows the primary's release" test_standby_init_and_refresh
  t "standby.sh promote and drill (fakes): --confirm, the fencing note, the running refresh stopped (an active timer that cannot be stopped is refused), files restored, stack up, smoke, DNS with TTL 300; the drill promotes with archiving off, no worker, no alert channels and no escalation addresses, and returns to a standby with the env file as escrowed — also when it fails midway (the promoted copy torn down)" test_standby_promote_and_drill
  t "standby.sh install-timer: a systemd timer every 15 minutes" test_standby_install_timer
  t "rehearse.sh graduate (fakes): checklist §10 steps 3-10 in order — inventory, final backup, testers revoked, data plane dropped, secrets rotated, live + api/worker + gate off, operator with two-step, the live gates, the simulator webhooks 401 → 404 with their routing headers (a 404 before graduation is a FAIL; the TEST page's 404 is a note, never an assertion), no alpha workspace, smoke, backup and restore; each assertion bites; a failing step aborts with a FAILED record; a second run refuses and keeps the record" test_rehearse_graduate
  t "gameday.sh (fakes): an acknowledged critical alert pages nobody else; an unacknowledged one reaches the backup and the sponsor; the status page; the delays put back to what the file held, also after a failure; a missing escalation fails" test_gameday
  t "zap-baseline.sh (fake docker): one ZAP run per public host with its rules file and the rehearsal's names, the summary counts, a failed scan exits 1 (kb/runbooks/security-testing.md §2)" "$here/zap/zap-baseline.test.sh"
  t "load/run.sh (fake docker): the dev and rehearsal profiles, the probe /healthz (api. keeps /readyz private), accounts and secret only in a mode-600 env file, one k6 run per scenario on the host network, the process sampled, the summary table, exit 2 on a breach and 1 on a failed run (deploy.md §4.2)" "$prod/load/run.test.sh"
  t "load/lighthouse.sh (fake lighthouse): runs per URL, the median by performance score, the desktop preset on request, a failed URL marked and exit 1, bad arguments refused" "$prod/load/lighthouse.test.sh"
  if [ "${OWLETLY_TEST_CORE_CONFIG:-}" = 1 ]; then
    t "owletly-core's prod config validation accepts the generated secrets" test_core_accepts_generated_secrets
  fi
fi
if [ "$what" = all ] || [ "$what" = configs ]; then
  t "alerts: render without channels (amtool check-config)" test_alerts_render_without_channels
  t "alerts: Telegram and email, on-call window, quoting (amtool)" test_alerts_render_telegram_and_email
  t "alerts: refuse a non-numeric Telegram chat id" test_alerts_refuse_bad_chat_id
  t "alerts: email trusts a private CA only through OWLETLY_ALERT_SMTP_CA_FILE (amtool)" test_alerts_render_email_ca_file
  t "alerts: the escalation chain — critical → on duty, backup after 15m, sponsor after 30m (amtool routes test); delays validated; each step needs its address" test_alerts_render_escalation
  t "compose: config resolves; only Caddy publishes; runtime role; brain key toggle" test_compose_config
  t "compose: the public origins and CORS lists default to OWLETLY_DOMAIN's labels and the env file overrides each; the CORS lists follow OWLETLY_CONSOLE_URL; .env.example §1.1 lists them" test_compose_public_origins
  t "compose: behind a load balancer: trusted proxies, client-IP header, admin listener and drain default to today's behaviour; the scrape job, probe and heartbeat follow OWLETLY_ADMIN_ADDR; .env.example §1.2 lists them" test_compose_load_balancer_settings
  t "compose: the staging set resolves in live mode, api + worker, loopback only" test_staging_compose_config
  t "compose: the voice slot (beta A13) is its own project, hardened, publishes nothing, holds core's key, sends results only to core's API host; the e2e softphone stays private" test_voice_compose_config
  t "voice: Asterisk's entrypoint renders the trunk from the environment (escaped password, host:port), refuses multi-line values and a missing ARI password" test_voice_asterisk_entrypoint
  t "server profiles: small fits an 8 GB VPS with the vps-8gb model, large a 24 GB one; .env beats the profile" test_profiles_fit_their_servers
  t "Caddyfile: caddy fmt and adapt with the generated app bodies (the owletly-web binary)" test_caddyfile_valid
  t "Caddyfile: OWLETLY_GATE_CONSOLE on|off renders app. gated or not, ops. and mon. always; a typo stops the edge" test_caddyfile_console_gate
  t "Caddyfile: OWLETLY_EDGE_SITE, _CONSOLE, _OPS, _CHECKOUT make each app's site optional — the full edge by default, an API-only edge without any app body, an admin edge with gated ops; a typo stops the edge (WEB-6, DEP-6)" test_caddyfile_optional_apps
  t "compose: the web stack resolves in both layouts (remote publishes 80/443 from the edge only; local nothing, on the API stack's network as web-edge); stage and configure without network; the edge serves the apps volume read-only; configure's Node is the image build's; the API stack joins <project>-web only while an app is web (ADR-0034)" test_web_stack_compose_config
  t "Caddyfile: the split modes — web per app (files from web-edge:8080, API paths to core, the gate as before), ops-api. (gated, off by default), auth.'s remote gate check (off by default); the web stack's edge in both layouts (remote gates app. and ops. through auth., forwards ops' API; local plain http, no gate); typos stop both (ADR-0034, DEP-7)" test_caddyfile_web_modes
  t "web stack served for real: two compose projects on one host (web.sh up, the API edge in web mode, stub core and gate): configured files, header policy after reload, same-origin API paths, the console's gate, the remote gate check, ops-api., a release switched in one rename; the remote layout's edge asks the gate over the network and forwards ops' API (ADR-0034)" test_web_stack_serves_both_layouts
  t "Caddyfile: edge rate limits on sign-in, sign-up, recovery, verify and checkout submit, per client, on api., ops. and pay. only" test_caddyfile_edge_limits
  t "Caddyfile: the client address trusts no proxy by default, a CDN's ranges strictly from the right when set; core gets it in X-Real-IP and X-Forwarded-For (EDGE-1)" test_caddyfile_client_ip
  t "Caddyfile: api., auth., mon., mta-sts. and status. send HSTS" test_caddyfile_hsts
  t "status page: Caddy renders status.<domain> from the fixed public-probe query and the notice; never gated, never cached, no script; GET/HEAD only, no body or query reaches VictoriaMetrics, no other path; unknown (200) when it is down; rate limited per client (page and direct probes 120/min, 429 with Retry-After, the page's own sub-requests never)" test_status_page_renders
  t "gate: authelia validate-config" test_gate_config_valid
  t "VictoriaMetrics scrape, vmalert rules, blackbox modules" test_metrics_configs_valid
  t "monitoring: probe-public and Caddy's monitoring-network names follow OWLETLY_EDGE_<APP> (VictoriaMetrics lists the targets); the full edge is today's six with today's labels; .env cannot set the aliases; OWLETLY_PROBE_EXTERNAL_APPS=on probes the apps hosted elsewhere over the internet (DEP-8); web keeps its alias" test_probes_follow_the_edge_switches
  t "monitoring: mail, SMS and AI probes follow their settings; Watchdog silent and checked by the heartbeat" test_slot_probes_follow_settings
  t "backup.sh: one at a time (lock), a waiting run never touches the running one's files" test_backup_runs_one_at_a_time
  t "compose: PITR wiring — the database runs the owletly-backup image with archive_command, shares its socket and settings with the backup service; OWLETLY_PG_IMAGE_VERSION pins" test_compose_pitr_wiring
  t "alerts: the PITR and standby rules are gated on what is configured (archive failures never), measure first, and point at headings that exist" test_pitr_alert_rules
  t "PITR end to end (one container): archive, nightly full, restore-test restores to a second between markers, the exporter's query as owletly_monitor, restore-files, a standby replaying the archive and promoted" test_pitr_end_to_end
  t "standby-watch.sh: the standby's report in the off-site repository becomes metrics; the newest wins; forget keeps 8" test_standby_watch_reads_reports
  t "Fluent Bit: --dry-run" test_logship_config_valid
  t "Fluent Bit: ships this project's records with their service and JSON fields, drops others" test_logship_ships_only_this_project
  t "Grafana dashboards: JSON, unique uids, datasource" test_dashboards_valid
  t "k6 load scenarios: every script compiles in the k6 image without network; the seven scenarios exist" test_load_scenarios_compile
  t "shellcheck (style) on every script" test_shellcheck
  t "provision.sh --dry-run on a throwaway Ubuntu 24.04" test_provision_dry_run
  t "setup.sh --dry-run end to end on a throwaway Ubuntu 24.04 (relay mail)" test_setup_dry_run_on_ubuntu
fi
echo "deploy/prod/tests: $pass passed, $fail failed"
[ "$fail" = 0 ]
