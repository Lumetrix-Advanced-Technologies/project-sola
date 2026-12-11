-- owletly connect, alpha Phase 2 (2026-12-07; founders' answers D-1068..D-1119, alpha-plan §5 P2g-P2n). Forward-only.
-- Every new tenant table has tenant_id and FORCED row-level security (platform.enable_tenant_rls).

-- ---------------------------------------------------------------------------------------------------------------
-- P2g (NEW-10, D-1074, CF-18): the last unit. stock.Reserve already holds stock atomically and conditionally (quants
-- locked FOR UPDATE, all or nothing) in the order imports reach owletly. Orders that reach owletly within the tie
-- window of each other count as simultaneous: the channel's own order time, then a fixed channel order decide. The
-- losing order is cancelled automatically on the merchant's own stores and waits for the owner's approval on Daraz
-- and Amazon (seller cancellations count against their seller metrics).
-- ---------------------------------------------------------------------------------------------------------------
CREATE TABLE connect.last_unit_decisions (
  id                   uuid PRIMARY KEY,
  tenant_id            uuid NOT NULL REFERENCES platform.tenants(id),
  product_id           uuid NOT NULL,                         -- stock product (no FK across schemas)
  winner_order_id      uuid NOT NULL,                         -- sales orders
  loser_order_id       uuid NOT NULL,
  loser_link_id        uuid NOT NULL REFERENCES connect.order_links(id),
  loser_connection_id  uuid NOT NULL REFERENCES connect.connections(id),
  loser_platform       text NOT NULL,
  loser_external_id    text NOT NULL,
  rule                 text NOT NULL CHECK (rule IN ('arrival','channel_time','channel_order')),
  action               text NOT NULL CHECK (action IN ('auto_cancel','owner_approval')),
  status               text NOT NULL CHECK (status IN ('pending_approval','cancelling','cancelled','kept','failed')),
  cancel_on_channel    text NOT NULL DEFAULT '' CHECK (cancel_on_channel IN ('','done','by_hand','failed')),
  error                text NOT NULL DEFAULT '' CHECK (length(error) <= 500),
  decided_by           text NOT NULL DEFAULT '',
  decided_at           timestamptz,
  note                 text NOT NULL DEFAULT '' CHECK (length(note) <= 500),
  created_at           timestamptz NOT NULL,
  updated_at           timestamptz NOT NULL,
  UNIQUE (tenant_id, loser_order_id)
);
CREATE INDEX last_unit_decisions_status_idx ON connect.last_unit_decisions (tenant_id, status, created_at DESC);
SELECT platform.enable_tenant_rls('connect.last_unit_decisions');
COMMENT ON TABLE connect.last_unit_decisions IS 'Two channels sold the last unit: who won, why, and what happened to the losing order (P2g, NEW-10).';

-- The per-product safety buffer: units withheld from slower channels (connection setting withhold_safety_buffer).
CREATE TABLE connect.product_safety_buffers (
  tenant_id   uuid NOT NULL REFERENCES platform.tenants(id),
  product_id  uuid NOT NULL,
  safety_qty  bigint NOT NULL CHECK (safety_qty BETWEEN 0 AND 100000),
  updated_by  text NOT NULL DEFAULT '',
  updated_at  timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, product_id)
);
SELECT platform.enable_tenant_rls('connect.product_safety_buffers');

-- ---------------------------------------------------------------------------------------------------------------
-- P2h (NEW-12, D-1075): gateways' settlement reports (an adapter where the gateway has an API, a CSV otherwise),
-- fees kept on refunds booked as an expense, and a reconciliation queue (human in the loop) with re-run recovery.
-- ---------------------------------------------------------------------------------------------------------------
CREATE TABLE connect.settlement_imports (
  id             uuid PRIMARY KEY,
  tenant_id      uuid NOT NULL REFERENCES platform.tenants(id),
  connection_id  uuid NOT NULL REFERENCES connect.connections(id),
  source         text NOT NULL CHECK (source IN ('api','csv')),
  external_id    text NOT NULL CHECK (length(external_id) BETWEEN 1 AND 200), -- the gateway's settlement / batch id
  currency       char(3) NOT NULL,
  settled_at     timestamptz NOT NULL,
  lines          int NOT NULL DEFAULT 0,
  gross_minor    bigint NOT NULL DEFAULT 0,
  fees_minor     bigint NOT NULL DEFAULT 0,
  refunds_minor  bigint NOT NULL DEFAULT 0,
  net_minor      bigint NOT NULL DEFAULT 0,
  matched        int NOT NULL DEFAULT 0,
  queued         int NOT NULL DEFAULT 0,
  booked_minor   bigint NOT NULL DEFAULT 0,
  status         text NOT NULL CHECK (status IN ('booked','partial','queued')),
  created_by     text NOT NULL DEFAULT '',
  created_at     timestamptz NOT NULL,
  updated_at     timestamptz NOT NULL,
  UNIQUE (tenant_id, connection_id, external_id)
);
SELECT platform.enable_tenant_rls('connect.settlement_imports');

