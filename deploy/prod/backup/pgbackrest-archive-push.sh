#!/bin/bash
# PostgreSQL's archive_command in the database container (compose.yml: `archive_command = pgbackrest-archive-push.sh
# %p`; the name carries "pgbackrest" because pgBackRest's check insists the command mentions it;
# kb/runbooks/backups.md §6). With OWLETLY_PITR=off it accepts the segment and does nothing, so archive_mode can stay
# on and the switch to PITR is a setting, not a database restart with a new configuration. With OWLETLY_PITR=on,
# pgBackRest pushes the segment to the repository (asynchronously: the queue of a bucket outage drains by itself).
# Exit 0 means "archived": PostgreSQL recycles the segment; anything else makes it retry the same segment forever.
set -euo pipefail
# shellcheck source=pitr.sh
. "$(dirname "${BASH_SOURCE[0]}")/pitr.sh"
mode="$(pitr_mode)" || exit 2
[ "$mode" = on ] || exit 0
[ $# -eq 1 ] || { echo "pgbackrest-archive-push.sh: usage: pgbackrest-archive-push.sh <wal path (%p)>" >&2; exit 2; }
pitr_env
exec pgbackrest --log-level-console=warn archive-push "$1"
