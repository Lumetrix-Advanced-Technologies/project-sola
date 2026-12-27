#!/usr/bin/env bash
# Starts the dev stack of docker-compose.yml (Postgres on 55432, Redis on 56379, NATS on 54222) on a CI runner.
#
# Those host ports lie inside Linux's ephemeral range (32768-60999), so any outgoing connection an earlier step made
# (go module downloads, the linters' fetches) can hold one of them as its source port, and Docker then fails with
# "failed to bind host port for 0.0.0.0:55432 … address already in use" at random (PR #17's voice job, 2026-12-26).
# The ports are reserved first, so the kernel stops handing them out; a connection opened before that still holds its
# port until it closes, so `docker compose up` is retried a few times.
#
#   .github/scripts/dev-stack-up.sh        (from the repository root)
set -euo pipefail
ports=54222,55432,56379
# non-interactive and not fatal: on a workstation without passwordless sudo the retries below still cover a clash
if [ "$(id -u)" -eq 0 ]; then
  sysctl -q -w net.ipv4.ip_local_reserved_ports="$ports" || echo "dev-stack-up: could not reserve $ports" >&2
elif command -v sudo >/dev/null 2>&1; then
  sudo -n sysctl -q -w net.ipv4.ip_local_reserved_ports="$ports" || echo "dev-stack-up: could not reserve $ports" >&2
fi
for attempt in 1 2 3 4 5; do
  if docker compose up -d --wait; then
    exit 0
  fi
  echo "dev-stack-up: attempt $attempt failed; waiting for the ports to be released" >&2
  sleep $((attempt * 5))
done
echo "dev-stack-up: the dev stack did not start" >&2
docker compose ps -a >&2 || true
exit 1
