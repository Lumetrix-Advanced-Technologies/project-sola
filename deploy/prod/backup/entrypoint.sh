#!/bin/bash
# owletly-backup commands (kb/runbooks/backups.md):
#   schedule        (default) nightly backup at OWLETLY_BACKUP_AT (Asia/Dhaka), the weekly restore test, the standby watch
#   backup          one backup now (dump, files, both repositories, retention; the pgBackRest full when PITR is on)
#   restore-test    restore the latest snapshot into a throwaway cluster and check it (and the archive to a second)
#   snapshots       list the snapshots of the local (and remote) repository
#   restore-dump <dir>   write the latest snapshot's files to <dir> (for a real restore, backups.md §5)
#   restore-files        the latest snapshot's Caddy certificates and gate devices into /restore/caddy and /restore/gate
#                        (volumes mounted there; the standby's promotion, backups.md §8)
#   pitr <pgbackrest args…>   pgBackRest with this stack's settings (info, check, expire, …; backups.md §6)
#   restore-to '<timestamp>'  the production database to that second, INTO the postgres service's stopped volume
#                             (backups.md §6.2): compose.sh run --rm --no-deps --entrypoint …/entrypoint.sh postgres restore-to …
#   standby-restore [--delta] build the standby's data directory from the archive (standby.sh init; backups.md §7)
#   standby-watch [--once]    the primary's view of the standby's reports (schedule.sh runs it; metrics)
set -euo pipefail
lib="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cmd="${1:-schedule}"
[ $# -gt 0 ] && shift
case "$cmd" in
  schedule) exec "$lib/schedule.sh" ;;
  backup) exec "$lib/backup.sh" "$@" ;;
  restore-test) exec "$lib/restore-test.sh" "$@" ;;
  standby-restore) exec "$lib/standby-restore.sh" "$@" ;;
  standby-watch) exec "$lib/standby-watch.sh" "$@" ;;
  snapshots)
    # shellcheck source=lib.sh
    . "$lib/lib.sh"
    echo "== local: $OWLETLY_BACKUP_LOCAL_REPO"; restic -r "$OWLETLY_BACKUP_LOCAL_REPO" snapshots
    if [ -n "${OWLETLY_BACKUP_REMOTE_REPO:-}" ]; then echo "== remote"; restic -r "$OWLETLY_BACKUP_REMOTE_REPO" snapshots; fi
    if pitr_on; then pitr_env; echo "== point-in-time archive ($PGBACKREST_REPO1_TYPE $PGBACKREST_REPO1_PATH)"; pgbr info; fi
    ;;
  restore-dump)
    # shellcheck source=lib.sh
    . "$lib/lib.sh"
    [ $# -eq 1 ] || die "usage: restore-dump <target dir>"
    restic -r "${OWLETLY_RESTORE_REPO:-$OWLETLY_BACKUP_LOCAL_REPO}" restore latest --tag owletly --target "$1"
    ;;
  restore-files)
    # shellcheck source=lib.sh
    . "$lib/lib.sh"
    [ -d /restore/caddy ] && [ -d /restore/gate ] || die "mount the caddy_data volume at /restore/caddy and gate_data at /restore/gate"
    tmp="$(mktemp -d)"
    restic -r "${OWLETLY_RESTORE_REPO:-$OWLETLY_BACKUP_LOCAL_REPO}" restore latest --tag owletly --target "$tmp" \
      --include /backups/.staging/current/files >/dev/null
    files="$tmp/backups/.staging/current/files"
    [ -f "$files/caddy-data.tar" ] && tar -C /restore/caddy -xf "$files/caddy-data.tar" && log "Caddy's certificates and ACME account restored"
    [ -f "$files/gate.sqlite3" ] && install -m 0600 "$files/gate.sqlite3" /restore/gate/db.sqlite3 && log "the gate's devices database restored"
    rm -rf "$tmp"
    ;;
  pitr)
    # shellcheck source=lib.sh
    . "$lib/lib.sh"
    pitr_on || die "OWLETLY_PITR is off (backups.md §6)"
    pitr_env
    exec gosu postgres pgbackrest "$@"
    ;;
  restore-to)
    # shellcheck source=lib.sh
    . "$lib/lib.sh"
    [ $# -eq 1 ] || die "usage: restore-to '<YYYY-MM-DD HH:MM:SS+06>' (the second to recover to)"
    pitr_on || die "OWLETLY_PITR is off (backups.md §6)"
    pitr_env
    pg="$PGBACKREST_PG1_PATH"
    [ ! -f "$pg/postmaster.pid" ] || die "the database is running: compose.sh stop postgres first (backups.md §6.2)"
    install -d -m 0700 -o postgres -g postgres "$pg" "$PGBACKREST_SPOOL_PATH" "$PGBACKREST_LOCK_PATH" 2>/dev/null || true
    # --delta: only what differs from the chosen backup is copied over the stopped data directory; the restore picks the
    # newest backup taken before the target and recovery promotes when it reaches the target
    pgbr restore --delta --type=time --target="$1" --target-action=promote --log-level-console=info
    # pgBackRest's own restore_command line lacks the options the wrappers derive from OWLETLY_PITR_*: the later line wins
    gosu postgres bash -c "printf '%s\n' \"restore_command = '/usr/local/lib/owletly-backup/pgbackrest-archive-get.sh %f \\\"%p\\\"'\" >>'$pg/postgresql.auto.conf'"
    log "restored to $1: compose.sh up -d postgres replays the archive to that second and promotes (a new timeline); then the stack, smoke.sh and a backup (backups.md §6.2)"
    ;;
  *) exec "$cmd" "$@" ;;
esac
