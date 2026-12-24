#!/usr/bin/env bash
# Self-test of run.sh with a fake docker and a fake curl on PATH (no k6, no network, nothing served): the dev profile
# takes the dev seed's accounts and samples the named process; the rehearsal profile reads the rehearsal's env file
# and the e2e accounts, resolves api.<domain> to Caddy's address and skips certificate checks, and lowers the sign-in
# and checkout-submit rates under the edge limits; every scenario is one k6 run from the image on the host network with
# the scripts mounted read-only; the secret and the password travel in a mode-600 env file and never on the command
# line; the summary table is built from the JSON each run writes; a breached threshold exits 2, a run that failed
# exits 1, an unknown scenario or profile is refused before anything runs; the dev profile samples the process that
# listens on the target's port (a fake ss), by name only as the fallback and with a warning when the name is
# ambiguous (a fake pgrep), and nothing when the target is another machine; the probe before a run is /healthz on both
# profiles, because the fake curl, like Caddy's api. host, answers 404 to /readyz; --help prints the header and nothing
# else.
# kb/runbooks/deploy.md §4.2; run by hand or from deploy/prod/tests/run.sh.
#
#   deploy/prod/load/run.test.sh
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/bin" "$work/rehearsal"
printf 'OWLETLY_DOMAIN=owletly.test\nOWLETLY_HTTPS_BIND=127.0.0.1:18443\nOWLETLY_LINK_SECRET=rehearsal-link-secret-value-0123456789\n' >"$work/rehearsal/.env"
printf 'OWLETLY_E2E_OWNER_EMAIL=e2e-owner@owletly.test\nOWLETLY_E2E_OWNER_PASSWORD=Owner-Pw-From-E2E\n' >"$work/rehearsal/e2e-logins.env"

# the fake docker: records its arguments, copies the env file it was given (the real one is removed after the run),
# writes the JSON summary k6's handleSummary would into the mounted /out, answers `docker stats`, exits as told
cat >"$work/bin/docker" <<'FAKE'
#!/usr/bin/env bash
set -euo pipefail
if [ "${1:-}" = stats ]; then
  echo "owletly-rehearsal-core-api-1 12.50% 95.3MiB / 512MiB"
  echo "owletly-rehearsal-postgres-1 3.00% 1.2GiB / 1.25GiB"
  exit 0
