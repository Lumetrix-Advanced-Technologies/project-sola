#!/usr/bin/env bash
# Self-test of zap-baseline.sh with a fake docker on PATH (no ZAP, no network, nothing served): the rehearsal env file is
# read, every target gets its own run with the right first page, rules file and the mounted hosts file (both reachable
# by the image's zap user, uid 1000, under a restrictive umask), the summary counts the FAIL-NEW / WARN-NEW lines, and
# a ZAP that could not scan (exit 3) makes the script exit 1 while the others still run.
# kb/runbooks/security-testing.md §2; run by hand or from deploy/prod/tests/run.sh.
#
#   deploy/prod/tests/zap/zap-baseline.test.sh
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/bin" "$work/rehearsal"
printf 'OWLETLY_DOMAIN=owletly.test\nOWLETLY_HTTPS_BIND=127.0.0.1:18443\n' >"$work/rehearsal/.env"

# the fake: records its arguments, writes the report files ZAP would, prints alerts by target, exits as told
cat >"$work/bin/docker" <<'FAKE'
#!/usr/bin/env bash
set -euo pipefail
echo "$*" >>"$FAKE_LOG"
out=""; target=""; rules=""; hosts=""
while [ $# -gt 0 ]; do
  case "$1" in
    -v) case "$2" in *:/zap/wrk:rw) out="${2%%:*}" ;; *:/etc/hosts:ro) hosts="${2%%:*}" ;; esac; shift 2 ;;
    -t) target="$2"; shift 2 ;;
    -c) rules="$2"; shift 2 ;;
    -r) : >"$out/$2"; shift 2 ;;
    -J|-w) : >"$out/$2"; shift 2 ;;
    *) shift ;;
  esac
done
[ -f "$out/$rules" ] || { echo "rules file $rules not in the work dir" >&2; exit 9; }
grep -qE "^127.0.0.1 api\.owletly\.(test|example)$" "$hosts" || { echo "hosts file lacks the rehearsal names" >&2; exit 9; }
# the zap user (uid 1000) in the image is not the uid running the script on a CI runner: the work dir must be
# writable and the hosts file readable by others
[ "$(stat -c %A "$out" | cut -c8-10)" = rwx ] || { echo "work dir $out not writable by others ($(stat -c %A "$out"))" >&2; exit 9; }
[ "$(stat -c %A "$hosts" | cut -c8)" = r ] || { echo "hosts file $hosts not readable by others ($(stat -c %A "$hosts"))" >&2; exit 9; }
[ "$(stat -c %A "$out/$rules" | cut -c8)" = r ] || { echo "rules file $rules not readable by others ($(stat -c %A "$out/$rules"))" >&2; exit 9; }
case "$target" in
  https://owletly.test:18443/) echo "WARN-NEW: Timestamp Disclosure - Unix [10096] x 2"; echo "WARN-NEW: Modern Web Application [10109] x 1"
    echo "FAIL-NEW: 0	FAIL-INPROG: 0	WARN-NEW: 2	WARN-INPROG: 0	INFO: 0	IGNORE: 5	PASS: 53"; exit 2 ;;
  https://pay.owletly.test:18443/) echo "FAIL-NEW: Content Security Policy (CSP) Header Not Set [10038] x 3"; echo "WARN-NEW: Cookie No HttpOnly Flag [10010] x 1"
    echo "FAIL-NEW: 1	FAIL-INPROG: 0	WARN-NEW: 1	WARN-INPROG: 0	INFO: 0	IGNORE: 5	PASS: 53"; exit 1 ;;
  https://api.owletly.test:18443/healthz) echo "ZAP failed to access the target"; exit 3 ;;
  *) echo "FAIL-NEW: 0	FAIL-INPROG: 0	WARN-NEW: 0	WARN-INPROG: 0	INFO: 0	IGNORE: 5	PASS: 60"; exit 0 ;;
esac
FAKE
chmod +x "$work/bin/docker"

