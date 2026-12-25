-- notify 0072 (2026-12-25, public beta phase 4 follow-ups, BUG-1416): capability links are kept apart from the stored
-- copy. A template's Links keys (the autopilot's approve and stop links, identity's email-verification and
-- password-reset links) carry a signed, single-use or expiring link; a queued message is sent later from its row, so the
-- link cannot simply be masked like a Secret. The stored body (what the delivery log, GET /v1/notify/messages, shows to
-- owners and admins) now holds a placeholder URL on a reserved name, and the link itself sits in this column only until
-- the message is final (sent, failed, suppressed, skipped): the delivery job puts it into the copy that leaves and the
-- final update writes NULL. The column is never listed by the API nor exported. The table keeps its forced RLS
-- (0001: platform.enable_tenant_rls), so a workspace reads only its own rows.
ALTER TABLE notify.messages ADD COLUMN links jsonb;

COMMENT ON COLUMN notify.messages.links IS
  'The template''s Links values (capability links) while the message may still be sent; NULL once it is final. Never listed or exported; the body holds a placeholder.';
