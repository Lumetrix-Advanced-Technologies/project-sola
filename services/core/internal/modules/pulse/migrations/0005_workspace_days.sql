-- owletly pulse 0005 (2026-12-19, BUG-1043): business days in the workspace's own time zone (D-024). Forward-only.
--
-- Until now every *_on column, KPI day and report range was an Asia/Dhaka calendar day whatever the workspace's zone,
-- so an Australian workspace's Sunday-morning orders (00:00-05:00 Sydney) were counted on Saturday. From this release
-- pulse counts days in tenant.timezone (Asia/Dhaka for a Bangladeshi workspace, whose rows do not change).
--
-- pulse.day_zones records the zone a workspace's stored days are counted in. Every day stored so far is a Dhaka day,
-- so each workspace with pulse rows starts at Asia/Dhaka. The workspaces whose zone is not Asia/Dhaka get the
-- pulse.rezone job queued here: it recomputes their stored days from the stored timestamps (conversations, carts,
-- every order's timeline and attribution day), re-splits the ad cost of the days orders moved between, rebuilds the
-- daily KPIs and records the new zone (internal/modules/pulse/zone.go). pulse also queues it itself whenever a
-- workspace's zone and its stored days differ later (ops corrected the zone). Ad spend days (ad_spend_daily.date,
-- the ad account's days as Meta reports them) and raised alerts are facts and are not moved.

CREATE TABLE pulse.day_zones (
  tenant_id   uuid PRIMARY KEY REFERENCES platform.tenants(id),
  timezone    text NOT NULL CHECK (length(timezone) BETWEEN 1 AND 64),   -- IANA zone the stored *_on / KPI days are in
  updated_at  timestamptz NOT NULL
);
SELECT platform.enable_tenant_rls('pulse.day_zones');
COMMENT ON TABLE pulse.day_zones IS 'Zone the workspace''s stored pulse days are counted in (BUG-1043); pulse.rezone moves them to tenant.timezone';

SET LOCAL app.bypass_rls = 'on'; -- the backfill reads every tenant's rows (RLS is forced, also for the table owner)

INSERT INTO pulse.day_zones (tenant_id, timezone, updated_at)
SELECT t.id, 'Asia/Dhaka', now() FROM platform.tenants t
 WHERE EXISTS (SELECT 1 FROM pulse.order_economics o WHERE o.tenant_id = t.id)
    OR EXISTS (SELECT 1 FROM pulse.conversations c WHERE c.tenant_id = t.id)
    OR EXISTS (SELECT 1 FROM pulse.carts c WHERE c.tenant_id = t.id)
    OR EXISTS (SELECT 1 FROM pulse.daily_kpis k WHERE k.tenant_id = t.id)
ON CONFLICT (tenant_id) DO NOTHING;

-- the recomputation of the workspaces in another zone (the job's kind, payload and unique key: zone.go)
INSERT INTO platform.jobs (id, kind, tenant_id, payload, status, run_at, max_attempts, unique_key, created_at, updated_at)
SELECT gen_random_uuid(), 'pulse.rezone', t.id, '{"sweep": false}'::jsonb, 'pending', now(), 8, 'pulse.rezone:' || t.id::text, now(), now()
  FROM platform.tenants t JOIN pulse.day_zones z ON z.tenant_id = t.id
 WHERE coalesce(nullif(t.timezone, ''), 'Asia/Dhaka') <> z.timezone
   AND NOT EXISTS (SELECT 1 FROM platform.jobs j WHERE j.unique_key = 'pulse.rezone:' || t.id::text
                     AND j.status IN ('pending', 'running', 'failed'));
