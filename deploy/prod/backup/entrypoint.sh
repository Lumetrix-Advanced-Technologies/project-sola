#!/bin/bash
# owletly-backup commands (kb/runbooks/backups.md):
#   schedule        (default) nightly backup at OWLETLY_BACKUP_AT (Asia/Dhaka) and the weekly restore test
#   backup          one backup now (dump, files, both repositories, retention)
#   restore-test    restore the latest snapshot into a throwaway cluster and check it
#   snapshots       list the snapshots of the local (and remote) repository
#   restore-dump <dir>   write the latest snapshot's files to <dir> (for a real restore, backups.md §5)
set -euo pipefail
lib="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cmd="${1:-schedule}"
[ $# -gt 0 ] && shift
case "$cmd" in
  schedule) exec "$lib/schedule.sh" ;;
  backup) exec "$lib/backup.sh" "$@" ;;
  restore-test) exec "$lib/restore-test.sh" "$@" ;;
  snapshots)
    # shellcheck source=lib.sh
    . "$lib/lib.sh"
    echo "== local: $OWLETLY_BACKUP_LOCAL_REPO"; restic -r "$OWLETLY_BACKUP_LOCAL_REPO" snapshots
    if [ -n "${OWLETLY_BACKUP_REMOTE_REPO:-}" ]; then echo "== remote"; restic -r "$OWLETLY_BACKUP_REMOTE_REPO" snapshots; fi
    ;;
  restore-dump)
    # shellcheck source=lib.sh
    . "$lib/lib.sh"
    [ $# -eq 1 ] || die "usage: restore-dump <target dir>"
    restic -r "${OWLETLY_RESTORE_REPO:-$OWLETLY_BACKUP_LOCAL_REPO}" restore latest --tag owletly --target "$1"
    ;;
  *) exec "$cmd" "$@" ;;
esac
