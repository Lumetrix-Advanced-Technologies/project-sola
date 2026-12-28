#!/usr/bin/env bash
# Smoke test of a running stack through Caddy, exactly as a browser reaches it (kb/runbooks/deploy.md §6). Used after
# every deploy (deploy.sh) and by the rehearsal (rehearse.sh). Exit 0 only when every check passes.
#
#   deploy/prod/smoke.sh                         the production names on this server (127.0.0.1:443)
#   options (env): OWLETLY_ENV_FILE (default deploy/prod/.env), OWLETLY_SMOKE_ADDR (default 127.0.0.1),
#                  OWLETLY_SMOKE_CACERT (a CA file: the rehearsal's Caddy root), OWLETLY_COMPOSE_PROJECT
#   with a gate account it also signs in and loads the apps behind the gate:
#                  OWLETLY_SMOKE_GATE_USER, OWLETLY_SMOKE_GATE_PASSWORD, OWLETLY_SMOKE_GATE_TOTP_SECRET (base32; an admin)
#   An app this edge does not serve (OWLETLY_EDGE_SITE, _CONSOLE, _OPS or _CHECKOUT=off in the env file: an API-only or
#   admin edge, deploy.md §1.9) is not checked through this Caddy: its host is served elsewhere. When OWLETLY_DNS_<NAME>
#   says where (A:<ip>, the web stack's server, or CNAME:<target>, a static host or a CDN: deploy/prod/targets.sh,
#   hosting-topology.md DEP-13) it is checked there, as a browser reaches it: the page, the API it names, the gate in
#   front of a gated console or ops; otherwise its checks are listed as skip (smoke-test it where it is hosted, e.g.
#   deploy/web/stack/web.sh smoke). An app set to `web` (the web stack on this host, deploy.md §1.10) is checked through
#   this Caddy like one it serves itself. The API's answer to a browser's preflight from the console's origin (and from
#   the checkout's when that is hosted elsewhere, so cross-origin) is checked too.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
env_file="${OWLETLY_ENV_FILE:-$here/.env}"
get() { { grep -E "^$1=" "$env_file" || true; } | tail -n 1 | cut -d= -f2-; }
domain="$(get OWLETLY_DOMAIN)"
port_suffix="$(get OWLETLY_ORIGIN_PORT)"
port="${port_suffix#:}"; port="${port:-443}"
addr="${OWLETLY_SMOKE_ADDR:-127.0.0.1}"
[ -n "$domain" ] || { echo "smoke.sh: OWLETLY_DOMAIN missing in $env_file" >&2; exit 2; }

jar="$(mktemp)"; body="$(mktemp)"; hdrs="$(mktemp)"
trap 'rm -f "$jar" "$body" "$hdrs"' EXIT
failed=0
ok() { printf 'ok    %s\n' "$*"; }
bad() { printf 'FAIL  %s\n' "$*"; failed=1; }
skip() { printf 'skip  %s\n' "$*"; }
# whether this edge serves an app: OWLETLY_EDGE_<APP> as compose passes it to Caddy (unset or anything but off = on;
# web = through this Caddy too)
serves() { [ "$(get "OWLETLY_EDGE_$1")" != off ]; }
# shellcheck source=deploy/prod/targets.sh
. "$here/targets.sh"
# where an app this edge does not serve is hosted (targets.sh): an address, `dns` (a CNAME: public DNS) or '' (unknown)
elsewhere_at() { # NAME
  local t; t="$(target_of "$1")"
  case "$t" in A:*) t="${t#A:}"; printf '%s' "${t%%,*}" ;; CNAME:*) printf dns ;; esac
}
api_url="$(get OWLETLY_PUBLIC_API_URL)"; api_url="${api_url:-https://api.$domain$port_suffix}"

curl_opts=(-sS -m 20 -o "$body" -D "$hdrs" -w '%{http_code}' -b "$jar" -c "$jar")
for n in "${owletly_names[@]}"; do
  h="$(label_of "$n")."; [ "$h" = @. ] && h=""
  a="$(app_of "$n")" at="$addr"
  if [ -n "$a" ] && ! serves "$a"; then at="$(elsewhere_at "$n")"; [ "$at" = dns ] && at=""; fi
  [ -n "$at" ] && curl_opts+=(--resolve "${h}${domain}:${port}:${at}")
done
curl_opts+=(--resolve "mta-sts.${domain}:${port}:${addr}")
# a rehearsal's Caddy issues from its own CA (OWLETLY_CADDY_GLOBAL=local_certs): trust exactly that CA, read from Caddy
if [ -z "${OWLETLY_SMOKE_CACERT:-}" ] && [ "$(get OWLETLY_CADDY_GLOBAL)" = local_certs ]; then
  OWLETLY_SMOKE_CACERT="$(mktemp)"
  "$here/compose.sh" exec -T caddy cat /data/caddy/pki/authorities/local/root.crt >"$OWLETLY_SMOKE_CACERT" 2>/dev/null || true
