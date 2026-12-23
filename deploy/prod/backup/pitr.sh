#!/bin/bash
# Point-in-time recovery with pgBackRest (kb/runbooks/backups.md §6; beta E8). Sourced by pgbackrest-archive-push.sh (in the
# database container, called by archive_command), backup.sh, restore-test.sh, standby-restore.sh and schedule.sh: all
# of them run the same image (the database service runs owletly-backup too, compose.yml), so one file turns the
# OWLETLY_PITR_* settings of deploy/prod/.env into pgBackRest's PGBACKREST_* environment options.
#
#   OWLETLY_PITR              off (default; the alpha, a rehearsal) | on
#   OWLETLY_PITR_S3_ENDPOINT  the S3-compatible endpoint of the OFF-SITE bucket (B2: s3.<region>.backblazeb2.com,
#                             R2: <account>.r2.cloudflarestorage.com); EMPTY = a repository in the local docker volume
#                             pitr_local, mounted at /pitr (a rehearsal or a test only: a lost server loses it too)
#   OWLETLY_PITR_S3_BUCKET    the bucket; the repository lives under /pitr in it, beside restic's /owletly
#   OWLETLY_PITR_S3_REGION    B2: read from the endpoint; R2 and others: set it (default auto)
#   OWLETLY_PITR_KEEP_FULL    nightly full backups kept, and with them their WAL (default 7: a week of any second)
#   OWLETLY_PITR_QUEUE_MAX    WAL kept waiting when the bucket is unreachable before segments are DROPPED to save the
#                             disk (default 4GiB; pgBackRest archive-push-queue-max; PITRArchiveFailing fires long before)
#
# The bucket key is the restic one (OWLETLY_BACKUP_S3_ACCESS_KEY_ID / _SECRET_ACCESS_KEY: the same bucket) and the
# repository is encrypted on this server with RESTIC_PASSWORD as pgBackRest's cipher passphrase: one root key for
# everything in the bucket, escrowed once, rotated once at graduation. The bucket only ever sees ciphertext.
# shellcheck disable=SC2034

pitr_mode() { # → off | on; anything else is refused (a typo must never silently stop archiving)
  local m="${OWLETLY_PITR:-off}"
  case "$m" in off|on) printf '%s' "$m" ;; *) printf 'pitr.sh: OWLETLY_PITR must be on or off, got %s\n' "$m" >&2; return 1 ;; esac
}

pitr_on() { [ "$(pitr_mode)" = on ]; }

# Exports pgBackRest's options. Every option pgBackRest might see is set or unset here: an EMPTY PGBACKREST_* variable
# is an error to pgBackRest, and an S3 option with a posix repository is one too.
pitr_env() {
  export PGBACKREST_STANZA="${OWLETLY_PITR_STANZA:-owletly}"
  export PGBACKREST_PG1_PATH="${OWLETLY_PITR_PG_PATH:-/var/lib/postgresql/data}"
  # libpq over the socket directory the database container shares with the backup container (compose volume pg_socket)
  export PGBACKREST_PG1_SOCKET_PATH="${OWLETLY_PITR_PG_SOCKET_PATH:-/var/run/postgresql}"
  export PGBACKREST_PG1_PORT="${OWLETLY_PITR_PG_PORT:-5432}"
  export PGBACKREST_PG1_USER=postgres
  export PGBACKREST_LOG_LEVEL_CONSOLE="${OWLETLY_PITR_LOG_LEVEL:-info}"
  export PGBACKREST_LOG_LEVEL_FILE=off
  export PGBACKREST_LOCK_PATH="${OWLETLY_PITR_LOCK_PATH:-/tmp/pgbackrest}"
  export PGBACKREST_SPOOL_PATH="${OWLETLY_PITR_SPOOL_PATH:-/var/spool/pgbackrest}"
  export PGBACKREST_ARCHIVE_ASYNC=y
  export PGBACKREST_ARCHIVE_PUSH_QUEUE_MAX="${OWLETLY_PITR_QUEUE_MAX:-4GiB}"
  # the standby prefetches up to four segments into the spool (compose.yml mounts it as a 96 MB tmpfs: the queue plus
  # room for the status files — a queue the size of the tmpfs would fill it and fail every fetch while behind)
  export PGBACKREST_ARCHIVE_GET_QUEUE_MAX=64MiB
  export PGBACKREST_PROCESS_MAX="${OWLETLY_PITR_PROCESS_MAX:-2}"
  export PGBACKREST_REPO1_RETENTION_FULL="${OWLETLY_PITR_KEEP_FULL:-7}"
  export PGBACKREST_REPO1_CIPHER_TYPE=aes-256-cbc
  export PGBACKREST_REPO1_CIPHER_PASS="${RESTIC_PASSWORD:?RESTIC_PASSWORD is not set (deploy/prod/.env, gen-secrets.sh)}"
  export PGBACKREST_START_FAST=y
  if [ -n "${OWLETLY_PITR_S3_ENDPOINT:-}" ]; then
    local region="${OWLETLY_PITR_S3_REGION:-}"
    # Backblaze names the region in the endpoint (s3.us-west-004.backblazeb2.com); the others say it
    if [ -z "$region" ] && [[ "$OWLETLY_PITR_S3_ENDPOINT" =~ ^s3\.([a-z0-9-]+)\.backblazeb2\.com$ ]]; then region="${BASH_REMATCH[1]}"; fi
    export PGBACKREST_REPO1_TYPE=s3
    export PGBACKREST_REPO1_PATH=/pitr
    export PGBACKREST_REPO1_S3_ENDPOINT="$OWLETLY_PITR_S3_ENDPOINT"
    export PGBACKREST_REPO1_S3_BUCKET="${OWLETLY_PITR_S3_BUCKET:?OWLETLY_PITR_S3_BUCKET is not set}"
    export PGBACKREST_REPO1_S3_REGION="${region:-auto}"
    export PGBACKREST_REPO1_S3_KEY="${OWLETLY_BACKUP_S3_ACCESS_KEY_ID:?OWLETLY_BACKUP_S3_ACCESS_KEY_ID is not set}"
    export PGBACKREST_REPO1_S3_KEY_SECRET="${OWLETLY_BACKUP_S3_SECRET_ACCESS_KEY:?OWLETLY_BACKUP_S3_SECRET_ACCESS_KEY is not set}"
    export PGBACKREST_REPO1_S3_URI_STYLE=path
  else
    export PGBACKREST_REPO1_TYPE=posix
    export PGBACKREST_REPO1_PATH="${OWLETLY_PITR_LOCAL_REPO:-/pitr}"
    unset PGBACKREST_REPO1_S3_ENDPOINT PGBACKREST_REPO1_S3_BUCKET PGBACKREST_REPO1_S3_REGION \
      PGBACKREST_REPO1_S3_KEY PGBACKREST_REPO1_S3_KEY_SECRET PGBACKREST_REPO1_S3_URI_STYLE
  fi
}

