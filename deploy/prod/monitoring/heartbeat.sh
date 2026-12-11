#!/bin/sh
# Outside heartbeat (ADR-0026 §2, kb/runbooks/monitoring.md §4): once a minute, when owletly-core reports ready (its
# database, Redis and NATS answer) AND the alert pipeline works, GET $OWLETLY_HEARTBEAT_URL: a push monitor on the watch
# VPS (Uptime Kuma, or any dead-man's switch). "The alert pipeline works" means Alertmanager holds the always-firing
# Watchdog alert: VictoriaMetrics scraped, vmalert evaluated and Alertmanager received (review 2026-12-08: a dead
# vmalert or Alertmanager silenced every other alert and nothing noticed). When the pings stop (the server, its
# network, the stack or its alerting is down) the watch VPS alerts the person on duty. With no URL the container idles.
set -eu
url="${OWLETLY_HEARTBEAT_URL:-}"
am="${OWLETLY_HEARTBEAT_ALERTMANAGER:-http://alertmanager:9093/alertmanager}"
if [ -z "$url" ]; then
  echo "heartbeat: OWLETLY_HEARTBEAT_URL is empty: no outside heartbeat (set it in deploy/prod/.env)"
  exec sleep 2147483647
fi
echo "heartbeat: pinging the watch VPS every 60s while owletly-core is ready and the alert pipeline works"
while :; do
  if ! wget -q -T 5 -O /dev/null http://core-api:8080/readyz; then
    echo "heartbeat: owletly-core is not ready: no ping"
  elif ! wget -q -T 5 -O - "$am/api/v2/alerts?active=true&silenced=false&inhibited=false&filter=alertname%3D%22Watchdog%22" 2>/dev/null \
    | grep -q '"alertname":"Watchdog"'; then
    echo "heartbeat: Alertmanager holds no Watchdog alert (VictoriaMetrics, vmalert or Alertmanager is down): no ping"
  else
    wget -q -T 10 -O /dev/null "$url" || echo "heartbeat: the watch VPS did not answer"
  fi
  sleep 60
done
