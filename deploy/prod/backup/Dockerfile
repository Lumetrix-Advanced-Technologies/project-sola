# owletly-backup: nightly encrypted Postgres backups with restic (local repository + S3-compatible off-site copy),
# 14-day retention, and the restore test (kb/runbooks/backups.md). Built on the database image itself, so pg_dump and
# the throwaway restore cluster are exactly the server's PostgreSQL 17 with pgvector.
#
#   docker build -t owletly-backup deploy/prod/backup
#   (in the stack) deploy/prod/compose.sh run --rm backup backup        one backup now
#                  deploy/prod/compose.sh run --rm restore-test         restore the latest into a throwaway container
FROM pgvector/pgvector:pg17
RUN apt-get update \
    && apt-get install -y --no-install-recommends restic ca-certificates curl sqlite3 \
    && rm -rf /var/lib/apt/lists/* \
    && restic version
COPY lib.sh backup.sh restore-test.sh schedule.sh entrypoint.sh /usr/local/lib/owletly-backup/
RUN chmod 0755 /usr/local/lib/owletly-backup/*.sh
ENV TZ=Asia/Dhaka
ENTRYPOINT ["/usr/local/lib/owletly-backup/entrypoint.sh"]
CMD ["schedule"]
