#!/usr/bin/env bash
# Third-party images pinned by digest (beta E14, supply chain; kb/runbooks/deploy.md §2 and §8).
#
# Every image this stack pulls that is not built by this repository's release workflow — the gate, Redis, NATS, the
# monitoring stack, the rehearsal's mail catcher, the mail slot's server, and the base images of the owletly images
# built here — is written as <name>:<exact tag>@sha256:<digest>. A tag can be moved by whoever controls the
# repository (or whoever steals its token); the digest cannot, and docker pulls exactly it. The exact tag next to the
# digest says what that digest is, so a bump reads as "2.15.4 → 2.15.5" in the diff.
#
#   deploy/prod/images.sh list            every reference: file, image, tag, digest (unpinned ones say so)
#   deploy/prod/images.sh check           CI: every reference is pinned, and its digest is what its tag resolves to at
#                                         the registry today (a moved tag or a re-pushed release is caught)
#   deploy/prod/images.sh bump [image…]   the monthly bump (deploy.md §8): rewrites each digest to what its tag resolves
#                                         to now, and pins an unpinned reference; then change the tags you mean to
#                                         move, run it again, read the release notes, rehearse, commit
#
# Files: compose.yml, the slot files (mail/, sms/, deploy/ai/compose.ai.yml: the llama.cpp server, beta D4;
# deploy/voice/compose.voice.yml: the voice gateway, beta A13; deploy/web/stack/compose.yml: the web stack's Node,
# ADR-0034), rehearse.compose.yml, backup/Dockerfile, web.Dockerfile
# (the web host's Caddy and Node bases),
# services/core/Dockerfile (owletly-core's golang build image and Alpine base, BUG-1507), services/brain/Dockerfile and
# the voice gateway's two Dockerfiles (services/telephony-gateway/Dockerfile: the official
# golang build image, the one image A13 added; asterisk/Dockerfile: the stack's Alpine) (OWLETLY_IMAGES_FILES overrides
# the list; the tests do). The owletly images (${OWLETLY_IMAGE_PREFIX}/…, signed and verified by digest at deploy time,
# deploy.sh) and the locally built SMS tunnel, voice gateway and brain (the AI slot's llm-fake) are not references to
# pin here.
# Registries: Docker Hub, ghcr.io and quay.io anonymously over HTTPS (curl + jq); OWLETLY_IMAGES_RESOLVER=<command>
# replaces the lookup (`<command> <repository> <tag>` prints the digest; the tests use a fake).
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo="$(cd "$here/../.." && pwd)"

usage() { sed -n '2,25p' "$0" | sed 's/^# \{0,1\}//'; }

files=()
if [ -n "${OWLETLY_IMAGES_FILES:-}" ]; then
  # shellcheck disable=SC2206 # the override is a whitespace-separated list of paths without spaces
  files=($OWLETLY_IMAGES_FILES)
else
  files=("$here/compose.yml" "$here/mail/compose.yml" "$here/sms/compose.yml" "$repo/deploy/ai/compose.ai.yml"
    "$repo/deploy/voice/compose.voice.yml" "$repo/deploy/web/stack/compose.yml" "$here/rehearse.compose.yml" "$here/backup/Dockerfile" "$here/web.Dockerfile"
    "$repo/services/core/Dockerfile" "$repo/services/brain/Dockerfile" "$repo/services/telephony-gateway/Dockerfile" "$repo/services/telephony-gateway/asterisk/Dockerfile")
fi
for f in "${files[@]}"; do [ -f "$f" ] || { echo "images.sh: no such file: $f" >&2; exit 2; }; done

