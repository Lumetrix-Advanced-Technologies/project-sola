#!/bin/bash
# The restore test (kb/runbooks/backups.md §4): restores the latest snapshot into a THROWAWAY PostgreSQL 17 cluster
# (same image as the server, pgvector included) and checks it, then deletes it. Run in its own container with no
# network (compose service restore-test) or weekly by the scheduler. Checks:
#   - the snapshot holds a dump that pg_restore restores with --exit-on-error, roles and ownership included;
#   - every table exists with exactly the row count it had in the dump's snapshot (counts.txt);
#   - the same tables have row-level security enabled and forced (rls.txt), the same extensions exist;
#   - tenant isolation still holds: the runtime role (owletly_app) sees zero rows of a tenant table without a
#     tenant set, while the table has rows;
#   - timing: how long the restore took (A-23: the restore is timed and recorded).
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
cleanup() {
  rc=$?
  if [ "$cluster_up" = 1 ]; then gosu postgres pg_ctl -D "$work/pgdata" -m immediate stop >/dev/null 2>&1 || true; fi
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

[ "$failed" = 0 ] || die "restore test FAILED (see above)"
note "restore test passed in $(( $(date +%s) - started ))s"
