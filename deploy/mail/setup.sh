#!/usr/bin/env bash
# One-time (idempotent) set-up of Owletly's mail server (deploy/prod/mail/compose.yml; kb/runbooks/email-and-sms.md §2):
#
#   deploy/mail/setup.sh [--env-file deploy/prod/.env] [--selector owl1] [--dry-run]
#
#   1. mailboxes: no-reply@ (owletly-core's login, its envelope sender, and the mailbox core reads bounces from over
#      POP3S: the server's sender-spoof protection lets core send only as no-reply@, so bounces return there),
#      privacy@ (P1-19), support@ (feedback copies, A-19), security@, postmaster@, alerts@ (Alertmanager, the gate)
#   2. aliases to postmaster@: abuse@, dmarc@ (DMARC aggregate reports), tls-reports@ (TLS-RPT), hostmaster@
#   3. the DKIM key (RSA 2048, selector owl1) — restart the server once afterwards
#   4. core's settings in the env file, never overwriting a value: OWLETLY_SMTP_URL, OWLETLY_SMTP_PASSWORD,
#      OWLETLY_MAIL_BOUNCE_URL, OWLETLY_MAIL_BOUNCE_PASSWORD (the no-reply@ login too). A bounce URL still naming
#      the old bounces@ mailbox (before 2026-12-07) is moved to no-reply@
#   5. the team mailboxes' first passwords in <env-file>.mail (mode 600, git-ignored): move them to the password
#      manager, then delete that file (accounts-and-secrets.md S19)
#
# It never prints a password. MAIL_EXEC overrides how `setup` is reached (tests: "docker exec -i <container>").
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
prod="$(cd "$here/../prod" && pwd)"
env_file="$prod/.env"
selector=owl1
dry=0
while [ $# -gt 0 ]; do
  case "$1" in
    --env-file) env_file="$2"; shift 2 ;;
    --selector) selector="$2"; shift 2 ;;
    --dry-run) dry=1; shift ;;
    -h|--help) sed -n '2,17p' "$0"; exit 0 ;;
    *) echo "setup.sh: unknown argument $1" >&2; exit 2 ;;
  esac
done
[ -f "$env_file" ] || { echo "setup.sh: $env_file does not exist (run deploy/prod/gen-secrets.sh first)" >&2; exit 1; }
[[ "$selector" =~ ^[a-z0-9-]{1,63}$ ]] || { echo "setup.sh: bad selector" >&2; exit 2; }

get() { grep -E "^$1=" "$env_file" | tail -n 1 | cut -d= -f2-; }
domain="$(get OWLETLY_DOMAIN)"
[[ "$domain" =~ ^[a-z0-9.-]+\.[a-z]{2,}$ ]] || { echo "setup.sh: OWLETLY_DOMAIN missing or invalid in $env_file" >&2; exit 1; }

if [ -n "${MAIL_EXEC:-}" ]; then
  read -r -a mail_exec <<<"$MAIL_EXEC"
else
  mail_exec=("$prod/compose.sh" --profile mail exec -T mail)
fi
run() { if [ "$dry" = 1 ]; then echo "dry-run: setup $*"; else "${mail_exec[@]}" setup "$@"; fi; }
pw() { openssl rand -hex 24; }

# set_once KEY VALUE: append KEY=VALUE unless the env file already has a non-empty value
set_once() {
  local cur
  cur="$(get "$1" || true)"
  if [ -n "$cur" ]; then echo "keep  $1 (already set)"; return; fi
  if [ "$dry" = 1 ]; then echo "dry-run: would set $1"; return; fi
  local tmp; tmp="$(mktemp)"
  grep -vE "^$1=" "$env_file" >"$tmp" || true
  printf '%s=%s\n' "$1" "$2" >>"$tmp"
  cat "$tmp" >"$env_file"; rm -f "$tmp"
  echo "set   $1"
}

existing="$( [ "$dry" = 1 ] || "${mail_exec[@]}" setup email list 2>/dev/null || true)"
has() { grep -qiE "^\* $1( |$)" <<<"$existing" || grep -qiF "$1" <<<"$existing"; }

team_file="$env_file.mail"
umask 077
for box in no-reply privacy support security postmaster alerts; do
  addr="$box@$domain"
  if has "$addr"; then echo "keep  mailbox $addr"; continue; fi
  secret="$(pw)"
  run email add "$addr" "$secret" >/dev/null
  echo "added mailbox $addr"
  case "$box" in
    no-reply) set_once OWLETLY_SMTP_PASSWORD "$secret"; set_once OWLETLY_MAIL_BOUNCE_PASSWORD "$secret" ;;
    *) [ "$dry" = 1 ] || printf '%s=%s\n' "$addr" "$secret" >>"$team_file" ;;
  esac
done
[ -f "$team_file" ] && chmod 600 "$team_file" && echo "team mailbox passwords: $team_file (move them to the password manager, then delete it)"

aliases="$( [ "$dry" = 1 ] || "${mail_exec[@]}" setup alias list 2>/dev/null || true)"
for a in abuse dmarc tls-reports hostmaster; do
  if grep -qiF "$a@$domain" <<<"$aliases"; then echo "keep  alias $a@"; continue; fi
  run alias add "$a@$domain" "postmaster@$domain" >/dev/null
  echo "added alias $a@ -> postmaster@"
done

key_present() { "${mail_exec[@]}" sh -c "ls /tmp/docker-mailserver/opendkim/keys/$domain/$selector.private" >/dev/null 2>&1; }
if [ "$dry" = 1 ] || ! key_present; then
  run config dkim keysize 2048 selector "$selector" domain "$domain" >/dev/null
  echo "created DKIM key $selector for $domain: recreate the mail container once (compose.sh --profile mail up -d --force-recreate mail)"
else
  echo "keep  DKIM key $selector"
fi

set_once OWLETLY_SMTP_URL "smtp://no-reply%40$domain@mail.$domain:587"
# sender-spoof protection (deploy/prod/mail/compose.yml SPOOF_PROTECTION=1): core's envelope sender is no-reply@, so
# bounces come back to no-reply@ and core reads them there. Move a bounce reader still pointed at bounces@.
if [[ "$(get OWLETLY_MAIL_BOUNCE_URL || true)" == pop3s://bounces%40* ]]; then
  if [ "$dry" = 1 ]; then echo "dry-run: would move OWLETLY_MAIL_BOUNCE_URL to no-reply@"
  else
    tmp="$(mktemp)"
    grep -vE '^OWLETLY_MAIL_BOUNCE_(URL|PASSWORD)=' "$env_file" >"$tmp" || true
    printf 'OWLETLY_MAIL_BOUNCE_PASSWORD=%s\n' "$(get OWLETLY_SMTP_PASSWORD)" >>"$tmp"
    cat "$tmp" >"$env_file"; rm -f "$tmp"
    echo "moved OWLETLY_MAIL_BOUNCE_URL from bounces@ to no-reply@ (sender-spoof protection)"
  fi
fi
set_once OWLETLY_MAIL_BOUNCE_URL "pop3s://no-reply%40$domain@mail.$domain:995"
if [ -n "$(get OWLETLY_SMTP_PASSWORD || true)" ]; then set_once OWLETLY_MAIL_BOUNCE_PASSWORD "$(get OWLETLY_SMTP_PASSWORD)"; fi
echo
echo "next: restart core (compose.sh up -d core-api core-worker), publish the DNS records:"
echo "      deploy/mail/dns-records.sh --domain $domain --ipv4 <server IPv4> --from-container"
