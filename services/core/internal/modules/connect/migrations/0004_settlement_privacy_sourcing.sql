-- owletly connect, run 2 (2026-12-04): status-aware payouts with their lines, channel fees per order, clearing
-- settlement, channel-held stock and listing issues, per-channel listing data, privacy requests, AliExpress sourcing
-- orders, webhook registration state, app-credential extras. Forward-only; every new tenant table has FORCED RLS.
-- (0002_* and 0003_* stay reserved for the open platform and Meta connect.)

-- 1. Payouts: upserted by external id; posted to books only when final (paid); a posted payout that changes is
--    reversed and posted again (versioned source ref), one that stops being final is reversed.
ALTER TABLE connect.payouts DROP CONSTRAINT IF EXISTS payouts_posting_status_check;
ALTER TABLE connect.payouts ADD CONSTRAINT payouts_posting_status_check
  CHECK (posting_status IN ('pending','posted','failed','reversed'));
ALTER TABLE connect.payouts
  ADD COLUMN posted_fingerprint   text NOT NULL DEFAULT '',          -- status + amounts of the posted version
  ADD COLUMN posting_version      int NOT NULL DEFAULT 0 CHECK (posting_version >= 0),
  ADD COLUMN reversal_entry_ids   uuid[] NOT NULL DEFAULT '{}',
  ADD COLUMN prebooked_fees_minor bigint NOT NULL DEFAULT 0 CHECK (prebooked_fees_minor >= 0), -- order fees already booked
  ADD COLUMN lines_count          int NOT NULL DEFAULT 0;
UPDATE connect.payouts SET posted_fingerprint = status || ':' || gross_minor || ':' || fees_minor || ':' || shipping_minor || ':' ||
  refunds_minor || ':' || adjustments_minor || ':' || net_minor, posting_version = 1 WHERE posting_status = 'posted';

CREATE TABLE connect.payout_lines (
  id                 uuid PRIMARY KEY,
  tenant_id          uuid NOT NULL REFERENCES platform.tenants(id),
  payout_id          uuid NOT NULL REFERENCES connect.payouts(id) ON DELETE CASCADE,
  connection_id      uuid NOT NULL REFERENCES connect.connections(id),
  line_no            int NOT NULL CHECK (line_no >= 1),
  type               text NOT NULL CHECK (type IN ('sale','refund','fee','shipping','adjustment')),
  external_order_id  text NOT NULL DEFAULT '',
  amount_minor       bigint NOT NULL,          -- signed: positive = owed to the merchant
  description        text NOT NULL DEFAULT '',
  created_at         timestamptz NOT NULL,
  UNIQUE (tenant_id, payout_id, line_no)
);
CREATE INDEX payout_lines_order_idx ON connect.payout_lines (tenant_id, connection_id, external_order_id) WHERE external_order_id <> '';
SELECT platform.enable_tenant_rls('connect.payout_lines');

-- 2. Order links: tax, channel fee (booked per order), how the money was collected and when it settled (clearing),
--    the channel's own shipment (ready to ship on Daraz logistics), the history-policy skip reason.
ALTER TABLE connect.order_links
  ADD COLUMN payment_method     text NOT NULL DEFAULT '',
  ADD COLUMN tax_minor          bigint NOT NULL DEFAULT 0,
  ADD COLUMN fee_minor          bigint NOT NULL DEFAULT 0 CHECK (fee_minor >= 0),
  ADD COLUMN fee_entry_id       uuid,
  ADD COLUMN collected_at       timestamptz,
  ADD COLUMN settled_payout_id  uuid,
  ADD COLUMN settled_at         timestamptz,
  ADD COLUMN settlement         text NOT NULL DEFAULT '' CHECK (settlement IN ('','payout','manual')),
  ADD COLUMN channel_carrier    text NOT NULL DEFAULT '',
  ADD COLUMN channel_tracking   text NOT NULL DEFAULT '',
  ADD COLUMN channel_label_ref  text NOT NULL DEFAULT '',
  ADD COLUMN rts_at             timestamptz,
  ADD COLUMN skip_reason        text NOT NULL DEFAULT '';
CREATE INDEX order_links_clearing_idx ON connect.order_links (tenant_id, connection_id, collected_at)
  WHERE payment_recorded AND settled_at IS NULL;

-- 3. Listing links: stock the channel holds (FBA, Daraz FBD: never pushed) and the channel's review issues.
ALTER TABLE connect.listing_links
  ADD COLUMN channel_held  boolean NOT NULL DEFAULT false,
  ADD COLUMN issues        jsonb NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(issues) = 'array'),
  ADD COLUMN issues_at     timestamptz;

-- 4. Alerts: a listing whose push the channel refuses for good is paused alone (push_failed); only an oversell at
--    import pauses the product everywhere.
ALTER TABLE connect.oversell_alerts DROP CONSTRAINT IF EXISTS oversell_alerts_source_check;
ALTER TABLE connect.oversell_alerts ADD CONSTRAINT oversell_alerts_source_check CHECK (source IN ('import','push','push_failed'));
ALTER TABLE connect.oversell_alerts ADD COLUMN link_id uuid;

-- 5. Connections: webhook registration state (EnsureWebhooks) and how the connection authenticates.
ALTER TABLE connect.connections
  ADD COLUMN webhooks_url     text NOT NULL DEFAULT '',
  ADD COLUMN webhooks_at      timestamptz,
  ADD COLUMN webhooks_error   text NOT NULL DEFAULT '',
  ADD COLUMN credential_kind  text NOT NULL DEFAULT 'oauth' CHECK (credential_kind IN ('oauth','api_key'));

