-- owletly stock: catalog, pricing, double-entry inventory, reservations, purchasing.
-- Owned by the stock team. Forward-only (0001_schema.sql created the schema).
--
-- Conventions (kb/architecture/data-model.md §3):
--   * every table: tenant_id right after the key, RLS enrolled (platform.enable_tenant_rls);
--   * intra-schema foreign keys are COMPOSITE (tenant_id, x_id) -> (tenant_id, id): FK checks bypass RLS,
--     so a single-column FK would let a tenant reference another tenant's row by guessing its UUID;
--   * money = bigint minor units + currency; quantities numeric(18,4);
--   * quants are maintained ONLY by applying moves (see service_inventory.go); reserved_qty only by reservations.

CREATE EXTENSION IF NOT EXISTS btree_gist; -- EXCLUDE constraint on price events (uuid/text/int equality + range overlap)

-- ---------------------------------------------------------------------------
-- Human-readable numbers (PO-2026-0001), allocated with SELECT ... FOR UPDATE.
-- ---------------------------------------------------------------------------
CREATE TABLE stock.sequences (
  tenant_id  uuid   NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  series     text   NOT NULL,
  next_value bigint NOT NULL DEFAULT 1 CHECK (next_value >= 1),
  PRIMARY KEY (tenant_id, series)
);
SELECT platform.enable_tenant_rls('stock.sequences');

-- ---------------------------------------------------------------------------
-- Catalog
-- ---------------------------------------------------------------------------
CREATE TABLE stock.categories (
  id          uuid PRIMARY KEY,
  tenant_id   uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  parent_id   uuid,
  code        text NOT NULL CHECK (code ~ '^[a-z0-9][a-z0-9_-]{0,62}$'),
  name        text NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
  name_bn     text NOT NULL DEFAULT '' CHECK (length(name_bn) <= 120),
  created_at  timestamptz NOT NULL,
  updated_at  timestamptz NOT NULL,
  archived_at timestamptz,
  CONSTRAINT categories_tenant_id_uq UNIQUE (tenant_id, id),
  CONSTRAINT categories_parent_fk FOREIGN KEY (tenant_id, parent_id) REFERENCES stock.categories (tenant_id, id),
  CONSTRAINT categories_not_self_ck CHECK (parent_id IS NULL OR parent_id <> id)
);
CREATE UNIQUE INDEX categories_tenant_code_uq ON stock.categories (tenant_id, code);
SELECT platform.enable_tenant_rls('stock.categories');

