#!/usr/bin/env bash
# The k6 load scenarios against a running Owletly (kb/runbooks/deploy.md §4.2; beta E18): sign-in, the inbox list,
# the price quote, shield's assessment, the shopper's checkout (page, quote, submit) and a webhook burst, each at a
# modest constant rate chosen to stay under the edge and core limits so the numbers are the application's latency,
# not the limiter's; plus `saturate`, a ramp that finds where one owletly-core starts to queue. k6 runs from its
# official image on the host's network; the process under test is sampled (CPU, memory) while each scenario runs;
# the results land as one JSON per scenario and a summary.md table to paste into deploy.md §4.2. Nothing here runs
# against production: the targets are the dev core and the rehearsal stack.
#
#   deploy/prod/load/run.sh dev [scenario…]         the dev core on http://127.0.0.1:8080 (make run) with the dev seed's
#                                                   workspace and accounts (make seed)
#   deploy/prod/load/run.sh rehearsal [scenario…]   the rehearsal stack through Caddy (api.owletly.test on
#                                                   127.0.0.1:18443, deploy/prod/rehearse.sh up) with the accounts
#                                                   `rehearse.sh e2e` made (rehearsal/e2e-logins.env); the checkout
#                                                   submit and sign-in rates lowered under the edge limits
#   scenarios:  login inbox quote assess checkout webhooks   (the default set, in this order)
#               saturate                                     (by name only; run it alone)
#
#   OWLETLY_LOAD_OUT=<dir>          results (default <rehearsal dir>/load/<profile>-<UTC time>): <scenario>.json
#                                   (the compact summary), .log (k6's output), .stats (the samples), summary.md
#   OWLETLY_LOAD_DURATION=60s       each constant-rate scenario's length (the ramps add 20 s)
#   OWLETLY_LOAD_BASE_URL=<url>     another target for the dev profile (a staging set, a laptop over the LAN)
#   OWLETLY_LOAD_EMAIL, _PASSWORD, _TENANT, _EMAILS   the accounts (per-profile defaults; see lib.js)
#   OWLETLY_LOAD_LINK_SECRET        the target's OWLETLY_LINK_SECRET, for the webhook signatures (dev: from the
#                                   environment, OWLETLY_LINK_SECRET also read; rehearsal: its env file). Never on a
#                                   command line: k6 gets it through a mode-600 env file that is removed afterwards
#   OWLETLY_LOAD_RATE_<NAME>        one scenario's rate per second (LOGIN, INBOX, QUOTE, ASSESS, CHECKOUT_PAGE,
#                                   CHECKOUT_SUBMIT, WEBHOOKS), OWLETLY_LOAD_SATURATE_MAX the ramp's top
#   OWLETLY_LOAD_PID=<pid>          the process to sample in the dev profile (default: the owletly-core listening on the
#                                   target's port; by name when ss cannot tell, with a warning when several exist)
#   OWLETLY_LOAD_IMAGE=<image>      default grafana/k6:2.4.0 (the tag deploy/prod/tests/run.sh compiles the scripts with)
#
# Exit 0 when every scenario ran within its thresholds, 2 when one breached a threshold (summary.md names it), 1 when a
# scenario could not run at all (the target down, a sign-in refused, a setup that failed) or an argument is wrong.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
prod="$(cd "$here/.." && pwd)"
dir="${OWLETLY_REHEARSAL_DIR:-$prod/rehearsal}"
image="${OWLETLY_LOAD_IMAGE:-grafana/k6:2.4.0}"
duration="${OWLETLY_LOAD_DURATION:-60s}"
all_scenarios="login inbox quote assess checkout webhooks"

usage() { awk 'NR > 1 { if ($0 !~ /^#/) exit; sub(/^# ?/, ""); print }' "$0"; } # the header: every comment line before the code
die() { echo "load: $*" >&2; exit 1; }

