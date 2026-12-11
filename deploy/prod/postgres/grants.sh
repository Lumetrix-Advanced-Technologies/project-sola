#!/bin/sh
# Runs after every `owletly migrate up` (compose service db-grants), as owletly_owner: gives the monitoring role the
# few NON-PERSONAL columns its queue and outbox gauges read (monitoring/postgres-exporter/queries.yml), and nothing
# else. Column grants: no payload, error text, tenant id or event data is readable by owletly_monitor. Idempotent.
set -eu
psql -v ON_ERROR_STOP=1 -X -q <<'SQL'
GRANT USAGE ON SCHEMA platform TO owletly_monitor;
GRANT SELECT (created_at, published_at, attempts, next_attempt_at) ON platform.outbox TO owletly_monitor;
GRANT SELECT (kind, status, run_at, attempts, updated_at, finished_at) ON platform.jobs TO owletly_monitor;
SQL
echo "db-grants: monitoring grants applied"
