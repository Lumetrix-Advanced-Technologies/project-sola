#!/usr/bin/env bash
# The compaction's finders (kb/architecture/compaction.md §4 and §6, D-1695), all local: dead Go code, staticcheck,
# unused TypeScript exports and files (knip.json), copy-paste per language (.jscpd.json), and the brain's ruff and
# vulture. Prints one count per finder; the full reports go to $OUT (default a temporary directory).
#
#   scripts/compaction/finders.sh
#
# Binaries: GOBIN (default ~/go/bin: deadcode, staticcheck), KNIP and JSCPD (default: npx knip / npx jscpd).
set -uo pipefail
root="$(cd "$(dirname "$0")/../.." && pwd)"
OUT="${OUT:-$(mktemp -d)}"
mkdir -p "$OUT"
GOBIN="${GOBIN:-$HOME/go/bin}"
KNIP="${KNIP:-npx --no-install knip}"
JSCPD="${JSCPD:-npx --no-install jscpd}"
count() { printf '%-34s %s\n' "$1" "$2"; }

cd "$root/services/core"
"$GOBIN/deadcode" ./... >"$OUT/deadcode.txt" 2>&1
count "deadcode (core)" "$(grep -c 'unreachable func' "$OUT/deadcode.txt")"
"$GOBIN/deadcode" -test ./... >"$OUT/deadcode-test.txt" 2>&1
count "deadcode -test (core)" "$(grep -c 'unreachable func' "$OUT/deadcode-test.txt")"
"$GOBIN/staticcheck" ./... >"$OUT/staticcheck.txt" 2>&1
count "staticcheck (core)" "$(grep -c '^[^ ].*:[0-9]*:[0-9]*: ' "$OUT/staticcheck.txt")"
cd "$root/services/telephony-gateway"
"$GOBIN/staticcheck" ./... >"$OUT/staticcheck-telephony.txt" 2>&1
count "staticcheck (telephony)" "$(grep -c '^[^ ].*:[0-9]*:[0-9]*: ' "$OUT/staticcheck-telephony.txt")"

cd "$root"
$KNIP --reporter json >"$OUT/knip.json" 2>"$OUT/knip.err"
node -e '
const d = JSON.parse(require("fs").readFileSync(process.argv[1], "utf8"))
const n = (k) => d.issues.reduce((s, i) => s + (i[k] ? (Array.isArray(i[k]) ? i[k].length : Object.keys(i[k]).length) : 0), 0)
for (const k of ["exports", "types", "unlisted", "dependencies", "devDependencies"]) console.log(`knip ${k}`.padEnd(34), n(k))
console.log("knip files".padEnd(34), d.files.length)' "$OUT/knip.json"

# jscpd per language (one run with every language runs out of memory); TypeScript counts only its typescript and tsx
# formats (jscpd 4.3 also reads .tsx as javascript)
jscpd() { # name, formats to count, formats, paths…
  local name="$1" keep="$2" formats="$3"
  shift 3
  $JSCPD --silent --format "$formats" --reporters json --output "$OUT/jscpd-$name" "$@" >/dev/null 2>&1
  node -e '
const d = JSON.parse(require("fs").readFileSync(process.argv[1], "utf8"))
const keep = process.argv[2].split(",")
let clones = 0, lines = 0
for (const [f, s] of Object.entries(d.statistics.formats)) if (keep.includes(f)) { clones += s.total.clones; lines += s.total.duplicatedLines }
const test = (n) => /_test\.go$|\.test\.tsx?$|\/test\/|\/tests\//.test(n)
const outside = d.duplicates.filter((c) => keep.includes(c.format) && !test(c.firstFile.name) && !test(c.secondFile.name)).length
console.log(`jscpd ${process.argv[3]} clones (lines)`.padEnd(34), `${clones} (${lines}), ${outside} outside tests`)' "$OUT/jscpd-$name/jscpd-report.json" "$keep" "$name"
}
jscpd ts typescript,tsx typescript,tsx packages apps
jscpd go go go services/core services/telephony-gateway
jscpd py python python services/brain

cd "$root/services/brain"
count "ruff" "$(.venv/bin/ruff check . --output-format concise 2>/dev/null | grep -c ':[0-9]*:[0-9]*: ')"
count "vulture (60 % confidence)" "$(.venv/bin/vulture src tests --min-confidence 60 2>/dev/null | wc -l)"
echo "reports: $OUT"