fi
echo "$*" >>"$FAKE_LOG"
out="" summary="" script="" envf=""
while [ $# -gt 0 ]; do
  case "$1" in
    -v) case "$2" in *:/out) out="${2%%:*}" ;; esac; shift 2 ;;
    -e) case "$2" in OWLETLY_LOAD_SUMMARY=*) summary="${2#*=}" ;; esac; shift 2 ;;
    --env-file) envf="$2"; shift 2 ;;
    /load/*.js) script="${1#/load/}"; shift ;;
    *) shift ;;
  esac
done
[ -n "$envf" ] && [ "$(stat -c %a "$envf")" = 600 ] || { echo "env file $envf missing or not mode 600" >&2; exit 9; }
cp "$envf" "$FAKE_ENV_COPY.${script%.js}"
s="${script%.js}"
file="$out/${summary#/out/}"
case "$s" in
  login)
    printf '{"base_url":"x","duration_s":10,"rows":[{"scenario":"login","requests":4,"rps":0.4,"p50_ms":35.3,"p95_ms":52.9,"p99_ms":55,"max_ms":55.4},{"scenario":"all","requests":4,"rps":0.4,"p50_ms":35.3,"p95_ms":52.9,"p99_ms":55,"max_ms":55.4,"failed_rate":0,"checks_rate":1}],"thresholds_breached":[]}' >"$file"
    exit 0 ;;
  inbox)
    printf '{"base_url":"x","duration_s":10,"rows":[{"scenario":"inbox","requests":50,"rps":5,"p50_ms":180.2,"p95_ms":410.7,"p99_ms":600,"max_ms":700.1},{"scenario":"all","requests":50,"rps":5,"p50_ms":180.2,"p95_ms":410.7,"p99_ms":600,"max_ms":700.1,"failed_rate":0.02,"checks_rate":0.98}],"thresholds_breached":["http_req_duration{scenario:inbox}: p(95)<300"]}' >"$file"
    exit 99 ;;
  checkout)
    printf '{"base_url":"x","duration_s":10,"rows":[{"scenario":"checkout_page","requests":40,"rps":4,"p50_ms":17,"p95_ms":31.5,"p99_ms":32,"max_ms":32.6},{"scenario":"checkout_submit","requests":5,"rps":0.5,"p50_ms":50,"p95_ms":67.3,"p99_ms":69,"max_ms":69.7},{"scenario":"all","requests":45,"rps":4.5,"p50_ms":20,"p95_ms":60,"p99_ms":69,"max_ms":69.7,"failed_rate":0,"checks_rate":1}],"thresholds_breached":[]}' >"$file"
    exit 0 ;;
  webhooks) echo "setup: OWLETLY_LOAD_LINK_SECRET is not set" >&2; exit 107 ;;
  *) exit 0 ;;
esac
FAKE
chmod +x "$work/bin/docker"
# the fake curl: the probe answers — except /readyz through Caddy, which the api. host keeps private (Caddyfile
# `@private`, 404; smoke.sh asserts it): a probe of it fails as `curl -f` does on a 404 (exit 22), so a runner that
# asks the edge for readiness dies here as it did on the first real rehearsal attempt
cat >"$work/bin/curl" <<'FAKE'
#!/usr/bin/env bash
echo "$*" >>"$FAKE_CURL_LOG"
case "${*: -1}" in https://*/readyz) echo "curl: (22) The requested URL returned error: 404" >&2; exit 22 ;; esac
exit 0
FAKE
chmod +x "$work/bin/curl"
# the fake ss and pgrep: what listens on the port (FAKE_SS_PIDS, one line per pid) and what is named owletly-core
# (FAKE_PGREP_PIDS); the pids are this test's own shell so that /proc has them
cat >"$work/bin/ss" <<'FAKE'
#!/usr/bin/env bash
echo "$*" >>"$FAKE_SS_LOG"
for p in ${FAKE_SS_PIDS:-}; do echo "LISTEN 0 4096 *:8080 *:* users:((\"owletly-core\",pid=$p,fd=9))"; done
FAKE
cat >"$work/bin/pgrep" <<'FAKE'
#!/usr/bin/env bash
echo "$*" >>"$FAKE_PGREP_LOG"
for p in ${FAKE_PGREP_PIDS:-}; do echo "$p"; done
[ -n "${FAKE_PGREP_PIDS:-}" ]
FAKE
chmod +x "$work/bin/ss" "$work/bin/pgrep"
export FAKE_LOG="$work/docker.log" FAKE_CURL_LOG="$work/curl.log" FAKE_ENV_COPY="$work/env" FAKE_SS_LOG="$work/ss.log" FAKE_PGREP_LOG="$work/pgrep.log"

fail() { echo "FAIL: $*" >&2; echo "--- run.log"; cat "$work/run.log" 2>/dev/null; echo "--- docker.log"; cat "$FAKE_LOG" 2>/dev/null; exit 1; }
run() { # profile args… → exit code; output in run.log
  local rc=0
  PATH="$work/bin:$PATH" OWLETLY_REHEARSAL_DIR="$work/rehearsal" OWLETLY_LOAD_OUT="$work/out" OWLETLY_LOAD_DURATION=10s \
    OWLETLY_LOAD_IMAGE=grafana/k6:test "$here/run.sh" "$@" >"$work/run.log" 2>&1 || rc=$?
  return $rc
}

