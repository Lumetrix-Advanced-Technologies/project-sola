#!/usr/bin/env bash
# Deploy one released version on the server (kb/runbooks/deploy.md §6). Run by the "deploy alpha" workflow over SSH,
# or by hand as the deploy user in /opt/owletly:
#
#   deploy/prod/deploy.sh v0.7.0          pull the images of that tag, verify their signatures, back up, migrate,
#                                         restart, smoke test
#   deploy/prod/deploy.sh --rollback      go back to the last release that deployed successfully before the running one
#                                         (deploy.md §6.3): refused when the database already holds migrations that
#                                         release does not have (the schema stays; migrations are forward-only)
#
# OWLETLY_IMAGES=local in the env file (deploy/prod/setup.sh --images build|local: images built on this server or loaded
# from a file, never on a live server — gen-secrets.sh --check refuses it there) skips the pull and the signature check
# and refuses to start when an image is missing.
#
# Order: settings check → pull (nothing stops if a pull fails) → cosign verification of every owletly image's digest
# (security.md §11; the verified local images are what `up` runs: --pull never) → on a rollback, the schema check →
# a backup of the running database → migrations as the owner role (core-migrate, before api and worker) → api, then
# worker and the rest (compose recreates what changed) → the web stack on this host when any app is set to `web`
# (deploy.md §1.10) → smoke test. Exits non-zero, leaving the previous containers
# running, when anything before `up` fails.
#
# .deploy-history (tab separated: time, version, what): `deploy` and `rollback` lines are releases that came up
# healthy, `failed` lines are attempts that did not. A rollback undoes the newest deploy that is still in effect, so
# two rollbacks in a row walk back two releases (never forward again to the one just left).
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
record() { printf '%s\t%s\t%s\n' "$(date -u +%FT%TZ)" "$1" "$2" >>"$state"; }

# The releases in effect, oldest first: every healthy deploy pushes its version, every healthy rollback pops the
# release it left (older history lines have no third field: deploys).
in_effect() {
  [ -f "$state" ] || return 0
  awk -F'\t' '
    NF < 2 || $2 == "" { next }
    $3 == "" || $3 == "deploy" { s[++n] = $2; next }
    $3 == "rollback" { if (n > 0) n--; if (n == 0 || s[n] != $2) s[++n] = $2; next }
    END { for (i = 1; i <= n; i++) print s[i] }' "$state"
}