export FAKE_LOG="$work/docker.log"
rc=0
# umask 077: what the script creates would be private to this uid unless it opens it for the container's user
PATH="$work/bin:$PATH" OWLETLY_REHEARSAL_DIR="$work/rehearsal" OWLETLY_ZAP_OUT="$work/out" OWLETLY_ZAP_MINUTES=1 \
  bash -c 'umask 077; exec "$0" "$@"' "$here/zap-baseline.sh" >"$work/run.log" 2>&1 || rc=$?
fail() { echo "FAIL: $*" >&2; echo "--- run.log"; cat "$work/run.log"; echo "--- docker.log"; cat "$FAKE_LOG"; exit 1; }
[ "$rc" = 1 ] || fail "exit $rc, want 1 (the api target errored)"
[ "$(wc -l <"$FAKE_LOG")" = 6 ] || fail "docker ran $(wc -l <"$FAKE_LOG") times, want one per target"
grep -q -- '--network host' "$FAKE_LOG" || fail "ZAP must share the host network (Caddy on 127.0.0.1)"
grep -q 'zap-baseline.py -t https://owletly.test:18443/ -c rules-web.tsv -m 1 -r zap-site.html -J zap-site.json -w zap-site.md -I' "$FAKE_LOG" || fail "site run"
grep -q 'zap-baseline.py -t https://api.owletly.test:18443/healthz -c rules-api.tsv ' "$FAKE_LOG" || fail "api run with its own rules"
grep -q 'zap-baseline.py -t https://auth.owletly.test:18443/ -c rules-web.tsv ' "$FAKE_LOG" || fail "auth run"
for f in zap-site.html zap-pay.json zap-auth.md zap-api.log rules-web.tsv rules-api.tsv summary.md; do [ -f "$work/out/$f" ] || fail "missing $f"; done
s="$work/out/summary.md"
grep -qF '| site | https://owletly.test:18443/ | warnings | 0 | 2 | zap-site.html |' "$s" || fail "site row (the totals line, not the alert lines, is counted): $(grep '| site' "$s")"
grep -qF '| pay | https://pay.owletly.test:18443/ | FAIL alerts | 1 | 1 | zap-pay.html |' "$s" || fail "pay row: $(grep '| pay' "$s")"
grep -qF '| api | https://api.owletly.test:18443/healthz | error (exit 3) | 0 | 0 | zap-api.html |' "$s" || fail "api row: $(grep '| api' "$s")"
grep -qF '| app | https://app.owletly.test:18443/ | clean | 0 | 0 | zap-app.html |' "$s" || fail "app row: $(grep '| app' "$s")"
grep -q 'owletly.test via 127.0.0.1:18443' "$s" || fail "summary header"

# a production-like bind (port 443) leaves the port out of the URLs; some targets only
: >"$FAKE_LOG"
printf 'OWLETLY_DOMAIN=owletly.example\nOWLETLY_HTTPS_BIND=443\n' >"$work/rehearsal/.env"
PATH="$work/bin:$PATH" OWLETLY_REHEARSAL_DIR="$work/rehearsal" OWLETLY_ZAP_OUT="$work/out2" OWLETLY_ZAP_TARGETS="www app" \
  "$here/zap-baseline.sh" >"$work/run2.log" 2>&1 || fail "two clean targets must exit 0: $(cat "$work/run2.log")"
[ "$(wc -l <"$FAKE_LOG")" = 2 ] || fail "targets filter"
grep -q ' -t https://www.owletly.example/ ' "$FAKE_LOG" || fail "no port suffix on 443: $(cat "$FAKE_LOG")"

# no rehearsal: a clear refusal, nothing run
: >"$FAKE_LOG"
if PATH="$work/bin:$PATH" OWLETLY_REHEARSAL_DIR="$work/nowhere" "$here/zap-baseline.sh" >"$work/run3.log" 2>&1; then fail "ran without an env file"; fi
grep -q 'run deploy/prod/rehearse.sh up first' "$work/run3.log" || fail "refusal message"
[ ! -s "$FAKE_LOG" ] || fail "docker ran without an env file"
echo "ok    zap-baseline.sh self-test"