CREATE TABLE stock.products (
  id                     uuid PRIMARY KEY,
  tenant_id              uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  sku                    text NOT NULL CHECK (sku ~ '^[A-Z0-9][A-Z0-9._/-]{0,63}$'),
  name                   text NOT NULL CHECK (length(name) BETWEEN 1 AND 200),
  name_bn                text NOT NULL DEFAULT '' CHECK (length(name_bn) <= 200),
  description            text NOT NULL DEFAULT '' CHECK (length(description) <= 5000),
  category_id            uuid,
  parent_id              uuid, -- variant of (template); variants carry their own stock
  attributes             jsonb NOT NULL DEFAULT '{}'::jsonb, -- {"size":"M","color":"Black"}
  type                   text NOT NULL DEFAULT 'stockable' CHECK (type IN ('stockable', 'consumable', 'service')),
  uom                    text NOT NULL DEFAULT 'pcs' CHECK (length(uom) BETWEEN 1 AND 16),
  list_price_minor       bigint NOT NULL CHECK (list_price_minor >= 0),
  cost_minor             bigint NOT NULL DEFAULT 0 CHECK (cost_minor >= 0), -- moving average, maintained by receipts
  currency               char(3) NOT NULL DEFAULT 'BDT',
  tax_rate_bp            int NOT NULL DEFAULT 0 CHECK (tax_rate_bp BETWEEN 0 AND 10000),
  barcode                text CHECK (barcode IS NULL OR barcode ~ '^[0-9A-Za-z-]{4,64}$'),
  tracking               text NOT NULL DEFAULT 'none' CHECK (tracking IN ('none', 'lot', 'serial')),
  images                 jsonb NOT NULL DEFAULT '[]'::jsonb,
  codes                  text[] NOT NULL DEFAULT '{}', -- short live/chat codes ("A12"), upper-case; unique via stock.product_codes
  is_seasonal            boolean NOT NULL DEFAULT false,
  active_months          smallint[] NOT NULL DEFAULT '{}', -- set of months 1..12 (Nov–Feb = {11,12,1,2}); tenant time zone
  off_season_price_minor bigint CHECK (off_season_price_minor >= 0),
  off_season_behavior    text NOT NULL DEFAULT 'off_season_price'
                         CHECK (off_season_behavior IN ('hide', 'off_season_price', 'pre_order')),
  version                int NOT NULL DEFAULT 1,
  created_at             timestamptz NOT NULL,
  updated_at             timestamptz NOT NULL,
  archived_at            timestamptz,
  CONSTRAINT products_tenant_id_uq UNIQUE (tenant_id, id),
  CONSTRAINT products_tenant_sku_uq UNIQUE (tenant_id, sku),
  CONSTRAINT products_category_fk FOREIGN KEY (tenant_id, category_id) REFERENCES stock.categories (tenant_id, id),
  CONSTRAINT products_parent_fk FOREIGN KEY (tenant_id, parent_id) REFERENCES stock.products (tenant_id, id),
  CONSTRAINT products_not_self_ck CHECK (parent_id IS NULL OR parent_id <> id),
  CONSTRAINT products_months_ck CHECK (active_months <@ '{1,2,3,4,5,6,7,8,9,10,11,12}'::smallint[]),
  CONSTRAINT products_season_ck CHECK (NOT is_seasonal OR cardinality(active_months) > 0)
);
CREATE UNIQUE INDEX products_tenant_barcode_uq ON stock.products (tenant_id, barcode) WHERE barcode IS NOT NULL;
CREATE INDEX products_tenant_parent_idx ON stock.products (tenant_id, parent_id);
CREATE INDEX products_tenant_category_idx ON stock.products (tenant_id, category_id);
CREATE INDEX products_tenant_name_idx ON stock.products (tenant_id, name, id);
-- trigram search (GiST via btree_gist so the index leads with tenant_id, data-model C4)
CREATE INDEX products_name_trgm_idx ON stock.products USING gist (tenant_id, name gist_trgm_ops);
CREATE INDEX products_name_bn_trgm_idx ON stock.products USING gist (tenant_id, name_bn gist_trgm_ops);
SELECT platform.enable_tenant_rls('stock.products');
COMMENT ON COLUMN stock.products.cost_minor IS 'moving-average unit cost (minor units), updated on receipts';
COMMENT ON COLUMN stock.products.active_months IS 'months 1..12 when in season, evaluated in the pricing_timezone setting';

-- Live/chat codes must be unique per tenant across products; codes of archived products are freed.
CREATE TABLE stock.product_codes (
  tenant_id  uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  code       text NOT NULL,
  product_id uuid NOT NULL,
  PRIMARY KEY (tenant_id, code),
  CONSTRAINT product_codes_product_fk FOREIGN KEY (tenant_id, product_id) REFERENCES stock.products (tenant_id, id)
);
CREATE INDEX product_codes_product_idx ON stock.product_codes (tenant_id, product_id);
SELECT platform.enable_tenant_rls('stock.product_codes');

CREATE FUNCTION stock.sync_product_codes() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
  DELETE FROM stock.product_codes WHERE tenant_id = NEW.tenant_id AND product_id = NEW.id;
  IF NEW.archived_at IS NULL THEN
    INSERT INTO stock.product_codes (tenant_id, code, product_id)
    SELECT NEW.tenant_id, c, NEW.id FROM unnest(NEW.codes) AS c;
  END IF;
  RETURN NULL;
END
$$;
CREATE TRIGGER products_codes_sync AFTER INSERT OR UPDATE OF codes, archived_at ON stock.products
  FOR EACH ROW EXECUTE FUNCTION stock.sync_product_codes();

-- Embeddings for hybrid search (ADR-0004, D-038). Vectors of different models are never compared.
CREATE TABLE stock.product_embeddings (
  product_id      uuid PRIMARY KEY,
  tenant_id       uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  embedding       vector(384) NOT NULL,
  embedding_model text NOT NULL,
  content_hash    text NOT NULL,
  updated_at      timestamptz NOT NULL,
  CONSTRAINT product_embeddings_product_fk FOREIGN KEY (tenant_id, product_id) REFERENCES stock.products (tenant_id, id)
);
CREATE INDEX product_embeddings_tenant_model_idx ON stock.product_embeddings (tenant_id, embedding_model);
SELECT platform.enable_tenant_rls('stock.product_embeddings');
-- HNSW (vector_cosine_ops) is added above ~10k rows per tenant via a Platform-approved step (D-038, D-066).

