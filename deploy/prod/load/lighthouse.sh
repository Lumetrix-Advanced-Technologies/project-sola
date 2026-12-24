#!/usr/bin/env bash
# Lighthouse (headless Chrome) against the built shopper pages and console (kb/runbooks/deploy.md §4.2; beta E18):
# the scores (performance, accessibility, best practices) and the field metrics (FCP, LCP, TBT, CLS, speed index) as
# one table row per URL, from Lighthouse's JSON. It measures what is served to it: run `vite preview` for the apps
# (apps/checkout on :5175, apps/console on :5173, both proxying the API to the dev core) or point it at a rehearsal's
# pay. and app. hosts with the CA trusted. Nothing is written but the reports.
#
#   deploy/prod/load/lighthouse.sh <url> [<url>…]
#   OWLETLY_LH_OUT=<dir>         the JSON reports (default <rehearsal dir>/load/lighthouse-<UTC time>)
#   OWLETLY_LH_FORM_FACTOR=      mobile (default: the shopper pages are phones) | desktop (the console)
#   OWLETLY_LH_RUNS=<n>          runs per URL, the median kept (default 3)
#   OWLETLY_LH_BIN=<command>     default: lighthouse on PATH (npm i -g lighthouse, or OWLETLY_LH_BIN="npx lighthouse")
#   OWLETLY_LH_CHROME_FLAGS=     default "--headless=new --no-sandbox --disable-gpu"
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
prod="$(cd "$here/.." && pwd)"
dir="${OWLETLY_REHEARSAL_DIR:-$prod/rehearsal}"
out="${OWLETLY_LH_OUT:-$dir/load/lighthouse-$(date -u +%Y%m%dT%H%M%SZ)}"
form="${OWLETLY_LH_FORM_FACTOR:-mobile}"
runs="${OWLETLY_LH_RUNS:-3}"
bin="${OWLETLY_LH_BIN:-lighthouse}"
flags="${OWLETLY_LH_CHROME_FLAGS:---headless=new --no-sandbox --disable-gpu}"

[ $# -gt 0 ] || { sed -n '2,15p' "$0" | sed 's/^# \{0,1\}//' >&2; exit 1; }
case "$form" in mobile | desktop) ;; *) echo "lighthouse: OWLETLY_LH_FORM_FACTOR is mobile or desktop" >&2; exit 1 ;; esac
case "$runs" in '' | *[!0-9]*) echo "lighthouse: OWLETLY_LH_RUNS is a number" >&2; exit 1 ;; esac
command -v jq >/dev/null || { echo "lighthouse: jq is required" >&2; exit 1; }
# shellcheck disable=SC2086
command -v ${bin%% *} >/dev/null || { echo "lighthouse: $bin not found (npm i -g lighthouse, or OWLETLY_LH_BIN=\"npx lighthouse\")" >&2; exit 1; }
mkdir -p "$out"

preset=()
[ "$form" = mobile ] || preset=(--preset=desktop)

# metric <report> <audit>: a numeric audit value (ms, or unitless for CLS)
metric() { jq -r --arg a "$2" '.audits[$a].numericValue // empty' "$1"; }
score() { jq -r --arg c "$2" '(.categories[$c].score // 0) * 100 | round' "$1"; }

{
  echo "| URL | Form factor | Performance | Accessibility | Best practices | FCP ms | LCP ms | TBT ms | CLS | Speed index ms | Transfer KB |"
  echo "|---|---|---|---|---|---|---|---|---|---|---|"
} >"$out/summary.md"
n=0
rc=0
for url in "$@"; do
  n=$((n + 1))
  reports=()
  for ((i = 1; i <= runs; i++)); do
    report="$out/$n-$i.json"
    # shellcheck disable=SC2086
    if ! $bin "$url" "${preset[@]}" --output=json --output-path="$report" --quiet --chrome-flags="$flags" \
      --only-categories=performance,accessibility,best-practices >"$out/$n-$i.log" 2>&1; then
      echo "lighthouse: run $i of $url failed (see $out/$n-$i.log)" >&2
      rc=1
      continue
    fi
    reports+=("$report")
  done
  if [ "${#reports[@]}" = 0 ]; then
    echo "| $url | $form | — | — | — | — | — | — | — | — | **failed** |" >>"$out/summary.md"
    continue
  fi
  # the median run by performance score (Lighthouse's own advice for repeated runs)
  median="$(for r in "${reports[@]}"; do printf '%s\t%s\n' "$(score "$r" performance)" "$r"; done | sort -n | awk -v k="$(((${#reports[@]} + 1) / 2))" 'NR == k { print $2 }')"
  fmt() { awk -v v="$1" 'BEGIN{ if (v == "") print "-"; else printf "%d", v + 0.5 }'; }
  printf '| %s | %s | %s | %s | %s | %s | %s | %s | %s | %s | %s |\n' "$url" "$form" \
    "$(score "$median" performance)" "$(score "$median" accessibility)" "$(score "$median" best-practices)" \
    "$(fmt "$(metric "$median" first-contentful-paint)")" "$(fmt "$(metric "$median" largest-contentful-paint)")" \
    "$(fmt "$(metric "$median" total-blocking-time)")" "$(jq -r '.audits["cumulative-layout-shift"].numericValue // "-" | if type == "number" then (. * 1000 | round / 1000) else . end' "$median")" \
    "$(fmt "$(metric "$median" speed-index)")" \
    "$(jq -r '(.audits["total-byte-weight"].numericValue // 0) / 1024 | round' "$median")" >>"$out/summary.md"
done
cat "$out/summary.md"
echo
echo "lighthouse: $runs run(s) per URL, the median by performance score; reports in $out"
exit "$rc"
