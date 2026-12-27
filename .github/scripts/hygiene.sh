#!/usr/bin/env bash
# Git hygiene of a change (kb/runbooks/git-workflow.md §4): what CI's required check "Repository hygiene" enforces on
# every pull request, and what a contributor can run before pushing.
#
#   .github/scripts/hygiene.sh <base-ref> [head-ref]     e.g.  .github/scripts/hygiene.sh origin/dev
#
# HYGIENE_BRANCH and HYGIENE_TITLE (the pull request's head branch and title; CI sets them) are checked when set.
# Checks, each with the reason it exists:
#   1. the branch name follows the hierarchy (feat|fix|chore|docs|ci|refactor|test|perf|release|hotfix/…, dependabot/…)
#   2. the title says what kind of change it is: "type(scope): summary" or a release "vX.Y.Z…: summary"
#   3. no fixup!, squash!, amend! or WIP commit is left in the range (they are for a local rebase, not for history)
#   4. no file that must never be committed: real env files, keys, build output, logs, OS litter, tmp/
#   5. no added or changed file over 5 MB (binaries belong in releases or object storage, not in git)
#   6. no merge-conflict marker left in a changed text file
set -euo pipefail
base="${1:?usage: hygiene.sh <base-ref> [head-ref]}"
head="${2:-HEAD}"
fail=0
bad() { echo "hygiene: $*" >&2; fail=1; }

if [ -n "${HYGIENE_BRANCH:-}" ]; then
  if ! [[ "$HYGIENE_BRANCH" =~ ^(feat|fix|chore|docs|ci|refactor|test|perf|release|hotfix)/[a-z0-9][a-z0-9._/-]*$ ||
    "$HYGIENE_BRANCH" =~ ^dependabot/ || "$HYGIENE_BRANCH" == "dev" ]]; then
    bad "branch '$HYGIENE_BRANCH' does not follow the hierarchy: use feat/, fix/, chore/, docs/, ci/, refactor/, test/, perf/, release/ or hotfix/ and a lower-case name"
  fi
fi

if [ -n "${HYGIENE_TITLE:-}" ]; then
  if ! [[ "$HYGIENE_TITLE" =~ ^(feat|fix|chore|docs|ci|refactor|test|perf|build|revert|style)(\([a-z0-9._/-]+\))?!?:\ .+ ||
    "$HYGIENE_TITLE" =~ ^v[0-9]+\.[0-9]+\.[0-9]+[A-Za-z0-9.-]*:\ .+ ]]; then
    bad "title '$HYGIENE_TITLE' should be 'type(scope): summary' (feat, fix, chore, docs, ci, refactor, test, perf, build, revert, style) or a release 'vX.Y.Z: summary'"
  fi
fi

range="$(git merge-base "$base" "$head")..$head"

while IFS= read -r subject; do
  [ -n "$subject" ] || continue
  if [[ "$subject" =~ ^(fixup|squash|amend)! || "$subject" =~ ^(WIP|wip)([^A-Za-z]|$) ]]; then
    bad "commit '$subject' is a local rebase marker or a WIP commit: squash it before the pull request"
  fi
done < <(git log --format=%s --no-merges "$range")

# the files the change adds or modifies (deletions are always welcome)
mapfile -t changed < <(git diff --name-only --diff-filter=AMR "$range")
for f in "${changed[@]}"; do
  [ -n "$f" ] || continue
  case "$f" in
    *.env.example) ;;
    .env | */.env | .env.* | */.env.*) bad "$f: an env file holds real settings; only *.env.example belongs in git" ;;
    *.pem | *.key | *.p12 | *.pfx | *id_rsa* | *id_ed25519* | *.kdbx | *.age)
      case "$f" in */testdata/* | */fixtures/*) ;; *) bad "$f: key material never belongs in git (keep it in the secrets store)" ;; esac ;;
    node_modules/* | */node_modules/* | */dist/* | dist/* | */.venv/* | .venv/* | */__pycache__/* | */.pytest_cache/*)
      bad "$f: build output or a local environment" ;;
    tmp/* | */tmp/* | *.log | *.swp | *~ | .DS_Store | */.DS_Store | Thumbs.db)
      bad "$f: local litter (it should be ignored, see .gitignore)" ;;
  esac
  if [ -f "$f" ]; then
    size="$(git cat-file -s "$head:$f" 2>/dev/null || echo 0)"
    if [ "$size" -gt $((5 * 1024 * 1024)) ]; then
      bad "$f is $((size / 1024 / 1024)) MB: files over 5 MB belong in a release asset or object storage"
    fi
    # text files only (git's own binary detection); a line that is exactly a conflict marker
    if grep -qv '^-' < <(git diff --numstat "$range" -- "$f"); then
      if git show "$head:$f" 2>/dev/null | grep -nE '^(<<<<<<<|>>>>>>>)( |$)|^=======$' >/dev/null; then
        case "$f" in *.md | *_test.go | */testdata/*) ;; *) bad "$f: a merge-conflict marker was left in" ;; esac
      fi
    fi
  fi
done

if [ "$fail" -ne 0 ]; then
  echo "hygiene: see kb/runbooks/git-workflow.md §4" >&2
  exit 1
fi
echo "hygiene: ok ($(git rev-list --count --no-merges "$range") commits, ${#changed[@]} files)"
