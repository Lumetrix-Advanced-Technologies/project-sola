#!/usr/bin/env bash
# Writes deploy/prod/.env: every internal secret of the server and its per-server settings (kb/runbooks/deploy.md §1,
# accounts-and-secrets.md §3). Run it ON THE SERVER (never on a laptop), then copy each secret into the two-holder
# password manager (A-16). The file is git-ignored and mode 600; values are never printed.
#
#   deploy/prod/gen-secrets.sh                       create the file, or add only what is missing (idempotent)
#   deploy/prod/gen-secrets.sh --check               validate an existing file (formats, no dev values); exit 1 if not
#   deploy/prod/gen-secrets.sh --rotate              NEW values for every secret (graduation to live, ADR-0026 §1
#                                                    step 4); the old file is kept as .env.rotated-<time> (mode 600)
#   options: --env-file PATH   --domain owletly.com   --origin-port :18443 (rehearsal only)   --image-prefix ghcr.io/x
#
# Formats (what owletly-core's config.Validate and the services accept):
#   OWLETLY_JWT_SECRET, OWLETLY_PII_PEPPER, OWLETLY_LINK_SECRET   48 random bytes, base64 (64 characters), all different
#   OWLETLY_VAULT_KEY                                             "v1:" + base64 of 32 random bytes (platform/vault)
#   passwords that go inside URLs (database, Redis, NATS)         32 random bytes, hex (no escaping needed)
#   gate (Authelia) session, storage and reset secrets             48 random bytes, hex
#   RESTIC_PASSWORD                                               48 random bytes, hex: a ROOT key, also kept offline
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
env_file="$here/.env"
mode=fill
domain=""
origin_port=""
origin_port_set=0
image_prefix=""

while [ $# -gt 0 ]; do
  case "$1" in
    --env-file) env_file="$2"; shift 2 ;;
    --domain) domain="$2"; shift 2 ;;
    --origin-port) origin_port="$2"; origin_port_set=1; shift 2 ;;
    --image-prefix) image_prefix="$2"; shift 2 ;;
    --check) mode=check; shift ;;
    --rotate) mode=rotate; shift ;;
    -h|--help) sed -n '2,20p' "$0"; exit 0 ;;
    *) echo "gen-secrets.sh: unknown option $1" >&2; exit 2 ;;
  esac
done

command -v openssl >/dev/null || { echo "gen-secrets.sh: openssl is required" >&2; exit 2; }

b64() { openssl rand -base64 "$1" | tr -d '\n'; }
hex() { openssl rand -hex "$1"; }

# name → generator. Order is the order in the file.
SECRETS=(
  OWLETLY_JWT_SECRET OWLETLY_PII_PEPPER OWLETLY_LINK_SECRET OWLETLY_VAULT_KEY OWLETLY_BRAIN_API_KEY
  OWLETLY_PG_SUPERUSER_PASSWORD OWLETLY_DB_OWNER_PASSWORD OWLETLY_DB_APP_PASSWORD OWLETLY_DB_BACKUP_PASSWORD
  OWLETLY_DB_MONITOR_PASSWORD OWLETLY_REDIS_PASSWORD OWLETLY_NATS_PASSWORD
  OWLETLY_GATE_SESSION_SECRET OWLETLY_GATE_STORAGE_KEY OWLETLY_GATE_RESET_SECRET OWLETLY_GRAFANA_SECRET_KEY
  RESTIC_PASSWORD
)
generate() {
  case "$1" in
    OWLETLY_JWT_SECRET|OWLETLY_PII_PEPPER|OWLETLY_LINK_SECRET) b64 48 ;;
    OWLETLY_VAULT_KEY) printf 'v1:%s' "$(b64 32)" ;;
    OWLETLY_GATE_SESSION_SECRET|OWLETLY_GATE_STORAGE_KEY|OWLETLY_GATE_RESET_SECRET|RESTIC_PASSWORD) hex 48 ;;
    *) hex 32 ;;
  esac
}

