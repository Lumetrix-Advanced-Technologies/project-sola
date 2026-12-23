# owletly-backup: nightly encrypted Postgres backups with restic (local repository + S3-compatible off-site copy),
# 14-day retention, the restore test, and point-in-time recovery with pgBackRest (kb/runbooks/backups.md). Built on
# the database image itself, so pg_dump and the throwaway restore cluster are exactly the server's PostgreSQL 17 with
# pgvector — and since the beta (E8) the production `postgres` service RUNS THIS IMAGE too (compose.yml): the database,
# its archive_command (pgbackrest-archive-push.sh) and the tools that restore from the archive are one build with one
# pgBackRest version, released, signed and verified like every other owletly image.
#
#   docker build -t owletly-backup deploy/prod/backup
#   (in the stack) deploy/prod/compose.sh run --rm backup backup        one backup now
#                  deploy/prod/compose.sh run --rm restore-test         restore the latest into a throwaway container
FROM pgvector/pgvector:1.0.0-pg17@sha256:5b07d56d9dff59b4dcfa6bb385f1870c9c4a2f30389bab4444e8d361e0739061
# pgBackRest pinned to one exact PGDG build: the archiver in the database container and the restore tooling in the
# backup container are this one image, so they always agree, and a bump is a deliberate release. The live PGDG suite
# (bookworm-pgdg, which the image already trusts) keeps only the current builds, so the pin is ALSO resolved from
# apt-archive.postgresql.org (suite bookworm-pgdg-archive, every superseded build, the same signing key): the day
# 2.61 is published this image still builds, and the pin is bumped when the release notes have been read.
ARG PGBACKREST_VERSION=2.60.2-1.pgdg12+1
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates \
    && echo "deb [ signed-by=/usr/local/share/keyrings/postgres.gpg.asc ] https://apt-archive.postgresql.org/pub/repos/apt bookworm-pgdg-archive main" \
        >/etc/apt/sources.list.d/pgdg-archive.list \
    && apt-get update \
    && apt-get install -y --no-install-recommends restic curl sqlite3 jq "pgbackrest=${PGBACKREST_VERSION}" \
    && rm -rf /var/lib/apt/lists/* \
    && restic version && pgbackrest version
COPY lib.sh pitr.sh backup.sh restore-test.sh schedule.sh standby-watch.sh standby-restore.sh pgbackrest-archive-push.sh pgbackrest-archive-get.sh entrypoint.sh \
    /usr/local/lib/owletly-backup/
RUN chmod 0755 /usr/local/lib/owletly-backup/*.sh
# the database container keeps UTC (compose.yml sets TZ there); the scheduler reads OWLETLY_BACKUP_AT in Dhaka time
ENV TZ=Asia/Dhaka
ENTRYPOINT ["/usr/local/lib/owletly-backup/entrypoint.sh"]
CMD ["schedule"]
