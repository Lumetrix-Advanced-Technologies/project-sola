#!/bin/bash
# Shared by backup.sh, restore-test.sh, schedule.sh and entrypoint.sh (sourced; the variables are theirs).
# shellcheck disable=SC2034
: "${OWLETLY_BACKUP_LOCAL_REPO:=/backups/restic}"
: "${OWLETLY_BACKUP_KEEP_WITHIN:=14d}"
: "${RESTIC_PASSWORD:?RESTIC_PASSWORD is not set (deploy/prod/.env, gen-secrets.sh)}"
export RESTIC_PASSWORD
export RESTIC_CACHE_DIR="${RESTIC_CACHE_DIR:-/backups/.restic-cache}"

log() { printf '%s owletly-backup: %s\n' "$(date +%FT%T%z)" "$*" >&2; }
die() { log "ERROR: $*"; exit 1; }

# Prometheus text lines to VictoriaMetrics (best effort: a backup never fails because monitoring is down).
push_metrics() {
  [ -n "${OWLETLY_METRICS_URL:-}" ] || return 0
  curl -fsS -m 10 --data-binary @- "$OWLETLY_METRICS_URL" >/dev/null 2>&1 || log "could not push metrics to $OWLETLY_METRICS_URL"
}

# repo → initialises a restic repository that does not exist yet (compression on, repository version 2)
ensure_repo() {
  if ! restic -r "$1" cat config >/dev/null 2>&1; then
    log "initialising restic repository $(redact "$1")"
    restic -r "$1" init --repository-version 2 >/dev/null
  fi
}

# a repository string without credentials, for logs
redact() { printf '%s' "$1" | sed -E 's#(://)[^/@]*@#\1***@#'; }

# The table list and row counts, inside one snapshot: what the restore test compares the restored database with.
COUNTS_SQL="SELECT n.nspname || '.' || c.relname, (xpath('/row/c/text()', query_to_xml(format('SELECT count(*) AS c FROM %I.%I', n.nspname, c.relname), false, true, '')))[1]::text FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE c.relkind IN ('r', 'p') AND n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname NOT LIKE 'pg\\_toast%' ORDER BY 1;"
# Tables with row-level security enabled and forced (ADR-0003): the restore must keep exactly these.
RLS_SQL="SELECT n.nspname || '.' || c.relname || '|' || c.relrowsecurity || '|' || c.relforcerowsecurity FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE c.relkind IN ('r', 'p') AND c.relrowsecurity ORDER BY 1;"
EXT_SQL="SELECT extname FROM pg_extension ORDER BY 1;"

# point-in-time recovery: pgBackRest's settings from OWLETLY_PITR_* (pitr_on, pitr_env, pgbr, pitr_info, …)
# shellcheck source=pitr.sh
. "$(dirname "${BASH_SOURCE[0]}")/pitr.sh"