fi
[ -n "${OWLETLY_SMOKE_CACERT:-}" ] && curl_opts+=(--cacert "$OWLETLY_SMOKE_CACERT")

url() { printf 'https://%s%s%s' "$1" "$domain" "$port_suffix"; }
# the status code; curl's -w already prints 000 when it cannot connect
fetch() { local c; c="$(curl "${curl_opts[@]}" "$@" 2>/dev/null)" || true; printf '%s' "${c:-000}"; }
# a header of the last answer, '' when it has none (never a failure: set -e would stop the test without a FAIL line)
header() { { grep -i "^$1:" "$hdrs" || true; } | head -n 1 | cut -d: -f2- | sed 's/^ //; s/\r$//'; }

expect() { # description, want status, url, [grep pattern in body]
  local what="$1" want="$2" u="$3" pat="${4:-}" code
  code="$(fetch "$u")"
  if [ "$code" != "$want" ]; then bad "$what: $u answered $code, want $want"; return; fi
  if [ -n "$pat" ] && ! grep -q "$pat" "$body"; then bad "$what: $u lacks '$pat'"; return; fi
  ok "$what ($code)"
}

# an app hosted elsewhere (OWLETLY_DNS_<NAME>): checked where it is, as a browser reaches it
elsewhere() { # NAME what host
  local at; at="$(elsewhere_at "$1")"
  [ -n "$at" ] || return 1
  printf 'note  %s (%s) is hosted elsewhere (%s): checked there\n' "$2" "$3" "$([ "$at" = dns ] && echo "CNAME, public DNS" || echo "$at")"
}
names_api() { # what host: the app's owletly-config.json names the API (deploy/web/configure.mjs ran on it)
  local code; code="$(fetch "$(url "$2")/owletly-config.json")"
  if [ "$code" = 200 ] && grep -q "\"apiUrl\": *\"$api_url\"" "$body"; then ok "$1's owletly-config.json names the API ($api_url)"
  else bad "$1's owletly-config.json ($code) does not name the API $api_url: run deploy/web/configure.mjs on it (web-hosting.md §3.3)"; fi
}
gated_at() { # what host: an anonymous visitor is sent to the gate's sign-in page
  local code loc
  code="$(fetch -H 'Accept: text/html' "$(url "$2")/")"; loc="$(header location)"
  if [ "$code" = 302 ] && [[ "$loc" == "https://auth.$domain"* ]]; then ok "$1 is behind the gate (302 to auth.)"
  else bad "$1: anonymous visitor got $code (location '$loc'), want 302 to the gate"; fi
}
preflight() { # what origin: the API answers a browser's preflight from a web app on another origin (CORS)
  local code
  code="$(fetch -X OPTIONS -H "Origin: $2" -H 'Access-Control-Request-Method: POST' -H 'Access-Control-Request-Headers: content-type' "$api_url/public/v1/identity/auth/login")"
  if [[ "$code" == 2?? ]] && [ "$(header access-control-allow-origin)" = "$2" ]; then ok "the API allows $1 ($2) cross-origin (preflight $code)"
  else bad "the API refused the preflight from $1 ($2): $code, Access-Control-Allow-Origin '$(header access-control-allow-origin)' (OWLETLY_CORS_ORIGINS, deploy.md §1.7)"; fi
}

echo "== smoke test of $domain via $addr:$port"
expect "API liveness" 200 "$(url api.)/healthz" '"status":"ok"'
expect "API keeps /readyz private" 404 "$(url api.)/readyz"
expect "API keeps /metrics private" 404 "$(url api.)/metrics"
expect "API never serves the ops API" 404 "$(url api.)/ops/v1/system"
if serves SITE; then
  expect "owletly.com site" 200 "$(url '')/" 'Lumetrix'
  expect "the tester agreement the console's sign-in links to" 200 "$(url '')/legal/alpha-tester-agreement/" 'Lumetrix'
  expect "an unknown page on owletly.com is a real 404" 404 "$(url '')/no-such-page/"
elif elsewhere APEX "the site" "$domain"; then
  expect "owletly.com site (hosted elsewhere)" 200 "$(url '')/" 'Lumetrix'
else
  skip "the site ($domain, www.): OWLETLY_EDGE_SITE=off, served elsewhere"