# per-server settings: written once with these defaults, then edited by hand (deploy.md §1)
SETTINGS=(
  "OWLETLY_DOMAIN=owletly.com"
  "OWLETLY_ORIGIN_PORT="
  "OWLETLY_IMAGE_PREFIX=ghcr.io/lumetrix"
  "OWLETLY_RELEASE_REPOSITORY="
  "OWLETLY_VERIFY_SIGNATURES=on"
  "OWLETLY_IMAGES=registry"
  "OWLETLY_VERSION=dev"
  "OWLETLY_ALPHA=1"
  "OWLETLY_INTEGRATIONS_MODE=simulator"
  "OWLETLY_CORE_API_ROLE=all"
  "OWLETLY_CORE_WORKER_REPLICAS=0"
  "OWLETLY_WEB_META=off"
  "OWLETLY_SERVER_NAME=core-sg1"
  "OWLETLY_SERVER_PROFILE=small"
  "OWLETLY_NETWORK=owletly"
  "OWLETLY_AI_PROFILE="
  "OWLETLY_ACME_EMAIL="
  "OWLETLY_GATE_CONSOLE_POLICY=one_factor"
  "OWLETLY_BACKUP_DIR=/var/backups/owletly"
  "OWLETLY_BACKUP_REMOTE_REPO="
  "OWLETLY_BACKUP_S3_ACCESS_KEY_ID="
  "OWLETLY_BACKUP_S3_SECRET_ACCESS_KEY="
  "OWLETLY_ALERT_TELEGRAM_BOT_TOKEN="
  "OWLETLY_ALERT_TELEGRAM_CHAT_ID="
  "OWLETLY_ALERT_EMAIL_TO="
  "OWLETLY_ALERT_SMTP_SMARTHOST="
  "OWLETLY_HEARTBEAT_URL="
)

get() { # name file → value ("" when absent)
  local line
  line="$(grep -E "^$1=" "$2" 2>/dev/null | tail -n 1 || true)"
  printf '%s' "${line#*=}"
}
has() { grep -qE "^$1=" "$2" 2>/dev/null; }

