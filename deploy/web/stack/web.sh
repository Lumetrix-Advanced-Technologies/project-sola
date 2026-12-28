#!/usr/bin/env bash
# The web stack: the console, the checkout and the owletly.com site (and, if asked, ops) as static builds on an edge of
# their own, apart from the API (ADR-0034; kb/runbooks/deploy.md §1.10, kb/runbooks/web-hosting.md §3.4).
#
#   deploy/web/stack/web.sh check             the settings, and what web.sh derives from them (exit 1 on a problem)
#   deploy/web/stack/web.sh deploy v1.2.3     a server of its own: OWLETLY_VERSION in the env file, pull, the image's
#                                             signature (cosign, as deploy/prod/deploy.sh), up, Caddy reload, smoke
#   deploy/web/stack/web.sh up -d | ps | logs -f edge | down | …
#                                             docker compose with the project, the env file and the layout's file; after
#                                             `up -d` Caddy reloads, so a new release's header policy is served at once
#   deploy/web/stack/web.sh smoke             the names this edge serves, as a browser reaches them (a server of its own)
#
# Two layouts (OWLETLY_WEB_LAYOUT, else the env file's, else remote):
#   remote  a server of its own (or a VM): env file deploy/web/stack/.env (deploy/web/stack/.env.example), Caddy on
#           80/443 with its own certificates, the console and the checkout cross-origin to the API, the gate asked over
#           https at auth.<domain> (the API server sets OWLETLY_GATE_REMOTE=on)
#   local   the API server's host, a second compose project: `deploy/prod/compose.sh web up -d` runs this with the API
#           stack's own env file; the apps served are those set to `web` there (OWLETLY_EDGE_<APP>=web)
#
# The env file is the only source of settings (the shell's OWLETLY_* variables are dropped, as deploy/prod/compose.sh
# does). Control variables: OWLETLY_WEB_ENV_FILE, OWLETLY_WEB_LAYOUT, OWLETLY_WEB_PROJECT (default owletly-web),
# OWLETLY_WEB_NETWORK (local: the shared network, set by compose.sh); for tests OWLETLY_WEB_DOCKER and OWLETLY_WEB_CURL;
# for smoke OWLETLY_WEB_SMOKE_ADDR (default 127.0.0.1), OWLETLY_WEB_SMOKE_API_ADDR (resolve the API's and the gate's
# hosts there), OWLETLY_WEB_SMOKE_CACERT.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
env_file="${OWLETLY_WEB_ENV_FILE:-$here/.env}"
project="${OWLETLY_WEB_PROJECT:-owletly-web}"
DOCKER="${OWLETLY_WEB_DOCKER:-docker}"
CURL="${OWLETLY_WEB_CURL:-curl}"

die() { echo "web.sh: $*" >&2; exit 2; }
[ -f "$env_file" ] || die "$env_file does not exist: copy deploy/web/stack/.env.example (a server of its own) or run deploy/prod/compose.sh web (the API's host)"
get() { { grep -E "^$1=" "$env_file" || true; } | tail -n 1 | cut -d= -f2-; }

while IFS= read -r v; do
  case "$v" in
    OWLETLY_WEB_ENV_FILE|OWLETLY_WEB_LAYOUT|OWLETLY_WEB_PROJECT|OWLETLY_WEB_NETWORK|OWLETLY_WEB_DOCKER|OWLETLY_WEB_CURL|OWLETLY_WEB_SMOKE_*) ;;
    *) unset "$v" ;;
  esac
done < <(compgen -e | grep -E '^OWLETLY_' || true)

