#!/bin/bash
# Builds (or refreshes) the warm standby's data directory from the archive repository (kb/runbooks/backups.md §7):
# pgBackRest restores the newest full backup as a STANDBY (standby.signal, restore_command = archive-get) into the
# `postgres` service's volume, so the database then starts in recovery and replays every segment the primary archives,
# forever, until `standby.sh promote`. Run on the standby server by deploy/prod/standby/standby.sh init as
#   compose.sh run --rm --no-deps --entrypoint /usr/local/lib/owletly-backup/entrypoint.sh postgres standby-restore
# (the postgres service's own image, volume and PITR settings). With --delta an existing data directory is brought
# back to the backup instead of being copied whole (a re-initialisation after a drill).
set -euo pipefail
# shellcheck source=pitr.sh
. "$(dirname "${BASH_SOURCE[0]}")/pitr.sh"
pitr_on || { pitr_log "OWLETLY_PITR is not on: a standby needs the archive repository (backups.md §6)"; exit 1; }
pitr_env
pg="$PGBACKREST_PG1_PATH"
delta=0
[ "${1:-}" = --delta ] && delta=1
if [ -f "$pg/postmaster.pid" ]; then pitr_log "$pg has a postmaster.pid: stop the database first (compose.sh stop postgres)"; exit 1; fi
if [ -n "$(ls -A "$pg" 2>/dev/null)" ] && [ "$delta" = 0 ]; then
  pitr_log "$pg is not empty: standby-restore --delta refreshes it in place, or remove the volume first"; exit 1
fi
install -d -m 0700 -o postgres -g postgres "$pg" "$PGBACKREST_SPOOL_PATH" "$PGBACKREST_LOCK_PATH" 2>/dev/null || true
chown postgres:postgres "$pg"
args=(restore --type=standby --log-level-console=info)
[ "$delta" = 1 ] && args+=(--delta)
pitr_log "restoring the newest backup of stanza $PGBACKREST_STANZA from the $PGBACKREST_REPO1_TYPE repository as a standby into $pg"
pgbr "${args[@]}"
# pgBackRest wrote `restore_command = 'pgbackrest archive-get …'`, which in the database container finds none of its
# options (they are derived from OWLETLY_PITR_* by the wrappers): the later line wins, and goes through the wrapper.
# And a standby fetching WAL from a bucket every 5 seconds (the default retry) would pay for 17,000 requests a day;
# the primary switches a segment at least every 15 minutes (archive_timeout), so one try a minute loses nothing.
gosu postgres bash -c "printf '%s\n' \"restore_command = '/usr/local/lib/owletly-backup/pgbackrest-archive-get.sh %f \\\"%p\\\"'\" \"wal_retrieve_retry_interval = '60s'\" 'hot_standby = on' >>'$pg/postgresql.auto.conf'"
[ -f "$pg/standby.signal" ] || { pitr_log "pgBackRest did not leave standby.signal in $pg"; exit 1; }
pitr_log "standby data directory ready: $(du -sh "$pg" 2>/dev/null | cut -f1) ($(grep -c . "$pg/postgresql.auto.conf") recovery settings); start it with compose.sh up -d postgres"
