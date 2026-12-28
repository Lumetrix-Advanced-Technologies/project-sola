#!/bin/sh
# Outside heartbeat (ADR-0026 §2, kb/runbooks/monitoring.md §4, deploy.md §5.3): once a minute, when owletly-core
# reports ready (its database, Redis and NATS answer), the public API answers THROUGH CADDY (the edge, its certificate
# and its routing: what a shopper's phone reaches) AND the alert pipeline works, GET $OWLETLY_HEARTBEAT_URL: a
# dead-man's switch outside this server — Healthchecks.io's free plan by default (D-1122), or the optional watch VPS's
# Uptime Kuma push monitor. "The alert pipeline works" means Alertmanager holds the always-firing Watchdog alert:
# VictoriaMetrics scraped, vmalert evaluated and Alertmanager received (review 2026-12-08). When the pings stop (the
# server, its network, Caddy, the stack or its alerting is down) the outside service alerts the person on duty.
# The ping is a bare GET: no body, no data beyond "alive" (and the server's own public address). With no URL the
# container idles.
set -eu
url="${OWLETLY_HEARTBEAT_URL:-}"
am="${OWLETLY_HEARTBEAT_ALERTMANAGER:-http://alertmanager:9093/alertmanager}"
public="${OWLETLY_HEARTBEAT_PUBLIC_URL:-}"
# core's /readyz: on :8080, or on its admin listener (OWLETLY_ADMIN_ADDR; compose.yml sets this)
ready="${OWLETLY_HEARTBEAT_READY_URL:-http://core-api:8080/readyz}"
interval="${OWLETLY_HEARTBEAT_INTERVAL:-60}"
if [ -z "$url" ]; then
  echo "heartbeat: OWLETLY_HEARTBEAT_URL is empty: no outside heartbeat (deploy/prod/setup.sh watch)"
  exec sleep 2147483647
fi
# a rehearsal's Caddy has its own CA (OWLETLY_HEARTBEAT_INSECURE=1, set by setup.sh --local-certs); a server's has
# Let's Encrypt's, which busybox wget verifies
check_tls=""
[ "${OWLETLY_HEARTBEAT_INSECURE:-}" = 1 ] && check_tls="--no-check-certificate"
echo "heartbeat: pinging every ${interval}s while owletly-core is ready, ${public:-the edge} answers and the alert pipeline works"
while :; do
  if ! wget -q -T 5 -O /dev/null "$ready"; then
    echo "heartbeat: owletly-core is not ready: no ping"
  elif [ -n "$public" ] && ! wget -q -T 8 ${check_tls:+"$check_tls"} -O /dev/null "$public"; then
    echo "heartbeat: $public does not answer through Caddy (stopped, certificate or routing): no ping"
  elif ! wget -q -T 5 -O - "$am/api/v2/alerts?active=true&silenced=false&inhibited=false&filter=alertname%3D%22Watchdog%22" 2>/dev/null \
    | grep -q '"alertname":"Watchdog"'; then
    echo "heartbeat: Alertmanager holds no Watchdog alert (VictoriaMetrics, vmalert or Alertmanager is down): no ping"
  else
    wget -q -T 10 -O /dev/null "$url" || echo "heartbeat: the outside service did not answer"
  fi
  [ "${OWLETLY_HEARTBEAT_ONCE:-}" = 1 ] && exit 0
  sleep "$interval"
done
