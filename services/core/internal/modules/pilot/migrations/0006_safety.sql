-- owletly pilot: the dry run's digest and the safety stops (public beta tasks C6 and C7; ADR-0030 §6 and §7,
-- kb/architecture/modules/pilot.md §9 and §10).
--
-- The anomaly stop: a workspace's policy whose action had an unusual day — more decisions than max(3 × the rolling
-- seven-day baseline, the policy's day limit), more money than max(3 × the baseline amount, the policy's day amount),
-- or one amount above twice the largest one approved — is PAUSED by the runtime: paused_at, the trigger
-- (paused_reason) and its numbers (paused_detail), and the ops incident it opened (paused_incident, "INC-NNNN"). A
-- paused policy runs at "off" in the workspace and every branch (pilot/policy.go EffectiveMode) until an owner or admin
-- resumes it; the owner's mode and limits are kept, so resuming restores exactly what was set.
--
-- pilot.approvals.policy_by: the person whose workspace policy let the autopilot ask (its last writer when the approval
-- opened). Money out above the two-step threshold is approved by someone else when the workspace has two or more
-- owners and admins (maker and checker, task C7).
--
-- pilot.stops: every one-tap stop (POST /v1/pilot/stop, the console's button or the digest's signed link): who, how,
-- how many policies it switched off, and the workspace's own override of the flag pilot.enabled before it (on, off
-- or unset), so the owner's release restores the flag exactly — never switching on an autopilot the platform had not
-- switched on for the workspace — while every policy stays off.
--
-- pilot.digest_workspaces: the workspaces with autopilot activity since a time (ids only; the daily digest's fan-out,
-- the due_approvals pattern), so the digest runs in tenant transactions under RLS.
--
-- Conventions (data-model.md §3): tenant_id right after the key, forced RLS, no DB-side now(). The people are
-- identity's users (soft references): no foreign key leaves schema pilot (contract §4 rule 2).
ALTER TABLE pilot.policies
  ADD COLUMN paused_at       timestamptz,
  ADD COLUMN paused_reason   text CHECK (paused_reason IN ('anomaly_day_count', 'anomaly_day_amount', 'anomaly_single_amount')),
  ADD COLUMN paused_detail   jsonb,
  ADD COLUMN paused_incident text CHECK (length(paused_incident) <= 40),
  ADD CONSTRAINT policies_paused_pair CHECK ((paused_at IS NULL) = (paused_reason IS NULL));
COMMENT ON COLUMN pilot.policies.paused_at IS 'the anomaly stop paused the action (the workspace row only): it runs at off until an owner or admin resumes it';

ALTER TABLE pilot.approvals ADD COLUMN policy_by uuid;
COMMENT ON COLUMN pilot.approvals.policy_by IS 'identity.users (soft): the last writer of the workspace policy that let the autopilot ask; with two or more owners and admins a two-step approval is decided by someone else';

CREATE TABLE pilot.stops (
  id              uuid        PRIMARY KEY,
  tenant_id       uuid        NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  stopped_by      uuid        NOT NULL, -- identity.users (soft)
  stopped_by_name text        NOT NULL DEFAULT '' CHECK (length(stopped_by_name) <= 200),
  via             text        NOT NULL CHECK (via IN ('console', 'link')),
  reason          text        NOT NULL DEFAULT '' CHECK (length(reason) <= 500),
  flag_before     text        NOT NULL CHECK (flag_before IN ('on', 'off', 'unset')), -- the workspace's own override of pilot.enabled
  policies_off    int         NOT NULL CHECK (policies_off >= 0),
  released_at     timestamptz,
  released_by     uuid,       -- identity.users (soft): the owner who released it
  created_at      timestamptz NOT NULL,
  CONSTRAINT stops_released_pair CHECK ((released_at IS NULL) = (released_by IS NULL)),
  CONSTRAINT stops_tenant_id_uq UNIQUE (tenant_id, id)
);
SELECT platform.enable_tenant_rls('pilot.stops');
CREATE INDEX stops_created_idx ON pilot.stops (tenant_id, created_at DESC);
COMMENT ON TABLE pilot.stops IS 'Every one-tap stop of the autopilot (every policy off and the flag off) and its release by an owner';

-- the workspaces with proposals or open approvals since p_since (ids only; the digest runs in tenant transactions)
CREATE FUNCTION pilot.digest_workspaces(p_since timestamptz, p_limit int)
RETURNS TABLE (tenant_id uuid)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET app.bypass_rls = 'on' AS $$
  SELECT t.tenant_id FROM (
    SELECT p.tenant_id FROM pilot.proposals p WHERE p.created_at >= p_since
    UNION
    SELECT a.tenant_id FROM pilot.approvals a WHERE a.status = 'pending'
  ) t
  ORDER BY t.tenant_id
  LIMIT greatest(1, least(p_limit, 10000))
$$;
REVOKE ALL ON FUNCTION pilot.digest_workspaces(timestamptz, int) FROM PUBLIC;
