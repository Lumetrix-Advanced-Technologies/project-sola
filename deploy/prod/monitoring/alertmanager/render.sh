#!/bin/sh
# Alertmanager's entrypoint: renders /tmp/alertmanager.yml from the alert channels in the environment
# (deploy/prod/.env: OWLETLY_ALERT_*), so no token is ever written into the repository, then starts Alertmanager.
#
# Routing (A-20: a named primary and backup on duty 10:00-22:00 Asia/Dhaka):
#   severity=critical   immediately, at any hour, to every configured channel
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

# YAML double-quoted scalar: escape backslashes and double quotes
q() { printf '"%s"' "$(printf '%s' "$1" | sed 's/\\/\\\\/g; s/"/\\"/g')"; }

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
  echo "    - matchers: ['severity=\"critical\"']"
  echo "      receiver: on-duty"
  echo "      repeat_interval: 1h"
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
    case "$tg_chat" in -[0-9]*|[0-9]*) ;; *) echo "render.sh: OWLETLY_ALERT_TELEGRAM_CHAT_ID must be a number" >&2; exit 1;; esac
    echo "    telegram_configs:"
    echo "      - bot_token: $(q "$tg_token")"
    echo "        chat_id: $tg_chat"
    echo "        parse_mode: HTML"
    echo "        send_resolved: true"
    channels="telegram"
  fi
  if [ -n "$mail_to" ] && [ -n "$smarthost" ]; then
    echo "    email_configs:"
    echo "      - to: $(q "$mail_to")"
    echo "        send_resolved: true"
    # the certificate is always checked (mail.<domain>); a private CA such as a rehearsal's Caddy CA is trusted only
    # through this file, never by switching the check off
    if [ -n "${OWLETLY_ALERT_SMTP_CA_FILE:-}" ]; then
      echo "        tls_config:"
      echo "          ca_file: $(q "$OWLETLY_ALERT_SMTP_CA_FILE")"
    fi
    channels="$channels email"
  fi
  echo "  - name: watchdog"
} >"$out"
chmod 600 "$out"

if [ -z "$channels" ]; then
  echo "render.sh: WARNING no alert channel configured (OWLETLY_ALERT_TELEGRAM_* or OWLETLY_ALERT_EMAIL_TO with a smarthost): alerts reach nobody" >&2
else
  echo "render.sh: alerts go to:$channels"
fi

[ -z "${OWLETLY_RENDER_ONLY:-}" ] || exit 0 # tests: deploy/prod/tests/run.sh checks the file with amtool
exec /bin/alertmanager --config.file="$out" --storage.path=/alertmanager \
  --web.external-url="${OWLETLY_MON_URL:-http://localhost:9093}/alertmanager" --web.route-prefix=/alertmanager \
  --cluster.listen-address=
