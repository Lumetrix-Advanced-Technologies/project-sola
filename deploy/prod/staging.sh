#!/usr/bin/env bash
# The staging set (kb/runbooks/deploy.md §7.3; ADR-0026 §1 "a staging set remains necessary"; beta plan A1): the
# production compose in LIVE mode on a throwaway host — an hourly VPS, or a team machine behind a Cloudflare named
# tunnel — with its own gen-secrets set, OWLETLY_ENV=prod, OWLETLY_INTEGRATIONS_MODE=live, OWLETLY_ALPHA empty,
# owletly-core split into api and worker, and the sandbox campaign's TEST credentials in its env file
# (OWLETLY_<PROVIDER>_<FIELD>, D-1676; never a live key: `up` refuses one it can recognise). Every sandbox run
# (kb/logbook/sandbox-runs.md) happens here: never on the production server, never on the alpha. Its database is born
# in the live epoch (the first migrate writes the marker, ADR-0026), so `cli alpha status` passes env.live_mode and
# db.epoch here; the provider gates stay off until each recorded run. gen-secrets.sh --check and owletly-core itself
# (config.StagingSet) know the set by its domain — a `staging` label or a reserved test domain — and take the TEST
# credentials a live server refuses, while refusing the live keys a live server needs.
#
#   deploy/prod/staging.sh up --version v0.8.0   the signed release images (deploy.sh: --check, pull, cosign verify,
#                                                 migrate, up --wait, smoke.sh); the first run writes the env file
#   deploy/prod/staging.sh up --images local      images built on this machine (a workstation without registry access)
#   deploy/prod/staging.sh lab                    the lab: a gate admin and an operator, then the lab workspace
#                                                 (owletly-lab, profile team) — one-time passwords shown once
#   deploy/prod/staging.sh status                 `cli alpha status` and smoke.sh
#   deploy/prod/staging.sh cli <args>             the owletly CLI against the set (`cli alpha status --json`)
#   deploy/prod/staging.sh down                   stop; the data stays
#   deploy/prod/staging.sh destroy                everything gone: containers, volumes, its gate accounts, env file, dir
#
# Settings, as environment or as flags of `up`:
#   OWLETLY_STAGING_DOMAIN / --domain          default staging.owletly.com: the set answers app./api./ops./pay.<domain>.
#                                              It must carry a DNS label "staging" or be a reserved test domain (.test,
#                                              .example, .invalid): a staging set never answers the production names
#   OWLETLY_STAGING_ORIGIN_PORT / --origin-port  empty (default): a host with public 80/443 and Let's Encrypt
#                                              (--acme-email / OWLETLY_STAGING_ACME_EMAIL required); ":28443": loopback
#                                              only (127.0.0.1:28080/28443) with Caddy's own CA — a named tunnel points
#                                              at it, or a workstation (deploy/prod/rehearse.sh staging)
#   OWLETLY_STAGING_IMAGES / --images          registry (default; needs --version and OWLETLY_STAGING_RELEASE_REPOSITORY
#                                              for cosign) or local (built here, unsigned: a workstation only)
#   OWLETLY_STAGING_DIR                        default deploy/prod/staging (git-ignored): env file, backups, logins
#   OWLETLY_STAGING_OPERATOR_EMAIL, OWLETLY_STAGING_LAB_OWNER_EMAIL   the lab's people (default ops@/lab@<domain>)
#   OWLETLY_STAGING_DRY_RUN=1 / --dry-run       print what would run instead of running it; the env file is still
#                                              written and checked (deploy/prod/tests/run.sh)
#
# What differs from a production server: rehearse.compose.yml is merged (a mail catcher at 127.0.0.1:28025 receives
# every mail the set sends — invitations, alerts — so nothing reaches a real inbox; owletly-core on 127.0.0.1:28081),
# the backups stay under OWLETLY_STAGING_DIR, and the sim_state volume stays empty (live mode keeps no simulator state).
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
dir="${OWLETLY_STAGING_DIR:-$here/staging}"
export OWLETLY_ENV_FILE="$dir/.env"
export OWLETLY_COMPOSE_PROJECT=owletly-staging
export OWLETLY_COMPOSE_EXTRA=rehearse.compose.yml
compose="$here/compose.sh"
gate_users="$here/gate/accounts/users.yml"
dry="${OWLETLY_STAGING_DRY_RUN:-}"
# settings: a flag of `up`, else the environment, else (a second `up`) the existing env file, else the default
domain="${OWLETLY_STAGING_DOMAIN:-}"
origin_port="${OWLETLY_STAGING_ORIGIN_PORT:-}"
origin_port_set=0; [ -n "${OWLETLY_STAGING_ORIGIN_PORT+x}" ] && origin_port_set=1
images="${OWLETLY_STAGING_IMAGES:-}"
version="${OWLETLY_STAGING_VERSION:-}"
acme_email="${OWLETLY_STAGING_ACME_EMAIL:-}"
http_port="${OWLETLY_STAGING_HTTP_PORT:-28080}"
core_port="${OWLETLY_STAGING_CORE_PORT:-28081}"
mail_ui="${OWLETLY_STAGING_MAIL_UI:-28025}"
image_prefix="${OWLETLY_STAGING_IMAGE_PREFIX:-ghcr.io/lumetrix}"
release_repo="${OWLETLY_STAGING_RELEASE_REPOSITORY:-}"
gate_admin=staging-admin