fi
if serves CHECKOUT; then
  expect "checkout (shopper pages, public)" 200 "$(url pay.)/" '<div id="root">'
  csp="$(header content-security-policy)"
  if [[ "$csp" == *"frame-ancestors 'none'"* ]]; then ok "checkout sends its CSP header with frame-ancestors"; else bad "checkout CSP header missing or without frame-ancestors"; fi
  if [ "$(header strict-transport-security)" = "max-age=31536000; includeSubDomains" ]; then ok "checkout sends HSTS"; else bad "checkout HSTS missing"; fi
  expect "checkout reaches core's public API on its own origin" 404 "$(url pay.)/public/v1/no-such-route" '"type"'
elif elsewhere PAY checkout pay.; then
  expect "checkout (shopper pages, hosted elsewhere)" 200 "$(url pay.)/" '<div id="root">'
  names_api checkout pay.
  checkout_origin="$(get OWLETLY_PUBLIC_BASE_URL)"; preflight "the checkout" "${checkout_origin:-https://pay.$domain$port_suffix}"
else
  skip "checkout (pay.): OWLETLY_EDGE_CHECKOUT=off, served elsewhere"
fi
console_origin="$(get OWLETLY_CONSOLE_URL)"; console_origin="${console_origin:-https://app.$domain$port_suffix}"
# the console is built against api. (cross-origin) wherever it is served
preflight "the console" "$console_origin"
expect "gate sign-in page" 200 "$(url auth.)/" 'Authelia\|authelia'
expect "MTA-STS policy for the mail server (RFC 8461)" 200 "$(url mta-sts.)/.well-known/mta-sts.txt" "mx: mail.$domain"
expect "status page (public, rendered by Caddy from the probes)" 200 "$(url status.)/" 'Owletly status'
if [ "$(header cache-control)" = "no-store" ]; then ok "status page is never cached"; else bad "status page Cache-Control is '$(header cache-control)', want no-store"; fi
# the console is behind the gate while OWLETLY_GATE_CONSOLE=on (the alpha) and served to everyone once it is off (the
# public beta, deploy.md §5); ops. and mon. stay gated either way
gated="mon."
if serves OPS; then gated="ops. $gated"
elif elsewhere OPS "the ops console" ops.; then
  gated_at "ops (hosted elsewhere)" ops.
  code="$(fetch "$(url ops.)/ops/v1/system")"
  if [ "$code" = 302 ] || [ "$code" = 401 ]; then ok "ops API (hosted elsewhere) refuses anonymous visitors at the gate ($code)"; else bad "ops API (hosted elsewhere) answered $code to an anonymous visitor"; fi
else skip "ops console (ops.): OWLETLY_EDGE_OPS=off, no ops console on this server (or one the web stack serves: OWLETLY_DNS_OPS says where)"; fi
# ops-api.<domain> (OWLETLY_EDGE_OPS_API=on): the ops API for an ops console on the web stack, behind the gate here
if [ "$(get OWLETLY_EDGE_OPS_API)" = on ]; then
  code="$(fetch "$(url ops-api.)/ops/v1/system")"
  if [ "$code" = 302 ] || [ "$code" = 401 ]; then ok "ops-api. refuses anonymous visitors at the gate ($code)"; else bad "ops-api. answered $code to an anonymous visitor, want the gate's 302 or 401"; fi
fi
# OWLETLY_GATE_REMOTE=on: auth. answers a web edge's forward-auth check for the host it names (app.), not for itself
if [ "$(get OWLETLY_GATE_REMOTE)" = on ]; then
  code="$(fetch -H 'Accept: text/html' -H "X-Forwarded-Proto: https" -H "X-Forwarded-Host: app.$domain$port_suffix" -H 'X-Forwarded-Uri: /' -H 'X-Forwarded-Method: GET' "$(url auth.)/api/authz/forward-auth")"
  # the gate lets everyone open auth. itself (200): a 200 here means it was asked about auth., not app.
  if [ "$code" = 302 ] || [ "$code" = 401 ]; then ok "the gate answers a remote edge's check for app. ($code, not auth.'s own 200)"
  else bad "auth./api/authz/forward-auth answered $code for an anonymous visitor of app.: a remote web edge would let everyone in (OWLETLY_GATE_REMOTE, Caddyfile gate_remote_on)"; fi
else
  # off: no other server may ask the gate, so a web edge set up to ask it serves nothing behind it (fails closed)
  expect "the gate refuses other servers' checks (OWLETLY_GATE_REMOTE=off)" 403 "$(url auth.)/api/authz/forward-auth"