# ───────────────────────── settings ─────────────────────────
domain="$(get OWLETLY_DOMAIN)"
port="$(get OWLETLY_ORIGIN_PORT)"
layout="${OWLETLY_WEB_LAYOUT:-$(get OWLETLY_WEB_LAYOUT)}"; layout="${layout:-remote}"
api="$(get OWLETLY_PUBLIC_API_URL)"; api="${api:-https://api.$domain$port}"
console_url="$(get OWLETLY_CONSOLE_URL)"; console_url="${console_url:-https://app.$domain$port}"
checkout_url="$(get OWLETLY_PUBLIC_BASE_URL)"; checkout_url="${checkout_url:-https://pay.$domain$port}"
site_url="https://$domain$port"
gate_console="$(get OWLETLY_GATE_CONSOLE)"; gate_console="${gate_console:-on}"
problems=()
problem() { problems+=("$1"); }
switch() { # NAME DEFAULT → on|off (check_settings names a bad value)
  local v; v="$(get "$1")"; v="${v:-$2}"
  case "$v" in on|off) printf '%s' "$v" ;; *) printf '%s' "$2" ;; esac
}
web_of() { [ "$(get "OWLETLY_EDGE_$1")" = web ] && echo on || echo off; }

site=off console=off checkout=off ops_mode=off console_gate=off scheme="" wport="" global="" trusted="" checkout_api="" gate_url="" ops_upstream=""
case "$layout" in
  remote)
    site="$(switch OWLETLY_WEB_SITE on)"; console="$(switch OWLETLY_WEB_CONSOLE on)"; checkout="$(switch OWLETLY_WEB_CHECKOUT on)"
    ops="$(switch OWLETLY_WEB_OPS off)"
    ops_mode=off; [ "$ops" = on ] && ops_mode=remote
    console_gate=off; [ "$gate_console" != off ] && console_gate=remote
    scheme="" wport="" global="$(get OWLETLY_CADDY_GLOBAL)" trusted="$(get OWLETLY_WEB_TRUSTED_PROXIES)"
    checkout_api="$api"
    gate_url="$(get OWLETLY_WEB_GATE_URL)"; gate_url="${gate_url:-https://auth.$domain$port}"
    ops_upstream="$(get OWLETLY_WEB_OPS_API_UPSTREAM)"; ops_upstream="${ops_upstream:-https://ops-api.$domain$port}"
    ;;
  local)
    # the apps the API's edge forwards here; it holds the names, the certificates, the gate and the API routes, so the
    # checkout and ops stay same-origin (its pay. and ops. route /public, /hooks, /v1 and /ops to core)
    site="$(web_of SITE)" console="$(web_of CONSOLE)" checkout="$(web_of CHECKOUT)"
    ops_mode=off; [ "$(web_of OPS)" = on ] && ops_mode=static
    console_gate=off
    scheme="http://" wport=":8080" global="auto_https off" trusted="private_ranges"
    checkout_api=""
    gate_url="" ops_upstream=""
    ;;
  *) problem "OWLETLY_WEB_LAYOUT must be remote or local, not '$layout'" ;;
esac