# the credential slots of the sandbox campaign (D-1676): every OWLETLY_<PROVIDER>_<FIELD> of .env.example §5.7 — the
# one list owletly-core reads (config.CredentialEnvNames; the template, compose.yml and gen-secrets.sh are kept in step
# with it by tests) — written EMPTY into the env file once, so the two holders see every name; the values are each
# provider's TEST or sandbox credentials, never live
credential_slots() {
  [ -f "$here/.env.example" ] || die "$here/.env.example is missing: the credential slots come from its §5.7"
  sed -n '/^# 5.7 /,/^# ─/p' "$here/.env.example" | grep -oE '^# OWLETLY_[A-Z0-9_]+=' | sed 's/^# //; s/=$//'
}

die() { echo "staging.sh: $*" >&2; exit 1; }
log() { printf '\n== staging: %s\n' "$*"; }
get() { grep -E "^$1=" "$OWLETLY_ENV_FILE" 2>/dev/null | tail -n 1 | cut -d= -f2-; }
get_in() { grep -E "^$1=" "$2" 2>/dev/null | tail -n 1 | cut -d= -f2-; }
set_kv() { # key value
  local tmp
  tmp="$(mktemp "$dir/.env.XXXXXX")"; chmod 600 "$tmp"
  grep -vE "^$1=" "$OWLETLY_ENV_FILE" >"$tmp" || true
  printf '%s=%s\n' "$1" "$2" >>"$tmp"
  mv "$tmp" "$OWLETLY_ENV_FILE"
}
# run <command...>: runs it, or under --dry-run prints it (paths shortened to their basename for readable plans)
run() {
  if [ -n "$dry" ]; then
    local shown=() a
    for a in "$@"; do case "$a" in "$here"/*) shown+=("${a#"$here"/}") ;; *) shown+=("$a") ;; esac; done
    echo "+ ${shown[*]}"
    return 0
  fi
  "$@"
}

# a staging set never answers the production names: a DNS label "staging", or a reserved test domain (RFC 6761 / 2606);
# the same rule gen-secrets.sh --check (staging_domain) and owletly-core (config.StagingSet) apply
staging_domain_ok() {
  case "$(tr '[:upper:]' '[:lower:]' <<<"$1")" in
    staging|staging.*|*.staging|*.staging.*) return 0 ;;
    *.test|*.example|*.invalid) return 0 ;;
  esac
  return 1
}
# never on the production server: its env file, if there is one next to this script, names the production domain
refuse_production_host() {
  local d
  [ -f "$here/.env" ] || return 0
  d="$(get_in OWLETLY_DOMAIN "$here/.env")"
  if [ -n "$d" ] && ! staging_domain_ok "$d"; then
    die "deploy/prod/.env names $d: this is a production server. The staging set runs on a throwaway host (deploy.md §7.3)"
  fi
}
# TEST credentials only: refuse the live keys this script can recognise (Stripe's sk_/pk_/rk_live_ prefixes)
refuse_live_credentials() {
  local hits
  hits="$(grep -E '^OWLETLY_STRIPE_[A-Z_]+=(sk|pk|rk)_live_' "$OWLETLY_ENV_FILE" | cut -d= -f1 || true)"
  [ -z "$hits" ] || die "$(tr '\n' ' ' <<<"$hits")holds a LIVE Stripe key: the staging set takes TEST credentials only (sk_test_…, D-1676; accounts-and-secrets.md §1.4)"
}

check_env() { # gen-secrets.sh --check knows the staging set by its domain: TEST credentials pass, a live key and the
  # production names are refused, and local images are allowed in live mode here (a live server runs signed images only)
  "$here/gen-secrets.sh" --env-file "$OWLETLY_ENV_FILE" --check
  if [ "$(get OWLETLY_IMAGES)" = local ]; then
    echo "staging.sh: NOTE local, unsigned images in live mode: allowed on this throwaway staging set only (TEST credentials," \
      "nothing public); a server runs the signed release images (gen-secrets.sh --check refuses local + live there)"
  fi
}

up() {
  while [ $# -gt 0 ]; do
    case "$1" in
      --version) version="$2"; shift 2 ;;
      --images) images="$2"; shift 2 ;;
      --domain) domain="$2"; shift 2 ;;
      --origin-port) origin_port="$2"; origin_port_set=1; shift 2 ;;
      --acme-email) acme_email="$2"; shift 2 ;;
      --release-repository) release_repo="$2"; shift 2 ;;
      --dry-run) dry=1; shift ;;
      *) die "up: unknown option $1" ;;
    esac
  done
  [ -n "$dry" ] && echo "staging.sh: DRY RUN — nothing is started; the env file is written and checked"
  refuse_production_host
  if [ -f "$OWLETLY_ENV_FILE" ]; then # a second up: what the set already is
    [ -n "$domain" ] || domain="$(get OWLETLY_DOMAIN)"
    [ "$origin_port_set" = 1 ] || origin_port="$(get OWLETLY_ORIGIN_PORT)"
    [ -n "$images" ] || images="$(get OWLETLY_IMAGES)"
    [ -n "$version" ] || version="$(get OWLETLY_VERSION)"
  fi
  domain="${domain:-staging.owletly.com}"
  images="${images:-registry}"
  staging_domain_ok "$domain" || die "OWLETLY_STAGING_DOMAIN=$domain: a staging set needs a DNS label 'staging' or a reserved test domain (never the production names)"
  case "$images" in
    registry) [[ "$version" =~ ^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$ ]] || die "up: --version <release tag> is required with registry images (the signed release to stage)" ;;
    local) [ -n "$version" ] || version=staging ;;
    *) die "up: --images must be registry or local" ;;
  esac
  [[ -z "$origin_port" || "$origin_port" =~ ^:[0-9]{2,5}$ ]] || die "--origin-port must be empty (public 443) or like :28443"
  if [ -z "$origin_port" ] && [ -z "$acme_email" ] && [ -z "$(get OWLETLY_ACME_EMAIL)" ]; then
    die "a public staging host needs --acme-email (Let's Encrypt); a tunnel or a workstation sets --origin-port :28443 instead"
  fi

  mkdir -p "$dir/backups"
  chmod 700 "$dir"
  if [ ! -f "$OWLETLY_ENV_FILE" ]; then
    local prefix="$image_prefix"
    [ "$images" = local ] && prefix=owletly-staging
    "$here/gen-secrets.sh" --env-file "$OWLETLY_ENV_FILE" --domain "$domain" --origin-port "$origin_port" --image-prefix "$prefix" >/dev/null
    echo "staging.sh: wrote $OWLETLY_ENV_FILE (its own secret set, mode 600)"
  fi
  # the live epoch, split roles (deploy.md §9 step 4), never the alpha acknowledgement
  set_kv OWLETLY_INTEGRATIONS_MODE live
  set_kv OWLETLY_ALPHA ''
  set_kv OWLETLY_CORE_API_ROLE api
  set_kv OWLETLY_CORE_WORKER_REPLICAS 1
  set_kv OWLETLY_VERSION "$version"
  set_kv OWLETLY_SERVER_NAME staging
  set_kv OWLETLY_NETWORK owletly-staging
  set_kv OWLETLY_BACKUP_DIR "$dir/backups"
  [ -n "$acme_email" ] && set_kv OWLETLY_ACME_EMAIL "$acme_email"
  [ -n "$release_repo" ] && set_kv OWLETLY_RELEASE_REPOSITORY "$release_repo"
  case "$images" in
    registry) set_kv OWLETLY_IMAGES registry; set_kv OWLETLY_VERIFY_SIGNATURES on ;;
    local) set_kv OWLETLY_IMAGES local; set_kv OWLETLY_VERIFY_SIGNATURES off ;;
  esac
  if [ -n "$origin_port" ]; then
    # loopback only, Caddy's own CA: a named tunnel (cloudflared on this host) or a workstation reaches it
    set_kv OWLETLY_HTTP_BIND "127.0.0.1:$http_port"
    set_kv OWLETLY_HTTPS_BIND "127.0.0.1:${origin_port#:}"
    set_kv OWLETLY_CADDY_GLOBAL local_certs
    set_kv OWLETLY_PROBE_MODULE https_2xx_insecure
  fi
  # every mail the set sends lands in the catcher (rehearse.compose.yml), as on the rehearsal
  set_kv OWLETLY_SMTP_URL "smtp://no-reply%40$domain@mail.$domain:1025?tls=starttls&ca_file=/srv/caddy-ca/root.crt"
  grep -q '^OWLETLY_SMTP_PASSWORD=.' "$OWLETLY_ENV_FILE" || set_kv OWLETLY_SMTP_PASSWORD "$(openssl rand -hex 16)"
  set_kv OWLETLY_MONITOR_MAIL ''
  set_kv OWLETLY_ALERT_EMAIL_TO "alerts@$domain"
  set_kv OWLETLY_ALERT_SMTP_SMARTHOST "mail.$domain:1025"
  set_kv OWLETLY_ALERT_SMTP_FROM "Owletly staging alerts <alerts@$domain>"
  set_kv OWLETLY_ALERT_SMTP_USERNAME "alerts@$domain"
  grep -q '^OWLETLY_ALERT_SMTP_PASSWORD=.' "$OWLETLY_ENV_FILE" || set_kv OWLETLY_ALERT_SMTP_PASSWORD "$(openssl rand -hex 16)"
  set_kv OWLETLY_ALERT_SMTP_CA_FILE /srv/caddy-ca/root.crt
  set_kv OWLETLY_REHEARSAL_CORE_PORT "$core_port"
  set_kv OWLETLY_REHEARSAL_MAIL_UI "$mail_ui"
  # the campaign's credential slots (.env.example §5.7), once, empty: the holders fill TEST values by hand (never in
  # the repository)
  if ! grep -q '^# --- sandbox campaign TEST credentials' "$OWLETLY_ENV_FILE"; then
    local missing=() slots n
    slots="$(credential_slots)"
    [ -n "$slots" ] || die "$here/.env.example §5.7 lists no OWLETLY_<PROVIDER>_<FIELD> variable"
    for n in $slots; do grep -qE "^$n=" "$OWLETLY_ENV_FILE" || missing+=("$n="); done
    {
      echo
      echo "# --- sandbox campaign TEST credentials (D-1676; accounts-and-secrets.md §1.4): each provider's TEST or sandbox"
      echo "# values only, never a live key; empty = that provider stays closed. staging.sh refuses a live Stripe key."
      printf '%s\n' "${missing[@]}"
    } >>"$OWLETLY_ENV_FILE"
  fi
  refuse_live_credentials
  check_env

  log "the staging set: $domain${origin_port:+ on 127.0.0.1$origin_port} (project $OWLETLY_COMPOSE_PROJECT, live mode, api + worker, $images images, $version)"
  if [ "$images" = registry ]; then
    # exactly the production deploy: --check, pull, cosign verification, a backup when a database runs, core-migrate
    # (which writes the live epoch on the first run), up --wait, smoke.sh
    run "$here/deploy.sh" "$version"
  else
    log "building images one at a time (core, brain, web, backup)"
    for s in core-api brain caddy backup; do run "$compose" build "$s"; done
    log "starting the stack"
    run "$compose" up -d --no-build --wait --wait-timeout 300
    run "$here/smoke.sh"
  fi
  [ -n "$dry" ] || "$compose" ps --format 'table {{.Service}}\t{{.Status}}'
  echo "staging.sh: next: deploy/prod/staging.sh lab (the lab workspace), then the sandbox runs (kb/logbook/sandbox-runs.md)"
}

# lab: the people and the workspace every sandbox run uses — a gate admin and an operator (one-time passwords shown
# once by user.sh and the CLI, or emailed into the catcher), then the lab workspace on the free alpha plan
lab() {
  [ -f "$OWLETLY_ENV_FILE" ] || die "no staging set here ($OWLETLY_ENV_FILE): staging.sh up first"
  local d operator lab_owner
  d="$(get OWLETLY_DOMAIN)"
  operator="${OWLETLY_STAGING_OPERATOR_EMAIL:-ops@$d}"
  lab_owner="${OWLETLY_STAGING_LAB_OWNER_EMAIL:-lab@$d}"
  log "the gate: admin $gate_admin ($operator) — TOTP on first sign-in at https://auth.$d$(get OWLETLY_ORIGIN_PORT)"
  OWLETLY_GATE_USERS="$gate_users" run "$here/gate/user.sh" add "$gate_admin" "$operator" admins "Staging operator"
  log "the operator (A-13) and the lab workspace owletly-lab (profile team, the free alpha plan)"
  run "$compose" run --rm -T cli admin create --email "$operator" --name "Staging operator"
  run "$compose" run --rm -T cli workspace create --name "Owletly Lab" --slug owletly-lab --owner-email "$lab_owner" \
    --owner-name "Lab owner" --profile team --country BD \
    --note "the lab workspace of the sandbox campaign (kb/logbook/sandbox-runs.md); TEST credentials only"
  echo "staging.sh: one-time passwords: in the output above, or in the mail catcher at http://127.0.0.1:$(get OWLETLY_REHEARSAL_MAIL_UI)" \
    "(ssh -L $(get OWLETLY_REHEARSAL_MAIL_UI):127.0.0.1:$(get OWLETLY_REHEARSAL_MAIL_UI) <host> from a laptop)"
}

status() {
  [ -f "$OWLETLY_ENV_FILE" ] || die "no staging set here ($OWLETLY_ENV_FILE): staging.sh up first"
  log "live gates and the epoch (env.live_mode, env.alpha_unset and db.epoch pass on a staging set)"
  run "$compose" run --rm -T cli alpha status
  log "smoke test through Caddy"
  run "$here/smoke.sh"
}

down() {
  [ -f "$OWLETLY_ENV_FILE" ] || die "no staging set here ($OWLETLY_ENV_FILE)"
  log "stopping (the data stays; destroy removes it)"
  run "$compose" --profile tools --profile mail --profile sms down --remove-orphans
}

destroy() {
  log "destroying the staging set (containers, volumes, its gate accounts, env file, $dir)"
  if [ -f "$OWLETLY_ENV_FILE" ]; then
    run "$compose" --profile tools --profile mail --profile sms down -v --remove-orphans || true
  fi
  OWLETLY_GATE_USERS="$gate_users" run "$here/gate/user.sh" remove "$gate_admin" || true
  if [ -n "$dry" ]; then
    echo "+ rm -rf $dir"
    return 0
  fi
  # root-owned files the backup container wrote
  [ -d "$dir/backups" ] && docker run --rm -v "$dir:/r" alpine:3.24 rm -rf /r/backups
  rm -rf "$dir"
  echo "staging.sh: gone. A throwaway VPS is destroyed at the provider now (hourly billing, deploy.md §7.3)"
}

cmd="${1:-}"
[ $# -gt 0 ] && shift
case "$cmd" in
  up) up "$@" ;;
  lab) lab ;;
  status) status ;;
  cli)
    [ -f "$OWLETLY_ENV_FILE" ] || die "no staging set here ($OWLETLY_ENV_FILE)"
    run "$compose" run --rm -T cli "$@" ;;
  down) down ;;
  destroy) destroy ;;
  *) sed -n '2,40p' "$0"; exit 2 ;;
esac
