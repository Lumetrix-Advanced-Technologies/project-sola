-- owletly pilot: the autopilot's proposals (public beta track C4; ADR-0030 §5, kb/architecture/modules/pilot.md §7).
--
-- One row per thing the autopilot proposed: a deterministic core rule (pilot/rules.go) turned one source event into one
-- catalogue action and its input ("AI proposes, core disposes", D-1681). Unique per rule and dedupe key (the rule's
-- entity, or the event id), so a redelivered event never proposes twice. The decision of the owner policy (C3) and what
-- became of it live on the row: queued (an "act" waiting for its job, or for the quiet hours to end), executing (the
-- command call is under way, or a crash interrupted it: the job resumes it under the same idempotency key), executed,
-- failed (the command's own answer, never retried), refused (a limit, or the executor before the call), awaiting_approval
-- (task C5 decides it), suggested, dry_run (outcome is what WOULD have happened) and skipped (the rule no longer applied,
-- or the policy changed, before it ran). Policy off: no row at all.
--
-- Conventions (data-model.md §3): tenant_id right after the key, forced RLS, money as bigint minor units with its
-- currency, no DB-side now(). branch_id is a soft reference to stock.branches, policy_id to pilot.policies (a policy row
-- may be removed), agent_id to identity.api_keys: no foreign key leaves the row's own module (contract §4 rule 2).
CREATE TABLE pilot.proposals (
  id                uuid        PRIMARY KEY,
  tenant_id         uuid        NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  action            text        NOT NULL CHECK (action ~ '^[a-z]+\.[a-z_]+\.[a-z_]+$'), -- a catalogue code
  rule              text        NOT NULL CHECK (rule ~ '^[a-z][a-z_]{2,60}$'),
  dedupe_key        text        NOT NULL CHECK (length(dedupe_key) BETWEEN 1 AND 200),
  source_event_id   uuid        NOT NULL,
  source_event_type text        NOT NULL,
  subject           text        NOT NULL DEFAULT '', -- the entity the action is about (an order, a purchase order, ...)
  branch_id         uuid,       -- stock.branches (soft); NULL = no branch (the workspace)
  input             jsonb       NOT NULL,            -- the catalogue action's input, valid against its schema
  amount_minor      bigint      CHECK (amount_minor >= 0),
  currency          char(3)     CHECK (currency ~ '^[A-Z]{3}$'),
  status            text        NOT NULL CHECK (status IN ('queued', 'executing', 'executed', 'failed', 'refused',
                                  'awaiting_approval', 'suggested', 'dry_run', 'skipped')),
  mode              text        NOT NULL CHECK (mode IN ('dry_run', 'suggest', 'approve', 'act')), -- the policy's, when decided
  outcome           text        NOT NULL CHECK (outcome IN ('suggest', 'approve', 'act', 'refused')),
  dry_run           boolean     NOT NULL,
  two_step          boolean     NOT NULL,
  reasons           text[]      NOT NULL,
  not_before        timestamptz, -- an "act" inside the quiet hours runs then
  policy_id         uuid,
  policy_version    int         NOT NULL CHECK (policy_version >= 0),
  agent_id          uuid,
  http_status       int,
  replayed          boolean     NOT NULL DEFAULT false,
  error             jsonb,      -- pilot.CallError: the refusal or the command's problem (status, code, message, permission)
  attempts          int         NOT NULL DEFAULT 0 CHECK (attempts >= 0),
  started_at        timestamptz, -- the first execution attempt (the idempotency key replays for 24 hours from it)
  executed_at       timestamptz,
  version           int         NOT NULL DEFAULT 1 CHECK (version >= 1),
  created_at        timestamptz NOT NULL,
  updated_at        timestamptz NOT NULL,
  CONSTRAINT proposals_amount_pair CHECK ((amount_minor IS NULL) = (currency IS NULL)),
  CONSTRAINT proposals_tenant_id_uq UNIQUE (tenant_id, id),
  CONSTRAINT proposals_rule_key_uq UNIQUE (tenant_id, rule, dedupe_key)
);
SELECT platform.enable_tenant_rls('pilot.proposals');
CREATE INDEX proposals_created_idx ON pilot.proposals (tenant_id, created_at DESC, id DESC);
CREATE INDEX proposals_action_day_idx ON pilot.proposals (tenant_id, action, created_at);
CREATE INDEX proposals_open_idx ON pilot.proposals (tenant_id, status) WHERE status IN ('queued', 'executing');
COMMENT ON TABLE pilot.proposals IS 'What the autopilot proposed from a source event through a deterministic rule, the owner policy''s decision and its outcome; unique per rule and dedupe key';