origin_ok() { [[ "$1" =~ ^https://[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+(:[0-9]{2,5})?$ ]]; }
check_settings() {
  [[ "$domain" =~ ^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$ ]] || problem "OWLETLY_DOMAIN '$domain' is not a domain name"
  [[ -z "$port" || "$port" =~ ^:[0-9]{2,5}$ ]] || problem "OWLETLY_ORIGIN_PORT must be empty or like :18443"
  [ -n "$(get OWLETLY_IMAGE_PREFIX)" ] || problem "OWLETLY_IMAGE_PREFIX is empty (the registry prefix of the owletly-web image, as on the API server)"
  [ -n "$(get OWLETLY_VERSION)" ] || problem "OWLETLY_VERSION is empty (web.sh deploy <tag> sets it)"
  local n v
  for n in OWLETLY_GATE_CONSOLE OWLETLY_WEB_SITE OWLETLY_WEB_CONSOLE OWLETLY_WEB_CHECKOUT OWLETLY_WEB_OPS; do
    v="$(get "$n")"
    case "$v" in ""|on|off) ;; *) problem "$n must be on or off, not '$v'" ;; esac
  done
  origin_ok "$api" || problem "the API's origin '$api' (OWLETLY_PUBLIC_API_URL) must be an https origin with no path"
  origin_ok "$console_url" || problem "OWLETLY_CONSOLE_URL '$console_url' must be an https origin with no path"
  origin_ok "$checkout_url" || problem "OWLETLY_PUBLIC_BASE_URL '$checkout_url' must be an https origin with no path"
  if [ "$layout" = remote ]; then
    # the gate's rules name app.<domain>, and its cookie is set on <domain>: a gated console elsewhere is never let in
    if [ "$console" = on ] && [ "$console_gate" = remote ] && [ "$console_url" != "https://app.$domain$port" ]; then
      problem "a gated console must be served as https://app.$domain$port (the gate's rule and cookie domain), not $console_url: set OWLETLY_GATE_CONSOLE=off only by the founders' decision (hosting-topology DEP-7)"
    fi
    origin_ok "$gate_url" || problem "OWLETLY_WEB_GATE_URL '$gate_url' must be an https origin"
    [ "$ops_mode" != remote ] || origin_ok "$ops_upstream" || problem "OWLETLY_WEB_OPS_API_UPSTREAM '$ops_upstream' must be an https origin"
    [ -z "$(get OWLETLY_WEB_TRUSTED_PROXIES)" ] || [[ "$(get OWLETLY_WEB_TRUSTED_PROXIES)" =~ ^[0-9a-f:./\ _a-z]+$ ]] || problem "OWLETLY_WEB_TRUSTED_PROXIES: space separated CIDRs (or private_ranges)"
  elif [ "$layout" = local ]; then
    [ -n "${OWLETLY_WEB_NETWORK:-}" ] || problem "the local layout runs through the API stack: deploy/prod/compose.sh web …"
  fi
}
check_settings
# nothing to serve: a stack being taken down (down, ps, logs) is fine, one being brought up is not
case "${1:-}" in
  up|deploy|check|config)
    [ "$site$console$checkout$ops_mode" != offoffoffoff ] || problem "this web stack serves no app (remote: OWLETLY_WEB_SITE, _CONSOLE, _CHECKOUT, _OPS; local: OWLETLY_EDGE_<APP>=web)" ;;
esac

export OWLETLY_WEB_API_URL="$api" OWLETLY_WEB_CHECKOUT_API_URL="$checkout_api" OWLETLY_WEB_CONSOLE_URL="$console_url" \
  OWLETLY_WEB_SITE_URL="$site_url" OWLETLY_WEB_CHECKOUT_URL="$checkout_url" OWLETLY_WEB_GLOBAL="$global" \
  OWLETLY_WEB_SCHEME="$scheme" OWLETLY_WEB_PORT="$wport" OWLETLY_WEB_SITE="$site" OWLETLY_WEB_CONSOLE="$console" \
  OWLETLY_WEB_CHECKOUT="$checkout" OWLETLY_WEB_OPS_MODE="$ops_mode" OWLETLY_WEB_CONSOLE_GATE="$console_gate" \
  OWLETLY_WEB_GATE_URL="$gate_url" OWLETLY_WEB_OPS_API_UPSTREAM="$ops_upstream" OWLETLY_WEB_TRUSTED_PROXIES="$trusted"
files=(-f "$here/compose.yml" -f "$here/compose.$layout.yml")
compose() { "$DOCKER" compose --project-name "$project" --project-directory "$here" --env-file "$env_file" "${files[@]}" "$@"; }

report() {
  echo "web stack ($layout layout, project $project, env file $env_file)"
  printf '  %-28s %s\n' "site ($domain)" "$site" "console (app.)" "$console$([ "$console" = on ] && echo ", gate $console_gate")" \
    "checkout (pay.)" "$checkout" "ops (ops.)" "$ops_mode" "API" "$api" "the checkout's API" "${checkout_api:-(its own origin)}"
  [ "$layout" = remote ] && printf '  %-28s %s\n' "gate (forward-auth)" "$gate_url" "ops API" "$([ "$ops_mode" = remote ] && echo "$ops_upstream" || echo -)"
  ungated_note
  return 0
}
# OWLETLY_GATE_CONSOLE is set on both servers: the API server's decides (its smoke.sh checks app. as browsers reach it),
# this one's applies it. Off here while on there serves the console to everyone, which nothing on this server can see.
ungated_note() {
  if [ "$layout" = remote ] && [ "$console" = on ] && [ "$console_gate" = off ]; then
    echo "note  the console is served without the gate (OWLETLY_GATE_CONSOLE=off): right only once the API server has OWLETLY_GATE_CONSOLE=off too (the public beta, kb/runbooks/deploy.md §5); while it is on there, its smoke.sh fails on this console"
  fi
}
if [ "${#problems[@]}" -gt 0 ]; then
  printf 'web.sh: %s\n' "${problems[@]}" >&2
  exit "$([ "${1:-}" = check ] && echo 1 || echo 2)"