-- ---------------------------------------------------------------------------
-- Price events (festival / flash / season overlays). period is [start, end).
-- ---------------------------------------------------------------------------
CREATE TABLE stock.price_events (
  id              uuid PRIMARY KEY,
  tenant_id       uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  code            text NOT NULL CHECK (code ~ '^[a-z0-9][a-z0-9_-]{0,62}$'), -- Quote.Rule = "event:<code>"
  name            text NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
  name_bn         text NOT NULL DEFAULT '' CHECK (length(name_bn) <= 120),
  kind            text NOT NULL CHECK (kind IN ('festival', 'flash', 'season')),
  period          tstzrange NOT NULL CHECK (NOT isempty(period) AND NOT lower_inf(period) AND NOT upper_inf(period)),
  price_minor     bigint CHECK (price_minor >= 0),
  percent_off_bps int CHECK (percent_off_bps BETWEEN 1 AND 10000),
  currency        char(3) NOT NULL DEFAULT 'BDT',
  scope           text NOT NULL CHECK (scope IN ('product', 'category', 'all')),
  product_id      uuid,
  category_id     uuid,
  scope_key       uuid GENERATED ALWAYS AS (coalesce(product_id, category_id, '00000000-0000-0000-0000-000000000000'::uuid)) STORED,
  priority        int NOT NULL DEFAULT 0 CHECK (priority BETWEEN -1000 AND 1000),
  version         int NOT NULL DEFAULT 1,
  created_at      timestamptz NOT NULL,
  updated_at      timestamptz NOT NULL,
  archived_at     timestamptz,
  CONSTRAINT price_events_value_ck CHECK ((price_minor IS NULL) <> (percent_off_bps IS NULL)),
  CONSTRAINT price_events_scope_ck CHECK (
    (scope = 'product'  AND product_id IS NOT NULL AND category_id IS NULL) OR
    (scope = 'category' AND category_id IS NOT NULL AND product_id IS NULL) OR
    (scope = 'all'      AND product_id IS NULL AND category_id IS NULL)),
  CONSTRAINT price_events_product_fk FOREIGN KEY (tenant_id, product_id) REFERENCES stock.products (tenant_id, id),
  CONSTRAINT price_events_category_fk FOREIGN KEY (tenant_id, category_id) REFERENCES stock.categories (tenant_id, id),
  -- no two live events for the same scope target at the same priority may overlap in time
  CONSTRAINT price_events_no_overlap EXCLUDE USING gist (
    tenant_id WITH =, scope WITH =, scope_key WITH =, priority WITH =, period WITH &&) WHERE (archived_at IS NULL)
);
CREATE UNIQUE INDEX price_events_tenant_code_uq ON stock.price_events (tenant_id, code) WHERE archived_at IS NULL;
CREATE INDEX price_events_tenant_period_idx ON stock.price_events USING gist (tenant_id, period) WHERE archived_at IS NULL;
SELECT platform.enable_tenant_rls('stock.price_events');

-- ---------------------------------------------------------------------------
-- Warehouses and locations (Odoo-style double entry: every move goes from one location to another).
-- Only internal and transit locations hold quants; customer/supplier/loss/virtual are ledger endpoints.
-- ---------------------------------------------------------------------------
CREATE TABLE stock.warehouses (
  id          uuid PRIMARY KEY,
  tenant_id   uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  code        text NOT NULL CHECK (code ~ '^[A-Z0-9][A-Z0-9_-]{0,31}$'),
  name        text NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
  address     jsonb NOT NULL DEFAULT '{}'::jsonb, -- contracts.Address
  is_default  boolean NOT NULL DEFAULT false,
  created_at  timestamptz NOT NULL,
  updated_at  timestamptz NOT NULL,
  archived_at timestamptz,
  CONSTRAINT warehouses_tenant_id_uq UNIQUE (tenant_id, id),
  CONSTRAINT warehouses_tenant_code_uq UNIQUE (tenant_id, code)
);
CREATE UNIQUE INDEX warehouses_one_default_uq ON stock.warehouses (tenant_id) WHERE is_default;
SELECT platform.enable_tenant_rls('stock.warehouses');

