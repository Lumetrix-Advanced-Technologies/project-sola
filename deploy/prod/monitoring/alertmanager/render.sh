#!/bin/sh
# Alertmanager's entrypoint: renders /tmp/alertmanager.yml from the alert channels in the environment
# (deploy/prod/.env: OWLETLY_ALERT_*), so no token is ever written into the repository, then starts Alertmanager.
#
# Routing (A-20: a named primary and backup on duty 10:00-22:00 Asia/Dhaka, D-1692):
#   severity=critical   immediately, at any hour, to every configured channel of the person on duty; then the
#                       escalation chain (beta E12, kb/runbooks/on-call.md §4): the same alert reaches the BACKUP after
#                       OWLETLY_ALERT_ESCALATE_BACKUP_AFTER (default 15m) and the founder SPONSOR after
#                       OWLETLY_ALERT_ESCALATE_SPONSOR_AFTER (default 30m) unless it was acknowledged or resolved first.
#                       "Acknowledged" is a silence on the alert (Alertmanager UI or `amtool silence add`, the on-duty
#                       person's name in the comment): Alertmanager has no other acknowledgement, and a silenced alert
#                       never reaches a receiver. The chain is three sibling routes with `continue` and a longer
#                       group_wait each: a group whose alerts are all silenced or resolved when its wait ends sends
#                       nothing. A backup or sponsor is configured by its own address (OWLETLY_ALERT_BACKUP_*,
#                       OWLETLY_ALERT_SPONSOR_*: an email, a Telegram chat id with the same bot, or both); without one
#                       that step of the chain is left out and the container says so.
#   severity=warning    only inside the on-call window; outside it the notification waits for 10:00
#   alertname=Watchdog  nobody: the always-firing proof that the alert pipeline works, which the heartbeat checks
#                       before it pings the watch VPS (monitoring.md §4)
# Channels: Telegram (bot token + chat id) and email (address + smarthost, the mail slot). With neither, alerts are
# only visible at https://mon.<domain>/alertmanager/ and the container logs a warning.
set -eu

out="${OWLETLY_RENDER_OUT:-/tmp/alertmanager.yml}"
tg_token="${OWLETLY_ALERT_TELEGRAM_BOT_TOKEN:-}"
tg_chat="${OWLETLY_ALERT_TELEGRAM_CHAT_ID:-}"
mail_to="${OWLETLY_ALERT_EMAIL_TO:-}"
smarthost="${OWLETLY_ALERT_SMTP_SMARTHOST:-}"
backup_mail="${OWLETLY_ALERT_BACKUP_EMAIL_TO:-}"
backup_chat="${OWLETLY_ALERT_BACKUP_TELEGRAM_CHAT_ID:-}"
sponsor_mail="${OWLETLY_ALERT_SPONSOR_EMAIL_TO:-}"
sponsor_chat="${OWLETLY_ALERT_SPONSOR_TELEGRAM_CHAT_ID:-}"
backup_after="${OWLETLY_ALERT_ESCALATE_BACKUP_AFTER:-15m}"
sponsor_after="${OWLETLY_ALERT_ESCALATE_SPONSOR_AFTER:-30m}"