profile="${1:-}"
[ -n "$profile" ] || { usage >&2; exit 1; }
shift
case "$profile" in dev | rehearsal) ;; -h | --help) usage; exit 0 ;; *) die "unknown profile $profile (dev | rehearsal)" ;; esac
scenarios="${*:-$all_scenarios}"
for s in $scenarios; do
  [ -f "$here/$s.js" ] && [ "$s" != lib ] || die "unknown scenario $s ($all_scenarios saturate)"
done
command -v docker >/dev/null || die "docker is required (k6 runs from $image)"
command -v jq >/dev/null || die "jq is required"

get() { grep -E "^$1=" "$2" | tail -n 1 | cut -d= -f2-; }

# core_pid <url>: the process the dev profile samples — the one listening on the target's port (ss), because several
# owletly-core processes exist while the gate or an e2e run has an api/worker pair up and the lowest PID of that name
# is then an idle process, not the one serving :8080; by name only when ss shows no owner (another user's process),
# with a warning when the name is ambiguous. Empty, with a note, when the target is not on this machine.
core_pid() {
  local url="$1" hostport host port pids n
  hostport="${url#*://}"
  hostport="${hostport%%/*}"
  host="${hostport%:*}"
  port="${hostport##*:}"
  if [ "$host" = "$port" ]; then # no port in the URL
    case "$url" in https://*) port=443 ;; *) port=80 ;; esac
  fi
  case "$host" in
    127.* | localhost | '[::1]' | 0.0.0.0) ;;
    *) echo "load: $host is not this machine: the process is not sampled (OWLETLY_LOAD_PID names one)" >&2; return 0 ;;
  esac
  pids="$(ss -ltnpH "sport = :$port" 2>/dev/null | grep -o 'pid=[0-9]*' | cut -d= -f2 | sort -u || true)"
  if [ -z "$pids" ]; then
    pids="$(pgrep -x owletly-core || true)"
    n="$(wc -w <<<"$pids")"
    [ "$n" -le 1 ] || echo "load: $n owletly-core processes and none visibly listens on :$port; sampling the lowest PID — set OWLETLY_LOAD_PID to the one serving $url" >&2
  else
    n="$(wc -w <<<"$pids")"
    [ "$n" -le 1 ] || echo "load: $n processes listen on :$port ($(tr '\n' ' ' <<<"$pids")); sampling the first" >&2
  fi
  head -n 1 <<<"$pids"
}

