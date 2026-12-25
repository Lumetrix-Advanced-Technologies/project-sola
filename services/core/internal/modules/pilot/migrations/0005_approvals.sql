-- owletly pilot: the approvals inbox and the phone path (public beta track C5; ADR-0030 §7, kb/architecture/modules/pilot.md §8).
--
-- pilot.approvals: one row per proposal the owner policy sent for a person's approval (status awaiting_approval). A
-- person holding pilot.approve AND the action's own permission approves it — the proposal is queued and its job runs
-- the command as the agent principal — or rejects it (the proposal is rejected and the day's budget it held is
-- released); unanswered, it expires (expires_at, the job pilot.expire_approvals) and nothing is done. Decided once:
-- pending → approved | rejected | expired, never back.
--
-- pilot.approval_links: the signed, single-use, expiring link each approver gets by email and SMS (notify's template
-- pilot_approval) to /public/v1/pilot/decide/{token}. The token is signed with OWLETLY_LINK_SECRET and carries the
-- workspace, the link's id and its expiry, so nothing secret is stored; used_at makes it single use. A GET only shows
-- the proposal; the page POSTs the decision. Money out is never approved from the link: it needs a signed-in session
-- (with two-step login above the two-step threshold); rejecting is one tap for every action.
--
-- The proposal statuses gain rejected and expired (what became of a proposal a person rejected, or nobody answered).
--
-- Conventions (data-model.md §3): tenant_id right after the key, forced RLS, money as bigint minor units with its
-- currency, no DB-side now(). The approvers are identity's users and branch_id a soft reference to stock.branches: no
-- foreign key leaves schema pilot (contract §4 rule 2).
ALTER TABLE pilot.proposals DROP CONSTRAINT proposals_status_check;
ALTER TABLE pilot.proposals ADD CONSTRAINT proposals_status_check CHECK (status IN ('queued', 'executing', 'executed', 'failed',
  'refused', 'awaiting_approval', 'suggested', 'dry_run', 'skipped', 'rejected', 'expired'));

CREATE TABLE pilot.approvals (
  id              uuid        PRIMARY KEY,
  tenant_id       uuid        NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  proposal_id     uuid        NOT NULL,
  action          text        NOT NULL CHECK (action ~ '^[a-z]+\.[a-z_]+\.[a-z_]+$'), -- the proposal's catalogue code
  branch_id       uuid,       -- stock.branches (soft); NULL = the workspace
  money_out       boolean     NOT NULL,
  two_step        boolean     NOT NULL, -- money out above the two-step threshold: approved with two-step login only
  amount_minor    bigint      CHECK (amount_minor >= 0),
  currency        char(3)     CHECK (currency ~ '^[A-Z]{3}$'),
  status          text        NOT NULL CHECK (status IN ('pending', 'approved', 'rejected', 'expired')),
  expires_at      timestamptz NOT NULL,
  decided_at      timestamptz,
  decided_by      uuid,       -- identity.users (soft): the person who approved or rejected it
  decided_by_name text        NOT NULL DEFAULT '' CHECK (length(decided_by_name) <= 200),
  decided_via     text        CHECK (decided_via IN ('console', 'link', 'expiry')),
  reason          text        NOT NULL DEFAULT '' CHECK (length(reason) <= 500),
  notified_at     timestamptz, -- the approvers were sent their links
  version         int         NOT NULL DEFAULT 1 CHECK (version >= 1),
  created_at      timestamptz NOT NULL,
  updated_at      timestamptz NOT NULL,
  CONSTRAINT approvals_amount_pair CHECK ((amount_minor IS NULL) = (currency IS NULL)),
  CONSTRAINT approvals_decided CHECK ((status = 'pending') = (decided_at IS NULL) AND (status = 'pending') = (decided_via IS NULL)),
  CONSTRAINT approvals_tenant_id_uq UNIQUE (tenant_id, id),
  CONSTRAINT approvals_proposal_uq UNIQUE (tenant_id, proposal_id),
  CONSTRAINT approvals_proposal_fk FOREIGN KEY (tenant_id, proposal_id) REFERENCES pilot.proposals (tenant_id, id) ON DELETE CASCADE
);
SELECT platform.enable_tenant_rls('pilot.approvals');
CREATE INDEX approvals_created_idx ON pilot.approvals (tenant_id, created_at DESC, id DESC);
CREATE INDEX approvals_expiry_idx ON pilot.approvals (expires_at) WHERE status = 'pending';
COMMENT ON TABLE pilot.approvals IS 'Proposals of the autopilot waiting for (or decided by) a person: approved, rejected or expired once';

CREATE TABLE pilot.approval_links (
  id          uuid        PRIMARY KEY,
  tenant_id   uuid        NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  approval_id uuid        NOT NULL,
  user_id     uuid        NOT NULL, -- identity.users (soft): the approver the link was sent to
  expires_at  timestamptz NOT NULL,
  used_at     timestamptz,          -- single use: set by the decision it carried
  decision    text        CHECK (decision IN ('approve', 'reject')),
  created_at  timestamptz NOT NULL,
  CONSTRAINT approval_links_used CHECK ((used_at IS NULL) = (decision IS NULL)),
  CONSTRAINT approval_links_tenant_id_uq UNIQUE (tenant_id, id),
  CONSTRAINT approval_links_user_uq UNIQUE (tenant_id, approval_id, user_id),
  CONSTRAINT approval_links_approval_fk FOREIGN KEY (tenant_id, approval_id) REFERENCES pilot.approvals (tenant_id, id) ON DELETE CASCADE
);
SELECT platform.enable_tenant_rls('pilot.approval_links');
COMMENT ON TABLE pilot.approval_links IS 'The signed, single-use, expiring approve/reject link each approver of an approval was sent (the token itself is never stored)';

-- pending approvals past their deadline (ids only; the expiry runs in tenant transactions under RLS)
CREATE FUNCTION pilot.due_approvals(p_now timestamptz, p_limit int)
RETURNS TABLE (tenant_id uuid, approval_id uuid)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET app.bypass_rls = 'on' AS $$
  SELECT a.tenant_id, a.id FROM pilot.approvals a
   WHERE a.status = 'pending' AND a.expires_at <= p_now
   ORDER BY a.expires_at
   LIMIT greatest(1, least(p_limit, 5000))
$$;
REVOKE ALL ON FUNCTION pilot.due_approvals(timestamptz, int) FROM PUBLIC;