check() { # file → prints problems, returns 1 if any
  local f="$1" bad=0 n v
  problem() { echo "  - $*"; bad=1; }
  [ -f "$f" ] || { echo "  - $f does not exist"; return 1; }
  local perm
  perm="$(stat -c %a "$f" 2>/dev/null || stat -f %Lp "$f")"
  [ "$perm" = 600 ] || problem "$f is mode $perm, want 600"
  for n in "${SECRETS[@]}"; do
    v="$(get "$n" "$f")"
    if [ -z "$v" ]; then problem "$n is missing"; continue; fi
    case "$v" in dev-only*|*insecure*|changeme*|CHANGE*) problem "$n holds a development or placeholder value";; esac
    case "$n" in
      OWLETLY_JWT_SECRET|OWLETLY_PII_PEPPER|OWLETLY_LINK_SECRET) [ "${#v}" -ge 32 ] || problem "$n is shorter than 32 characters" ;;
      OWLETLY_VAULT_KEY)
        local key="${v#*:}" bytes
        bytes="$(printf '%s' "$key" | openssl base64 -d -A 2>/dev/null | wc -c | tr -d ' ')"
        [ "$bytes" = 32 ] || problem "OWLETLY_VAULT_KEY must be [<kid>:]base64 of 32 bytes" ;;
      *) [[ "$v" =~ ^[0-9a-f]{40,}$ ]] || problem "$n must be lowercase hex, at least 40 characters (it goes inside URLs)" ;;
    esac
  done
  local j p l
  j="$(get OWLETLY_JWT_SECRET "$f")"; p="$(get OWLETLY_PII_PEPPER "$f")"; l="$(get OWLETLY_LINK_SECRET "$f")"
  if [ -n "$j" ] && { [ "$j" = "$p" ] || [ "$j" = "$l" ] || [ "$p" = "$l" ]; }; then
    problem "OWLETLY_JWT_SECRET, OWLETLY_PII_PEPPER and OWLETLY_LINK_SECRET must differ"
  fi
  local d
  d="$(get OWLETLY_DOMAIN "$f")"
  [[ "$d" =~ ^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$ ]] || problem "OWLETLY_DOMAIN '$d' is not a domain name"
  case "$d" in *localhost) problem "OWLETLY_DOMAIN must not be a localhost name (owletly-core refuses it in prod; use owletly.test for a rehearsal)";; esac
  v="$(get OWLETLY_ORIGIN_PORT "$f")"
  [[ -z "$v" || "$v" =~ ^:[0-9]{2,5}$ ]] || problem "OWLETLY_ORIGIN_PORT must be empty or like :18443"
  v="$(get OWLETLY_RELEASE_REPOSITORY "$f")"
  [[ -z "$v" || "$v" =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$ ]] || problem "OWLETLY_RELEASE_REPOSITORY must be <owner>/<repository> (or empty: the deploy workflow passes it)"
  v="$(get OWLETLY_VERIFY_SIGNATURES "$f")"
  case "${v:-on}" in on|off) ;; *) problem "OWLETLY_VERIFY_SIGNATURES must be on or off";; esac
  if [ "${v:-on}" = off ] && [ "$(get OWLETLY_INTEGRATIONS_MODE "$f")" = live ]; then
    problem "OWLETLY_VERIFY_SIGNATURES=off in live mode: only a disposable copy may run unsigned images"
  fi
  v="$(get OWLETLY_IMAGES "$f")"
  case "${v:-registry}" in
    registry) ;;
    local)
      [ "$(get OWLETLY_VERIFY_SIGNATURES "$f")" = off ] || problem "OWLETLY_IMAGES=local runs unsigned images: set OWLETLY_VERIFY_SIGNATURES=off to say so"
      [ "$(get OWLETLY_INTEGRATIONS_MODE "$f")" = live ] && problem "OWLETLY_IMAGES=local in live mode: a live server runs only the signed release images" ;;
    *) problem "OWLETLY_IMAGES must be registry or local" ;;
  esac
  v="$(get OWLETLY_INTEGRATIONS_MODE "$f")"
  case "$v" in simulator|live) ;; *) problem "OWLETLY_INTEGRATIONS_MODE must be simulator or live";; esac
  if [ "$v" = live ] && [ "$(get OWLETLY_ALPHA "$f")" = 1 ]; then problem "OWLETLY_ALPHA=1 with live mode: graduate first (ADR-0026)"; fi
  # the team's Android phone sends SMS in the alpha only (D-1126; a SIM is no lawful A2P route in Bangladesh, CF-10):
  # owletly-core refuses it in live mode too, this stops the deploy before anything changes
  if [ "$v" = live ] && [ -n "$(get OWLETLY_SMS_ANDROID_URL "$f")" ]; then
    problem "OWLETLY_SMS_ANDROID_URL is set in live mode: the Android phone route is alpha-only (deploy/prod/setup.sh sms-phone --remove)"
  fi
  local sp
  sp="$(get OWLETLY_SERVER_PROFILE "$f")"
  if [ -n "$sp" ] && { [[ ! "$sp" =~ ^[a-z0-9-]+$ ]] || [ ! -f "$here/profiles/$sp.env" ]; }; then
    problem "OWLETLY_SERVER_PROFILE '$sp' has no deploy/prod/profiles/$sp.env (small or large)"
  fi
  # owletly-core as one process (core-api role all, no core-worker) or split (api + worker); the simulators keep their
  # state in memory per process, so simulator mode needs the one process (rehearsal 2026-12-07)
  local role replicas
  role="$(get OWLETLY_CORE_API_ROLE "$f")"; replicas="$(get OWLETLY_CORE_WORKER_REPLICAS "$f")"
  case "${role:-api}/${replicas:-1}" in
    all/0) ;;
    api/1) [ "$v" = simulator ] && problem "simulator mode with a separate worker: the simulators' state would differ between the two processes; set OWLETLY_CORE_API_ROLE=all and OWLETLY_CORE_WORKER_REPLICAS=0" ;;
    *) problem "OWLETLY_CORE_API_ROLE / OWLETLY_CORE_WORKER_REPLICAS must be all / 0 (one process) or api / 1 (split)" ;;
  esac
  return "$bad"
}

