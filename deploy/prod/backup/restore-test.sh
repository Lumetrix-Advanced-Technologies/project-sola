#!/bin/bash
# The restore test (kb/runbooks/backups.md §4): restores the latest snapshot into a THROWAWAY PostgreSQL 17 cluster
# (same image as the server, pgvector included) and checks it, then deletes it. Run in its own container with no
# network (compose service restore-test) or weekly by the scheduler. Checks:
#   - the snapshot holds a dump that pg_restore restores with --exit-on-error, roles and ownership included;
#   - every table exists with exactly the row count it had in the dump's snapshot (counts.txt);
#   - the same tables have row-level security enabled and forced (rls.txt), the same extensions exist;
#   - tenant isolation still holds: the runtime role (owletly_app) sees zero rows of a tenant table without a
#     tenant set, while the table has rows;
#   - timing: how long the restore took (A-23: the restore is timed and recorded);
#   - with OWLETLY_PITR=on (backups.md §6, beta E8): the archive restored to a chosen SECOND into a second throwaway
#     cluster, proven by marker rows committed just before and just after it ("PITR:" lines in the result).
# Exit 0 only when every check passes. The result is written to /backups/restore-test-last.txt (and pushed as a metric
# when the network allows it). OWLETLY_RESTORE_REPO picks another repository (e.g. the off-site one).
set -euo pipefail
# shellcheck source=lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

repo="${OWLETLY_RESTORE_REPO:-$OWLETLY_BACKUP_LOCAL_REPO}"
started=$(date +%s)
# inside the container (its own writable layer, gone with a throwaway container), never in the backup directory
work="${OWLETLY_RESTORE_WORKDIR:-/var/tmp/owletly-restore}/$(date +%Y%m%dT%H%M%S)"
port=55499
mkdir -p "$work"
chmod 755 "$(dirname "$work")"
report="$work/report.txt"
: >"$report"
cluster_up=0

note() { printf '%s\n' "$*" | tee -a "$report" >&2; }
pitr_done=0
pitr_cluster_up=0
pitr_started=0
cleanup() {
  rc=$?
  if [ "$cluster_up" = 1 ]; then gosu postgres pg_ctl -D "$work/pgdata" -m immediate stop >/dev/null 2>&1 || true; fi
  if [ "$pitr_cluster_up" = 1 ]; then gosu postgres pg_ctl -D "$work/pitr" -m immediate stop >/dev/null 2>&1 || true; fi
  {
    echo "restore test $(date -u +%FT%TZ): $([ $rc -eq 0 ] && echo PASSED || echo FAILED) in $(( $(date +%s) - started ))s"
    cat "$report"
  } >/backups/restore-test-last.txt
  rm -rf "$work"
  if [ $rc -eq 0 ]; then
    # timestamped samples (ms), pushed now when the network allows and again by every backup run (a throwaway restore
    # container has no network), so the alert sees the time of the test, not of the push
    local now; now=$(date +%s)
    printf 'owletly_restore_test_last_success_timestamp_seconds %s %s000\nowletly_restore_test_duration_seconds %s %s000\n' \
      "$now" "$now" "$(( now - started ))" "$now" >/backups/restore-test-last.prom
    # the point-in-time restore (PITRRestoreTestStale looks at it only while OWLETLY_PITR=on)
    [ "$pitr_done" = 1 ] && printf 'owletly_pitr_restore_test_last_success_timestamp_seconds %s %s000\nowletly_pitr_restore_test_duration_seconds %s %s000\n' \
      "$now" "$now" "$(( now - pitr_started ))" "$now" >>/backups/restore-test-last.prom
    push_metrics </backups/restore-test-last.prom
  else
    printf 'owletly_restore_test_last_failure_timestamp_seconds %s\n' "$(date +%s)" | push_metrics
  fi
}
trap cleanup EXIT

restic -r "$repo" cat config >/dev/null 2>&1 || die "no restic repository at $(redact "$repo")"
snap=$(restic -r "$repo" snapshots --tag owletly --latest 1 --json | sed -n 's/.*"short_id":"\([0-9a-f]*\)".*/\1/p' | tail -n 1)
[ -n "$snap" ] || die "the repository has no owletly snapshot yet"
note "snapshot $snap of $(redact "$repo")"
restic -r "$repo" restore "$snap" --target "$work/files" --include /backups/.staging/current/db >/dev/null
db="$work/files/backups/.staging/current/db"
for f in owletly.dump roles.sql counts.txt rls.txt extensions.txt manifest.json; do
  [ -s "$db/$f" ] || [ "$f" = rls.txt ] || die "the snapshot lacks $f"