# pgBackRest runs as the database's own user (uid 999 in both containers): a posix repository and the lock and spool
# directories it creates stay writable by the archiver in the database container; as root they would not be.
pgbr() {
  if [ "$(id -u)" = 0 ]; then gosu postgres pgbackrest "$@"; else pgbackrest "$@"; fi
}

pitr_log() { printf '%s owletly-pitr: %s\n' "$(date +%FT%T%z)" "$*" >&2; }

# Creates the stanza when the repository has none yet (the first night, a new bucket) and checks that archive_command
# reaches the repository (pgBackRest `check`: a WAL switch, then it waits for that segment to arrive). A posix
# repository (the pitr_local volume, root's when docker makes it) is given to the database's user first, since the
# archiver in the database container writes to it as that user. The caller has run pitr_env.
pitr_ensure_stanza() {
  if [ "$PGBACKREST_REPO1_TYPE" = posix ] && [ "$(id -u)" = 0 ]; then
    install -d -m 0750 "$PGBACKREST_REPO1_PATH" && chown postgres:postgres "$PGBACKREST_REPO1_PATH" || return 1
  fi
  # status 0 = ok, 2 = no backups yet: the stanza exists; 1 or 3 (missing path or data): create it
  if ! pgbr info --output=json 2>/dev/null \
      | jq -e --arg s "$PGBACKREST_STANZA" '.[] | select(.name == $s) | .status.code | . == 0 or . == 2' >/dev/null 2>&1; then
    pitr_log "creating pgBackRest stanza $PGBACKREST_STANZA in the $PGBACKREST_REPO1_TYPE repository $PGBACKREST_REPO1_PATH"
    pgbr stanza-create --log-level-console=warn || return 1
  fi
  pgbr check --log-level-console=warn
}

# The repository's state for the metrics: prints "<last full backup end, epoch> <backups> <repo bytes> <max WAL>" or
# nothing when the stanza does not exist yet (the first night) or the repository does not answer.
pitr_info() {
  local json
  json="$(pgbr info --output=json 2>/dev/null)" || return 1
  jq -r --arg s "$PGBACKREST_STANZA" '
    .[] | select(.name == $s) |
    ((.backup | map(select(.type == "full")) | sort_by(.timestamp.stop) | last | .timestamp.stop) // 0 | tostring)
    + " " + (.backup | length | tostring)
    + " " + ((.backup | map(.info.repository.size // 0) | add) // 0 | tostring)
    + " " + ((.archive | last | .max) // "-")' <<<"$json" 2>/dev/null
}

# What standby.sh asks the standby's database every 15 minutes (one row, | separated): in recovery?, the replay lag in
# seconds (-1 before anything replayed), the replayed LSN and the timeline — wal_segment_name turns the last two into
# the segment the standby is at, to compare with the archive's newest. deploy/prod/tests/run.sh asks a real standby
# the same question (test_pitr_end_to_end), so the SQL lives here and not in standby.sh.
standby_state_query() {
  printf '%s' "SELECT pg_is_in_recovery(), coalesce(extract(epoch FROM now() - pg_last_xact_replay_timestamp())::bigint, -1), coalesce(pg_last_wal_replay_lsn()::text, ''), (SELECT timeline_id FROM pg_control_checkpoint())"
}

# WAL segment name of an LSN on a timeline (16 MB segments): what the archive holds for the LSN the standby replayed.
# pg_walfile_name() cannot run during recovery, so the standby computes it here.
wal_segment_name() { # <timeline (decimal)> <lsn X/Y> → 000000TTXXXXXXXXYYYYYYYY
  local tli="$1" lsn="$2" hi lo
  [[ "$lsn" =~ ^([0-9A-Fa-f]+)/([0-9A-Fa-f]+)$ ]] || return 1
  hi=$((16#${BASH_REMATCH[1]}))
  lo=$((16#${BASH_REMATCH[2]} >> 24))
  printf '%08X%08X%08X\n' "$tli" "$hi" "$lo"
}
# the sequence number of a segment, to subtract two names
wal_segment_number() { # <segment name> → decimal
  local n="$1"
  [ ${#n} -eq 24 ] || return 1
  echo $(( (16#${n:8:8} << 8) + 16#${n:16:8} ))
}
