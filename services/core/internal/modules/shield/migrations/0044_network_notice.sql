-- shield 0044 (public beta, track D1; D-1686): an order reaches the network only when its shopper was shown the
-- fraud-check notice (kb/legal/drafts/shopper-page-footer.md §3) in the version recorded as current (setting
-- network_notice_version, global only). The notice version an order was taken under is kept with its provenance
-- (checkout's consent record for an order taken on a checkout page; for an order from the merchant's WooCommerce shop,
-- the version its notice snippet recorded on that order, source.marketplace.notice_version, read only while
-- network_share_woocommerce is on; only a version the pages have shown, else ''), so the backfill applies the same
-- rule later. Rows written before this migration have none and lose their network flag, so a later outcome of such an
-- order is never shared either (rows they contributed before stay until the alpha's network is emptied at graduation,
-- shield.PurgeAlpha).
-- Numbered after 0043 (shield's sequence has gaps on purpose; forward-only).
SET LOCAL app.bypass_rls = 'on'; -- every tenant's rows (RLS is forced, also for the table owner)

ALTER TABLE shield.order_origins
  ADD COLUMN notice_version text NOT NULL DEFAULT ''
    CHECK (notice_version ~ '^([0-9a-z][0-9a-z.-]{0,31})?$');
COMMENT ON COLUMN shield.order_origins.notice_version IS
  'Shopper fraud-check notice version the order was taken under (D-1686); empty = none: never shared';

UPDATE shield.order_origins SET network = false WHERE network AND notice_version = '';
