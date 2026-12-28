#!/usr/bin/env bash
# The web apps as release artefacts, apart from the edge image (kb/architecture/hosting-topology.md WEB-6, DEP-6;
# kb/runbooks/web-hosting.md §3.3): each app's files taken out of an owletly-web image and packed with its host
# configs, so a static host, a CDN or an edge of its own serves exactly the files that image carries (the same bytes,
# not a second build), and a front-end release or rollback is an upload instead of an edge deploy.
#
#   deploy/web/release.sh <out-dir> --image <ref> [--version v1.2.3]
#
#   <ref>      an owletly-web image (deploy/prod/web.Dockerfile): the release's, by digest
#              (ghcr.io/<owner>/owletly-web@sha256:…), or one built here (docker build -f deploy/prod/web.Dockerfile
#              --build-arg VERSION=v1.2.3 -t owletly-web:local .). Pulled when it is not on this machine.
#   --version  the archives' names; default: the image's org.opencontainers.image.version label
#
# writes into <out-dir>:
#
#   owletly-web-<app>-<version>.tar.gz   for site, console, ops and checkout:
#     <app>/dist/       the image's /srv/owletly/<app>: the build, with owletly-config.json (console, ops, checkout),
#                       the runtime configuration
#     <app>/hosts/      the image's /etc/caddy/apps/<app>: the host configs that build wrote (OWLETLY_EDGE_OUT):
#                       _headers, nginx.conf, Caddyfile, envoy.yaml and site.caddy, for the image's domain
#     <app>/configure.mjs  (console, ops, checkout) points the build at another API or other app URLs on the host,
#                       policy included: node configure.mjs dist --api-url https://api.example.com --hosts hosts
#   SHA256SUMS           the checksums of the archives
#
# Ops is packed too, but only an edge of the API's own server can serve it: its API is routed only through
# ops.<domain> there (kb/runbooks/deploy.md §1.9).
#
# The image says which Meta policy its console was built with (label org.owletly.web-meta, web.Dockerfile). With
# off (the alpha, founders NEW-15) the archives are refused when the console's page or host configs still admit
# Meta's origins, the same guard the image's build applies, so a CDN never ships a policy the image refuses. An image
# without the label (built before 2026-12-28) is refused.
# The release workflow (.github/workflows/release.yml, job web-build) runs this on the image it has just pushed; job
# web signs each archive with cosign and attaches it to the GitHub release. OWLETLY_WEB_DOCKER names the docker to run
# (deploy/prod/tests/run.sh passes a fake one).
set -euo pipefail

die() { echo "release.sh: $*" >&2; exit 2; }
out=""
image=""
version=""
while [ $# -gt 0 ]; do
  case "$1" in
    --image) [ $# -ge 2 ] || die "--image needs a value"; image="$2"; shift 2 ;;
    --image=*) image="${1#*=}"; shift ;;
    --version) [ $# -ge 2 ] || die "--version needs a value"; version="$2"; shift 2 ;;
    --version=*) version="${1#*=}"; shift ;;
    -h|--help) sed -n '2,/^set -euo/p' "$0" | sed '$d; s/^# \{0,1\}//'; exit 0 ;;
    -*) die "unknown option $1" ;;
    *) [ -z "$out" ] || die "one <out-dir> only"; out="$1"; shift ;;
  esac
done
[ -n "$out" ] && [ -n "$image" ] || die "usage: release.sh <out-dir> --image <ref> [--version v1.2.3]"
case "$image" in *[!A-Za-z0-9._:/@-]*|-*) die "bad --image: $image" ;; esac
docker="${OWLETLY_WEB_DOCKER:-docker}"

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
mkdir -p "$out"
out="$(cd "$out" && pwd)"
work="$(mktemp -d)"
cid=""
cleanup() { [ -z "$cid" ] || "$docker" rm -f "$cid" >/dev/null 2>&1 || true; rm -rf "$work"; }
trap cleanup EXIT

# a stopped container of the image: its files are copied out, nothing in it runs
cid="$("$docker" create "$image")" || die "cannot create a container of $image"
label() { "$docker" inspect --format "{{ index .Config.Labels \"$1\" }}" "$cid" 2>/dev/null || true; }
[ -n "$version" ] || version="$(label org.opencontainers.image.version)"
case "$version" in *[!A-Za-z0-9._+-]*|""|"<no value>") die "bad --version: '$version' (pass --version, or label the image)" ;; esac
meta="$(label org.owletly.web-meta)"
case "$meta" in on|off) ;; *) die "$image does not say its console's Meta policy (label org.owletly.web-meta): rebuild it with this release's deploy/prod/web.Dockerfile" ;; esac

archives=()
for app in site console ops checkout; do
  stage="$work/stage/$app"
  mkdir -p "$stage"
  "$docker" cp "$cid:/srv/owletly/$app" "$stage/dist" >/dev/null || die "$app: $image has no /srv/owletly/$app"
  "$docker" cp "$cid:/etc/caddy/apps/$app" "$stage/hosts" >/dev/null || die "$app: $image has no /etc/caddy/apps/$app"
  [ -s "$stage/dist/index.html" ] || die "$app: the image's build has no index.html"
  [ -s "$stage/hosts/site.caddy" ] || die "$app: the image has no host configs for it"
  if [ "$app" != site ]; then
    [ -s "$stage/dist/owletly-config.json" ] || die "$app: the image's build has no owletly-config.json"
    grep -q '<meta name="owletly-api-origin" content="' "$stage/dist/index.html" || die "$app: the image's index.html names no API (<meta name=\"owletly-api-origin\">): configure.mjs could not point it elsewhere"
    cp "$here/configure.mjs" "$stage/configure.mjs"
  fi
  # NEW-15: with Meta's script left out, no policy of the console may admit its origins (as web.Dockerfile checks)
  if [ "$meta" = off ] && [ "$app" = console ] && grep -rlq facebook "$stage/dist/index.html" "$stage/hosts"; then
    die "the image says OWLETLY_WEB_META=off but the console's policy still admits Meta's origins ($(grep -rl facebook "$stage/dist/index.html" "$stage/hosts" | sed "s#^$work/stage/##" | tr '\n' ' '))"
  fi
  name="owletly-web-$app-$version.tar.gz"
  # reproducible: sorted names, fixed owner, mode bits as in the image, fixed time, no extended attributes
  tar --sort=name --owner=0 --group=0 --numeric-owner --mtime='2000-01-01 00:00:00Z' --no-xattrs \
    -C "$work/stage" -cf - "$app" | gzip -n >"$out/$name"
  archives+=("$name")
done
(cd "$out" && sha256sum "${archives[@]}" >SHA256SUMS)
echo "release.sh: ${#archives[@]} archives of $image (version $version, Meta $meta) and SHA256SUMS in $out"
