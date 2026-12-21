#!/bin/bash
# The backup container's main process: a backup every night at OWLETLY_BACKUP_AT (HH:MM, TZ=Asia/Dhaka) and, on
# weekday OWLETLY_RESTORE_TEST_WEEKDAY (1 = Monday … 7 = Sunday), the restore test right after it. A failed run is
# logged and alerted (metrics); the loop goes on.
set -uo pipefail
# shellcheck source=lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/lib.sh"
at="${OWLETLY_BACKUP_AT:-02:30}"
[[ "$at" =~ ^([01][0-9]|2[0-3]):[0-5][0-9]$ ]] || die "OWLETLY_BACKUP_AT must be HH:MM, got $at"
weekday="${OWLETLY_RESTORE_TEST_WEEKDAY:-7}"
log "scheduler: backups daily at $at ($(date +%Z)), restore test on weekday $weekday"

while :; do
  now=$(date +%s)
  next=$(date -d "today $at" +%s)
  [ "$next" -gt "$now" ] || next=$(date -d "tomorrow $at" +%s)
  log "next backup at $(date -d "@$next" '+%F %T %Z')"
  sleep $(( next - now ))
  /usr/local/lib/owletly-backup/backup.sh || log "the backup FAILED (alert BackupMissing follows if it keeps failing)"
  if [ "$(date +%u)" = "$weekday" ]; then
    /usr/local/lib/owletly-backup/restore-test.sh || log "the restore test FAILED"
  fi
  sleep 61
done