done
note "manifest: $(tr -d '\n ' <"$db/manifest.json")"
if command -v sha256sum >/dev/null; then
  want=$(sed -n 's/.*"dump_sha256": "\([0-9a-f]*\)".*/\1/p' "$db/manifest.json")
  [ "$(sha256sum "$db/owletly.dump" | cut -d' ' -f1)" = "$want" ] || die "the dump's checksum does not match its manifest"
  note "ok   dump checksum"
fi

# ---- a throwaway cluster ----
chown -R postgres:postgres "$work"
gosu postgres initdb -D "$work/pgdata" -U postgres --auth=trust -E UTF8 >/dev/null
gosu postgres pg_ctl -D "$work/pgdata" -w -t 60 -l "$work/pg.log" \
  -o "-p $port -k $work -c listen_addresses='' -c shared_buffers=128MB -c fsync=off -c full_page_writes=off -c max_wal_size=2GB" start >/dev/null
cluster_up=1
export PGHOST="$work" PGPORT="$port" PGUSER=postgres PGPASSWORD=""
q() { psql -X -q -At -v ON_ERROR_STOP=1 "$@"; }

# roles first (no passwords: nobody logs in to this copy), then the database with its owner, ownership and grants
psql -X -q -At -d postgres -f "$db/roles.sql" >/dev/null 2>"$work/roles.err" || true
if [ "$(grep -v 'already exists' "$work/roles.err" | grep -c ERROR || true)" -gt 0 ]; then cat "$work/roles.err" >&2; die "restoring the roles failed"; fi
owner=$(q -d postgres -c "SELECT 1 FROM pg_roles WHERE rolname = 'owletly_owner'")
q -d postgres -c "CREATE DATABASE owletly $([ "$owner" = 1 ] && echo 'OWNER owletly_owner')"
t0=$(date +%s)
pg_restore --exit-on-error --dbname=owletly "$db/owletly.dump" 2>"$work/restore.err" \
  || { tail -n 20 "$work/restore.err" >&2; die "pg_restore failed"; }
note "ok   pg_restore --exit-on-error ($(( $(date +%s) - t0 ))s)"

# ---- checks ----
failed=0
check() { if "$@"; then :; else failed=1; fi; }

q -d owletly -c "$COUNTS_SQL" >"$work/counts.txt"
if diff -u "$db/counts.txt" "$work/counts.txt" >"$work/counts.diff"; then
  note "ok   row counts of $(wc -l <"$work/counts.txt" | tr -d ' ') tables equal the dump's snapshot"
else
  note "FAIL row counts differ:"; head -n 40 "$work/counts.diff" | tee -a "$report" >&2; failed=1
fi
q -d owletly -c "$RLS_SQL" >"$work/rls.txt"
if diff -u "$db/rls.txt" "$work/rls.txt" >/dev/null; then
  forced=$(grep -c '|true|true$' "$work/rls.txt" || true)
  note "ok   row-level security: $(wc -l <"$work/rls.txt" | tr -d ' ') tables, $forced forced, as in the dump"
else
  note "FAIL row-level security differs from the dump"; failed=1
fi
q -d owletly -c "$EXT_SQL" >"$work/ext.txt"
if diff -u "$db/extensions.txt" "$work/ext.txt" >/dev/null; then note "ok   extensions: $(paste -sd, "$work/ext.txt")"; else note "FAIL extensions differ"; failed=1; fi

# tenant isolation on the copy: a forced-RLS table with rows, read as the runtime role without a tenant → 0 rows
sample=$(awk -F'|' '$3 == "true" {print $1}' "$work/rls.txt" | while read -r t; do
  n=$(awk -F'|' -v t="$t" '$1 == t {print $2}' "$work/counts.txt"); [ "${n:-0}" -gt 0 ] && { echo "$t"; break; }; done || true)
if [ -n "$sample" ] && [ "$(q -d postgres -c "SELECT count(*) FROM pg_roles WHERE rolname = 'owletly_app'")" = 1 ]; then
  seen=$(q -d owletly -c "SET ROLE owletly_app; SELECT count(*) FROM $sample;" | tail -n 1)
  if [ "$seen" = 0 ]; then note "ok   tenant isolation: owletly_app sees 0 rows of $sample without a tenant"; else note "FAIL owletly_app sees $seen rows of $sample without a tenant"; failed=1; fi
else
  note "skip tenant isolation: no forced-RLS table with rows yet"
