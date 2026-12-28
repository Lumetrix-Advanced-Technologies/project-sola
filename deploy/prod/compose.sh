#!/usr/bin/env bash
# docker compose for the production stack, with the right project, env file and slot files (kb/runbooks/deploy.md §3):
#
#   deploy/prod/compose.sh up -d
#   deploy/prod/compose.sh ps | logs -f core-api | run --rm cli admin create … | run --rm restore-test
#
# Slots, added when their file exists (the notifications engineer fills them; paths inside resolve from deploy/prod/):
#   deploy/prod/mail/compose.yml   the mail server
#   deploy/prod/sms/compose.yml    the SMS gateway
# The local model server (deploy/ai/compose.ai.yml, the AI engineer's) is its OWN compose project on this stack's
# backend network (OWLETLY_NETWORK): `deploy/prod/compose.sh ai up -d llm` runs it with the profile named by
# OWLETLY_AI_PROFILE in the env file (deploy/ai/profiles/<profile>.env). The voice gateway (deploy/voice/compose.voice.yml,
# beta A13) is one too: `deploy/prod/compose.sh voice build && deploy/prod/compose.sh voice up -d` (kb/runbooks/voice.md).
# So is the web stack on this host (deploy/web/stack, its local layout; kb/runbooks/deploy.md §1.10, ADR-0034):
# `deploy/prod/compose.sh web up -d` runs it with this env file as project <project>-web, serving the apps set to `web`
# (OWLETLY_EDGE_<APP>=web), which this stack's Caddy then forwards to it over the network compose.web.yml adds.
# The server profile (OWLETLY_SERVER_PROFILE in the env file: small, the default, or large; deploy/prod/profiles/) is read
# BEFORE the env file: it sets the memory limits and Postgres settings, and any value in the env file wins over it.
# OWLETLY_ENV_FILE picks another env file and OWLETLY_COMPOSE_PROJECT another project name (the rehearsal uses both,
# deploy/prod/rehearse.sh). OWLETLY_COMPOSE_SLOTS=none leaves the mail and SMS slots out. OWLETLY_COMPOSE_EXTRA adds
# override files (colon separated, relative to deploy/prod/): the rehearsal's own additions (rehearse.compose.yml: a
# mail catcher, core on 127.0.0.1 for the E2E suite) — never on a server.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

# The stack belongs to the deploy user (provision.sh): `sudo deploy/prod/compose.sh …` runs as that user, so root never
# writes a file the deploy user then cannot change (the gate's accounts, .env). Environment variables are kept.
owner="$(stat -c %U "$here" 2>/dev/null || echo root)"
if [ "$(id -u)" = 0 ] && [ "$owner" != root ] && [ "$owner" != UNKNOWN ]; then
  exec runuser -u "$owner" -- env HOME="$(getent passwd "$owner" | cut -d: -f6)" "$0" "$@"
fi
env_file="${OWLETLY_ENV_FILE:-$here/.env}"
project="${OWLETLY_COMPOSE_PROJECT:-owletly}"

[ -f "$env_file" ] || { echo "compose.sh: $env_file does not exist: run deploy/prod/gen-secrets.sh first" >&2; exit 1; }

get() { grep -E "^$1=" "$env_file" | tail -n 1 | cut -d= -f2-; }

# The env file is the ONLY source of settings: docker compose lets shell variables win over --env-file, so a developer's
# exported dev values (the root Makefile exports .env, with the dev-only secrets) would silently replace the server's.
while IFS= read -r v; do
  case "$v" in
    OWLETLY_ENV_FILE|OWLETLY_COMPOSE_PROJECT|OWLETLY_COMPOSE_SLOTS|OWLETLY_COMPOSE_EXTRA) ;;
    *) unset "$v" ;;
  esac
done < <(compgen -e | grep -E '^(OWLETLY_|RESTIC_|ANTHROPIC_|AWS_|POSTGRES_)' || true)

