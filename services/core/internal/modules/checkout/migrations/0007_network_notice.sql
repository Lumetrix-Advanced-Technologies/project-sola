-- owletly checkout (public beta, track D1; D-1686): the shopper fraud-check notice. Every shopper page shows the EN and
-- BN text of the legal footer draft §3 ("How your information is used", kb/legal/drafts/shopper-page-footer.md); the
-- checkout page sends the version it showed with the order, and it is stored on the order's consent record. shield
-- shares an order with the Owletly network only when it was taken under the notice version recorded as current (shield
-- setting network_notice_version, read through contracts.ShopperNotices). A checkout consent is now written for every
-- submitted order whose page showed the notice, with or without published policies ([] then).
-- Conventions: kb/architecture/data-model.md §3. Forward-only; the table keeps its forced RLS (0006).
ALTER TABLE checkout.consents
  ADD COLUMN network_notice_version text NOT NULL DEFAULT ''
    CHECK (network_notice_version ~ '^([0-9a-z][0-9a-z.-]{0,31})?$');
COMMENT ON COLUMN checkout.consents.network_notice_version IS
  'Version of the shopper fraud-check notice the page showed (contracts.ShopperNoticeVersion); empty = not shown (before 2026-12-25, or a page without it)';
CREATE INDEX consents_notice_idx ON checkout.consents (tenant_id, order_id) WHERE network_notice_version <> '';
