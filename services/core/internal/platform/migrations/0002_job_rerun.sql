-- Coalesced re-runs (jobs.Job.Coalesce, 2026-12-04): a request that arrives while the job with the same unique key is
-- running is not dropped any more. It is kept on the running row (the latest request's payload and time) and, when
-- that run finishes, exactly one follow-up run is queued (done / dead) or the pending retry carries it (failed).
ALTER TABLE platform.jobs ADD COLUMN rerun_payload jsonb;
ALTER TABLE platform.jobs ADD COLUMN rerun_at timestamptz;
COMMENT ON COLUMN platform.jobs.rerun_payload IS 'jobs.Coalesce: payload of a request made while this job was running (one follow-up run)';
COMMENT ON COLUMN platform.jobs.rerun_at IS 'jobs.Coalesce: when that follow-up run may start';