if [ "${1:-}" = ai ]; then
  shift
  profile="$(get OWLETLY_AI_PROFILE)"
  [ -n "$profile" ] || { echo "compose.sh: set OWLETLY_AI_PROFILE (vps-4gb, vps-8gb, vps-16gb) in $env_file" >&2; exit 1; }
  ai_env="$here/../ai/profiles/$profile.env"
  [ -f "$ai_env" ] || { echo "compose.sh: no AI profile $ai_env" >&2; exit 1; }
  network="$(get OWLETLY_NETWORK)"
  export OWLETLY_NETWORK="${network:-owletly}"
  exec docker compose --project-name "${project}-ai" --env-file "$ai_env" -f "$here/../ai/compose.ai.yml" "$@"
fi

if [ "${1:-}" = voice ]; then
  shift
  network="$(get OWLETLY_NETWORK)"
  export OWLETLY_NETWORK="${network:-owletly}"
  exec docker compose --project-name "${project}-voice" --env-file "$env_file" -f "$here/../voice/compose.voice.yml" "$@"
fi

if [ "${1:-}" = web ]; then
  shift
  export OWLETLY_WEB_ENV_FILE="$env_file" OWLETLY_WEB_LAYOUT=local OWLETLY_WEB_PROJECT="${project}-web" OWLETLY_WEB_NETWORK="${project}-web"
  exec "$here/../web/stack/web.sh" "$@"
fi

server_profile="$(get OWLETLY_SERVER_PROFILE || true)"
server_profile="${server_profile:-small}"
[[ "$server_profile" =~ ^[a-z0-9-]+$ ]] && [ -f "$here/profiles/$server_profile.env" ] || {
  echo "compose.sh: OWLETLY_SERVER_PROFILE=$server_profile: no deploy/prod/profiles/$server_profile.env (small or large)" >&2; exit 1; }

files=(-f "$here/compose.yml")
if [ "${OWLETLY_COMPOSE_SLOTS:-all}" != none ]; then
  for slot in "$here/mail/compose.yml" "$here/sms/compose.yml"; do
    [ -f "$slot" ] && files+=(-f "$slot")
  done
fi

if [ -n "${OWLETLY_COMPOSE_EXTRA:-}" ]; then
  IFS=: read -r -a extra <<<"$OWLETLY_COMPOSE_EXTRA"
  for f in "${extra[@]}"; do
    case "$f" in /*) ;; *) f="$here/$f" ;; esac
    [ -f "$f" ] || { echo "compose.sh: OWLETLY_COMPOSE_EXTRA: no file $f" >&2; exit 1; }
    files+=(-f "$f")
  done
fi

# the gate needs its accounts file, with at least one (disabled placeholder) account, before it starts
OWLETLY_GATE_USERS="$here/gate/accounts/users.yml" "$here/gate/user.sh" init

# Caddy's names on the monitoring network (compose.yml): an app this edge does not serve (OWLETLY_EDGE_<APP>=off,
# deploy.md §1.9) gives up its public name there, so the probes and core reach it where it is hosted, not a Caddy
# with no site for it. Exported for every app (the shell wins over the env file, so .env cannot set these). An app
# set to `web` keeps its name here: this Caddy still answers it, forwarding to the web stack on this host
# (compose.web.yml joins their shared network; deploy.md §1.10).
domain="$(get OWLETLY_DOMAIN || true)"
web=0
for app in SITE:"" CONSOLE:app. OPS:ops. CHECKOUT:pay.; do
  name="${app%%:*}"
  switch="$(get "OWLETLY_EDGE_$name" || true)"
  if [ "$switch" = off ]; then alias="${name,,}.edge-off.invalid"; else alias="${app#*:}$domain"; fi
  [ "$switch" = web ] && web=1
  export "OWLETLY_CADDY_ALIAS_$name=$alias"
done
[ "$web" = 0 ] || files+=(-f "$here/compose.web.yml")

export OWLETLY_COMPOSE_PROJECT="$project"
exec docker compose --project-name "$project" --project-directory "$here" --env-file "$here/profiles/$server_profile.env" \
  --env-file "$env_file" "${files[@]}" "$@"