fi
if ! serves CONSOLE; then
  if elsewhere APP console app.; then
    if [ "$(get OWLETLY_GATE_CONSOLE)" = off ]; then expect "console (hosted elsewhere) served ungated" 200 "$(url app.)/" '<div id="root">'; names_api console app.
    else gated_at "console (hosted elsewhere)" app.; fi
  elif [ "$(get OWLETLY_GATE_CONSOLE)" != off ] && getent hosts "app.$domain" >/dev/null 2>&1; then
    # the gate is this server's setting, but the web stack's edge (its own OWLETLY_GATE_CONSOLE) or a static host applies
    # it: whatever app.<domain> points at must send an anonymous visitor to the gate, so it is checked through public
    # DNS even without OWLETLY_DNS_APP (a name that does not resolve, such as a rehearsal's, is skipped)
    printf 'note  console (app.) is hosted elsewhere (public DNS; OWLETLY_DNS_APP unset): checked there, as the gate is on\n'
    gated_at "console (hosted elsewhere)" app.
  else skip "console (app.): OWLETLY_EDGE_CONSOLE=off, served elsewhere"; fi
elif [ "$(get OWLETLY_GATE_CONSOLE)" = off ]; then
  expect "console served ungated (OWLETLY_GATE_CONSOLE=off)" 200 "$(url app.)/" '<div id="root">'
else
  gated="app. $gated"
fi
for h in $gated; do
  code="$(fetch -H 'Accept: text/html' "$(url "$h")/")"
  loc="$(header location)"
  if [ "$code" = 302 ] && [[ "$loc" == "https://auth.$domain"* ]]; then ok "${h%.} is behind the gate (302 to auth.)"; else bad "${h%.}: anonymous visitor got $code (location '$loc'), want 302 to the gate"; fi
done
if serves OPS; then
  code="$(fetch "$(url ops.)/ops/v1/system")"
  if [ "$code" = 302 ] || [ "$code" = 401 ]; then ok "ops API refuses anonymous visitors at the gate ($code)"; else bad "ops API answered $code to an anonymous visitor"; fi
fi

if [ -n "${OWLETLY_SMOKE_GATE_USER:-}" ]; then
  echo "== signed in at the gate as $OWLETLY_SMOKE_GATE_USER"
  payload=$(printf '{"username":"%s","password":"%s","keepMeLoggedIn":false,"targetURL":"%s/"}' \
    "$OWLETLY_SMOKE_GATE_USER" "$OWLETLY_SMOKE_GATE_PASSWORD" "$(url ops.)")
  code="$(fetch -X POST -H 'Content-Type: application/json' --data "$payload" "$(url auth.)/api/firstfactor")"
  if [ "$code" = 200 ]; then ok "first factor accepted"; else bad "first factor: $code $(head -c 200 "$body")"; fi
  if [ -n "${OWLETLY_SMOKE_GATE_TOTP_SECRET:-}" ]; then
    totp="$(python3 - "$OWLETLY_SMOKE_GATE_TOTP_SECRET" <<'PY'
import base64, hashlib, hmac, struct, sys, time
key = base64.b32decode(sys.argv[1].upper() + "=" * (-len(sys.argv[1]) % 8))
h = hmac.new(key, struct.pack(">Q", int(time.time()) // 30), hashlib.sha1).digest()
o = h[-1] & 15
print("%06d" % ((struct.unpack(">I", h[o:o + 4])[0] & 0x7FFFFFFF) % 1000000))
PY
)"
    payload=$(printf '{"token":"%s","targetURL":"%s/"}' "$totp" "$(url ops.)")
    code="$(fetch -X POST -H 'Content-Type: application/json' --data "$payload" "$(url auth.)/api/secondfactor/totp")"
    if [ "$code" = 200 ]; then ok "second factor (TOTP) accepted"; else bad "second factor: $code $(head -c 200 "$body")"; fi
  fi
  if serves CONSOLE; then
    expect "console loads behind the gate" 200 "$(url app.)/" '<div id="root">'
    expect "console's hashed assets load" 200 "$(url app.)/$(grep -o 'assets/[^"]*\.js' "$body" | head -n 1)"
  fi
  if [ -n "${OWLETLY_SMOKE_GATE_TOTP_SECRET:-}" ]; then
    if serves OPS; then
      expect "ops console loads behind the gate" 200 "$(url ops.)/" '<div id="root">'
      expect "ops API reaches core through the gate (core asks for its own sign-in)" 401 "$(url ops.)/ops/v1/system" 'unauthorized\|unauthenticated'
    fi
    expect "monitoring (Grafana) loads behind the gate" 200 "$(url mon.)/api/health" 'database'
    expect "VictoriaMetrics UI behind the gate" 200 "$(url mon.)/vm/api/v1/query?query=up" '"status":"success"'
    expect "VictoriaLogs behind the gate" 200 "$(url mon.)/logs/select/logsql/query?query=*&limit=1"
    expect "Alertmanager behind the gate" 200 "$(url mon.)/alertmanager/-/ready"
  fi
fi

if [ "$failed" = 0 ]; then echo "smoke.sh: every check passed"; else echo "smoke.sh: some checks FAILED" >&2; exit 1; fi
