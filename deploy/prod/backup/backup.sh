#!/bin/bash
# One backup (kb/runbooks/backups.md §2):
#   1. pg_dump (custom format, uncompressed so restic deduplicates night to night) of the owletly database INSIDE an
#      exported snapshot, and in that same snapshot the row count of every table, the RLS-forced tables and the
#      extensions: the restore test compares a restored copy with exactly these;
#   2. the roles (no passwords), the gate's accounts database (sqlite .backup), Caddy's certificates and the alpha's
#      simulator state;
#   3. restic: the local repository (/backups/restic) and, when OWLETLY_BACKUP_REMOTE_REPO is set, the S3-compatible
#      one; both encrypted with RESTIC_PASSWORD; then retention (--keep-within 14d) and a quick integrity check;
#   4. with OWLETLY_PITR=on (backups.md §6): the nightly pgBackRest FULL backup into the archive repository (the WAL
#      the database archives continuously belongs to it: together they restore to any second of the last 7 days);
#   5. metrics for the alerts (BackupMissing, BackupOffsiteMissing, PITRBackupMissing).
# Runs as root in the backup container; connects as owletly_backup (read-only, BYPASSRLS: every tenant's rows);
# pgBackRest as the database's user over the shared socket (pitr.sh).
set -euo pipefail
# shellcheck source=lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

# One backup at a time (review 2026-12-08). The nightly run (schedule.sh in the long-running container) and deploy.sh's
# pre-deploy run (a second container on the same /backups) share the staging directory, whose fixed path the restore
# test reads back from the snapshot: without the lock each run deleted the other's dump. The second run waits for the
# first (OWLETLY_BACKUP_LOCK_WAIT seconds, default 1800) and fails clearly if it is still running then.
mkdir -p /backups/.staging
exec 9>/backups/.backup.lock
lock_wait="${OWLETLY_BACKUP_LOCK_WAIT:-1800}"
if ! flock -n 9; then
  log "another backup is running: waiting up to ${lock_wait}s for it"
  flock -w "$lock_wait" 9 || die "another backup still holds /backups/.backup.lock after ${lock_wait}s: not starting a second one"
fi

started=$(date +%s)
stage=/backups/.staging/current
rm -rf "$stage"
mkdir -p "$stage/db" "$stage/files"
chmod 700 /backups/.staging

fail() { die "$*"; }
on_exit() {
  local rc=$?
  [ "$rc" -eq 0 ] || printf 'owletly_backup_last_failure_timestamp_seconds %s\n' "$(date +%s)" | push_metrics
  rm -rf "$stage"
}
trap on_exit EXIT

pg_isready -q -t 30 || fail "postgres is not ready at ${PGHOST:-local}"

# ---- 1. dump + counts in one snapshot ----
coproc PSQL { psql -X -q -At -v ON_ERROR_STOP=1 2>&1; }
psql_in=${PSQL[1]}
psql_out=${PSQL[0]}
printf '%s\n' "BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;" "SELECT pg_export_snapshot();" >&"$psql_in"
IFS= read -r -t 60 -u "$psql_out" snapshot || fail "could not export a snapshot"
[[ "$snapshot" =~ ^[0-9A-F]+-[0-9A-F]+-[0-9]+$ ]] || fail "unexpected snapshot id from psql: $snapshot"

read_until_end() { # file: psql output lines until the __END__ marker
  local line
  : >"$1"
  while IFS= read -r -t 1800 -u "$psql_out" line; do
    [ "$line" = "__END__" ] && return 0
    printf '%s\n' "$line" >>"$1"
  done
  return 1
}
printf '%s\n' "$COUNTS_SQL" "SELECT '__END__';" >&"$psql_in"
read_until_end "$stage/db/counts.txt" || fail "could not count rows"
printf '%s\n' "$RLS_SQL" "SELECT '__END__';" >&"$psql_in"
read_until_end "$stage/db/rls.txt" || fail "could not list RLS tables"
printf '%s\n' "$EXT_SQL" "SELECT '__END__';" >&"$psql_in"
read_until_end "$stage/db/extensions.txt" || fail "could not list extensions"

log "dumping database ${PGDATABASE:-owletly} (snapshot $snapshot)"
pg_dump --format=custom --compress=0 --snapshot="$snapshot" --file="$stage/db/owletly.dump" \
  || fail "pg_dump failed"
printf '%s\n' "COMMIT;" '\q' >&"$psql_in"
wait "$PSQL_PID" 2>/dev/null || true

pg_dumpall --roles-only --no-role-passwords -l "${PGDATABASE:-owletly}" >"$stage/db/roles.sql" || fail "pg_dumpall --roles-only failed"
pg_restore --list "$stage/db/owletly.dump" >/dev/null || fail "the dump does not read back (pg_restore --list)"

tables=$(wc -l <"$stage/db/counts.txt" | tr -d ' ')
migrations=$(awk -F'|' '$1 == "platform.schema_migrations" {print $2}' "$stage/db/counts.txt")
dump_bytes=$(stat -c %s "$stage/db/owletly.dump")
cat >"$stage/db/manifest.json" <<JSON
{
  "created_at": "$(date -u +%FT%TZ)",
  "server": "${OWLETLY_SERVER_NAME:-core}",
  "database": "${PGDATABASE:-owletly}",
  "postgres": "$(psql -X -At -c 'SHOW server_version')",
  "tables": ${tables:-0},
  "schema_migrations": ${migrations:-0},
  "dump_bytes": $dump_bytes,
  "dump_sha256": "$(sha256sum "$stage/db/owletly.dump" | cut -d' ' -f1)"
}
JSON