# The digest of <repository>:<tag> at its registry: the manifest list (index) digest, which is what `docker pull
# name:tag@sha256:…` expects for a multi-platform image and what `docker buildx imagetools inspect` prints.
resolve() { # repository tag
  local repository="$1" tag="$2" host path token registry accept
  if [ -n "${OWLETLY_IMAGES_RESOLVER:-}" ]; then "$OWLETLY_IMAGES_RESOLVER" "$repository" "$tag"; return; fi
  accept='application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.v2+json, application/vnd.oci.image.manifest.v1+json'
  case "$repository" in
    ghcr.io/*) host=ghcr.io; path="${repository#ghcr.io/}"
      token="$(curl -fsS "https://ghcr.io/token?service=ghcr.io&scope=repository:$path:pull" | jq -r .token)" ;;
    quay.io/*) host=quay.io; path="${repository#quay.io/}"
      token="$(curl -fsS "https://quay.io/v2/auth?service=quay.io&scope=repository:$path:pull" | jq -r .token)" ;;
    *.*/*) host="${repository%%/*}"; path="${repository#*/}"; token="" ;; # another registry: anonymous, no token service
    *) host="registry-1.docker.io"; path="$repository"; [[ "$path" == */* ]] || path="library/$path"
      token="$(curl -fsS "https://auth.docker.io/token?service=registry.docker.io&scope=repository:$path:pull" | jq -r .token)" ;;
  esac
  registry="https://$host"
  curl -fsSI ${token:+-H "Authorization: Bearer $token"} -H "Accept: $accept" "$registry/v2/$path/manifests/$tag" \
    | awk 'tolower($1)=="docker-content-digest:"{gsub("\r","",$2); print $2}'
}

# References in a file, one per line: "<line number> <repository> <tag> <digest or ->".
#   compose: `image: <ref>`; `${VAR:-<default>}` is read as its default (the server's env file may override it)
#   Dockerfile: `FROM <ref>` and `ARG NAME=<ref>` with a tag (an ARG-interpolated FROM is pinned through its ARG)
refs() { # file
  local f="$1" n raw ref
  while IFS= read -r line; do
    n="${line%%:*}"; raw="${line#*:}"
    case "$f" in
      *Dockerfile*) ref="$(sed -E 's/^[[:space:]]*(FROM|ARG)[[:space:]]+//; s/^[A-Za-z_][A-Za-z0-9_]*=//; s/[[:space:]]+(AS|as)[[:space:]].*$//; s/[[:space:]]+#.*$//; s/[[:space:]]*$//' <<<"$raw")" ;;
      *) ref="$(sed -E 's/^[[:space:]]*image:[[:space:]]*//; s/[[:space:]]+#.*$//; s/[[:space:]]*$//; s/^["'\'']//; s/["'\'']$//' <<<"$raw")" ;;
    esac
    # ${VAR:-default} → default (anywhere in the reference); a reference still holding a variable is not pinnable here
    while [[ "$ref" =~ \$\{[A-Za-z_][A-Za-z0-9_]*:-([^}]*)\} ]]; do ref="${ref/"${BASH_REMATCH[0]}"/${BASH_REMATCH[1]}}"; done
    # shellcheck disable=SC2016 # a literal "${": a reference still holding a variable
    case "$ref" in
      ''|*'${'*|owletly-local/*|*/owletly-*|owletly-*) continue ;; # own images: signed releases, verified by deploy.sh; owletly-brain:latest (llm-fake) is built here
    esac
    [[ "$ref" =~ ^([A-Za-z0-9][A-Za-z0-9._/-]*):([A-Za-z0-9][A-Za-z0-9._-]*)(@sha256:([0-9a-f]{64}))?$ ]] || {
      case "$f" in *Dockerfile*) [[ "$ref" =~ ^[a-z0-9] ]] || continue ;; esac # ARG lines that are not images (versions)
      echo "$n $ref - unparsable"; continue; }
    echo "$n ${BASH_REMATCH[1]} ${BASH_REMATCH[2]} ${BASH_REMATCH[4]:--}"
  done < <(case "$f" in
    *Dockerfile*) grep -nE '^[[:space:]]*(FROM[[:space:]]+[^$]|ARG[[:space:]]+[A-Za-z_][A-Za-z0-9_]*=[a-z0-9][A-Za-z0-9._/-]*:[A-Za-z0-9])' "$f" || true ;;
    *) grep -nE '^[[:space:]]*image:' "$f" || true ;;
  esac)
}

cmd_list() {
  local f n repository tag digest
  for f in "${files[@]}"; do
    while read -r n repository tag digest; do
      printf '%s:%s %s %s %s\n' "${f#"$repo"/}" "$n" "$repository" "$tag" "$digest"
    done < <(refs "$f")
  done
}

