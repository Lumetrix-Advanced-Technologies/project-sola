#!/usr/bin/env bash
# The OWASP ZAP baseline (spider plus passive scan, zap-baseline.py) against a running rehearsal stack, one public host
# at a time (kb/runbooks/security-testing.md §2; beta E11, D-1692). It reports; people decide: CI runs it by hand and
# never blocks on it (.github/workflows/ci.yml, job zap). Needs docker and the rehearsal up (deploy/prod/rehearse.sh up):
# the hosts of owletly.test resolve to Caddy's bind address through a hosts file the ZAP container mounts, and ZAP does
# not validate the rehearsal's local certificate.
#
#   deploy/prod/tests/zap/zap-baseline.sh                  the site, www, the console, the shopper pages, the API, the gate
#   OWLETLY_ZAP_TARGETS="site pay" …                       some of: site www app pay api auth
#   OWLETLY_ZAP_OUT=<dir>                                  the reports (default <rehearsal dir>/zap): zap-<target>.html,
#                                                          .json and .md per target, summary.md for all
#   OWLETLY_ZAP_MINUTES=<n>                                spider time per target (default 2)
#   OWLETLY_ZAP_IMAGE=<image>                              default ghcr.io/zaproxy/zaproxy:stable
#
# Exit 0 when every target was scanned (WARN and FAIL alerts included: read the reports), 1 when ZAP could not scan one.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
prod="$(cd "$here/../.." && pwd)"
dir="${OWLETLY_REHEARSAL_DIR:-$prod/rehearsal}"
env_file="${OWLETLY_ENV_FILE:-$dir/.env}"
out="${OWLETLY_ZAP_OUT:-$dir/zap}"
minutes="${OWLETLY_ZAP_MINUTES:-2}"
image="${OWLETLY_ZAP_IMAGE:-ghcr.io/zaproxy/zaproxy:stable}"
targets="${OWLETLY_ZAP_TARGETS:-site www app pay api auth}"

[ -f "$env_file" ] || { echo "zap-baseline: no rehearsal env file at $env_file: run deploy/prod/rehearse.sh up first" >&2; exit 1; }
command -v docker >/dev/null || { echo "zap-baseline: docker is required" >&2; exit 1; }
get() { grep -E "^$1=" "$env_file" | tail -n 1 | cut -d= -f2-; }
domain="$(get OWLETLY_DOMAIN)"
[ -n "$domain" ] || { echo "zap-baseline: OWLETLY_DOMAIN is empty in $env_file" >&2; exit 1; }
bind="$(get OWLETLY_HTTPS_BIND)"
bind="${bind:-127.0.0.1:443}"
addr="${bind%:*}"
port="${bind##*:}"
[ "$addr" != "$port" ] || addr=127.0.0.1 # a bare port
suffix=""
[ "$port" = 443 ] || suffix=":$port"

# url <target>: the first page ZAP opens on that host; kind <target>: which rules file applies
url() {
  case "$1" in
    site) echo "https://$domain$suffix/" ;;
    www) echo "https://www.$domain$suffix/" ;;
    app) echo "https://app.$domain$suffix/" ;;
    pay) echo "https://pay.$domain$suffix/" ;;
    api) echo "https://api.$domain$suffix/healthz" ;;
    auth) echo "https://auth.$domain$suffix/" ;;
    *) echo "zap-baseline: unknown target $1 (site www app pay api auth)" >&2; return 1 ;;
  esac
}
kind() { if [ "$1" = api ]; then echo api; else echo web; fi; }

mkdir -p "$out"
cp "$here/rules-web.tsv" "$here/rules-api.tsv" "$out/"
hosts="$(mktemp)"
trap 'rm -f "$hosts"' EXIT
# the container runs on the host's network (Caddy listens on 127.0.0.1 in a rehearsal) with the rehearsal's names
# resolved to that address; mounted over /etc/hosts, which works with and without --add-host support
{ cat /etc/hosts; for h in "" www. app. ops. pay. api. auth. mon. mail. mta-sts. status.; do echo "$addr ${h}${domain}"; done; } >"$hosts"
# ZAP runs as its own user (zap, uid 1000) inside the image, whatever uid runs this script (1001 on a GitHub runner):
# the work dir must be writable and the hosts file readable by that user, or zap-baseline.py cannot write -r/-J/-w
# and the container cannot resolve the rehearsal's names (mktemp makes the file 0600, cp follows the umask)
chmod a+rwx "$out"
chmod a+r "$hosts" "$out/rules-web.tsv" "$out/rules-api.tsv"

summary="$out/summary.md"
{
  echo "# ZAP baseline, $(date -u +%Y-%m-%dT%H:%M:%SZ), $domain via $addr:$port, image $image"
  echo
  echo "| Target | URL | Result | FAIL | WARN | Report |"
  echo "|---|---|---|---|---|---|"
} >"$summary"
errors=0
for t in $targets; do
  u="$(url "$t")"
  k="$(kind "$t")"
  echo "== zap-baseline: $t ($u, rules-$k.tsv, $minutes min)"
  rc=0
  docker run --rm --network host -v "$out:/zap/wrk:rw" -v "$hosts:/etc/hosts:ro" "$image" \
    zap-baseline.py -t "$u" -c "rules-$k.tsv" -m "$minutes" -r "zap-$t.html" -J "zap-$t.json" -w "zap-$t.md" -I \
    >"$out/zap-$t.log" 2>&1 || rc=$?
  # zap-baseline.py: 0 clean, 1 a FAIL rule fired, 2 a WARN fired (not with -I), 3 ZAP itself failed; its last line
  # is the totals ("FAIL-NEW: 0	FAIL-INPROG: 0	WARN-NEW: 3	…	PASS: 57"), the alert lines above it name each rule
  totals="$(grep -E '^FAIL-NEW: [0-9]+[[:space:]]' "$out/zap-$t.log" | tail -n 1 || true)"
  fails="$(sed -n 's/.*FAIL-NEW: \([0-9]*\).*/\1/p' <<<"$totals")"
  warns="$(sed -n 's/.*WARN-NEW: \([0-9]*\).*/\1/p' <<<"$totals")"
  fails="${fails:-0}"
  warns="${warns:-0}"
  case "$rc" in
    0) result=clean ;;
    1) result="FAIL alerts" ;;
    2) result="warnings" ;;
    *) result="error (exit $rc)"; errors=$((errors + 1)) ;;
  esac
  printf '| %s | %s | %s | %s | %s | zap-%s.html |\n' "$t" "$u" "$result" "$fails" "$warns" "$t" >>"$summary"
  tail -n 15 "$out/zap-$t.log" | sed 's/^/   /'
done
echo
cat "$summary"
echo "reports: $out"
[ "$errors" = 0 ]