CREATE TABLE stock.locations (
  id           uuid PRIMARY KEY,
  tenant_id    uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  warehouse_id uuid,
  code         text NOT NULL CHECK (code ~ '^[A-Z0-9][A-Z0-9_/-]{0,63}$'),
  name         text NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
  kind         text NOT NULL CHECK (kind IN ('internal', 'customer', 'supplier', 'transit', 'loss', 'virtual')),
  is_primary   boolean NOT NULL DEFAULT false, -- the warehouse's default receiving/stock location
  created_at   timestamptz NOT NULL,
  updated_at   timestamptz NOT NULL,
  archived_at  timestamptz,
  CONSTRAINT locations_tenant_id_uq UNIQUE (tenant_id, id),
  CONSTRAINT locations_tenant_code_uq UNIQUE (tenant_id, code),
  CONSTRAINT locations_warehouse_fk FOREIGN KEY (tenant_id, warehouse_id) REFERENCES stock.warehouses (tenant_id, id),
  CONSTRAINT locations_internal_ck CHECK (kind <> 'internal' OR warehouse_id IS NOT NULL),
  CONSTRAINT locations_primary_ck CHECK (NOT is_primary OR kind = 'internal')
);
CREATE UNIQUE INDEX locations_primary_uq ON stock.locations (tenant_id, warehouse_id) WHERE is_primary;
SELECT platform.enable_tenant_rls('stock.locations');

CREATE TABLE stock.lots (
  id         uuid PRIMARY KEY,
  tenant_id  uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  product_id uuid NOT NULL,
  code       text NOT NULL CHECK (code ~ '^[A-Za-z0-9][A-Za-z0-9._/-]{0,63}$'),
  kind       text NOT NULL CHECK (kind IN ('lot', 'serial')),
  expires_on date,
  created_at timestamptz NOT NULL,
  CONSTRAINT lots_tenant_id_uq UNIQUE (tenant_id, id),
  CONSTRAINT lots_product_code_uq UNIQUE (tenant_id, product_id, code),
  CONSTRAINT lots_product_fk FOREIGN KEY (tenant_id, product_id) REFERENCES stock.products (tenant_id, id)
);
SELECT platform.enable_tenant_rls('stock.lots');

-- ---------------------------------------------------------------------------
-- Operations (a group of moves done together: receipt, outgoing, return, adjustment, transfer, write_off)
-- and moves (one product line from_location -> to_location).
-- ---------------------------------------------------------------------------
CREATE TABLE stock.operations (
  id                uuid PRIMARY KEY,
  tenant_id         uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  kind              text NOT NULL CHECK (kind IN ('receipt', 'outgoing', 'return', 'adjustment', 'transfer', 'write_off')),
  state             text NOT NULL CHECK (state IN ('draft', 'done', 'cancelled')),
  ref               text NOT NULL DEFAULT '' CHECK (length(ref) <= 200),
  idem_key          text CHECK (idem_key IS NULL OR length(idem_key) BETWEEN 1 AND 200),
  warehouse_id      uuid,
  reservation_id    uuid,
  purchase_order_id uuid,
  note              text NOT NULL DEFAULT '' CHECK (length(note) <= 2000),
  created_by        text NOT NULL DEFAULT '',
  created_at        timestamptz NOT NULL,
  updated_at        timestamptz NOT NULL,
  done_at           timestamptz,
  cancelled_at      timestamptz,
  CONSTRAINT operations_tenant_id_uq UNIQUE (tenant_id, id),
  CONSTRAINT operations_warehouse_fk FOREIGN KEY (tenant_id, warehouse_id) REFERENCES stock.warehouses (tenant_id, id),
  CONSTRAINT operations_done_ck CHECK (state <> 'done' OR done_at IS NOT NULL)
);
CREATE UNIQUE INDEX operations_tenant_idem_uq ON stock.operations (tenant_id, idem_key) WHERE idem_key IS NOT NULL;
CREATE INDEX operations_tenant_ref_idx ON stock.operations (tenant_id, ref);
CREATE INDEX operations_tenant_created_idx ON stock.operations (tenant_id, created_at DESC, id DESC);
SELECT platform.enable_tenant_rls('stock.operations');