# ── the profile: target, accounts, secret, how the process is sampled ──────────────────────────────────────────────
# The probe is /healthz, the liveness route every target serves, not /readyz: Caddy keeps /readyz private on api.
# (Caddyfile `@private` → 404; smoke.sh asserts it), so a readiness probe through the edge refused every rehearsal run
# before k6 started, and a dev target may be any Caddy-fronted copy too (OWLETLY_LOAD_BASE_URL). A dependency that is
# down shows in the first scenario's setup (the sign-in fails) rather than here.
base="" link_secret="" email="" password="" tenant="dhaka-threads" emails="" sample_kind="" sample_arg=""
docker_net=(--network host)
k6_flags=()
case "$profile" in
  dev)
    base="${OWLETLY_LOAD_BASE_URL:-http://127.0.0.1:8080}"
    email="${OWLETLY_LOAD_EMAIL:-sales@dhakathreads.test}"
    password="${OWLETLY_LOAD_PASSWORD:-${OWLETLY_SEED_PASSWORD:-owletly-dev-password}}"
    tenant="${OWLETLY_LOAD_TENANT:-dhaka-threads}"
    emails="${OWLETLY_LOAD_EMAILS:-owner@dhakathreads.test,accounts@dhakathreads.test,sales@dhakathreads.test,warehouse@dhakathreads.test}"
    link_secret="${OWLETLY_LOAD_LINK_SECRET:-${OWLETLY_LINK_SECRET:-}}"
    sample_kind="ps"
    sample_arg="${OWLETLY_LOAD_PID:-$(core_pid "$base")}"
    curl -fsS -m 5 "$base/healthz" >/dev/null || die "nothing answers $base/healthz (make run)"
    ;;
  rehearsal)
    env_file="${OWLETLY_ENV_FILE:-$dir/.env}"
    [ -f "$env_file" ] || die "no rehearsal env file at $env_file: run deploy/prod/rehearse.sh up first"
    domain="$(get OWLETLY_DOMAIN "$env_file")"
    [ -n "$domain" ] || die "OWLETLY_DOMAIN is empty in $env_file"
    bind="$(get OWLETLY_HTTPS_BIND "$env_file")"
    bind="${bind:-127.0.0.1:443}"
    addr="${bind%:*}"
    port="${bind##*:}"
    [ "$addr" != "$port" ] || addr=127.0.0.1 # a bare port
    suffix=""
    [ "$port" = 443 ] || suffix=":$port"
    base="https://api.$domain$suffix"
    link_secret="${OWLETLY_LOAD_LINK_SECRET:-$(get OWLETLY_LINK_SECRET "$env_file")}"
    if [ -n "${OWLETLY_LOAD_EMAIL:-}" ]; then
      email="$OWLETLY_LOAD_EMAIL"
      password="${OWLETLY_LOAD_PASSWORD:-}"
    else
      logins="$dir/e2e-logins.env"
      [ -f "$logins" ] || die "no accounts: set OWLETLY_LOAD_EMAIL and OWLETLY_LOAD_PASSWORD (an owner or sales member without two-step login), or run deploy/prod/rehearse.sh e2e once, which writes $logins"
      email="$(get OWLETLY_E2E_OWNER_EMAIL "$logins")"
      password="$(get OWLETLY_E2E_OWNER_PASSWORD "$logins")"
    fi
    [ -n "$password" ] || die "OWLETLY_LOAD_PASSWORD is empty"
    tenant="${OWLETLY_LOAD_TENANT:-dhaka-threads}"
    emails="${OWLETLY_LOAD_EMAILS:-$email}"
    # the rehearsal has the edge in front (security.md §2.1): sign-in 30 per minute per client and, in core, 10 per
    # minute per address; checkout submit 30 per 10 minutes per client. One address, so well under both.
    : "${OWLETLY_LOAD_RATE_LOGIN:=0.15}"
    : "${OWLETLY_LOAD_RATE_CHECKOUT_SUBMIT:=0.05}"
    export OWLETLY_LOAD_RATE_LOGIN OWLETLY_LOAD_RATE_CHECKOUT_SUBMIT
    docker_net+=(--add-host "api.$domain:$addr")
    k6_flags+=(--insecure-skip-tls-verify) # Caddy's own CA in a rehearsal
    sample_kind="docker"
    project="${OWLETLY_COMPOSE_PROJECT:-owletly-rehearsal}"
    sample_arg="${project}-core-api-1 ${project}-postgres-1"
    curl -fsS -m 5 -k --resolve "api.$domain:$port:$addr" "$base/healthz" >/dev/null || die "nothing answers $base/healthz through Caddy at $addr (rehearse.sh up)"
    ;;
esac

out="${OWLETLY_LOAD_OUT:-$dir/load/$profile-$(date -u +%Y%m%dT%H%M%SZ)}"
mkdir -p "$out"

# the env file k6 reads: every value, the secret included, off the command line and gone when the run ends
envf="$(mktemp)"
sampler=""
trap 'rm -f "$envf"; [ -z "$sampler" ] || kill "$sampler" 2>/dev/null || true' EXIT
chmod 600 "$envf"
{
  echo "OWLETLY_LOAD_BASE_URL=$base"
  echo "OWLETLY_LOAD_EMAIL=$email"
  echo "OWLETLY_LOAD_PASSWORD=$password"
  echo "OWLETLY_LOAD_TENANT=$tenant"
  echo "OWLETLY_LOAD_EMAILS=$emails"
  echo "OWLETLY_LOAD_DURATION=$duration"
  [ -z "$link_secret" ] || echo "OWLETLY_LOAD_LINK_SECRET=$link_secret"
  env | grep -E '^OWLETLY_LOAD_(RATE_[A-Z_]+|SATURATE_MAX|PRODUCT_ID)=' || true
} >"$envf"

