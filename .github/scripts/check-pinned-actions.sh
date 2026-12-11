#!/usr/bin/env bash
# Every third-party GitHub Action is pinned by its full commit SHA, with the release it was taken from as a comment:
#   - uses: actions/checkout@fbc6f3992d24b796d5a048ff273f7fcc4a7b6c09 # v5.1.0
# A tag (v5) can be moved by whoever controls the action's repository; a SHA cannot, and release.yml holds
# packages:write and id-token:write (supply-chain hardening, phase-1 review, 2026-12-07; kb/runbooks/deploy.md §8).
# Local actions and reusable workflows of this repository (./...) and docker:// images pinned by digest are allowed.
# Dependabot (.github/dependabot.yml) proposes SHA bumps weekly.
#
#   .github/scripts/check-pinned-actions.sh [workflow files...]   (default: .github/workflows/*.yml)
set -euo pipefail
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
files=("$@")
[ ${#files[@]} -gt 0 ] || files=("$root"/.github/workflows/*.yml)
bad=0
for f in "${files[@]}"; do
  while IFS= read -r line; do
    n="${line%%:*}"
    ref="$(sed -E 's/^[0-9]+:[[:space:]]*(-[[:space:]]*)?uses:[[:space:]]*//; s/[[:space:]]+#.*$//; s/^["'\'']//; s/["'\'']$//' <<<"$line")"
    case "$ref" in
      ./*) continue ;;
      docker://*@sha256:*) continue ;;
    esac
    if ! [[ "$ref" =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_./-]+@[0-9a-f]{40}$ ]]; then
      echo "$f:$n: not pinned by commit SHA: $ref"
      bad=1
    elif ! grep -qE '#[[:space:]]*v[0-9]' <<<"$line"; then
      echo "$f:$n: pinned, but the release it was taken from is missing (add '# vX.Y.Z'): $ref"
      bad=1
    fi
  done < <(grep -nE '^[[:space:]]*(-[[:space:]]*)?uses:' "$f" || true)
done
exit "$bad"
