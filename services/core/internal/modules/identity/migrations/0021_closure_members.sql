-- identity 0021: the members of a closing workspace (E7 review, 2026-12-23; security.md §6.7). Forward-only.
-- The purge (close.go purgeWorkspace) deletes the workspace's rows on the owner connection and, in a later
-- transaction, the people who were members of nothing else. A purge that stops between the two (the worker died)
-- cannot re-read identity.memberships on the retry: the rows are gone. So the members are recorded on the closure row
-- when access closes, used on the retry, and cleared once the purge is done (the row keeps no personal data afterwards).
ALTER TABLE identity.workspace_closures
  ADD COLUMN members jsonb NOT NULL DEFAULT '[]'::jsonb;
COMMENT ON COLUMN identity.workspace_closures.members IS 'The members when access closed ({user_id, email, name, owner}); used by a resumed purge, [] once done';