fi

# Caddy reads each release's site.caddy and root.caddy at start or reload only (the admin API may need a moment after a
# start). Until it reloads it serves the previous release whole, its files under its own headers (root.caddy pins them),
# so a failed reload leaves the edge consistent but a release behind: web.sh exits non-zero and says how to finish.
reload_cmd=(exec -T edge caddy reload --config /etc/caddy/Caddyfile --adapter caddyfile)
reload() {
  local i
  for i in 1 2 3 4 5; do
    if compose "${reload_cmd[@]}" >/dev/null 2>&1; then echo "web.sh: Caddy reloaded"; return 0; fi
    sleep "$i"
  done
  local me="deploy/web/stack/web.sh" check="deploy/web/stack/web.sh smoke"
  [ "$layout" = local ] && me="deploy/prod/compose.sh web" check="deploy/prod/smoke.sh"
  echo "web.sh: Caddy did not reload: the edge still serves the previous release (its files and its headers), not the one just made current. Find the cause ($me logs edge; $me ${reload_cmd[*]} shows Caddy's error), then run $me ${reload_cmd[*]} (or $me up -d) and $check (kb/runbooks/deploy.md §1.10)" >&2
  return 1
}

# ───────────────────────── smoke ─────────────────────────
smoke() {
  local addr="${OWLETLY_WEB_SMOKE_ADDR:-127.0.0.1}" bind p body hdrs failed=0 code loc csp
  bind="$(get OWLETLY_WEB_HTTPS_BIND)"; p="${bind##*:}"; p="${p:-443}"
  body="$(mktemp)"; hdrs="$(mktemp)"
  # shellcheck disable=SC2064 # the paths are fixed now
  trap "rm -f '$body' '$hdrs'" RETURN
  local opts=(-sS -m 20 -o "$body" -D "$hdrs" -w '%{http_code}')
  for h in "" www. app. pay. ops.; do opts+=(--resolve "$h$domain:$p:$addr"); done
  if [ -n "${OWLETLY_WEB_SMOKE_API_ADDR:-}" ]; then # the API's origin and the gate's are the API server's
    local o h hp
    for o in "$api" "$gate_url"; do
      [ -n "$o" ] || continue
      h="${o#https://}" hp=443
      if [[ "$h" == *:* ]]; then hp="${h##*:}"; h="${h%:*}"; fi
      opts+=(--resolve "$h:$hp:$OWLETLY_WEB_SMOKE_API_ADDR")
    done
  fi
  [ -z "${OWLETLY_WEB_SMOKE_CACERT:-}" ] || opts+=(--cacert "$OWLETLY_WEB_SMOKE_CACERT")
  ok() { printf 'ok    %s\n' "$*"; }
  bad() { printf 'FAIL  %s\n' "$*"; failed=1; }
  fetch() { local c; c="$("$CURL" "${opts[@]}" "$@" 2>/dev/null)" || true; printf '%s' "${c:-000}"; }
  header() { { grep -i "^$1:" "$hdrs" || true; } | head -n 1 | cut -d: -f2- | sed 's/^ //; s/\r$//'; }
  url() { printf 'https://%s%s%s' "$1" "$domain" "$([ "$p" = 443 ] && echo "$port" || echo ":$p")"; }
  expect() { # what status url [pattern]
    code="$(fetch "$3")"
    if [ "$code" != "$2" ]; then bad "$1: $3 answered $code, want $2"; return 1; fi
    if [ -n "${4:-}" ] && ! grep -q -- "$4" "$body"; then bad "$1: $3 lacks '$4'"; return 1; fi
    ok "$1 ($code)"
  }
  gated() { # what host
    code="$(fetch -H 'Accept: text/html' "$(url "$2")/")"; loc="$(header location)"
    if [ "$code" = 302 ] && [[ "$loc" == "https://auth.$domain"* ]]; then ok "$1 is behind the API server's gate (302 to auth.)"
    else bad "$1: an anonymous visitor got $code (location '$loc'), want 302 to https://auth.$domain (OWLETLY_GATE_REMOTE=on on the API server?)"; fi
  }
  configured() { # what host want-api: the page's API tag and its runtime file name the API
    if expect "$1" 200 "$(url "$2")/" '<div id="root">'; then
      csp="$(header content-security-policy)"
      if [[ "$csp" == *"frame-ancestors 'none'"* ]]; then ok "$1 sends its CSP header"; else bad "$1: CSP header missing or without frame-ancestors"; fi
      if grep -q "name=\"owletly-api-origin\" content=\"$3\"" "$body"; then ok "$1's page names the API ${3:-(its own origin)}"; else bad "$1's page does not name the API '$3' (deploy/web/configure.mjs did not run on it)"; fi
    fi
    if expect "$1's runtime file" 200 "$(url "$2")/owletly-config.json" && grep -q "\"apiUrl\": *\"$3\"" "$body"; then ok "$1's owletly-config.json names the API"
    else bad "$1's owletly-config.json does not name the API '$3'"; fi
  }
  preflight() { # what origin: the API answers a browser's preflight from that origin
    code="$(fetch -X OPTIONS -H "Origin: $2" -H 'Access-Control-Request-Method: POST' -H 'Access-Control-Request-Headers: content-type' "$api/public/v1/identity/auth/login")"
    if [[ "$code" == 2?? ]] && [ "$(header access-control-allow-origin)" = "$2" ]; then ok "the API allows $1 ($2) cross-origin"
    else bad "the API refused the preflight from $2 ($code, Access-Control-Allow-Origin '$(header access-control-allow-origin)'): add it to OWLETLY_CORS_ORIGINS on the API server"; fi
  }
  remote_gate() { # the API server's gate answers this edge's check for the console's host (OWLETLY_GATE_REMOTE=on there)
    code="$(fetch -H 'Accept: text/html' -H 'X-Forwarded-Proto: https' -H "X-Forwarded-Host: app.$domain$port" -H 'X-Forwarded-Uri: /' -H 'X-Forwarded-Method: GET' "$gate_url/api/authz/forward-auth")"
    case "$code" in
      302|401) ok "the API server's gate answers this edge's checks ($gate_url, $code)" ;;
      403) bad "the API server's gate refuses this edge's checks (403): set OWLETLY_GATE_REMOTE=on there (kb/runbooks/deploy.md §1.10); until then nothing behind the gate is served here" ;;
      200) bad "the API server's gate let an anonymous visitor of app. in (200): it was asked about auth. itself (OWLETLY_GATE_REMOTE, the API's Caddyfile gate_remote_on)" ;;
      *) bad "the API server's gate ($gate_url) answered $code: nothing behind the gate is served here while it does not answer" ;;
    esac
  }
  echo "== web stack smoke test of $domain via $addr:$p"
  if [ "$console_gate" = remote ] || [ "$ops_mode" = remote ]; then remote_gate; fi
  if [ "$site" = on ]; then
    expect "owletly.com site" 200 "$(url '')/" 'Lumetrix' || true
    expect "an unknown page is a real 404" 404 "$(url '')/no-such-page/" || true
  fi
  if [ "$checkout" = on ]; then configured checkout pay. "$checkout_api"; preflight "the checkout" "$checkout_url"; fi
  if [ "$console" = on ]; then
    if [ "$console_gate" = remote ]; then gated console app.; else ungated_note; configured console app. "$api"; fi
    preflight "the console" "$console_url"
  fi
  if [ "$ops_mode" = remote ]; then
    gated ops ops.
    code="$(fetch "$(url ops.)/ops/v1/system")"
    if [ "$code" = 302 ] || [ "$code" = 401 ]; then ok "the ops API refuses anonymous visitors ($code)"; else bad "the ops API answered $code to an anonymous visitor"; fi
  fi
  if [ "$failed" = 0 ]; then echo "web.sh smoke: every check passed"; else echo "web.sh smoke: some checks FAILED" >&2; return 1; fi
}

