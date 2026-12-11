#!/bin/sh
# Outside heartbeat (ADR-0026 §2, kb/runbooks/monitoring.md §4): once a minute, when owletly-core reports ready (its
# database, Redis and NATS answer), GET $OWLETLY_HEARTBEAT_URL: a push monitor on the watch VPS (Uptime Kuma, or any
# dead-man's switch). When the pings stop (the server, its network or the stack is down) the watch VPS alerts the person
# on duty. With no URL the container idles.
set -eu
url="${OWLETLY_HEARTBEAT_URL:-}"
if [ -z "$url" ]; then
  echo "heartbeat: OWLETLY_HEARTBEAT_URL is empty: no outside heartbeat (set it in deploy/prod/.env)"
  exec sleep 2147483647
fi
echo "heartbeat: pinging the watch VPS every 60s while owletly-core is ready"
while :; do
  if wget -q -T 5 -O /dev/null http://core-api:8080/readyz; then
    wget -q -T 10 -O /dev/null "$url" || echo "heartbeat: the watch VPS did not answer"
  else
    echo "heartbeat: owletly-core is not ready: no ping"
  fi
  sleep 60
done