fi
migr=$(awk -F'|' '$1 == "platform.schema_migrations" {print $2}' "$work/counts.txt")
note "info schema_migrations rows: ${migr:-0}; database size $(q -d owletly -c "SELECT pg_size_pretty(pg_database_size('owletly'))")"
# the dump's copy is done: free its memory and disk before the archive restore
gosu postgres pg_ctl -D "$work/pgdata" -m fast stop >/dev/null 2>&1 || true
cluster_up=0
rm -rf "$work/pgdata"

# ---- point-in-time recovery (backups.md §6): the archive restored to a second, and proof it is that second ----
# OWLETLY_RESTORE_PITR  auto (default): when OWLETLY_PITR=on and this container reaches the database socket and the
#                       repository (the backup service: `compose.sh run --rm backup restore-test`; the weekly run);
#                       the throwaway `restore-test` service has neither and notes a skip
#                       required: a skip is a failure (the scheduler sets it when PITR is on)
#                       off: not run
# The proof: a marker row committed in the maintenance database (postgres.public.owletly_pitr_marker) BEFORE the
# target second and one AFTER it, a WAL switch so both reach the archive, then pgBackRest restores to the target
# (--type=time) into a throwaway cluster that can never archive (--archive-mode=off): the first marker must be there,
# the second must not, and the owletly database must hold the dump's tables.
pitr_want="${OWLETLY_RESTORE_PITR:-auto}"
pitr_skip() { # reason
  note "PITR: skipped ($1)"
  [ "$pitr_want" != required ] || { note "FAIL PITR is required (OWLETLY_RESTORE_PITR=required)"; failed=1; }
}
pitr_started=$(date +%s)
pitr_stop() { [ "$pitr_cluster_up" = 1 ] && gosu postgres pg_ctl -D "$work/pitr" -m immediate stop >/dev/null 2>&1; pitr_cluster_up=0; }
sock="${OWLETLY_PITR_PG_SOCKET_PATH:-/var/run/postgresql}"
pq() { psql -X -q -At -v ON_ERROR_STOP=1 -h "$sock" -p "${OWLETLY_PITR_PG_PORT:-5432}" -U postgres -d postgres "$@"; }
if [ "$pitr_want" = off ]; then
  note "PITR: off (OWLETLY_RESTORE_PITR=off)"
elif ! pitr_on; then
  pitr_skip "OWLETLY_PITR=off: no archive to restore from, backups.md §6"
elif [ ! -S "$sock/.s.PGSQL.${OWLETLY_PITR_PG_PORT:-5432}" ]; then
  pitr_skip "no database socket in this container: run it as compose.sh run --rm backup restore-test"