-- 6. App credentials: platform extras (public ones in extra, secret ones sealed in sealed_extra).
ALTER TABLE connect.app_credentials
  ADD COLUMN extra         jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(extra) = 'object'),
  ADD COLUMN sealed_extra  text NOT NULL DEFAULT '';

-- 7. Per-channel listing data the owner (or the AI listing writer) sets for a product on a connection: the channel's
--    category, product attributes and per-variant SKU attributes (Daraz needs them to create a product).
CREATE TABLE connect.channel_listings (
  id                  uuid PRIMARY KEY,
  tenant_id           uuid NOT NULL REFERENCES platform.tenants(id),
  connection_id       uuid NOT NULL REFERENCES connect.connections(id),
  product_id          uuid NOT NULL,          -- the template or standalone product (no FK, D-048)
  category            text NOT NULL DEFAULT '' CHECK (length(category) <= 250),
  attributes          jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(attributes) = 'object'),
  variant_attributes  jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(variant_attributes) = 'object'),
  updated_by          text NOT NULL DEFAULT '',
  created_at          timestamptz NOT NULL,
  updated_at          timestamptz NOT NULL,
  UNIQUE (tenant_id, connection_id, product_id)
);
SELECT platform.enable_tenant_rls('connect.channel_listings');

-- 8. Privacy requests (Shopify compliance webhooks, disconnect erasure): ids only, never contact details.
CREATE TABLE connect.privacy_requests (
  id                   uuid PRIMARY KEY,
  tenant_id            uuid NOT NULL REFERENCES platform.tenants(id),
  connection_id        uuid NOT NULL REFERENCES connect.connections(id),
  kind                 text NOT NULL CHECK (kind IN ('customer_redact','shop_redact','customer_data_request','disconnect_erasure')),
  inbox_id             uuid,
  platform_request_id  text NOT NULL DEFAULT '' CHECK (length(platform_request_id) <= 200),
  customer_ref         text NOT NULL DEFAULT '' CHECK (length(customer_ref) <= 200), -- the platform's customer id
  external_order_ids   text[] NOT NULL DEFAULT '{}',
  status               text NOT NULL CHECK (status IN ('received','export_ready','completed','failed')),
  orders_found         int NOT NULL DEFAULT 0,
  orders_redacted      int NOT NULL DEFAULT 0,
  contacts_erased      int NOT NULL DEFAULT 0,
  contacts_kept        int NOT NULL DEFAULT 0,
  error                text NOT NULL DEFAULT '',
  due_at               timestamptz NOT NULL,       -- the platform's deadline (30 days)
  exported_at          timestamptz,
  exported_by          text NOT NULL DEFAULT '',
  completed_at         timestamptz,
  created_at           timestamptz NOT NULL,
  updated_at           timestamptz NOT NULL
);
CREATE INDEX privacy_requests_tenant_idx ON connect.privacy_requests (tenant_id, created_at DESC);
CREATE UNIQUE INDEX privacy_requests_inbox_uidx ON connect.privacy_requests (tenant_id, inbox_id) WHERE inbox_id IS NOT NULL;
SELECT platform.enable_tenant_rls('connect.privacy_requests');

-- 9. Sourcing (AliExpress dropshipping) orders: one supplier order per offer of an owletly order. The owner confirms
--    before anything is placed; payment stays in the owner's own AliExpress account (D-587: owletly moves no money).
CREATE TABLE connect.sourcing_orders (
  id                    uuid PRIMARY KEY,
  tenant_id             uuid NOT NULL REFERENCES platform.tenants(id),
  connection_id         uuid NOT NULL REFERENCES connect.connections(id),
  order_id              uuid NOT NULL,                 -- the owletly sales order it fulfils (no FK, D-048)
  order_number          text NOT NULL DEFAULT '',
  product_id            uuid,
  offer_id              text NOT NULL CHECK (length(offer_id) BETWEEN 1 AND 100),
  variant_id            text NOT NULL DEFAULT '',
  quantity              int NOT NULL CHECK (quantity BETWEEN 1 AND 1000),
  status                text NOT NULL CHECK (status IN ('draft','confirmed','placed','paid','shipped','delivered','cancelled','failed')),
  external_order_id     text NOT NULL DEFAULT '',
  supplier_total_minor  bigint,
  supplier_currency     char(3),
  carrier               text NOT NULL DEFAULT '',
  tracking_number       text NOT NULL DEFAULT '',
  tracking_attached     boolean NOT NULL DEFAULT false,
  error                 text NOT NULL DEFAULT '',
  checks                int NOT NULL DEFAULT 0,
  created_by            text NOT NULL DEFAULT '',
  confirmed_by          text NOT NULL DEFAULT '',
  confirmed_at          timestamptz,
  placed_at             timestamptz,
  shipped_at            timestamptz,
  created_at            timestamptz NOT NULL,
  updated_at            timestamptz NOT NULL,
  version               int NOT NULL DEFAULT 1
);
CREATE UNIQUE INDEX sourcing_orders_active_uidx ON connect.sourcing_orders (tenant_id, order_id, offer_id, variant_id)
  WHERE status NOT IN ('cancelled','failed');
CREATE INDEX sourcing_orders_order_idx ON connect.sourcing_orders (tenant_id, order_id);
SELECT platform.enable_tenant_rls('connect.sourcing_orders');
