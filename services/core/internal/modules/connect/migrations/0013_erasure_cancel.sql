-- owletly connect, 2026-12-05 minor fixes. Forward-only, additive.
--
-- A disconnect erasure that has not run yet is CANCELLED when the owner connects the same account again (revive.go):
-- the channel shares those buyers again, so erasing the contacts that came only from it a few seconds after the
-- reconnect would delete data the owner needs (and the next pull would bring them back without their history).
-- Once an erasure has run it is never undone. A cancelled request keeps its row (ids only) with the reason in error.
ALTER TABLE connect.privacy_requests DROP CONSTRAINT privacy_requests_status_check;
ALTER TABLE connect.privacy_requests
  ADD CONSTRAINT privacy_requests_status_check CHECK (status IN ('received','export_ready','completed','failed','cancelled'));
ALTER TABLE connect.privacy_requests ADD COLUMN cancelled_at timestamptz;
