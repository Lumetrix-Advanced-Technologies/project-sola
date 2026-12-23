-- identity 0022: branch-scoped roles (public beta, track B2; identity.md §8, security.md §3.3). Forward-only.
--
-- A membership may be narrowed to branches: the rows here are the branches the member sees and writes
-- (httpx.BranchScope); no rows = every branch. Owners and admins are never narrowed, whatever is here. The branch
-- ids point at stock.branches, which another schema owns, so there is no foreign key: identity checks them through
-- stock's Branches port when it is registered, and a branch's archive leaves the assignment in place (an archived
-- branch has nothing new to see).
CREATE TABLE identity.membership_branches (
  tenant_id     uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  membership_id uuid NOT NULL REFERENCES identity.memberships(id) ON DELETE CASCADE,
  branch_id     uuid NOT NULL,
  created_at    timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (membership_id, branch_id)
);
CREATE INDEX membership_branches_tenant_branch_idx ON identity.membership_branches (tenant_id, branch_id);
SELECT platform.enable_tenant_rls('identity.membership_branches');
COMMENT ON TABLE identity.membership_branches IS 'The branches a membership is narrowed to (none = every branch; owners and admins are never narrowed)';

-- An API key may be limited to branches too (NULL = every branch; its creator's scope narrows it again on use).
ALTER TABLE identity.api_keys ADD COLUMN branch_ids uuid[];
COMMENT ON COLUMN identity.api_keys.branch_ids IS 'The branches the key is limited to (NULL = every branch)';