# samples: "<unix> <name> <cpu %> <memory MiB>" of what runs the API, one line now and one every 2 s — the dev process
# through /proc (CPU over the interval, RSS), the rehearsal's api and database containers through docker stats
to_mib() { # "243.3MiB" | "1.2GiB" | "512KiB" → MiB
  local v="$1" n u
  n="${v%%[A-Za-z]*}"
  u="${v#"$n"}"
  case "$u" in GiB | GB) awk -v n="$n" 'BEGIN{printf "%.1f", n*1024}' ;; KiB | kB | KB) awk -v n="$n" 'BEGIN{printf "%.1f", n/1024}' ;; B) awk -v n="$n" 'BEGIN{printf "%.1f", n/1048576}' ;; *) printf '%s' "$n" ;; esac
}
prev_ticks="" prev_now=""
hz="$(getconf CLK_TCK 2>/dev/null || echo 100)"
sample_once() { # file: one line now ("-" for the CPU share until a second sample exists)
  local f="$1" now name cpu mem stat ticks
  now="$(date +%s)"
  case "$sample_kind" in
    ps)
      # utime + stime (fields 14 and 15 of /proc/<pid>/stat, after the bracketed command name) since the last
      # sample, as a share of one CPU over the interval; the resident set from /proc/<pid>/status
      if [ -n "$sample_arg" ] && stat="$(cat "/proc/$sample_arg/stat" 2>/dev/null)" && [ -n "$stat" ]; then
        ticks="$(awk '{ sub(/.*\) /, ""); print $12 + $13 }' <<<"$stat")"
        cpu="-"
        if [ -n "$prev_ticks" ] && [ "$now" -gt "$prev_now" ]; then
          cpu="$(awk -v t="$ticks" -v p="$prev_ticks" -v dt="$((now - prev_now))" -v hz="$hz" 'BEGIN{printf "%.1f", (t - p) * 100 / (dt * hz)}')"
        fi
        prev_ticks="$ticks"; prev_now="$now"
        mem="$(awk '/^VmRSS:/ {printf "%.1f", $2/1024}' "/proc/$sample_arg/status" 2>/dev/null || echo "-")"
        echo "$now owletly-core $cpu ${mem:--}" >>"$f"
      fi
      ;;
    docker)
      # shellcheck disable=SC2086
      docker stats --no-stream --format '{{.Name}} {{.CPUPerc}} {{.MemUsage}}' $sample_arg 2>/dev/null |
        while read -r name cpu mem _; do echo "$now $name ${cpu%\%} $(to_mib "$mem")"; done >>"$f" || true
      ;;
  esac
}
sample() { # file: the first sample now (so even a run of a second has one), then one every 2 s in the background
  sample_once "$1"
  while :; do sleep 2; sample_once "$1"; done &
  sampler=$!
}

# ── the runs ───────────────────────────────────────────────────────────────────────────────────────────────────────
echo "load: $profile → $base; scenarios: $scenarios; $duration each; results in $out"
breached=0
failed=0
for s in $scenarios; do
  echo
  echo "== $s"
  : >"$out/$s.stats"
  sample "$out/$s.stats"
  rc=0
  docker run --rm "${docker_net[@]}" --user "$(id -u):$(id -g)" --env-file "$envf" -e "OWLETLY_LOAD_SUMMARY=/out/$s.json" \
    -v "$here:/load:ro" -v "$out:/out" "$image" run -q "${k6_flags[@]}" "/load/$s.js" 2>&1 | tee "$out/$s.log" || rc=${PIPESTATUS[0]}
  kill "$sampler" 2>/dev/null || true
  wait "$sampler" 2>/dev/null || true
  sampler=""
  case "$rc" in
    0) echo "-- $s: ok" ;;
    99) echo "-- $s: a threshold was breached (see the table)"; breached=1 ;;
    *) echo "-- $s: k6 exited $rc (did not run to the end)" >&2; failed=1 ;;
  esac