# ── the usage: the header, whole and nothing else ─────────────────────────────────────────────────────────────────
run --help || fail "--help: exit $?, want 0"
grep -q "deploy/prod/load/run.sh dev \[scenario…\]" "$work/run.log" || fail "--help lacks the synopsis"
grep -q "^Exit 0 when every scenario ran within its thresholds" "$work/run.log" || fail "--help lacks the header's last paragraph"
grep -q "OWLETLY_LOAD_IMAGE" "$work/run.log" || fail "--help lacks the knobs"
grep -q "set -euo pipefail\|^here=\|^image=" "$work/run.log" && fail "--help printed code after the header"
rc=0; run || rc=$?
[ "$rc" = 1 ] || fail "no profile: exit $rc, want 1 with the usage"
grep -q "deploy/prod/load/run.sh rehearsal" "$work/run.log" || fail "no profile: the usage is printed"

# ── refusals, before anything runs ────────────────────────────────────────────────────────────────────────────────
rc=0; run dev nosuch || rc=$?
[ "$rc" = 1 ] || fail "unknown scenario: exit $rc, want 1"
grep -q "unknown scenario nosuch" "$work/run.log" || fail "unknown scenario not named"
[ ! -f "$FAKE_LOG" ] || fail "docker ran for an unknown scenario"
rc=0; run staging || rc=$?
[ "$rc" = 1 ] || fail "unknown profile: exit $rc, want 1"
rc=0; run lib || rc=$?
[ "$rc" = 1 ] || fail "lib.js is not a scenario: exit $rc, want 1"

# ── dev: the seed's accounts, the sampled process, the secret only in the env file, exit 2 on a breach ───────────
: >"$FAKE_LOG"; : >"$FAKE_CURL_LOG"; rm -rf "$work/out"
rc=0
OWLETLY_LINK_SECRET="dev-link-secret-value-9876543210abcdef" OWLETLY_LOAD_PID=$$ run dev login inbox checkout || rc=$?
[ "$rc" = 2 ] || fail "dev run: exit $rc, want 2 (inbox breached a threshold)"
[ "$(wc -l <"$FAKE_LOG")" = 3 ] || fail "docker ran $(wc -l <"$FAKE_LOG") times, want one per scenario"
grep -q "127.0.0.1:8080/healthz" "$FAKE_CURL_LOG" || fail "the dev liveness probe was not made"
grep -q "/readyz" "$FAKE_CURL_LOG" && fail "the probe must be /healthz: a Caddy-fronted target keeps /readyz private"
grep -q -- "--network host" "$FAKE_LOG" || fail "k6 must run on the host network"
grep -q -- "--user $(id -u):$(id -g)" "$FAKE_LOG" || fail "k6 must run as the caller (the results directory is the caller's)"
grep -q -- "-v $here:/load:ro" "$FAKE_LOG" || fail "the scripts are mounted read-only at /load"
grep -q -- "-v $work/out:/out" "$FAKE_LOG" || fail "the results directory is mounted at /out"
grep -q "grafana/k6:test run -q /load/login.js" "$FAKE_LOG" || fail "login: image and script"
grep -q "OWLETLY_LOAD_SUMMARY=/out/inbox.json" "$FAKE_LOG" || fail "inbox: the summary path"
grep -q -- "--add-host" "$FAKE_LOG" && fail "the dev profile needs no hosts entry"
grep -q -- "--insecure-skip-tls-verify" "$FAKE_LOG" && fail "the dev profile is plain http"
grep -q "dev-link-secret" "$FAKE_LOG" && fail "the link secret appeared on docker's command line"
grep -q "owletly-dev-password" "$FAKE_LOG" && fail "the password appeared on docker's command line"
grep -q "^OWLETLY_LOAD_LINK_SECRET=dev-link-secret-value-9876543210abcdef$" "$FAKE_ENV_COPY.login" || fail "the env file lacks the link secret"
grep -q "^OWLETLY_LOAD_PASSWORD=owletly-dev-password$" "$FAKE_ENV_COPY.login" || fail "the env file lacks the dev seed password"
grep -q "^OWLETLY_LOAD_EMAIL=sales@dhakathreads.test$" "$FAKE_ENV_COPY.login" || fail "the env file lacks the dev account"
grep -q "^OWLETLY_LOAD_EMAILS=owner@dhakathreads.test,accounts@dhakathreads.test,sales@dhakathreads.test,warehouse@dhakathreads.test$" "$FAKE_ENV_COPY.login" || fail "the env file lacks the four seed accounts"
grep -q "^OWLETLY_LOAD_BASE_URL=http://127.0.0.1:8080$" "$FAKE_ENV_COPY.login" || fail "the env file lacks the dev target"
grep -q "^OWLETLY_LOAD_DURATION=10s$" "$FAKE_ENV_COPY.login" || fail "the env file lacks the duration"
grep -q "^OWLETLY_LOAD_RATE_" "$FAKE_ENV_COPY.login" && fail "the dev profile sets no rate of its own"
grep -q "^| login | 4 | 0.4 | 35.3 | 52.9 | 55 | 55.4 | 0% | 100% | " "$work/out/summary.md" || fail "login row"
grep -q "^| inbox | 50 | 5 | 180.2 | 410.7 | 600 | 700.1 | 2% | 98% | .* | \*\*breached\*\*: http_req_duration{scenario:inbox}: p(95)<300 |" "$work/out/summary.md" || fail "inbox row with the breach"
grep -q "^| checkout · checkout_page | 40 | 4 | 17 | 31.5 | 32 | 32.6 | 0% | 100% |" "$work/out/summary.md" || fail "checkout page row"
grep -q "^| checkout_submit | 5 | 0.5 | 50 | 67.3 | 69 | 69.7 | 0% | 100% |" "$work/out/summary.md" || fail "checkout submit row"
grep -q "| met |$" "$work/out/summary.md" || fail "a met verdict"
# the dev sampler read this test's own process: the RSS in MiB at once, the CPU share from the second sample on
[ -s "$work/out/login.stats" ] || fail "no samples of the dev process"
awk '$2 != "owletly-core" || $3 !~ /^(-|[0-9.]+)$/ || $4 !~ /^[0-9.]+$/ { bad = 1 } END { exit bad }' "$work/out/login.stats" || fail "sample lines: $(head -n 2 "$work/out/login.stats")"
grep -q "^| login | .* | 0% | 100% | [-0-9.]* | [0-9.]* | met |$" "$work/out/summary.md" || fail "login row carries the memory peak: $(grep '^| login' "$work/out/summary.md")"
[ -f "$work/out/login.log" ] && [ -f "$work/out/inbox.log" ] || fail "k6 logs kept per scenario"
grep -q "results in $work/out" "$work/run.log" || fail "the results directory is named"