else
  # this container's own lock and spool directories, set through the OWLETLY_PITR_* inputs so that the throwaway
  # cluster's restore_command (pgbackrest-archive-get.sh, which derives pgBackRest's options afresh) inherits them too
  export OWLETLY_PITR_LOCK_PATH="$work/pitr-lock" OWLETLY_PITR_SPOOL_PATH="$work/pitr-spool"
  pitr_env
  install -d -m 0700 -o postgres -g postgres "$work/pitr" "$work/pitr-lock" "$work/pitr-spool"
  if ! pitr_info >/dev/null 2>&1; then
    pitr_skip "the $PGBACKREST_REPO1_TYPE repository does not answer (no network in this container, or no backup yet?): run it as compose.sh run --rm backup restore-test"
  else
    # markers around the target second, on the primary, then a WAL switch so the archive has them
    pq -c "CREATE TABLE IF NOT EXISTS public.owletly_pitr_marker (at timestamptz NOT NULL); DELETE FROM public.owletly_pitr_marker WHERE at < now() - interval '90 days';" >/dev/null
    marker_before=$(pq -c "INSERT INTO public.owletly_pitr_marker (at) VALUES (clock_timestamp()) RETURNING at")
    sleep 2
    target="${OWLETLY_RESTORE_PITR_TARGET:-$(pq -c "SELECT clock_timestamp()")}"
    sleep 2
    marker_after=$(pq -c "INSERT INTO public.owletly_pitr_marker (at) VALUES (clock_timestamp()) RETURNING at")
    switched=$(pq -c "SELECT pg_walfile_name(pg_switch_wal())")
    note "PITR: markers $marker_before < target $target < $marker_after; waiting for WAL $switched in the archive"
    archived=0
    for _ in $(seq "$(( ${OWLETLY_RESTORE_PITR_ARCHIVE_WAIT:-300} / 5 ))"); do
      read -r _ _ _ pitr_wal <<<"$(pitr_info || echo '0 0 0 -')"
      if [ "$pitr_wal" != - ] && [ "$(wal_segment_number "$pitr_wal")" -ge "$(wal_segment_number "$switched")" ] 2>/dev/null; then archived=1; break; fi
      sleep 5
    done
    if [ "$archived" = 0 ]; then
      note "FAIL PITR: the archive did not receive WAL $switched within ${OWLETLY_RESTORE_PITR_ARCHIVE_WAIT:-300}s (archive max ${pitr_wal:-?}): archive_command is not reaching the repository"; failed=1
    else
      t0=$(date +%s)
      if ! pgbr restore --pg1-path="$work/pitr" --type=time --target="$target" --target-action=promote --archive-mode=off \
          --log-level-console=info >"$work/pitr-restore.log" 2>&1; then
        tail -n 20 "$work/pitr-restore.log" >&2; note "FAIL PITR: pgbackrest restore failed"; failed=1
      else
        label=$(sed -n 's/.*restore backup set \([0-9A-Za-z_-]*\).*/\1/p' "$work/pitr-restore.log" | head -n 1)
        # hot_standby off: no connections during recovery, and no max_connections match with the primary needed;
        # archive_mode off twice over (pgBackRest wrote it into postgresql.auto.conf too)
        recovered=0
        if gosu postgres pg_ctl -D "$work/pitr" -w -t 60 -l "$work/pitr-pg.log" \
            -o "-p 55498 -k $work -c listen_addresses='' -c shared_buffers=128MB -c fsync=off -c full_page_writes=off -c hot_standby=off -c archive_mode=off -c shared_preload_libraries=''" start >/dev/null; then
          pitr_cluster_up=1
          export PGHOST="$work" PGPORT=55498 PGUSER=postgres PGPASSWORD=""
          for _ in $(seq "${OWLETLY_RESTORE_PITR_TIMEOUT:-1800}"); do
            if [ "$(q -d postgres -c 'SELECT pg_is_in_recovery()' 2>/dev/null)" = f ]; then recovered=1; break; fi
            gosu postgres pg_ctl -D "$work/pitr" status >/dev/null 2>&1 || break
            sleep 1
          done
        else
          tail -n 20 "$work/pitr-pg.log" >&2
        fi
        if [ "$recovered" = 0 ]; then
          grep -iE 'FATAL|recovery' "$work/pitr-pg.log" | tail -n 10 >&2; note "FAIL PITR: recovery did not finish (or the cluster died)"; failed=1
        else
          replayed=$(q -d postgres -c 'SELECT pg_last_xact_replay_timestamp()')
          before_n=$(q -d postgres -c "SELECT count(*) FROM public.owletly_pitr_marker WHERE at = '$marker_before'")
          after_n=$(q -d postgres -c "SELECT count(*) FROM public.owletly_pitr_marker WHERE at >= '$marker_after'")
          later_n=$(q -d postgres -c "SELECT count(*) FROM public.owletly_pitr_marker WHERE at > '$target'")
          q -d owletly -c "$COUNTS_SQL" | cut -d'|' -f1 >"$work/pitr-tables.txt"
          cut -d'|' -f1 "$db/counts.txt" >"$work/dump-tables.txt"
          if [ "$before_n" = 1 ] && [ "$after_n" = 0 ] && [ "$later_n" = 0 ]; then
            note "ok   PITR: the marker before the target is there, nothing after it (recovery replayed to $replayed)"
          else
            note "FAIL PITR: markers after restore to $target: before=$before_n (want 1), after=$after_n (want 0), later than target=$later_n (want 0); replayed to $replayed"; failed=1
          fi
          if diff -u "$work/dump-tables.txt" "$work/pitr-tables.txt" >"$work/pitr-tables.diff"; then
            note "ok   PITR: the owletly database holds the dump's $(wc -l <"$work/pitr-tables.txt" | tr -d ' ') tables"
          else
            note "FAIL PITR: the owletly database's tables differ from the dump's:"; head -n 20 "$work/pitr-tables.diff" | tee -a "$report" >&2; failed=1
          fi
          # the restored copy accepts writes: recovery really ended on its own timeline
          q -d postgres -c "CREATE TEMP TABLE pitr_write_check (x int); INSERT INTO pitr_write_check VALUES (1)" >/dev/null || { note "FAIL PITR: the restored cluster refuses writes"; failed=1; }
          [ "$failed" = 0 ] && pitr_done=1
          note "PITR: restored to $target from backup ${label:-?} in $(( $(date +%s) - t0 ))s (restore and recovery), $(( $(date +%s) - pitr_started ))s with the markers; replayed to $replayed"
        fi
      fi
    fi
    pitr_stop
    rm -rf "$work/pitr"
  fi
fi

[ "$failed" = 0 ] || die "restore test FAILED (see above)"
note "restore test passed in $(( $(date +%s) - started ))s"