CREATE TABLE stock.moves (
  id               uuid PRIMARY KEY,
  tenant_id        uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  operation_id     uuid NOT NULL,
  product_id       uuid NOT NULL,
  qty              numeric(18,4) NOT NULL CHECK (qty > 0),
  from_location_id uuid NOT NULL,
  to_location_id   uuid NOT NULL,
  state            text NOT NULL CHECK (state IN ('draft', 'reserved', 'done', 'cancelled')),
  kind             text NOT NULL CHECK (kind IN ('receipt', 'outgoing', 'return', 'adjustment', 'transfer', 'write_off')),
  ref              text NOT NULL DEFAULT '' CHECK (length(ref) <= 200),
  lot_id           uuid,
  unit_cost_minor  bigint NOT NULL DEFAULT 0 CHECK (unit_cost_minor >= 0),
  currency         char(3) NOT NULL DEFAULT 'BDT',
  done_at          timestamptz,
  created_at       timestamptz NOT NULL,
  updated_at       timestamptz NOT NULL,
  CONSTRAINT moves_operation_fk FOREIGN KEY (tenant_id, operation_id) REFERENCES stock.operations (tenant_id, id),
  CONSTRAINT moves_product_fk FOREIGN KEY (tenant_id, product_id) REFERENCES stock.products (tenant_id, id),
  CONSTRAINT moves_from_fk FOREIGN KEY (tenant_id, from_location_id) REFERENCES stock.locations (tenant_id, id),
  CONSTRAINT moves_to_fk FOREIGN KEY (tenant_id, to_location_id) REFERENCES stock.locations (tenant_id, id),
  CONSTRAINT moves_lot_fk FOREIGN KEY (tenant_id, lot_id) REFERENCES stock.lots (tenant_id, id),
  CONSTRAINT moves_locations_ck CHECK (from_location_id <> to_location_id),
  CONSTRAINT moves_done_ck CHECK (state <> 'done' OR done_at IS NOT NULL)
);
CREATE INDEX moves_tenant_operation_idx ON stock.moves (tenant_id, operation_id);
CREATE INDEX moves_tenant_product_idx ON stock.moves (tenant_id, product_id, done_at);
CREATE INDEX moves_tenant_created_idx ON stock.moves (tenant_id, created_at DESC, id DESC);
CREATE INDEX moves_tenant_ref_idx ON stock.moves (tenant_id, ref);
SELECT platform.enable_tenant_rls('stock.moves');

-- On-hand per product × location × lot. Written ONLY by the move-apply path (qty) and reservations (reserved_qty).
-- allow_negative records that the row was written while negative stock was allowed (setting allow_negative_stock
-- or a consumable product), so "qty >= 0 unless allow_negative_stock" is a real database invariant.
CREATE TABLE stock.quants (
  id             uuid PRIMARY KEY,
  tenant_id      uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  product_id     uuid NOT NULL,
  location_id    uuid NOT NULL,
  lot_id         uuid,
  qty            numeric(18,4) NOT NULL DEFAULT 0,
  reserved_qty   numeric(18,4) NOT NULL DEFAULT 0,
  allow_negative boolean NOT NULL DEFAULT false,
  updated_at     timestamptz NOT NULL,
  CONSTRAINT quants_key_uq UNIQUE NULLS NOT DISTINCT (tenant_id, product_id, location_id, lot_id),
  CONSTRAINT quants_tenant_id_uq UNIQUE (tenant_id, id),
  CONSTRAINT quants_product_fk FOREIGN KEY (tenant_id, product_id) REFERENCES stock.products (tenant_id, id),
  CONSTRAINT quants_location_fk FOREIGN KEY (tenant_id, location_id) REFERENCES stock.locations (tenant_id, id),
  CONSTRAINT quants_lot_fk FOREIGN KEY (tenant_id, lot_id) REFERENCES stock.lots (tenant_id, id),
  CONSTRAINT quants_qty_ck CHECK (qty >= 0 OR allow_negative),
  CONSTRAINT quants_reserved_ck CHECK (reserved_qty >= 0)
);
CREATE INDEX quants_tenant_location_idx ON stock.quants (tenant_id, location_id, product_id);
SELECT platform.enable_tenant_rls('stock.quants');