# ── dev: the sampled process is the one listening on the target's port, not the lowest PID of the name ────────────
: >"$FAKE_LOG"; : >"$FAKE_SS_LOG"; : >"$FAKE_PGREP_LOG"; rm -rf "$work/out"
FAKE_SS_PIDS="$$" FAKE_PGREP_PIDS="1 $$" run dev login || fail "dev run with the port lookup: exit $?"
grep -q -- "-ltnpH sport = :8080" "$FAKE_SS_LOG" || fail "ss must be asked for the listener on the target's port: $(cat "$FAKE_SS_LOG")"
[ ! -s "$FAKE_PGREP_LOG" ] || fail "pgrep must not be consulted when ss names the listener"
[ -s "$work/out/login.stats" ] || fail "no samples of the listening process"
grep -q "^| login | .* | [-0-9.]* | [0-9.]* | met |$" "$work/out/summary.md" || fail "login row carries the listener's memory: $(grep '^| login' "$work/out/summary.md")"
grep -q "owletly-core processes" "$work/run.log" && fail "no warning when the listener is known"
# another port in the target URL is what ss is asked about
: >"$FAKE_SS_LOG"
FAKE_SS_PIDS="$$" OWLETLY_LOAD_BASE_URL=http://localhost:9090 run dev login || fail "dev run on :9090: exit $?"
grep -q -- "sport = :9090" "$FAKE_SS_LOG" || fail "the port comes from the target URL: $(cat "$FAKE_SS_LOG")"
# ss shows no owner (another user's process): by name, the lowest PID, with a warning when several carry the name
: >"$FAKE_SS_LOG"; : >"$FAKE_PGREP_LOG"; rm -rf "$work/out"
FAKE_SS_PIDS="" FAKE_PGREP_PIDS="$$ 1" run dev login || fail "dev run with the name fallback: exit $?"
grep -q -- "-x owletly-core" "$FAKE_PGREP_LOG" || fail "pgrep by exact name as the fallback"
grep -q "2 owletly-core processes and none visibly listens on :8080" "$work/run.log" || fail "an ambiguous name must be said: $(grep load: "$work/run.log")"
grep -q "OWLETLY_LOAD_PID" "$work/run.log" || fail "the warning names the override"
[ -s "$work/out/login.stats" ] || fail "the fallback still samples"
# one process of the name: no warning
: >"$work/run.log"
FAKE_SS_PIDS="" FAKE_PGREP_PIDS="$$" run dev login || fail "dev run, one process by name: exit $?"
grep -q "owletly-core processes" "$work/run.log" && fail "one process of the name needs no warning"
# the target on another machine: nothing to sample, said once, the table shows no figure
rm -rf "$work/out"
FAKE_SS_PIDS="$$" FAKE_PGREP_PIDS="$$" OWLETLY_LOAD_BASE_URL=http://10.0.0.9:8080 run dev login || fail "dev run against a LAN target: exit $?"
grep -q "10.0.0.9 is not this machine" "$work/run.log" || fail "a remote target is said not to be sampled"
[ ! -s "$work/out/login.stats" ] || fail "a remote target must not sample a local process: $(head -n 1 "$work/out/login.stats")"
grep -q "^| login | .* | 0% | 100% | - | - | met |$" "$work/out/summary.md" || fail "no process: dashes in the table: $(grep '^| login' "$work/out/summary.md")"
# OWLETLY_LOAD_PID wins over the lookup
: >"$FAKE_SS_LOG"; : >"$FAKE_PGREP_LOG"
FAKE_SS_PIDS="1" FAKE_PGREP_PIDS="1" OWLETLY_LOAD_PID=$$ run dev login || fail "dev run with OWLETLY_LOAD_PID: exit $?"
[ ! -s "$FAKE_SS_LOG" ] && [ ! -s "$FAKE_PGREP_LOG" ] || fail "an explicit pid needs no lookup"