done

# ── summary.md ─────────────────────────────────────────────────────────────────────────────────────────────────────
peak() { # stats file, container name, column (3 cpu | 4 MiB) → the maximum of the numeric samples
  awk -v name="$2" -v col="$3" '$2 == name && $col != "-" { if (m == "" || $col + 0 > m) m = $col + 0 } END { if (m == "") print "-"; else printf "%.1f", m }' "$1"
}
{
  echo "# Load: $profile → $base"
  echo
  echo "$(date -u +%FT%TZ) · $(hostname) · $(nproc) CPUs · $(awk '/MemTotal/ {printf "%.1f", $2/1048576}' /proc/meminfo) GiB · $duration per scenario · k6 $image"
  echo
  echo "| Scenario | Requests | req/s | p50 ms | p95 ms | p99 ms | max ms | Failed | Checks | CPU max % | Memory max MiB | Thresholds |"
  echo "|---|---|---|---|---|---|---|---|---|---|---|---|"
  for s in $scenarios; do
    j="$out/$s.json"
    if [ ! -s "$j" ]; then
      echo "| $s | — | — | — | — | — | — | — | — | — | — | **did not run** (see $s.log) |"
      continue
    fi
    all_failed="$(jq -r '.rows[] | select(.scenario == "all") | if .failed_rate == null then "-" else ((.failed_rate * 100 * 100 | round) / 100 | tostring) + "%" end' "$j")"
    all_checks="$(jq -r '.rows[] | select(.scenario == "all") | if .checks_rate == null then "-" else ((.checks_rate * 100 * 100 | round) / 100 | tostring) + "%" end' "$j")"
    verdict="$(jq -r 'if (.thresholds_breached | length) == 0 then "met" else "**breached**: " + (.thresholds_breached | join("; ")) end' "$j")"
    cpu="" mem=""
    while read -r name; do
      [ -n "$name" ] || continue
      cpu="${cpu:+$cpu, }$(peak "$out/$s.stats" "$name" 3)"
      mem="${mem:+$mem, }$(peak "$out/$s.stats" "$name" 4)"
    done < <(awk '{print $2}' "$out/$s.stats" | sort -u)
    jq -r --arg s "$s" --arg failed "$all_failed" --arg checks "$all_checks" --arg cpu "${cpu:--}" --arg mem "${mem:--}" --arg verdict "$verdict" '
      def ms: if . == null then "-" else ((. * 10 | round) / 10 | tostring) end;
      [.rows[] | select(.scenario != "all")] as $rows
      | ($rows | length) as $n
      | $rows | to_entries[] | .value as $r
      | "| " + (if .key == 0 and $n > 1 then $s + " · " else "" end) + $r.scenario + " | " + ($r.requests | tostring) + " | " + ($r.rps | tostring)
        + " | " + ($r.p50_ms | ms) + " | " + ($r.p95_ms | ms) + " | " + ($r.p99_ms | ms) + " | " + ($r.max_ms | ms)
        + " | " + $failed + " | " + $checks + " | " + $cpu + " | " + $mem + " | " + $verdict + " |"' "$j"
  done
  echo
  echo "CPU and memory: the maximum sample (every 2 s) of the process under test during the scenario — the dev profile samples owletly-core (RSS), the rehearsal its core-api and postgres containers (docker stats), in that order."
} >"$out/summary.md"
echo
cat "$out/summary.md"
echo
echo "load: results in $out"
[ "$failed" = 0 ] || exit 1
[ "$breached" = 0 ] || exit 2
exit 0
