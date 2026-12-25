#!/usr/bin/env bash
# The compaction's line counts (kb/architecture/compaction.md §4, D-1695): scc's Code column per area, hand-written
# files only (generated files, testdata and the API-shape snapshots excluded), over the files git tracks or would track.
#
#   scripts/compaction/measure.sh [tree root]      (default: the repository this script is in)
#
# SCC=/path/to/scc overrides the binary (default ~/go/bin/scc, scc 3.7.0 for the K0 baseline).
set -euo pipefail
root="${1:-$(cd "$(dirname "$0")/../.." && pwd)}"
cd "$root"
SCC="${SCC:-$HOME/go/bin/scc}"

# generated or snapshot paths: never counted (every new generated path is added here and in .jscpd.json / knip.json)
generated='\.generated\.ts$|/testdata/|api-surface\.txt$|api-requests\.txt$|/tests/data/'

files() { # the files under $1 that git tracks or would track (a tree without .git: every file)
  if git rev-parse --git-dir >/dev/null 2>&1; then
    git ls-files -co --exclude-standard -- "$1" | while read -r f; do [ -f "$f" ] && printf '%s\n' "$f"; done
  else
    find "$1" -type f
  fi | grep -Ev "$generated" || true
}

row() { # area name; the file list on stdin
  local list
  list=$(cat)
  if [ -z "$list" ]; then printf '%-30s %6d %9d %9d\n' "$1" 0 0 0; return; fi
  printf '%s\n' "$list" | tr '\n' '\0' | xargs -0 "$SCC" --no-cocomo --no-complexity -f csv |
    awk -F, -v n="$1" 'NR > 1 && $1 != "Language" {f += $8; l += $2; c += $3} END {printf "%-30s %6d %9d %9d\n", n, f, l, c}'
}

printf '%-30s %6s %9s %9s\n' area files lines code
for svc in services/core services/telephony-gateway; do
  files "$svc" | grep '\.go$' | grep -v '_test\.go$' | row "go ${svc#services/}"
  files "$svc" | grep '_test\.go$' | row "go ${svc#services/} tests"
done
# tests: *.test.ts(x), anything under a test/ directory, and the SDK's snapshot tooling (packages/sdk/scripts: the
# surface and request snapshots of §3.2, run only by their tests), so the SDK's baseline counts its own code only
tests='\.test\.tsx?$|/test/|^packages/sdk/scripts/'
for ws in apps/console apps/ops packages/sdk apps/checkout packages/ui apps/demo apps/site; do
  files "$ws" | grep -E '\.(ts|tsx|mts|cts|js|mjs)$' | grep -Ev "$tests" | row "ts $ws"
  files "$ws" | grep -E '\.(ts|tsx|mts|cts|js|mjs)$' | grep -E "$tests" | row "ts $ws tests"
done
files services/brain | grep '\.py$' | grep -v '/tests/' | row "py brain"
files services/brain | grep '\.py$' | grep '/tests/' | row "py brain tests"