CREATE TABLE connect.reconciliation_items (
  id                 uuid PRIMARY KEY,
  tenant_id          uuid NOT NULL REFERENCES platform.tenants(id),
  connection_id      uuid NOT NULL REFERENCES connect.connections(id),
  import_id          uuid NOT NULL REFERENCES connect.settlement_imports(id),
  external_order_id  text NOT NULL DEFAULT '',
  reason             text NOT NULL CHECK (reason IN ('no_order','amount_mismatch','already_settled','currency_mismatch','refund_unrecorded','not_collected','unknown_line')),
  detail             text NOT NULL DEFAULT '' CHECK (length(detail) <= 500),
  gross_minor        bigint NOT NULL DEFAULT 0,  -- the report's sale amount for the order (signed lines summed)
  fee_minor          bigint NOT NULL DEFAULT 0,  -- fees the report kept for it (positive)
  refund_minor       bigint NOT NULL DEFAULT 0,  -- refunds in the report (positive)
  expected_minor     bigint,                     -- what owletly expected (the order link's collected amount)
  currency           char(3) NOT NULL,
  status             text NOT NULL CHECK (status IN ('open','accepted','ignored','resolved')),
  resolution         text NOT NULL DEFAULT '' CHECK (length(resolution) <= 500),
  decided_by         text NOT NULL DEFAULT '',
  decided_at         timestamptz,
  journal_entry_id   uuid,
  attempts           int NOT NULL DEFAULT 0,
  created_at         timestamptz NOT NULL,
  updated_at         timestamptz NOT NULL
);
CREATE INDEX reconciliation_items_open_idx ON connect.reconciliation_items (tenant_id, status, created_at DESC);
SELECT platform.enable_tenant_rls('connect.reconciliation_items');

-- ---------------------------------------------------------------------------------------------------------------
-- P2i (NEW-16, D-1068, CF-29): a Meta data deletion request disconnects the catalog automatically; the review has a
-- deadline and records the automatic disconnect (ops confirms or asks the owner to reconnect).
-- ---------------------------------------------------------------------------------------------------------------
ALTER TABLE connect.connections
  ADD COLUMN review_due_at          timestamptz,
  ADD COLUMN review_disconnected_at timestamptz,
  -- P2n (NEW-35, D-1117): an account move an operator allowed (the next reconnect may sign in to another account)
  ADD COLUMN account_move_until     timestamptz,
  ADD COLUMN account_move_by        text NOT NULL DEFAULT '' CHECK (length(account_move_by) <= 200),
  ADD COLUMN account_move_reason    text NOT NULL DEFAULT '' CHECK (length(account_move_reason) <= 300),
  ADD COLUMN moved_from_account     text NOT NULL DEFAULT '' CHECK (length(moved_from_account) <= 255);

DROP FUNCTION connect.review_rows(text, int);
CREATE FUNCTION connect.review_rows(p_ref text, p_limit int)
RETURNS TABLE (tenant_id uuid, connection_id uuid, platform text, status text, review_reason text, review_ref text,
               review_at timestamptz, review_due_at timestamptz, review_disconnected_at timestamptz)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET app.bypass_rls = 'on' AS $$
  SELECT c.tenant_id, c.id, c.platform, c.status, c.review_reason, c.review_ref, c.review_at, c.review_due_at,
         c.review_disconnected_at FROM connect.connections c
   WHERE c.review_reason <> '' AND (p_ref = '' OR c.review_ref = p_ref)
   ORDER BY c.review_due_at NULLS LAST, c.review_at DESC, c.id
   LIMIT greatest(1, least(p_limit, 500))
$$;
REVOKE ALL ON FUNCTION connect.review_rows(text, int) FROM PUBLIC;

-- ---------------------------------------------------------------------------------------------------------------
-- P2k (NEW-22, D-1078, CF-17): WooCommerce self-serve connect. A one-time code is placed in the shop (where only its
-- administrators see it) once the keys arrive; the starter types it in owletly before the shop is attached.
-- ---------------------------------------------------------------------------------------------------------------
ALTER TABLE connect.oauth_states
  ADD COLUMN verify_hash     text NOT NULL DEFAULT '' CHECK (verify_hash = '' OR verify_hash ~ '^[0-9a-f]{64}$'),
  ADD COLUMN verify_attempts int NOT NULL DEFAULT 0,
  ADD COLUMN verify_where    text NOT NULL DEFAULT '' CHECK (length(verify_where) <= 300),
  ADD COLUMN verify_ref      text NOT NULL DEFAULT '' CHECK (length(verify_ref) <= 200),
  ADD COLUMN verify_error    text NOT NULL DEFAULT '' CHECK (length(verify_error) <= 200);

-- "Assist me": a merchant asks Owletly's team for help connecting a shop (HITL; ops acts through actions).
CREATE TABLE connect.assist_requests (
  id            uuid PRIMARY KEY,
  tenant_id     uuid NOT NULL REFERENCES platform.tenants(id),
  platform      text NOT NULL,
  shop          text NOT NULL DEFAULT '' CHECK (length(shop) <= 300),
  message       text NOT NULL DEFAULT '' CHECK (length(message) <= 1000),
  requested_by  text NOT NULL,
  status        text NOT NULL CHECK (status IN ('open','in_progress','done','cancelled')),
  ops_note      text NOT NULL DEFAULT '' CHECK (length(ops_note) <= 1000),
  handled_by    text NOT NULL DEFAULT '',
  connection_id uuid REFERENCES connect.connections(id),
  created_at    timestamptz NOT NULL,
  updated_at    timestamptz NOT NULL
);
CREATE INDEX assist_requests_status_idx ON connect.assist_requests (tenant_id, status, created_at DESC);
SELECT platform.enable_tenant_rls('connect.assist_requests');

-- Open assist requests across workspaces for ops (ids, platform, status and times only; never the message).
CREATE FUNCTION connect.assist_rows(p_status text, p_limit int)
RETURNS TABLE (id uuid, tenant_id uuid, platform text, status text, created_at timestamptz, updated_at timestamptz)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET app.bypass_rls = 'on' AS $$
  SELECT a.id, a.tenant_id, a.platform, a.status, a.created_at, a.updated_at FROM connect.assist_requests a
   WHERE (p_status = '' OR a.status = p_status)
   ORDER BY a.created_at, a.id
   LIMIT greatest(1, least(p_limit, 500))
$$;
REVOKE ALL ON FUNCTION connect.assist_rows(text, int) FROM PUBLIC;

-- ---------------------------------------------------------------------------------------------------------------
-- P2l (NEW-23, D-1079): stock the channel holds (Amazon FBA, Daraz FBD) is tracked per channel-held listing, apart
-- from the merchant's own stock; the owner corrects it by hand (audited, with the history below).
-- ---------------------------------------------------------------------------------------------------------------
ALTER TABLE connect.listing_links
  ADD COLUMN channel_qty        numeric(18,4) CHECK (channel_qty IS NULL OR channel_qty >= 0),
  ADD COLUMN channel_qty_at     timestamptz,
  ADD COLUMN channel_qty_source text NOT NULL DEFAULT '' CHECK (channel_qty_source IN ('','channel','order','owner'));

CREATE TABLE connect.channel_stock_corrections (
  id          uuid PRIMARY KEY,
  tenant_id   uuid NOT NULL REFERENCES platform.tenants(id),
  link_id     uuid NOT NULL REFERENCES connect.listing_links(id),
  before_qty  numeric(18,4),
  after_qty   numeric(18,4) NOT NULL CHECK (after_qty >= 0),
  reason      text NOT NULL CHECK (length(reason) BETWEEN 3 AND 300),
  actor       text NOT NULL,
  created_at  timestamptz NOT NULL
);
CREATE INDEX channel_stock_corrections_link_idx ON connect.channel_stock_corrections (tenant_id, link_id, created_at DESC);
SELECT platform.enable_tenant_rls('connect.channel_stock_corrections');

-- ---------------------------------------------------------------------------------------------------------------
-- P2m (NEW-32, D-1114): automatic supplier orders for trusted suppliers, placed on the merchant's own AliExpress
-- account and paid there by the merchant; owletly never pays a supplier (D-587).
-- ---------------------------------------------------------------------------------------------------------------
ALTER TABLE connect.sourcing_orders
  ADD COLUMN supplier text NOT NULL DEFAULT '' CHECK (length(supplier) <= 80),
  ADD COLUMN auto     boolean NOT NULL DEFAULT false;

-- ---------------------------------------------------------------------------------------------------------------
-- P2n (NEW-33, D-1115): a failed import the channel may already have paid out is dismissed by ops, at the owner's
-- request (the request is kept on the link).
-- ---------------------------------------------------------------------------------------------------------------
ALTER TABLE connect.order_links
  ADD COLUMN dismiss_requested_at   timestamptz,
  ADD COLUMN dismiss_requested_by   text NOT NULL DEFAULT '' CHECK (length(dismiss_requested_by) <= 200),
  ADD COLUMN dismiss_request_reason text NOT NULL DEFAULT '' CHECK (length(dismiss_request_reason) <= 300);
-- EXECUTE for owletly_app is granted by the migration runner (GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA connect).

-- P2h: an order settled through a gateway's settlement report.
ALTER TABLE connect.order_links DROP CONSTRAINT IF EXISTS order_links_settlement_check;
ALTER TABLE connect.order_links ADD CONSTRAINT order_links_settlement_check
  CHECK (settlement IN ('', 'payout', 'manual', 'refunded', 'gateway'));