# ───────────────────────── deploy ─────────────────────────
set_version() {
  local tmp; tmp="$(mktemp "$(dirname "$env_file")/.env.XXXXXX")"
  chmod 600 "$tmp"
  { grep -vE '^OWLETLY_VERSION=' "$env_file" || true; echo "OWLETLY_VERSION=$1"; } >"$tmp"
  mv "$tmp" "$env_file"
}
verify_image() { # the owletly-web image of the tag carries the release workflow's keyless signature (security.md §11)
  if [ "$(get OWLETLY_VERIFY_SIGNATURES)" = off ]; then echo "web.sh: WARNING the image signature is NOT verified (OWLETLY_VERIFY_SIGNATURES=off)" >&2; return 0; fi
  command -v cosign >/dev/null 2>&1 || { echo "web.sh: cosign is not installed (deploy/prod/provision.sh installs the pinned version)" >&2; return 1; }
  local repo img ref identity
  repo="$(get OWLETLY_RELEASE_REPOSITORY)"
  [[ "$repo" =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$ ]] || { echo "web.sh: set OWLETLY_RELEASE_REPOSITORY=<owner>/<repository> in $env_file" >&2; return 1; }
  identity="^https://github\\.com/${repo//./\\.}/\\.github/workflows/release\\.yml@refs/tags/v"
  img="$(get OWLETLY_IMAGE_PREFIX)/owletly-web:$1"
  ref="$(grep -m1 -F "${img%:*}@sha256:" <<<"$("$DOCKER" image inspect --format '{{range .RepoDigests}}{{println .}}{{end}}' "$img" 2>/dev/null)" || true)"
  [ -n "$ref" ] || { echo "web.sh: $img has no registry digest (not pulled?)" >&2; return 1; }
  cosign verify --certificate-identity-regexp "$identity" --certificate-oidc-issuer https://token.actions.githubusercontent.com "$ref" >/dev/null \
    || { echo "web.sh: $ref has no valid signature from $repo's release workflow" >&2; return 1; }
  echo "web.sh: signature verified: $ref"
}
deploy() {
  local tag="${1:-}"
  [[ "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+([.-][0-9A-Za-z.-]+)?$ ]] || die "deploy <tag>: a release tag such as v1.2.3"
  [ "$layout" = remote ] || die "the local layout follows the API stack's release: deploy/prod/deploy.sh $tag deploys both"
  set_version "$tag"
  export OWLETLY_VERSION="$tag"
  if [ "$(get OWLETLY_IMAGES)" = local ]; then
    echo "web.sh: WARNING local images (OWLETLY_IMAGES=local): not pulled, signature NOT verified" >&2
  else
    compose pull --quiet || die "pulling the images of $tag failed (registry login?)"
    verify_image "$tag" || die "the owletly-web image of $tag did not pass the signature check: not deploying"
  fi
  compose up -d --no-build --pull never --remove-orphans || die "the web stack did not come up with $tag (web.sh logs stage configure edge)"
  reload
  smoke
}

case "${1:-}" in
  check) report; echo "web.sh: the settings are fine" ;;
  smoke) [ "$layout" = remote ] || die "smoke: the local layout is smoke-tested through the API's edge (deploy/prod/smoke.sh)"; smoke ;;
  deploy) shift; deploy "$@" ;;
  "") die "usage: web.sh check | deploy <tag> | smoke | <docker compose arguments>" ;;
  up)
    compose "$@"
    case " $* " in *" -d "*|*" --detach "*|*" --wait "*) reload ;; esac ;;
  *) compose "$@" ;;
esac