cmd_check() {
  local f n repository tag digest live bad=0 seen=0
  for f in "${files[@]}"; do
    while read -r n repository tag digest; do
      seen=$((seen + 1))
      if [ "$tag" = - ] || [ "$digest" = unparsable ]; then
        echo "${f#"$repo"/}:$n: $repository is not <name>:<tag>@sha256:<digest>"; bad=1; continue
      fi
      if [ "$digest" = - ]; then
        echo "${f#"$repo"/}:$n: $repository:$tag is not pinned by digest (deploy/prod/images.sh bump pins it)"; bad=1; continue
      fi
      if ! live="$(resolve "$repository" "$tag")" || [ -z "$live" ]; then
        echo "${f#"$repo"/}:$n: $repository:$tag could not be resolved at its registry"; bad=1; continue
      fi
      if [ "$live" != "sha256:$digest" ]; then
        echo "${f#"$repo"/}:$n: $repository:$tag moved: pinned sha256:$digest, the registry now serves $live (a deliberate bump is \`deploy/prod/images.sh bump\`; anything else is a re-pushed tag — stop and ask)"
        bad=1
      fi
    done < <(refs "$f")
  done
  [ "$seen" -gt 0 ] || { echo "images.sh: no image reference found" >&2; return 2; }
  [ "$bad" = 0 ] && echo "images.sh: $seen third-party image references pinned, every digest matches its tag"
  return "$bad"
}

cmd_bump() { # [image…]: only these repositories (any tag) when given
  local only=("$@") f n repository tag digest live changed=0 tmp
  for f in "${files[@]}"; do
    tmp="$(mktemp)"; cp "$f" "$tmp"
    while read -r n repository tag digest; do
      [ "$tag" != - ] && [ "$digest" != unparsable ] || { echo "${f#"$repo"/}:$n: $repository: not a pinnable reference, left alone" >&2; continue; }
      if [[ "$(sed -n "${n}p" "$f")" == *"\${"* ]]; then
        echo "${f#"$repo"/}:$n: $repository:$tag is a variable's default: write the reference literally, then bump (a variable could un-pin it)" >&2; continue
      fi
      if [ ${#only[@]} -gt 0 ]; then
        local want=0 o; for o in "${only[@]}"; do [ "$o" = "$repository" ] && want=1; done; [ "$want" = 1 ] || continue
      fi
      live="$(resolve "$repository" "$tag")" && [ -n "$live" ] || { echo "${f#"$repo"/}:$n: $repository:$tag could not be resolved" >&2; return 1; }
      [[ "$live" =~ ^sha256:[0-9a-f]{64}$ ]] || { echo "${f#"$repo"/}:$n: $repository:$tag: not a digest: $live" >&2; return 1; }
      if [ "$digest" = - ]; then
        # pin: add the digest right after the tag on that line, and only there
        sed -i -E "${n}s#(${repository//./\\.}:${tag//./\\.})([^@A-Za-z0-9._-]|$)#\\1@${live}\\2#" "$tmp"
        echo "${f#"$repo"/}:$n: $repository:$tag pinned to $live"; changed=$((changed + 1))
      elif [ "$live" != "sha256:$digest" ]; then
        sed -i -E "${n}s#(${repository//./\\.}:${tag//./\\.}@)sha256:${digest}#\\1${live}#" "$tmp"
        echo "${f#"$repo"/}:$n: $repository:$tag sha256:$digest → $live"; changed=$((changed + 1))
      fi
    done < <(refs "$f")
    if ! cmp -s "$f" "$tmp"; then cat "$tmp" >"$f"; fi
    rm -f "$tmp"
  done
  echo "images.sh: $changed reference(s) changed"
}

case "${1:-}" in
  list) cmd_list ;;
  check) cmd_check ;;
  bump) shift; cmd_bump "$@" ;;
  -h|--help|help|'') usage; [ -n "${1:-}" ] || exit 2 ;;
  *) echo "images.sh: unknown command $1" >&2; usage >&2; exit 2 ;;
esac
