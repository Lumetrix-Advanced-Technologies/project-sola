#!/usr/bin/env bash
# Deploy one released version on the server (kb/runbooks/deploy.md §6). Run by the "deploy alpha" workflow over SSH,
# or by hand as the deploy user in /opt/owletly:
#
#   deploy/prod/deploy.sh v0.7.0          pull the images of that tag, back up, migrate, restart, smoke test
#   deploy/prod/deploy.sh --rollback      redeploy the version that ran before the last deploy (schema stays: §6.3)
#
# Order: settings check → pull (nothing stops if a pull fails) → a backup of the running database → migrations as the
# owner role (core-migrate, before api and worker) → api, then worker and the rest (compose recreates what changed) →
# smoke test. Exits non-zero, leaving the previous containers running, when anything before `up` fails.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
env_file="${OWLETLY_ENV_FILE:-$here/.env}"
compose="$here/compose.sh"
state="$here/.deploy-history"

die() { echo "deploy.sh: $*" >&2; exit 1; }
get() { grep -E "^$1=" "$env_file" | tail -n 1 | cut -d= -f2-; }
set_version() {
  local tmp
  tmp="$(mktemp "$(dirname "$env_file")/.env.new.XXXXXX")"; chmod 600 "$tmp"
  if grep -qE '^OWLETLY_VERSION=' "$env_file"; then
    sed "s/^OWLETLY_VERSION=.*/OWLETLY_VERSION=$1/" "$env_file" >"$tmp"
  else
    cat "$env_file" >"$tmp"; echo "OWLETLY_VERSION=$1" >>"$tmp"
  fi
  mv "$tmp" "$env_file"
}

[ $# -eq 1 ] || die "usage: deploy.sh <version tag> | --rollback"
if [ "$1" = --rollback ]; then
  [ -f "$state" ] && [ "$(wc -l <"$state")" -ge 2 ] || die "no previous version recorded in $state"
  version="$(tail -n 2 "$state" | head -n 1 | cut -f2)"
  echo "deploy.sh: rolling back to $version (the database schema stays; migrations are forward-only, migrations.md §6)"
else
  version="$1"
fi
[[ "$version" =~ ^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$ ]] || die "not an image tag: $version"

"$here/gen-secrets.sh" --env-file "$env_file" --check
previous="$(get OWLETLY_VERSION)"
echo "deploy.sh: $previous → $version on $(get OWLETLY_DOMAIN)"

set_version "$version"
restore_version() { set_version "$previous"; echo "deploy.sh: kept $previous (the running containers are untouched)" >&2; }

if ! "$compose" pull --quiet; then
  restore_version; die "pulling the images of $version failed (registry login? deploy.md §6.1)"
fi

if [ -n "$("$compose" ps -q postgres 2>/dev/null)" ]; then
  echo "deploy.sh: backup before the deploy"
  "$compose" run --rm -T backup backup || { restore_version; die "the pre-deploy backup failed: not deploying"; }
fi

echo "deploy.sh: migrate and restart"
# core-migrate runs first (api and worker depend on it completing); a failed migration stops here
if ! "$compose" up -d --no-build --remove-orphans --wait --wait-timeout 300; then
  "$compose" ps -a >&2 || true
  "$compose" logs --tail 50 core-migrate core-api core-worker >&2 || true
  die "the stack did not come up healthy with $version: fix forward or run deploy.sh --rollback"
fi

if [ -n "$(get OWLETLY_AI_PROFILE)" ]; then
  echo "deploy.sh: the local model server (profile $(get OWLETLY_AI_PROFILE), deploy/ai)"
  "$compose" ai up -d llm || echo "deploy.sh: WARNING the model server did not start: the brain answers with templates" >&2
fi

printf '%s\t%s\n' "$(date -u +%FT%TZ)" "$version" >>"$state"
"$here/smoke.sh" || die "$version is up but the smoke test failed: investigate, or deploy.sh --rollback"
echo "deploy.sh: $version is live"