# ── dev: a scenario k6 could not run exits 1, the others still run and the table says so ──────────────────────────
: >"$FAKE_LOG"; rm -rf "$work/out"
rc=0
OWLETLY_LOAD_PID=$$ run dev webhooks login || rc=$?
[ "$rc" = 1 ] || fail "a failed run: exit $rc, want 1"
[ "$(wc -l <"$FAKE_LOG")" = 2 ] || fail "the login scenario must still run after webhooks failed"
grep -q "^| webhooks | — | .* \*\*did not run\*\* (see webhooks.log) |" "$work/out/summary.md" || fail "the table names the scenario that did not run"
grep -q "k6 exited 107" "$work/run.log" || fail "the k6 exit code is reported"
grep -q "^OWLETLY_LOAD_LINK_SECRET=" "$FAKE_ENV_COPY.login" && fail "no link secret given, none in the env file"

# ── rehearsal: the env file's domain, bind and secret; the e2e accounts; the edge-aware rates; hosts and TLS ─────
: >"$FAKE_LOG"; : >"$FAKE_CURL_LOG"; rm -rf "$work/out"
rc=0
run rehearsal login checkout || rc=$?
[ "$rc" = 0 ] || fail "rehearsal run: exit $rc, want 0"
grep -q -- "--resolve api.owletly.test:18443:127.0.0.1 https://api.owletly.test:18443/healthz" "$FAKE_CURL_LOG" || fail "the rehearsal probe goes through Caddy's address to /healthz (the route api. serves; /readyz is private there)"
grep -q -- "--add-host api.owletly.test:127.0.0.1" "$FAKE_LOG" || fail "api.<domain> must resolve to Caddy's bind address inside the container"
grep -q -- "run -q --insecure-skip-tls-verify /load/login.js" "$FAKE_LOG" || fail "the rehearsal's own CA: certificate checks off"
grep -q "^OWLETLY_LOAD_BASE_URL=https://api.owletly.test:18443$" "$FAKE_ENV_COPY.login" || fail "the rehearsal target"
grep -q "^OWLETLY_LOAD_EMAIL=e2e-owner@owletly.test$" "$FAKE_ENV_COPY.login" || fail "the e2e owner account"
grep -q "^OWLETLY_LOAD_PASSWORD=Owner-Pw-From-E2E$" "$FAKE_ENV_COPY.login" || fail "the e2e owner password"
grep -q "^OWLETLY_LOAD_EMAILS=e2e-owner@owletly.test$" "$FAKE_ENV_COPY.login" || fail "one address to rotate"
grep -q "^OWLETLY_LOAD_LINK_SECRET=rehearsal-link-secret-value-0123456789$" "$FAKE_ENV_COPY.login" || fail "the rehearsal's link secret from its env file"
grep -q "^OWLETLY_LOAD_RATE_LOGIN=0.15$" "$FAKE_ENV_COPY.login" || fail "sign-in at 9 per minute (edge 30 per minute, core 10 per address)"
grep -q "^OWLETLY_LOAD_RATE_CHECKOUT_SUBMIT=0.05$" "$FAKE_ENV_COPY.login" || fail "checkout submit at 3 per minute (edge 30 per 10 minutes)"
grep -q "rehearsal-link-secret" "$FAKE_LOG" && fail "the rehearsal's secret appeared on docker's command line"
grep -q "Owner-Pw-From-E2E" "$FAKE_LOG" && fail "the e2e password appeared on docker's command line"
# the rehearsal sampler: both containers, CPU without the sign, memory in MiB (1.2GiB → 1228.8)
grep -q "owletly-rehearsal-core-api-1 12.50 95.3" "$work/out/login.stats" || fail "core-api sample: $(head -n 2 "$work/out/login.stats")"
grep -q "owletly-rehearsal-postgres-1 3.00 1228.8" "$work/out/login.stats" || fail "postgres sample in MiB: $(head -n 2 "$work/out/login.stats")"
grep -q "^| login | 4 | 0.4 | .* | 12.5, 3.0 | 95.3, 1228.8 | met |$" "$work/out/summary.md" || fail "login row carries both containers' peaks: $(grep '^| login' "$work/out/summary.md")"