-- ---------------------------------------------------------------------------
-- Reservations (contracts.Inventory). ref is the idempotency key ("order:<id>", "live:<session>:<comment>").
-- ---------------------------------------------------------------------------
CREATE TABLE stock.reservations (
  id                     uuid PRIMARY KEY,
  tenant_id              uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  ref                    text NOT NULL CHECK (length(ref) BETWEEN 1 AND 200),
  state                  text NOT NULL CHECK (state IN ('active', 'committed', 'released', 'expired')),
  expires_at             timestamptz,
  release_reason         text NOT NULL DEFAULT '',
  committed_operation_id uuid,
  returned_operation_id  uuid,
  created_at             timestamptz NOT NULL,
  updated_at             timestamptz NOT NULL,
  committed_at           timestamptz,
  released_at            timestamptz,
  CONSTRAINT reservations_tenant_id_uq UNIQUE (tenant_id, id),
  CONSTRAINT reservations_tenant_ref_uq UNIQUE (tenant_id, ref)
);
CREATE INDEX reservations_tenant_expiry_idx ON stock.reservations (tenant_id, expires_at)
  WHERE state = 'active' AND expires_at IS NOT NULL;
CREATE INDEX reservations_tenant_created_idx ON stock.reservations (tenant_id, created_at DESC, id DESC);
SELECT platform.enable_tenant_rls('stock.reservations');

-- One row per allocation (a requested line may split across lots/bins of one warehouse).
-- quant_id/location_id are NULL for untracked (service/consumable) lines, which hold nothing.
CREATE TABLE stock.reservation_lines (
  id             uuid PRIMARY KEY,
  tenant_id      uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  reservation_id uuid NOT NULL,
  line_no        int  NOT NULL,
  product_id     uuid NOT NULL,
  warehouse_id   uuid NOT NULL,
  location_id    uuid,
  lot_id         uuid,
  quant_id       uuid,
  qty            numeric(18,4) NOT NULL CHECK (qty > 0),
  CONSTRAINT reservation_lines_reservation_fk FOREIGN KEY (tenant_id, reservation_id) REFERENCES stock.reservations (tenant_id, id),
  CONSTRAINT reservation_lines_product_fk FOREIGN KEY (tenant_id, product_id) REFERENCES stock.products (tenant_id, id),
  CONSTRAINT reservation_lines_warehouse_fk FOREIGN KEY (tenant_id, warehouse_id) REFERENCES stock.warehouses (tenant_id, id),
  CONSTRAINT reservation_lines_quant_fk FOREIGN KEY (tenant_id, quant_id) REFERENCES stock.quants (tenant_id, id)
);
CREATE INDEX reservation_lines_reservation_idx ON stock.reservation_lines (tenant_id, reservation_id);
SELECT platform.enable_tenant_rls('stock.reservation_lines');

-- ---------------------------------------------------------------------------
-- Replenishment: reorder rules, low-stock flags, purchase orders.
-- ---------------------------------------------------------------------------
CREATE TABLE stock.reorder_rules (
  id                uuid PRIMARY KEY,
  tenant_id         uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  product_id        uuid NOT NULL,
  warehouse_id      uuid NOT NULL,
  min_qty           numeric(18,4) NOT NULL CHECK (min_qty >= 0),
  max_qty           numeric(18,4) NOT NULL,
  multiple_qty      numeric(18,4) NOT NULL DEFAULT 1 CHECK (multiple_qty > 0),
  vendor_contact_id uuid, -- crm contact (no FK across schemas, D-048)
  vendor_name       text NOT NULL DEFAULT '' CHECK (length(vendor_name) <= 200),
  active            boolean NOT NULL DEFAULT true,
  triggered         boolean NOT NULL DEFAULT false, -- set when it fired; cleared when forecast is back above min
  last_triggered_at timestamptz,
  created_at        timestamptz NOT NULL,
  updated_at        timestamptz NOT NULL,
  CONSTRAINT reorder_rules_tenant_id_uq UNIQUE (tenant_id, id),
  CONSTRAINT reorder_rules_product_wh_uq UNIQUE (tenant_id, product_id, warehouse_id),
  CONSTRAINT reorder_rules_product_fk FOREIGN KEY (tenant_id, product_id) REFERENCES stock.products (tenant_id, id),
  CONSTRAINT reorder_rules_warehouse_fk FOREIGN KEY (tenant_id, warehouse_id) REFERENCES stock.warehouses (tenant_id, id),
  CONSTRAINT reorder_rules_max_ck CHECK (max_qty >= min_qty)
);
SELECT platform.enable_tenant_rls('stock.reorder_rules');