# a Prometheus duration a route's group_wait takes: digits and one unit; anything else (a typo) stops the container
# rather than rendering a chain that never escalates
duration_ok() { case "$1" in *[!0-9smh]*|"") return 1 ;; [0-9]*[smh]) return 0 ;; *) return 1 ;; esac; }
duration_ok "$backup_after" || { echo "render.sh: OWLETLY_ALERT_ESCALATE_BACKUP_AFTER=$backup_after: want <n>s, <n>m or <n>h" >&2; exit 1; }
duration_ok "$sponsor_after" || { echo "render.sh: OWLETLY_ALERT_ESCALATE_SPONSOR_AFTER=$sponsor_after: want <n>s, <n>m or <n>h" >&2; exit 1; }
chat_ok() { case "$1" in -[0-9]*|[0-9]*) return 0 ;; *) return 1 ;; esac; }
# a Telegram step needs the bot; an email step needs the smarthost (like the on-duty channels)
[ -z "$backup_chat" ] || [ -n "$tg_token" ] || { echo "render.sh: OWLETLY_ALERT_BACKUP_TELEGRAM_CHAT_ID without OWLETLY_ALERT_TELEGRAM_BOT_TOKEN" >&2; exit 1; }
[ -z "$sponsor_chat" ] || [ -n "$tg_token" ] || { echo "render.sh: OWLETLY_ALERT_SPONSOR_TELEGRAM_CHAT_ID without OWLETLY_ALERT_TELEGRAM_BOT_TOKEN" >&2; exit 1; }
[ -z "$backup_chat" ] || chat_ok "$backup_chat" || { echo "render.sh: OWLETLY_ALERT_BACKUP_TELEGRAM_CHAT_ID must be a number" >&2; exit 1; }
[ -z "$sponsor_chat" ] || chat_ok "$sponsor_chat" || { echo "render.sh: OWLETLY_ALERT_SPONSOR_TELEGRAM_CHAT_ID must be a number" >&2; exit 1; }
[ -z "$backup_mail" ] || [ -n "$smarthost" ] || { echo "render.sh: OWLETLY_ALERT_BACKUP_EMAIL_TO without OWLETLY_ALERT_SMTP_SMARTHOST" >&2; exit 1; }
[ -z "$sponsor_mail" ] || [ -n "$smarthost" ] || { echo "render.sh: OWLETLY_ALERT_SPONSOR_EMAIL_TO without OWLETLY_ALERT_SMTP_SMARTHOST" >&2; exit 1; }
backup=""; [ -n "$backup_mail$backup_chat" ] && backup=1
sponsor=""; [ -n "$sponsor_mail$sponsor_chat" ] && sponsor=1

# YAML double-quoted scalar: escape backslashes and double quotes
q() { printf '"%s"' "$(printf '%s' "$1" | sed 's/\\/\\\\/g; s/"/\\"/g')"; }
# a receiver's channels (the same bot for every Telegram step; the same smarthost for every email step)
receiver_telegram() { # chat id
  echo "    telegram_configs:"
  echo "      - bot_token: $(q "$tg_token")"
  echo "        chat_id: $1"
  echo "        parse_mode: HTML"
  echo "        send_resolved: true"
}
receiver_email() { # address
  echo "    email_configs:"
  echo "      - to: $(q "$1")"
  echo "        send_resolved: true"
  # the certificate is always checked (mail.<domain>); a private CA such as a rehearsal's Caddy CA is trusted only
  # through this file, never by switching the check off
  if [ -n "${OWLETLY_ALERT_SMTP_CA_FILE:-}" ]; then
    echo "        tls_config:"
    echo "          ca_file: $(q "$OWLETLY_ALERT_SMTP_CA_FILE")"
  fi
}

