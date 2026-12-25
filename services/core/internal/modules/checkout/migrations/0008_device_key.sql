-- owletly checkout (public beta, track D6): the device pseudonym. Owletly's own checkout page keeps one random code per
-- browser and sends it with the order; checkout keeps only DeviceHMAC of it (contracts.DeviceHMAC: HMAC-SHA256 with the
-- PII pepper and its own purpose label, never the code), on the order's consent record and only when the page showed a
-- notice version that names the device code (kb/legal/drafts/shopper-page-footer.md §3, version 2026-12-25). shield
-- reads it through contracts.ShopperNotices.DeviceKey for its DEVICE_REUSE signal (fraud-scoring §3.8). The daily job
-- checkout.forget_device_keys blanks it 30 days after the consent (contracts.DeviceKeyRetention; security.md §6.3).
-- Conventions: kb/architecture/data-model.md §3. Forward-only; the table keeps its forced RLS (0006).
ALTER TABLE checkout.consents
  ADD COLUMN device_hmac text NOT NULL DEFAULT ''
    CHECK (device_hmac ~ '^([0-9a-f]{64})?$');
COMMENT ON COLUMN checkout.consents.device_hmac IS
  'Device pseudonym (contracts.DeviceHMAC) sent by a page whose notice names the device code; empty = none or forgotten after 30 days';
CREATE INDEX consents_device_age_idx ON checkout.consents (created_at) WHERE device_hmac <> '';