-- Products currently below low_stock_threshold without a reorder rule (dedupes stock.reorder.triggered).
CREATE TABLE stock.low_stock_flags (
  tenant_id    uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  product_id   uuid NOT NULL,
  warehouse_id uuid NOT NULL,
  flagged_at   timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, product_id, warehouse_id),
  CONSTRAINT low_stock_flags_product_fk FOREIGN KEY (tenant_id, product_id) REFERENCES stock.products (tenant_id, id),
  CONSTRAINT low_stock_flags_warehouse_fk FOREIGN KEY (tenant_id, warehouse_id) REFERENCES stock.warehouses (tenant_id, id)
);
SELECT platform.enable_tenant_rls('stock.low_stock_flags');

CREATE TABLE stock.purchase_orders (
  id                uuid PRIMARY KEY,
  tenant_id         uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  number            text NOT NULL,
  state             text NOT NULL CHECK (state IN ('draft', 'sent', 'received', 'cancelled')),
  vendor_contact_id uuid, -- crm contact (no FK, D-048); required to send
  vendor_name       text NOT NULL DEFAULT '' CHECK (length(vendor_name) <= 200),
  warehouse_id      uuid NOT NULL,
  currency          char(3) NOT NULL DEFAULT 'BDT',
  total_minor       bigint NOT NULL DEFAULT 0 CHECK (total_minor >= 0),
  expected_on       date,
  origin            text NOT NULL DEFAULT 'manual' CHECK (origin IN ('manual', 'reorder', 'import', 'seed')),
  note              text NOT NULL DEFAULT '' CHECK (length(note) <= 2000),
  version           int NOT NULL DEFAULT 1,
  created_at        timestamptz NOT NULL,
  updated_at        timestamptz NOT NULL,
  sent_at           timestamptz,
  received_at       timestamptz,
  cancelled_at      timestamptz,
  CONSTRAINT purchase_orders_tenant_id_uq UNIQUE (tenant_id, id),
  CONSTRAINT purchase_orders_tenant_number_uq UNIQUE (tenant_id, number),
  CONSTRAINT purchase_orders_warehouse_fk FOREIGN KEY (tenant_id, warehouse_id) REFERENCES stock.warehouses (tenant_id, id)
);
CREATE INDEX purchase_orders_tenant_created_idx ON stock.purchase_orders (tenant_id, created_at DESC, id DESC);
SELECT platform.enable_tenant_rls('stock.purchase_orders');

CREATE TABLE stock.purchase_order_lines (
  id                uuid PRIMARY KEY,
  tenant_id         uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  purchase_order_id uuid NOT NULL,
  line_no           int NOT NULL,
  product_id        uuid NOT NULL,
  qty               numeric(18,4) NOT NULL CHECK (qty > 0),
  qty_received      numeric(18,4) NOT NULL DEFAULT 0 CHECK (qty_received >= 0),
  unit_cost_minor   bigint NOT NULL CHECK (unit_cost_minor >= 0),
  CONSTRAINT purchase_order_lines_po_fk FOREIGN KEY (tenant_id, purchase_order_id) REFERENCES stock.purchase_orders (tenant_id, id),
  CONSTRAINT purchase_order_lines_product_fk FOREIGN KEY (tenant_id, product_id) REFERENCES stock.products (tenant_id, id),
  CONSTRAINT purchase_order_lines_no_uq UNIQUE (tenant_id, purchase_order_id, line_no)
);
SELECT platform.enable_tenant_rls('stock.purchase_order_lines');

-- Season-start alerts already sent (one stock.season.starting per product and season start).
CREATE TABLE stock.season_alerts (
  tenant_id        uuid NOT NULL REFERENCES platform.tenants(id) ON DELETE CASCADE,
  product_id       uuid NOT NULL,
  season_starts_on date NOT NULL,
  alerted_at       timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, product_id, season_starts_on),
  CONSTRAINT season_alerts_product_fk FOREIGN KEY (tenant_id, product_id) REFERENCES stock.products (tenant_id, id)
);
SELECT platform.enable_tenant_rls('stock.season_alerts');

-- Per-tenant bookkeeping of the self-scheduling tick chain (jobs.go): one row per tenant.
CREATE TABLE stock.tenant_state (
  tenant_id    uuid PRIMARY KEY REFERENCES platform.tenants(id) ON DELETE CASCADE,
  tick_next_at timestamptz,
  last_tick_at timestamptz
);
SELECT platform.enable_tenant_rls('stock.tenant_state');