# ---- 2. files ----
if [ -f /files/gate/db.sqlite3 ]; then
  sqlite3 "file:/files/gate/db.sqlite3?mode=ro" ".backup '$stage/files/gate.sqlite3'" 2>/dev/null \
    || cp -p /files/gate/db.sqlite3 "$stage/files/gate.sqlite3"
fi
[ -d /files/caddy/caddy ] && tar -C /files/caddy -cf "$stage/files/caddy-data.tar" caddy
if [ -d /files/sim ] && [ -n "$(ls -A /files/sim 2>/dev/null)" ]; then tar -C /files -cf "$stage/files/sim-state.tar" sim; fi
# the mail slot's DKIM keys and mailboxes, once the notifications engineer mounts them here (backups.md §2)
for d in /files/mail /files/sms; do [ -d "$d" ] && tar -C /files -cf "$stage/files/$(basename "$d").tar" "$(basename "$d")"; done

# ---- 3. restic ----
tags=(--tag owletly --tag "server=${OWLETLY_SERVER_NAME:-core}")
backup_to() { # repo label
  ensure_repo "$1"
  restic -r "$1" unlock >/dev/null 2>&1 || true
  restic -r "$1" backup --quiet --host "owletly-${OWLETLY_SERVER_NAME:-core}" "${tags[@]}" "$stage" \
    && restic -r "$1" forget --quiet --tag owletly --keep-within "$OWLETLY_BACKUP_KEEP_WITHIN" --prune \
    && restic -r "$1" check --quiet --read-data-subset=5%
}

backup_to "$OWLETLY_BACKUP_LOCAL_REPO" || fail "local restic backup failed"
log "local copy written to $OWLETLY_BACKUP_LOCAL_REPO"
now=$(date +%s)
metrics="owletly_backup_last_success_timestamp_seconds $now
owletly_backup_duration_seconds $(( now - started ))
owletly_backup_dump_bytes $dump_bytes
owletly_backup_tables $tables"

remote_ok=0
if [ -n "${OWLETLY_BACKUP_REMOTE_REPO:-}" ]; then
  if backup_to "$OWLETLY_BACKUP_REMOTE_REPO"; then
    remote_ok=1
    log "off-site copy written to $(redact "$OWLETLY_BACKUP_REMOTE_REPO")"
    metrics="$metrics
owletly_backup_remote_last_success_timestamp_seconds $(date +%s)"
  else
    log "WARNING: the off-site copy failed (the local copy is fine)"
  fi
else
  log "WARNING: OWLETLY_BACKUP_REMOTE_REPO is empty: no off-site copy (backups.md §1)"
fi
metrics="$metrics
owletly_backup_remote_configured $([ -n "${OWLETLY_BACKUP_REMOTE_REPO:-}" ] && echo 1 || echo 0)"

# ---- 4. point-in-time recovery: the nightly pgBackRest full (backups.md §6) ----
# The dump above is the logical copy; the full backup plus the archived WAL is what restores to any second of the last
# OWLETLY_PITR_KEEP_FULL days (restore-test.sh proves it weekly). Like the off-site copy it never fails the dump: the
# alerts PITRBackupMissing and PITRArchiveFailing say when it keeps failing.
pitr_ok=0
if pitr_on; then
  pitr_env
  if pitr_ensure_stanza && pgbr backup --type=full --log-level-console=warn; then
    read -r full_end pitr_backups pitr_bytes pitr_wal <<<"$(pitr_info || echo '0 0 0 -')"
    pitr_ok=1
    log "pgBackRest full backup written to $PGBACKREST_REPO1_TYPE repository $PGBACKREST_REPO1_PATH ($pitr_backups backups kept, archive up to WAL $pitr_wal)"
    metrics="$metrics
owletly_pitr_last_full_timestamp_seconds ${full_end:-0}
owletly_pitr_backups ${pitr_backups:-0}
owletly_pitr_repo_bytes ${pitr_bytes:-0}"
  else
    log "WARNING: the pgBackRest full backup failed (the dump is fine; backups.md §6)"
    metrics="$metrics
owletly_pitr_last_failure_timestamp_seconds $(date +%s)"
  fi
fi
metrics="$metrics
owletly_pitr_configured $(pitr_on && echo 1 || echo 0)"
printf '%s\n' "$metrics" | push_metrics
# the last restore test's result (written by restore-test.sh, which may have run without network)
[ -s /backups/restore-test-last.prom ] && push_metrics </backups/restore-test-last.prom
log "backup done in $(( $(date +%s) - started ))s: $tables tables, dump $dump_bytes bytes, off-site $([ $remote_ok = 1 ] && echo yes || echo no), PITR full $(if ! pitr_on; then echo off; elif [ $pitr_ok = 1 ]; then echo yes; else echo FAILED; fi)"
