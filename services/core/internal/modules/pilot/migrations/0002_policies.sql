-- owletly pilot: the owner policies (public beta track C3; ADR-0030 §4, kb/architecture/modules/pilot.md §6).
--
-- One row per catalogue action for the whole workspace (branch_id NULL) and, optionally, per branch (track B: a branch's
-- own policy overrides the workspace's for that branch). No row = mode off: every action ships off (D-1681). The modes
-- and the hard rules (money out is never "act" above the two-step threshold, "act" only on the ERP tier and above and
-- after seven dry-run days or an audited owner override) are code (pilot/policy.go, policies.go); the table keeps what
-- the owner wrote and when the action's last dry run started and ended.
--
-- Conventions (data-model.md §3): tenant_id right after the key, forced RLS, money as bigint minor units with its
-- currency, no DB-side now(). branch_id is a soft reference to stock.branches and the users are identity's: no foreign
-- key leaves schema pilot (contract §4 rule 2).
CREATE TABLE pilot.policies (
  id                 uuid        PRIMARY KEY,
  tenant_id          uuid        NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  action             text        NOT NULL CHECK (action ~ '^[a-z]+\.[a-z_]+\.[a-z_]+$'), -- a catalogue code
  branch_id          uuid,       -- stock.branches (soft); NULL = the whole workspace
  mode               text        NOT NULL DEFAULT 'off' CHECK (mode IN ('off', 'dry_run', 'suggest', 'approve', 'act')),
  currency           char(3)     NOT NULL CHECK (currency ~ '^[A-Z]{3}$'), -- of the amount limits
  max_amount_minor   bigint      CHECK (max_amount_minor > 0),   -- per action
  daily_count        int         CHECK (daily_count > 0),        -- per workspace day
  daily_amount_minor bigint      CHECK (daily_amount_minor > 0), -- per workspace day
  quiet_start        text        CHECK (quiet_start ~ '^([01][0-9]|2[0-3]):[0-5][0-9]$'),
  quiet_end          text        CHECK (quiet_end ~ '^([01][0-9]|2[0-3]):[0-5][0-9]$'),
  dry_run_started_at timestamptz, -- the last dry run (seven days of it before "act", D-1681)
  dry_run_ended_at   timestamptz,
  act_override_at    timestamptz, -- an owner switched it to "act" without the seven days (audited)
  act_override_by    uuid,
  version            int         NOT NULL DEFAULT 1 CHECK (version >= 1),
  created_by         uuid,
  updated_by         uuid,
  created_at         timestamptz NOT NULL,
  updated_at         timestamptz NOT NULL,
  CONSTRAINT policies_quiet_pair CHECK ((quiet_start IS NULL) = (quiet_end IS NULL) AND (quiet_start IS NULL OR quiet_start <> quiet_end)),
  CONSTRAINT policies_override_pair CHECK ((act_override_at IS NULL) = (act_override_by IS NULL)),
  CONSTRAINT policies_tenant_id_uq UNIQUE (tenant_id, id),
  CONSTRAINT policies_action_branch_uq UNIQUE NULLS NOT DISTINCT (tenant_id, action, branch_id)
);
SELECT platform.enable_tenant_rls('pilot.policies');
COMMENT ON TABLE pilot.policies IS 'Owner policies of the autopilot: per catalogue action (and branch) the mode, limits and quiet hours; no row = off';
