#!/bin/bash
# The backup container's main process: a backup every night at OWLETLY_BACKUP_AT (HH:MM, TZ=Asia/Dhaka) and, on
# weekday OWLETLY_RESTORE_TEST_WEEKDAY (1 = Monday … 7 = Sunday), the restore test right after it — with the
# point-in-time restore required when OWLETLY_PITR=on (backups.md §6). With OWLETLY_STANDBY=on it also runs the
# standby watcher (standby-watch.sh) beside the loop: the warm standby's reports become metrics for StandbyStale.
# A failed run is logged and alerted (metrics); the loop goes on.
set -uo pipefail
# shellcheck source=lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/lib.sh"
at="${OWLETLY_BACKUP_AT:-02:30}"
[[ "$at" =~ ^([01][0-9]|2[0-3]):[0-5][0-9]$ ]] || die "OWLETLY_BACKUP_AT must be HH:MM, got $at"
weekday="${OWLETLY_RESTORE_TEST_WEEKDAY:-7}"
pitr_mode >/dev/null || exit 1
log "scheduler: backups daily at $at ($(date +%Z)), restore test on weekday $weekday, PITR $(pitr_mode), standby watch ${OWLETLY_STANDBY:-off}"

# what is configured, at once: the alert rules gate on these (an alert about a standby nobody has would be noise)
printf 'owletly_pitr_configured %s\nowletly_standby_configured %s\n' "$(pitr_on && echo 1 || echo 0)" \
  "$([ "${OWLETLY_STANDBY:-off}" = on ] && echo 1 || echo 0)" | push_metrics

if [ "${OWLETLY_STANDBY:-off}" = on ]; then
  /usr/local/lib/owletly-backup/standby-watch.sh &
  watcher=$!
  trap 'kill "$watcher" 2>/dev/null' EXIT
fi

while :; do
  now=$(date +%s)
  next=$(date -d "today $at" +%s)
  [ "$next" -gt "$now" ] || next=$(date -d "tomorrow $at" +%s)
  log "next backup at $(date -d "@$next" '+%F %T %Z')"
  sleep $(( next - now ))
  /usr/local/lib/owletly-backup/backup.sh || log "the backup FAILED (alert BackupMissing follows if it keeps failing)"
  if [ "$(date +%u)" = "$weekday" ]; then
    OWLETLY_RESTORE_PITR="$(pitr_on && echo required || echo auto)" /usr/local/lib/owletly-backup/restore-test.sh \
      || log "the restore test FAILED"
  fi
  sleep 61
done
