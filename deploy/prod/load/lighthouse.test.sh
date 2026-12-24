#!/usr/bin/env bash
# Self-test of lighthouse.sh with a fake lighthouse on PATH (no Chrome, nothing served): one headless run per URL per
# repetition with the JSON output and the three categories, the desktop preset only when asked, the median run by
# performance score in the table, the metrics rounded, a URL whose runs all failed marked and the exit code 1 while
# the others are still measured; bad arguments refused before anything runs.
# kb/runbooks/deploy.md §4.2; run by hand or from deploy/prod/tests/run.sh.
#
#   deploy/prod/load/lighthouse.test.sh
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/bin"

# the fake: records its arguments, writes a report whose scores depend on the URL and the run number
cat >"$work/bin/lighthouse" <<'FAKE'
#!/usr/bin/env bash
set -euo pipefail
echo "$*" >>"$FAKE_LOG"
url="$1"; path=""
for a in "$@"; do case "$a" in --output-path=*) path="${a#*=}" ;; esac; done
run="${path##*-}"; run="${run%.json}"
case "$url" in
  *fails*) echo "Runtime error encountered: Chrome could not be launched" >&2; exit 1 ;;
  *checkout*) perf=$((80 + run * 5)) ;; # 85, 90, 95: the median is run 2
  *) perf=$((70 - run * 10)) ;;        # 60, 50, 40: the median is run 2
esac
cat >"$path" <<EOF
{"categories":{"performance":{"score":0.$perf},"accessibility":{"score":0.98},"best-practices":{"score":1}},
 "audits":{"first-contentful-paint":{"numericValue":$((1000 + run))},"largest-contentful-paint":{"numericValue":$((1800 + run * 100)).4},
 "total-blocking-time":{"numericValue":12.6},"cumulative-layout-shift":{"numericValue":0.0123},"speed-index":{"numericValue":1500.2},
 "total-byte-weight":{"numericValue":$((250 * 1024))}}}
EOF
FAKE
chmod +x "$work/bin/lighthouse"
export FAKE_LOG="$work/lighthouse.log"

fail() { echo "FAIL: $*" >&2; echo "--- run.log"; cat "$work/run.log" 2>/dev/null; echo "--- lighthouse.log"; cat "$FAKE_LOG" 2>/dev/null; exit 1; }
run() {
  local rc=0
  PATH="$work/bin:$PATH" OWLETLY_LH_OUT="$work/out" "$here/lighthouse.sh" "$@" >"$work/run.log" 2>&1 || rc=$?
  return $rc
}

rc=0; run || rc=$?
[ "$rc" = 1 ] || fail "no URL: exit $rc, want 1"
rc=0; OWLETLY_LH_FORM_FACTOR=tablet run http://localhost:5175/ || rc=$?
[ "$rc" = 1 ] || fail "bad form factor: exit $rc, want 1"
rc=0; OWLETLY_LH_RUNS=three run http://localhost:5175/ || rc=$?
[ "$rc" = 1 ] || fail "bad run count: exit $rc, want 1"
[ ! -f "$FAKE_LOG" ] || fail "lighthouse ran despite a refused argument"

# mobile, three runs, the median row; a failing URL marked and the exit code 1
rm -rf "$work/out"; : >"$FAKE_LOG"
rc=0; run http://localhost:5175/o/checkout-token http://localhost:9/fails || rc=$?
[ "$rc" = 1 ] || fail "a failed URL: exit $rc, want 1"
[ "$(wc -l <"$FAKE_LOG")" = 6 ] || fail "lighthouse ran $(wc -l <"$FAKE_LOG") times, want 3 per URL"
grep -q "^http://localhost:5175/o/checkout-token --output=json --output-path=$work/out/1-1.json --quiet --chrome-flags=--headless=new --no-sandbox --disable-gpu --only-categories=performance,accessibility,best-practices$" "$FAKE_LOG" || fail "the mobile run's arguments"
grep -q -- "--preset=desktop" "$FAKE_LOG" && fail "mobile is the default: no desktop preset"
grep -q "^| http://localhost:5175/o/checkout-token | mobile | 90 | 98 | 100 | 1002 | 2000 | 13 | 0.012 | 1500 | 250 |$" "$work/out/summary.md" || fail "the median row: $(grep checkout-token "$work/out/summary.md")"
grep -q "^| http://localhost:9/fails | mobile | — | — | — | — | — | — | — | — | \*\*failed\*\* |$" "$work/out/summary.md" || fail "the failed row"
grep -q "run 1 of http://localhost:9/fails failed" "$work/run.log" || fail "the failure is reported with its log"
[ -f "$work/out/1-2.json" ] && [ -f "$work/out/2-1.log" ] || fail "reports and logs kept per URL and run"

# desktop, one run
rm -rf "$work/out"; : >"$FAKE_LOG"
OWLETLY_LH_FORM_FACTOR=desktop OWLETLY_LH_RUNS=1 run http://localhost:5173/login || fail "desktop run"
[ "$(wc -l <"$FAKE_LOG")" = 1 ] || fail "one run asked, $(wc -l <"$FAKE_LOG") made"
grep -q "^http://localhost:5173/login --preset=desktop --output=json" "$FAKE_LOG" || fail "the desktop preset"
grep -q "^| http://localhost:5173/login | desktop | 60 | 98 | 100 | 1001 | 1900 | 13 | 0.012 | 1500 | 250 |$" "$work/out/summary.md" || fail "the single run's row: $(grep login "$work/out/summary.md")"

# another binary (npx lighthouse)
rm -rf "$work/out"; : >"$FAKE_LOG"
cat >"$work/bin/npx" <<'FAKE'
#!/usr/bin/env bash
[ "$1" = lighthouse ] || exit 9
shift
exec lighthouse "$@"
FAKE
chmod +x "$work/bin/npx"
OWLETLY_LH_BIN="npx lighthouse" OWLETLY_LH_RUNS=1 run http://localhost:5175/ || fail "OWLETLY_LH_BIN with arguments"
[ "$(wc -l <"$FAKE_LOG")" = 1 ] || fail "npx lighthouse did not run once"

echo "ok    load/lighthouse.sh: runs, median, preset, failures, refusals"
