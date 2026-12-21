#!/usr/bin/env bash
# Accounts of the sign-in gate (A-13 admins, A-14 the testers' allow-list; kb/runbooks/deploy.md §5). Edits
# deploy/prod/gate/accounts/users.yml (git-ignored, mode 600) on the server; the gate reloads it by itself (it mounts the
# directory read-only, so the gate never rewrites it).
#
#   gate/user.sh add <username> <email> <admins|testers> ["Display Name"]   prints a one-time password ONCE
#   gate/user.sh reset <username>                                            new one-time password, printed once
#   gate/user.sh disable|enable <username>
#   gate/user.sh remove <username>
#   gate/user.sh list                                                         names, emails, groups (never hashes)
#   gate/user.sh codes                                                        the gate's last one-time codes (no mail yet)
#   gate/user.sh totp <username> [--force]                                    enrol TOTP now; prints the otpauth URI once
#
# Pass the one-time password to the person privately (A-27), never by email or a group chat. They register TOTP at
# https://auth.<domain> on first sign-in (admins must: A-13). At most OWLETLY_GATE_MAX_ADMINS (default 3) admins.
# OWLETLY_GATE_USERS overrides the file (tests); OWLETLY_GATE_HASHER overrides how a password is hashed (tests).
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
users="${OWLETLY_GATE_USERS:-$here/accounts/users.yml}"
max_admins="${OWLETLY_GATE_MAX_ADMINS:-3}"
image="${OWLETLY_GATE_IMAGE:-authelia/authelia:4.39}"

die() { echo "gate/user.sh: $*" >&2; exit 1; }

# The gate refuses to start with an empty accounts file, so a new file holds one DISABLED placeholder whose password
# nobody knows (the digest of 64 random characters that were thrown away); it can never sign in.
# shellcheck disable=SC2016 # a literal argon2 digest, not an expansion
PLACEHOLDER_DIGEST='$argon2id$v=19$m=65536,t=3,p=2$G7qWuwoVFo05r+E5F2zvIw$LCWxjgJOW8ybFzGTXO0zw4BmgDMoeDufWcAUnvuG6Ac'
ensure_file() {
  if [ ! -f "$users" ]; then
    mkdir -p "$(dirname "$users")"
    (
      umask 077
      printf '# Sign-in gate accounts (deploy/prod/gate/user.sh). Never commit this file.\nusers:\n'
      printf '  disabled-placeholder:\n    disabled: true\n    displayname: "placeholder (never signs in)"\n'
      printf '    email: "placeholder@invalid"\n    password: '"'%s'"'\n    groups: []\n' "$PLACEHOLDER_DIGEST"
    ) >"$users"
  fi
  [ -O "$users" ] || die "$users is not owned by $(id -un): fix its owner first (it must never be written by the gate)"
  chmod 600 "$users"
}

# prints "<password>\t<digest>": a random 24-character password and its argon2id digest (the gate's own parameters)
hash_new_password() {
  if [ -n "${OWLETLY_GATE_HASHER:-}" ]; then "$OWLETLY_GATE_HASHER"; return; fi
  local out pw digest
  out="$(docker run --rm --network none "$image" authelia crypto hash generate argon2 --random --random.length 24 \
    --random.charset alphanumeric --iterations 3 --memory 65536 --parallelism 2)"
  pw="$(printf '%s\n' "$out" | sed -n 's/^Random Password: //p')"
  digest="$(printf '%s\n' "$out" | sed -n 's/^Digest: //p')"
  [ -n "$pw" ] && [ -n "$digest" ] || die "could not generate a password with $image"
  printf '%s\t%s\n' "$pw" "$digest"
}

valid_name() { [[ "$1" =~ ^[a-z0-9][a-z0-9._-]{1,31}$ ]] || die "username must be 2-32 of a-z 0-9 . _ - (got '$1')"; }
exists() { grep -qE "^  $1:\$" "$users"; }

# the block of one user: from "  <name>:" up to the next line that is not indented by 4 spaces
block() { awk -v u="  $1:" '$0 == u {on=1; print; next} on && /^    / {print; next} {on=0}' "$users"; }

admins_count() { grep -cE '^    groups: \[.*"admins".*\]$' "$users" || true; }

# replace_users <tmp>: puts a new version of the accounts file in place in ONE rename, never by appending (a block
# appended in several writes could be loaded without its groups line). The gate reloads the file when it changes but
# misses a change that follows the previous one within about a second (measured in the rehearsal of 2026-12-07: a
# remove and an add 0.3 s apart gave one reload, and the new account was unknown to the gate): wait until the file in
# place is more than a second old first.
replace_users() {
  local tmp="$1" mt
  chmod 600 "$tmp"
  if [ -f "$users" ]; then
    mt="$(date -r "$users" +%s%N)"
    while [ $(($(date +%s%N) - mt)) -lt 1100000000 ]; do sleep 0.1; done
    touch "$tmp"
  fi
  mv "$tmp" "$users"
}

