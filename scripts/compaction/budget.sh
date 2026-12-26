#!/usr/bin/env bash
# The code budgets of the compaction (kb/architecture/compaction.md §10, ADR-0033, D-1695): fails when an area's code
# lines grow past its budget plus the margin, when a hand-written source file is longer than the limit, when more
# hand-written TypeScript lines are wider than the column limit than its budget allows, or when knip or jscpd count more
# than their budget. The budgets are scripts/compaction/budget.txt.
#
#   scripts/compaction/budget.sh [loc|files|width|knip|jscpd]...     (default: all five)
#
# SCC, KNIP and JSCPD name the binaries (default ~/go/bin/scc, npx --no-install knip, npx --no-install jscpd); CI
# (ci.yml, job compaction) pins scc 3.7.0, knip 5.88.1 and jscpd 4.3.0.
set -uo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
root="$(cd "$here/../.." && pwd)"
cd "$root" || exit 2
budgets="${BUDGETS:-$here/budget.txt}" # BUDGETS: another budget file (to try a change of it)
KNIP="${KNIP:-npx --no-install knip}"
JSCPD="${JSCPD:-npx --no-install jscpd}"
checks=("$@")
[ ${#checks[@]} -eq 0 ] && checks=(loc files width knip jscpd)
failed=0
fail() { printf 'FAIL  %s\n' "$*"; failed=1; }
ok() { printf 'ok    %s\n' "$*"; }
budget() { # the budget lines of a kind, without the kind
  grep -E "^$1 " "$budgets" | sed -E "s/^$1 //"
}

check_loc() {
  local margin measured
  margin="$(budget margin)"
  measured="$("$here/measure.sh")" || { fail "measure.sh"; return; }
  while read -r line; do
    local area="${line% *}" max="${line##* }" code
    code="$(printf '%s\n' "$measured" | awk -v a="$area" '{n = $1; for (i = 2; i <= NF - 3; i++) n = n " " $i; if (n == a) print $NF}')"
    if [ -z "$code" ]; then fail "loc $area: measure.sh prints no such area"; continue; fi
    local limit=$((max + (max * margin + 99) / 100))
    if [ "$code" -gt "$limit" ]; then
      fail "loc $area: $code code lines, budget $max + $margin % = $limit (delete code, or raise the budget in budget.txt in a reviewed change)"
    else
      ok "loc $area: $code of $max (+$margin %)"
    fi
  done < <(budget loc)
  # an area measure.sh prints that has no budget fails too: a new workspace gets its budget when it is added
  while read -r area; do
    grep -qE "^loc $area [0-9]+$" "$budgets" || fail "loc $area: no budget in budget.txt"
  done < <(printf '%s\n' "$measured" | awk 'NR > 1 {n = $1; for (i = 2; i <= NF - 3; i++) n = n " " $i; print n}')
}

check_files() { # every hand-written Go, TypeScript, JavaScript and Python file git tracks or would track
  local max over
  max="$(budget file-lines)"
  over="$(git ls-files -co --exclude-standard -- '*.go' '*.ts' '*.tsx' '*.js' '*.mjs' '*.cjs' '*.py' |
    grep -Ev '\.generated\.ts$|/testdata/|/tests/data/|(^|/)node_modules/' |
    while read -r f; do [ -f "$f" ] && printf '%s %s\n' "$(wc -l <"$f")" "$f"; done |
    awk -v m="$max" '$1 > m' | sort -rn)"
  if [ -n "$over" ]; then
    fail "files over $max lines (split along the file's seams, compaction.md §10):"
    printf '%s\n' "$over" | sed 's/^/      /'
  else
    ok "file-lines: none over $max"
  fi
}

check_width() { # hand-written TypeScript and TSX lines wider than COLS columns (characters, not bytes): at most MAX
  local cols max n
  read -r cols max < <(budget wide-lines)
  n="$(git ls-files -co --exclude-standard -- 'apps/*.ts' 'apps/*.tsx' 'packages/*.ts' 'packages/*.tsx' |
    grep -Ev '\.generated\.ts$|/testdata/|(^|/)node_modules/' |
    node -e '
const fs = require("fs")
const cols = Number(process.argv[1])
let n = 0
for (const f of fs.readFileSync(0, "utf8").split("\n")) {
  if (!f || !fs.existsSync(f)) continue
  for (const l of fs.readFileSync(f, "utf8").split("\n")) if ([...l].length > cols) n++
}
console.log(n)' "$cols")"
  if [ "$n" -gt "$max" ]; then
    fail "wide-lines: $n TypeScript lines over $cols columns, budget $max (break the new ones, compaction.md §16)"
  else
    ok "wide-lines: $n over $cols columns of $max"
  fi
}

check_knip() {
  local report
  report="$(mktemp)"
  $KNIP --reporter json >"$report" 2>/dev/null
  while read -r kind max; do
    local n
    n="$(node -e '
const d = JSON.parse(require("fs").readFileSync(process.argv[1], "utf8"))
const k = process.argv[2]
if (k === "files") { console.log(d.files.length); process.exit() }
console.log(d.issues.reduce((s, i) => s + (i[k] ? (Array.isArray(i[k]) ? i[k].length : Object.keys(i[k]).length) : 0), 0))' "$report" "$kind")"
    if [ -z "$n" ]; then fail "knip $kind: no report"; continue; fi
    if [ "$n" -gt "$max" ]; then fail "knip $kind: $n, budget $max"; else ok "knip $kind: $n of $max"; fi
  done < <(budget knip)
  rm -f "$report"
}

check_jscpd() { # per language, as finders.sh counts (one run with every language runs out of memory)
  local out
  out="$(mktemp -d)"
  while read -r lang max; do
    local formats paths
    case "$lang" in
    ts) formats=typescript,tsx paths=(packages apps) ;;
    go) formats=go paths=(services/core services/telephony-gateway) ;;
    py) formats=python paths=(services/brain) ;;
    *) fail "jscpd $lang: unknown language"; continue ;;
    esac
    $JSCPD --silent --format "$formats" --reporters json --output "$out/$lang" "${paths[@]}" >/dev/null 2>&1
    local n
    n="$(node -e '
const d = JSON.parse(require("fs").readFileSync(process.argv[1], "utf8"))
const keep = process.argv[2].split(",")
let n = 0
for (const [f, s] of Object.entries(d.statistics.formats)) if (keep.includes(f)) n += s.total.clones
console.log(n)' "$out/$lang/jscpd-report.json" "$formats" 2>/dev/null)"
    if [ -z "$n" ]; then fail "jscpd $lang: no report"; continue; fi
    if [ "$n" -gt "$max" ]; then fail "jscpd $lang: $n clones, budget $max"; else ok "jscpd $lang: $n clones of $max"; fi
  done < <(budget jscpd)
  rm -rf "$out"
}

for c in "${checks[@]}"; do
  case "$c" in
  loc) check_loc ;;
  files) check_files ;;
  width) check_width ;;
  knip) check_knip ;;
  jscpd) check_jscpd ;;
  *) echo "unknown check: $c (loc, files, width, knip, jscpd)" >&2; exit 2 ;;
  esac
done
exit $failed
