-- owletly pilot: a branch's policy written by an owner or admin binds the branch's managers (public beta track C3
-- review; ADR-0030 §4, kb/architecture/modules/pilot.md §6).
--
-- owner_held: the row was last written by an unscoped caller (an owner or admin; the workspace's own row always is). A
-- branch-scoped caller (a branch manager) may then only make it stricter — a lower mode, no limit removed or raised, the
-- same quiet hours — and may not remove it, so the owner's "this branch is off" stays off (pilot/policies.go
-- checkHeld). It stays set when a branch manager tightens the row; only an owner or admin removes it (by removing the
-- row). Rows from before this migration are held, the fail-closed reading; new rows always set it (no default).
--
-- This also corrects 0002's comments, which predate the review (0002 is applied and checksummed, so it is not edited):
-- a branch's policy does not override the workspace's, it is bounded by it (the lower mode, both sets of limits, both
-- quiet hours), and a branch row's day limits count that branch's day, not the workspace's.
ALTER TABLE pilot.policies ADD COLUMN owner_held boolean NOT NULL DEFAULT true;
ALTER TABLE pilot.policies ALTER COLUMN owner_held DROP DEFAULT;

COMMENT ON TABLE pilot.policies IS 'Owner policies of the autopilot: per catalogue action (and branch) the mode, limits and quiet hours; no row = off; a branch row is bounded by the workspace row';
COMMENT ON COLUMN pilot.policies.branch_id IS 'stock.branches (soft); NULL = the whole workspace; a branch row is bounded by the workspace row (the lower mode, both limits, both quiet hours)';
COMMENT ON COLUMN pilot.policies.daily_count IS 'per calendar day in the workspace zone: over the whole workspace for the workspace row, over that branch for a branch row';
COMMENT ON COLUMN pilot.policies.daily_amount_minor IS 'per calendar day in the workspace zone, in currency minor units: over the whole workspace for the workspace row, over that branch for a branch row';
COMMENT ON COLUMN pilot.policies.owner_held IS 'last written by an owner or admin (unscoped): a branch-scoped caller may only make it stricter and may not remove it';
