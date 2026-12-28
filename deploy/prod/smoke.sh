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
#   admin edge, deploy.md §1.9) is not checked here: its host is served elsewhere, so this Caddy has no site for it.
#   Its checks are listed as skip; smoke-test that host where it is hosted.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
env_file="${OWLETLY_ENV_FILE:-$here/.env}"
get() { grep -E "^$1=" "$env_file" | tail -n 1 | cut -d= -f2-; }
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
# whether this edge serves an app: OWLETLY_EDGE_<APP> as compose passes it to Caddy (unset or anything but off = on)
serves() { [ "$(get "OWLETLY_EDGE_$1")" != off ]; }

curl_opts=(-sS -m 20 -o "$body" -D "$hdrs" -w '%{http_code}' -b "$jar" -c "$jar")
for h in "" www. app. ops. pay. api. auth. mon. mta-sts. status.; do curl_opts+=(--resolve "${h}${domain}:${port}:${addr}"); done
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

echo "== smoke test of $domain via $addr:$port"
expect "API liveness" 200 "$(url api.)/healthz" '"status":"ok"'
expect "API keeps /readyz private" 404 "$(url api.)/readyz"
expect "API keeps /metrics private" 404 "$(url api.)/metrics"
expect "API never serves the ops API" 404 "$(url api.)/ops/v1/system"
if serves SITE; then
  expect "owletly.com site" 200 "$(url '')/" 'Lumetrix'
  expect "the tester agreement the console's sign-in links to" 200 "$(url '')/legal/alpha-tester-agreement/" 'Lumetrix'
  expect "an unknown page on owletly.com is a real 404" 404 "$(url '')/no-such-page/"
else
  skip "the site ($domain, www.): OWLETLY_EDGE_SITE=off, served elsewhere"
fi
if serves CHECKOUT; then
  expect "checkout (shopper pages, public)" 200 "$(url pay.)/" '<div id="root">'
  csp="$(header content-security-policy)"
  if [[ "$csp" == *"frame-ancestors 'none'"* ]]; then ok "checkout sends its CSP header with frame-ancestors"; else bad "checkout CSP header missing or without frame-ancestors"; fi
  if [ "$(header strict-transport-security)" = "max-age=31536000; includeSubDomains" ]; then ok "checkout sends HSTS"; else bad "checkout HSTS missing"; fi
  expect "checkout reaches core's public API on its own origin" 404 "$(url pay.)/public/v1/no-such-route" '"type"'
else
  skip "checkout (pay.): OWLETLY_EDGE_CHECKOUT=off, served elsewhere"
fi
expect "gate sign-in page" 200 "$(url auth.)/" 'Authelia\|authelia'
expect "MTA-STS policy for the mail server (RFC 8461)" 200 "$(url mta-sts.)/.well-known/mta-sts.txt" "mx: mail.$domain"
expect "status page (public, rendered by Caddy from the probes)" 200 "$(url status.)/" 'Owletly status'
if [ "$(header cache-control)" = "no-store" ]; then ok "status page is never cached"; else bad "status page Cache-Control is '$(header cache-control)', want no-store"; fi
# the console is behind the gate while OWLETLY_GATE_CONSOLE=on (the alpha) and served to everyone once it is off (the
# public beta, deploy.md §5); ops. and mon. stay gated either way
gated="mon."
if serves OPS; then gated="ops. $gated"; else skip "ops console (ops.): OWLETLY_EDGE_OPS=off, no ops console on this server (it cannot be hosted elsewhere)"; fi
if ! serves CONSOLE; then
  skip "console (app.): OWLETLY_EDGE_CONSOLE=off, served elsewhere"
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
