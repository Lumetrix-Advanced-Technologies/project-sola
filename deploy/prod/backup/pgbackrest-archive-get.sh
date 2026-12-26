#!/bin/bash
# PostgreSQL's restore_command on the warm standby and on any cluster restored from the archive (standby-restore.sh
# writes it into postgresql.auto.conf; kb/runbooks/backups.md §7): fetches one WAL segment from the repository. The
# database container carries only the OWLETLY_PITR_* settings, so this wrapper derives pgBackRest's options the same
# way pgbackrest-archive-push.sh does. A missing segment (not archived yet) is a normal non-zero exit: PostgreSQL asks
# again after wal_retrieve_retry_interval.
set -euo pipefail
# shellcheck source=pitr.sh
. "$(dirname "${BASH_SOURCE[0]}")/pitr.sh"
[ $# -eq 2 ] || { echo "pgbackrest-archive-get.sh: usage: pgbackrest-archive-get.sh <segment (%f)> <path (%p)>" >&2; exit 2; }
pitr_env
exec pgbackrest --log-level-console=warn archive-get "$1" "$2"