set_line() { # user key value: replaces "    key: ..." inside the user's block
  local tmp
  tmp="$(mktemp "${users}.XXXXXX")"
  awk -v u="  $1:" -v k="    $2:" -v v="    $2: $3" '
    $0 == u {on=1; print; next}
    on && index($0, k) == 1 {print v; next}
    on && !/^    / {on=0}
    {print}' "$users" >"$tmp"
  replace_users "$tmp"
}

cmd="${1:-}"
[ -n "$cmd" ] || { sed -n '2,15p' "$0"; exit 2; }
shift
case "$cmd" in
  add)
    [ $# -ge 3 ] || die "usage: add <username> <email> <admins|testers> [\"Display Name\"]"
    name="$1" email="$2" group="$3" display="${4:-$1}"
    valid_name "$name"
    [[ "$email" =~ ^[^@[:space:]\"]+@[^@[:space:]\"]+\.[^@[:space:]\"]+$ ]] || die "not an email address: $email"
    [[ "$display" != *'"'* ]] || die "the display name cannot contain a double quote"
    case "$group" in admins|testers) ;; *) die "group must be admins or testers (got '$group')";; esac
    ensure_file
    exists "$name" && die "user $name exists (use reset, enable or remove)"
    if grep -qiE "^    email: \"$(printf '%s' "$email" | sed 's/[].[^$*+?(){}|\\/]/\\&/g')\"\$" "$users"; then
      die "email $email is already used by another account"
    fi
    if [ "$group" = admins ] && [ "$(admins_count)" -ge "$max_admins" ]; then
      die "already $max_admins admins (A-13 allows at most $max_admins): remove one first"
    fi
    IFS=$'\t' read -r pw digest < <(hash_new_password)
    tmp="$(mktemp "${users}.XXXXXX")"
    {
      cat "$users"
      printf '  %s:\n' "$name"
      printf '    disabled: false\n'
      printf '    displayname: "%s"\n' "$display"
      printf '    email: "%s"\n' "$email"
      printf "    password: '%s'\n" "$digest"
      printf '    groups: ["%s"]\n' "$group"
    } >"$tmp"
    replace_users "$tmp"
    echo "added $name ($email) to $group."
    echo "one-time password (shown once, pass it privately): $pw"
    ;;
  reset)
    [ $# -eq 1 ] || die "usage: reset <username>"
    ensure_file; exists "$1" || die "no user $1"
    IFS=$'\t' read -r pw digest < <(hash_new_password)
    set_line "$1" password "'$digest'"
    echo "new one-time password for $1 (shown once, pass it privately): $pw"
    ;;
  disable|enable)
    [ $# -eq 1 ] || die "usage: $cmd <username>"
    ensure_file; exists "$1" || die "no user $1"
    set_line "$1" disabled "$([ "$cmd" = disable ] && echo true || echo false)"
    echo "$1 ${cmd}d"
    ;;
  remove)
    [ $# -eq 1 ] || die "usage: remove <username>"
    ensure_file; exists "$1" || die "no user $1"
    tmp="$(mktemp "${users}.XXXXXX")"
    awk -v u="  $1:" '$0 == u {skip=1; next} skip && /^    / {next} {skip=0; print}' "$users" >"$tmp"
    replace_users "$tmp"
    echo "removed $1 (their gate sessions end within the session inactivity time; restart the gate to end them now)"
    ;;
  list)
    ensure_file
    awk '/^  [^ ].*:$/ {name=substr($1, 1, length($1)-1)}
         /^    disabled: / {dis=$2}
         /^    email: / {em=$2}
         /^    groups: / {sub(/^    groups: /, ""); printf "%-20s %-32s %-14s %s\n", name, em, $0, (dis == "true" ? "disabled" : "")}' "$users" | tr -d '"'
    ;;
  codes)
    "$here/../compose.sh" exec -T gate sh -c 'tail -n 60 /data/notifications.txt 2>/dev/null || echo "(no one-time codes yet)"'
    ;;
  totp)
    # enrol the user's authenticator without mail: prints the otpauth:// URI ONCE (scan it as a QR code, e.g.
    # `qrencode -t ansiutf8 '<uri>'`, or type the secret); --force replaces an existing one
    [ $# -ge 1 ] || die "usage: totp <username> [--force]"
    ensure_file; exists "$1" || die "no user $1"
    force=(); [ "${2:-}" = --force ] && force=(--force)
    "$here/../compose.sh" exec -T gate authelia storage user totp generate "$1" "${force[@]}" \
      --config /config/configuration.yml | sed -n "s/.*URI '\(otpauth:[^']*\)'.*/\1/p"
    ;;
  init) # create the file with its placeholder when missing (compose.sh does this before the gate starts)
    ensure_file
    ;;
  block) # internal, for tests
    block "$1"
    ;;
  *)
    die "unknown command $cmd (add, reset, disable, enable, remove, list, codes, totp)"
    ;;
esac