[ $# -eq 1 ] || die "usage: deploy.sh <version tag> | --rollback"
previous="$(get OWLETLY_VERSION)"
kind=deploy
if [ "$1" = --rollback ]; then
  kind=rollback
  mapfile -t releases < <(in_effect)
  n=${#releases[@]}
  [ "$n" -ge 1 ] || die "no release recorded in $state"
  if [ "${releases[n-1]}" != "$previous" ]; then
    # the last attempt did not come up (the env file names the failed release): back to the last healthy one
    version="${releases[n-1]}"
  else
    [ "$n" -ge 2 ] || die "no release before $previous recorded in $state"
    version="${releases[n-2]}"
  fi
  echo "deploy.sh: rolling back to $version (the database schema stays; migrations are forward-only, migrations.md §6)"
else
  version="$1"
fi
[[ "$version" =~ ^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$ ]] || die "not an image tag: $version"

"$here/gen-secrets.sh" --env-file "$env_file" --check
echo "deploy.sh: $previous → $version on $(get OWLETLY_DOMAIN)"

set_version "$version"
restore_version() { set_version "$previous"; echo "deploy.sh: kept $previous (the running containers are untouched)" >&2; }

images_source="$(get OWLETLY_IMAGES || true)"
if [ "${images_source:-registry}" = local ]; then
  missing="$("$compose" config --images | sort -u | while IFS= read -r img; do
    case "$img" in "$(get OWLETLY_IMAGE_PREFIX)"/*) docker image inspect "$img" >/dev/null 2>&1 || echo "$img" ;; esac
  done)"
  if [ -n "$missing" ]; then
    restore_version; die "OWLETLY_IMAGES=local but these images are not on this server: $(tr '\n' ' ' <<<"$missing")(deploy/prod/setup.sh --images build)"
  fi
  echo "deploy.sh: WARNING local images (OWLETLY_IMAGES=local): not pulled, signatures NOT verified (a rehearsal or a first build only)" >&2
elif ! "$compose" pull --quiet; then
  restore_version; die "pulling the images of $version failed (registry login? deploy.md §6.1)"
fi

# Every owletly image is signed keylessly by this repository's release workflow on a version tag (release.yml,
# security.md §11): a tag re-pushed by anyone else (a leaked registry token, another workflow) has no such signature.
verify_images() {
  [ "${images_source:-registry}" = local ] && return 0
  if [ "$(get OWLETLY_VERIFY_SIGNATURES)" = off ]; then
    echo "deploy.sh: WARNING the image signatures are NOT verified (OWLETLY_VERIFY_SIGNATURES=off: a disposable copy only)" >&2
    return 0
  fi
  command -v cosign >/dev/null 2>&1 || { echo "cosign is not installed (deploy/prod/provision.sh installs the pinned version)" >&2; return 1; }
  local repo prefix img digests ref identity n=0
  repo="$(get OWLETLY_RELEASE_REPOSITORY)"; repo="${repo:-${OWLETLY_RELEASE_REPOSITORY:-}}"
  [[ "$repo" =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$ ]] || {
    echo "set OWLETLY_RELEASE_REPOSITORY=<owner>/<repository> in $env_file: the GitHub repository whose release workflow signs the images" >&2
    return 1
  }
  identity="^https://github\\.com/${repo//./\\.}/\\.github/workflows/release\\.yml@refs/tags/v"
  prefix="$(get OWLETLY_IMAGE_PREFIX)"
  while IFS= read -r img; do
    case "$img" in "$prefix"/*) ;; *) continue ;; esac
    digests="$(docker image inspect --format '{{range .RepoDigests}}{{println .}}{{end}}' "$img" 2>/dev/null || true)"
    ref="$(grep -m1 -F "${img%:*}@sha256:" <<<"$digests" || true)"
    [ -n "$ref" ] || { echo "$img has no registry digest (not pulled from the registry?)" >&2; return 1; }
    if ! cosign verify --certificate-identity-regexp "$identity" \
      --certificate-oidc-issuer https://token.actions.githubusercontent.com "$ref" >/dev/null; then
      echo "$ref: no valid signature from $repo's release workflow" >&2
      return 1
    fi
    echo "deploy.sh: signature verified: $ref"
    n=$((n + 1))
  done < <("$compose" config --images | sort -u)
  [ "$n" -gt 0 ] || { echo "no image under $prefix to verify" >&2; return 1; }
}
if ! verify_images; then
  restore_version; die "the images of $version did not pass the signature check: not deploying"
fi

# A rollback runs the older release's owletly-core on the database as it is. Its schema guard refuses a schema with
# migrations it does not embed, and in the alpha api and worker are ONE process (role all): the whole of core would
# crash-loop. Refuse before anything changes.
schema_ahead() { # prints the applied migrations $version does not embed ("module version")
  local embedded applied
  # the target image's own migration files (state "missing" = applied but not in that image: not embedded)
  embedded="$("$compose" run --rm -T --no-deps core-migrate migrate status --json)" || return 2
  applied="$("$compose" exec -T postgres psql -U postgres -d owletly -XAtc \
    "SELECT module || ' ' || version FROM platform.schema_migrations")" || return 2
  LC_ALL=C comm -13 \
    <(awk -F'"' '/"module":/ {m = $4} /"version":/ {v = $3; gsub(/[^0-9]/, "", v)} /"state":/ {if ($4 != "missing") print m " " (v + 0)}' \
      <<<"$embedded" | LC_ALL=C sort -u) \
    <(printf '%s\n' "$applied" | sed '/^$/d' | LC_ALL=C sort -u)
}
if [ "$kind" = rollback ]; then
  set +e; ahead="$(schema_ahead)"; rc=$?; set -e
  if [ "$rc" != 0 ]; then
    restore_version; die "could not compare the database's migrations with $version's: not rolling back"
  fi
  if [ -n "$ahead" ]; then
    restore_version
    die "the database holds migrations $version does not have ($(tr '\n' ',' <<<"$ahead" | sed 's/,$//; s/,/, /g')): its owletly-core would refuse this schema and stop. Fix forward with a new release, or restore the pre-deploy backup (backups.md §4; it loses what happened since) — deploy.md §6.3"
  fi
fi

if [ -n "$("$compose" ps -q postgres 2>/dev/null)" ]; then
  echo "deploy.sh: backup before the deploy"
  "$compose" run --rm -T backup backup || { restore_version; die "the pre-deploy backup failed: not deploying"; }
fi

echo "deploy.sh: migrate and restart"
# core-migrate runs first (api and worker depend on it completing); a failed migration stops here. --pull never: run
# exactly the images whose signatures were verified above.
if ! "$compose" up -d --no-build --pull never --remove-orphans --wait --wait-timeout 300; then
  "$compose" ps -a >&2 || true
  "$compose" logs --tail 50 core-migrate core-api core-worker >&2 || true
  record "$version" failed
  die "the stack did not come up healthy with $version. NOTE: $env_file now names $version, so a reboot or a \`compose.sh up\` starts it again. Fix forward with a new release, or run deploy.sh --rollback (back to ${previous:-the last healthy release}; refused when $version added migrations: deploy.md §6.3)"
fi

if [ -n "$(get OWLETLY_AI_PROFILE)" ]; then
  echo "deploy.sh: the local model server (profile $(get OWLETLY_AI_PROFILE), deploy/ai)"
  "$compose" ai up -d llm || echo "deploy.sh: WARNING the model server did not start: the brain answers with templates" >&2
fi

# the web stack on this host (OWLETLY_EDGE_<APP>=web; deploy.md §1.10): its own compose project, the same owletly-web
# image of this release (the edge's, verified above, so never pulled again), staged, pointed at the API and made
# current; Caddy reloads. --pull missing fetches only its configure step's Node the first time (pinned by digest).
if grep -qE '^OWLETLY_EDGE_(SITE|CONSOLE|OPS|CHECKOUT)=web$' "$env_file"; then
  echo "deploy.sh: the web stack on this host"
  "$compose" web up -d --no-build --pull missing --remove-orphans \
    || die "$version is up but the web stack on this host did not come up (deploy/prod/compose.sh web logs): the apps set to web answer 502 until it does"
fi

record "$version" "$kind"
"$here/smoke.sh" || die "$version is up but the smoke test failed: investigate, or deploy.sh --rollback"
echo "deploy.sh: $version is live"