write_new() { # file: a complete new file
  local f="$1" tmp n kv
  tmp="$(mktemp "$(dirname "$f")/.env.new.XXXXXX")"
  chmod 600 "$tmp"
  {
    echo "# Owletly server settings and secrets. Generated by deploy/prod/gen-secrets.sh on $(date -u +%FT%TZ)."
    echo "# NEVER commit or share this file. Copy each secret into the password manager (A-16, accounts-and-secrets.md)."
    echo "# The root keys (OWLETLY_VAULT_KEY, OWLETLY_PII_PEPPER, RESTIC_PASSWORD) also go to offline escrow: losing them"
    echo "# makes saved platform logins, the fraud network and every backup unrecoverable."
    echo
    echo "# --- per-server settings (edit) ---"
    for kv in "${SETTINGS[@]}"; do
      n="${kv%%=*}"
      case "$n" in
        OWLETLY_DOMAIN) echo "OWLETLY_DOMAIN=${domain:-${kv#*=}}" ;;
        OWLETLY_ORIGIN_PORT) echo "OWLETLY_ORIGIN_PORT=${origin_port}" ;;
        OWLETLY_IMAGE_PREFIX) echo "OWLETLY_IMAGE_PREFIX=${image_prefix:-${kv#*=}}" ;;
        *) echo "$kv" ;;
      esac
    done
    echo
    echo "# --- generated secrets (do not edit; --rotate replaces them all) ---"
    for n in "${SECRETS[@]}"; do echo "$n=$(generate "$n")"; done
  } >"$tmp"
  mv "$tmp" "$f"
}

case "$mode" in
  check)
    if out="$(check "$env_file")"; then echo "gen-secrets.sh: $env_file is valid"; exit 0; fi
    echo "gen-secrets.sh: $env_file has problems:" >&2
    echo "$out" >&2
    exit 1
    ;;
  rotate)
    if [ -f "$env_file" ]; then
      keep="$env_file.rotated-$(date -u +%Y%m%dT%H%M%SZ)"
      cp -p "$env_file" "$keep"; chmod 600 "$keep"
      # keep the per-server settings, replace every secret
      [ -n "$domain" ] || domain="$(get OWLETLY_DOMAIN "$env_file")"
      [ "$origin_port_set" = 1 ] || origin_port="$(get OWLETLY_ORIGIN_PORT "$env_file")"
      [ -n "$image_prefix" ] || image_prefix="$(get OWLETLY_IMAGE_PREFIX "$env_file")"
      old_settings="$(grep -E "^($(printf '%s|' "${SETTINGS[@]%%=*}" | sed 's/|$//'))=" "$env_file" || true)"
      write_new "$env_file"
      while IFS= read -r line; do
        [ -n "$line" ] || continue
        n="${line%%=*}"
        tmp="$(mktemp "$(dirname "$env_file")/.env.new.XXXXXX")"; chmod 600 "$tmp"
        awk -v n="$n" -v l="$line" 'index($0, n "=") == 1 {print l; next} {print}' "$env_file" >"$tmp"
        mv "$tmp" "$env_file"
      done <<<"$old_settings"
      echo "gen-secrets.sh: every secret in $env_file is NEW; the old file is $keep (mode 600)."
      echo "  Database, Redis and NATS passwords only apply to a NEW data plane (graduation drops it, ADR-0026 step 3)."
      echo "  Destroy $keep and the old values in the password manager after the graduation smoke test (step 7)."
    else
      write_new "$env_file"
      echo "gen-secrets.sh: wrote $env_file"
    fi
    ;;
  fill)
    if [ ! -f "$env_file" ]; then
      umask 077
      write_new "$env_file"
      echo "gen-secrets.sh: wrote $env_file (mode 600) with ${#SECRETS[@]} new secrets:"
      printf '  %s\n' "${SECRETS[@]}"
    else
      chmod 600 "$env_file"
      added=()
      for kv in "${SETTINGS[@]}"; do
        n="${kv%%=*}"
        has "$n" "$env_file" || { echo "$kv" >>"$env_file"; added+=("$n"); }
      done
      for n in "${SECRETS[@]}"; do
        has "$n" "$env_file" || { echo "$n=$(generate "$n")" >>"$env_file"; added+=("$n"); }
      done
      if [ "${#added[@]}" -eq 0 ]; then
        echo "gen-secrets.sh: $env_file already has every setting and secret; nothing changed"
      else
        echo "gen-secrets.sh: added to $env_file:"; printf '  %s\n' "${added[@]}"
      fi
    fi
    echo "Next: copy the secrets into the password manager (A-16), then: deploy/prod/gen-secrets.sh --check"
    ;;
esac