channels=""
{
  echo "# rendered by render.sh at $(date -u +%FT%TZ); do not edit"
  echo "global:"
  echo "  resolve_timeout: 5m"
  if [ -n "$smarthost" ]; then
    echo "  smtp_smarthost: $(q "$smarthost")"
    echo "  smtp_from: $(q "${OWLETLY_ALERT_SMTP_FROM:-Owletly alerts <alerts@owletly.com>}")"
    [ -n "${OWLETLY_ALERT_SMTP_USERNAME:-}" ] && echo "  smtp_auth_username: $(q "$OWLETLY_ALERT_SMTP_USERNAME")"
    [ -n "${OWLETLY_ALERT_SMTP_PASSWORD:-}" ] && echo "  smtp_auth_password: $(q "$OWLETLY_ALERT_SMTP_PASSWORD")"
    echo "  smtp_require_tls: true"
  fi
  echo "time_intervals:"
  echo "  - name: on-call"
  echo "    time_intervals:"
  echo "      - times: [{ start_time: '10:00', end_time: '22:00' }]"
  echo "        location: Asia/Dhaka"
  echo "route:"
  echo "  receiver: on-duty"
  echo "  group_by: [alertname, instance]"
  echo "  group_wait: 30s"
  echo "  group_interval: 5m"
  echo "  repeat_interval: 4h"
  echo "  routes:"
  echo "    # the always-firing dead man's switch: nobody is told; the heartbeat pings the watch VPS only while it is here"
  echo "    - matchers: ['alertname=\"Watchdog\"']"
  echo "      receiver: watchdog"
  echo "      repeat_interval: 24h"
  echo "    # critical: the person on duty at once, then the escalation chain (on-call.md §4); \`continue\` lets one"
  echo "    # alert take every step, each step's group_wait is its delay, and a silence (the acknowledgement) or a"
  echo "    # resolution before a step's wait ends stops that step and the ones after it"
  echo "    - matchers: ['severity=\"critical\"']"
  echo "      receiver: on-duty"
  echo "      repeat_interval: 1h"
  if [ -n "$backup" ] || [ -n "$sponsor" ]; then echo "      continue: true"; fi
  if [ -n "$backup" ]; then
    echo "    - matchers: ['severity=\"critical\"']"
    echo "      receiver: backup"
    echo "      group_wait: $backup_after"
    echo "      repeat_interval: 1h"
    [ -z "$sponsor" ] || echo "      continue: true"
  fi
  if [ -n "$sponsor" ]; then
    echo "    - matchers: ['severity=\"critical\"']"
    echo "      receiver: sponsor"
    echo "      group_wait: $sponsor_after"
    echo "      repeat_interval: 4h"
  fi
  echo "    - matchers: ['severity=\"warning\"']"
  echo "      receiver: on-duty"
  echo "      active_time_intervals: [on-call]"
  echo "inhibit_rules:"
  echo "  # one outage, one message: the API's own alerts are implied while Postgres or the whole edge is down"
  echo "  - source_matchers: ['alertname=\"PostgresDown\"']"
  echo "    target_matchers: ['alertname=~\"CoreAPIDown|InternalServiceDown|OutboxStuck|JobsBacklog|APIErrorRateHigh\"']"
  echo "receivers:"
  echo "  - name: on-duty"
  if [ -n "$tg_token" ] && [ -n "$tg_chat" ]; then
    chat_ok "$tg_chat" || { echo "render.sh: OWLETLY_ALERT_TELEGRAM_CHAT_ID must be a number" >&2; exit 1; }
    receiver_telegram "$tg_chat"
    channels="telegram"
  fi
  if [ -n "$mail_to" ] && [ -n "$smarthost" ]; then
    receiver_email "$mail_to"
    channels="$channels email"
  fi
  if [ -n "$backup" ]; then
    echo "  - name: backup"
    [ -z "$backup_chat" ] || receiver_telegram "$backup_chat"
    [ -z "$backup_mail" ] || receiver_email "$backup_mail"
  fi
  if [ -n "$sponsor" ]; then
    echo "  - name: sponsor"
    [ -z "$sponsor_chat" ] || receiver_telegram "$sponsor_chat"
    [ -z "$sponsor_mail" ] || receiver_email "$sponsor_mail"
  fi
  echo "  - name: watchdog"
} >"$out"
chmod 600 "$out"

if [ -z "$channels" ]; then
  echo "render.sh: WARNING no alert channel configured (OWLETLY_ALERT_TELEGRAM_* or OWLETLY_ALERT_EMAIL_TO with a smarthost): alerts reach nobody" >&2
else
  echo "render.sh: alerts go to:$channels"
fi
chain=""
[ -z "$backup" ] || chain="backup after $backup_after (${backup_chat:+telegram }${backup_mail:+email})"
[ -z "$sponsor" ] || chain="${chain:+$chain, }sponsor after $sponsor_after (${sponsor_chat:+telegram }${sponsor_mail:+email})"
if [ -n "$chain" ]; then
  echo "render.sh: critical alerts escalate: $chain (on-call.md §4)"
else
  echo "render.sh: WARNING no escalation chain (OWLETLY_ALERT_BACKUP_* / OWLETLY_ALERT_SPONSOR_*): an unacknowledged critical alert reaches nobody else" >&2
fi

[ -z "${OWLETLY_RENDER_ONLY:-}" ] || exit 0 # tests: deploy/prod/tests/run.sh checks the file with amtool
exec /bin/alertmanager --config.file="$out" --storage.path=/alertmanager \
  --web.external-url="${OWLETLY_MON_URL:-http://localhost:9093}/alertmanager" --web.route-prefix=/alertmanager \
  --cluster.listen-address=