# an explicit rate wins over the profile's
: >"$FAKE_LOG"; rm -rf "$work/out"
OWLETLY_LOAD_RATE_LOGIN=0.3 OWLETLY_LOAD_RATE_INBOX=2 run rehearsal login || fail "rehearsal with explicit rates"
grep -q "^OWLETLY_LOAD_RATE_LOGIN=0.3$" "$FAKE_ENV_COPY.login" || fail "an explicit sign-in rate must win"
grep -q "^OWLETLY_LOAD_RATE_INBOX=2$" "$FAKE_ENV_COPY.login" || fail "every OWLETLY_LOAD_RATE_* reaches k6"

# explicit accounts instead of the e2e file
rm -f "$work/rehearsal/e2e-logins.env"
rc=0; run rehearsal login || rc=$?
[ "$rc" = 1 ] || fail "no accounts: exit $rc, want 1"
grep -q "OWLETLY_LOAD_EMAIL and OWLETLY_LOAD_PASSWORD" "$work/run.log" || fail "no accounts: the fix is named"
OWLETLY_LOAD_EMAIL=owner@shop.test OWLETLY_LOAD_PASSWORD=Shop-Pw run rehearsal login || fail "explicit accounts"
grep -q "^OWLETLY_LOAD_EMAIL=owner@shop.test$" "$FAKE_ENV_COPY.login" || fail "the explicit account"

# no rehearsal env file: refused with the fix
rm -f "$work/rehearsal/.env"
rc=0; run rehearsal login || rc=$?
[ "$rc" = 1 ] || fail "no env file: exit $rc, want 1"
grep -q "rehearse.sh up" "$work/run.log" || fail "no env file: the fix is named"

echo "ok    load/run.sh: usage, profiles, env file, mounts, the sampled process, table, exit codes"
