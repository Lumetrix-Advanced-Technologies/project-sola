-- owletly pulse: marketing intelligence and net realised profit.
-- kb/architecture/modules/pulse.md · data-model §4.10 · contract §5 (RLS on every tenant table).
-- Money is bigint minor units; *_base_* / order economics are in the order's currency (BDT in v0.1).
-- Dates named *_on are Asia/Dhaka calendar days (clock.DhakaDate); timestamps are timestamptz.

-- ---------------------------------------------------------------------------------------------
-- Ads hierarchy (synced from Meta) and daily spend
-- ---------------------------------------------------------------------------------------------

CREATE TABLE pulse.ad_accounts (
  id              uuid PRIMARY KEY,
  tenant_id       uuid NOT NULL REFERENCES platform.tenants(id),
  external_id     text NOT NULL CHECK (length(external_id) BETWEEN 1 AND 64),   -- act_123456789
  name            text NOT NULL DEFAULT '',
  provider        text NOT NULL DEFAULT 'meta',
  currency        char(3) NOT NULL DEFAULT 'BDT',                              -- currency Meta bills in
  status          text NOT NULL DEFAULT 'active' CHECK (status IN ('active','paused','error')),
  last_synced_at  timestamptz,
  synced_through  date,                                                         -- last Dhaka day fully ingested
  last_error      text,
  created_at      timestamptz NOT NULL,
  updated_at      timestamptz NOT NULL,
  UNIQUE (tenant_id, external_id)
);
SELECT platform.enable_tenant_rls('pulse.ad_accounts');

CREATE TABLE pulse.campaigns (
  id             uuid PRIMARY KEY,
  tenant_id      uuid NOT NULL REFERENCES platform.tenants(id),
  ad_account_id  uuid REFERENCES pulse.ad_accounts(id) ON DELETE SET NULL,
  external_id    text NOT NULL CHECK (length(external_id) BETWEEN 1 AND 128),
  name           text NOT NULL DEFAULT '',
  status         text NOT NULL DEFAULT 'active' CHECK (status IN ('active','paused','archived')),
  objective      text NOT NULL DEFAULT '',
  created_at     timestamptz NOT NULL,
  updated_at     timestamptz NOT NULL,
  UNIQUE (tenant_id, external_id)
);
CREATE INDEX campaigns_account_idx ON pulse.campaigns (tenant_id, ad_account_id);
SELECT platform.enable_tenant_rls('pulse.campaigns');

CREATE TABLE pulse.adsets (
  id           uuid PRIMARY KEY,
  tenant_id    uuid NOT NULL REFERENCES platform.tenants(id),
  campaign_id  uuid NOT NULL REFERENCES pulse.campaigns(id) ON DELETE CASCADE,
  external_id  text NOT NULL CHECK (length(external_id) BETWEEN 1 AND 128),
  name         text NOT NULL DEFAULT '',
  status       text NOT NULL DEFAULT 'active' CHECK (status IN ('active','paused','archived')),
  created_at   timestamptz NOT NULL,
  updated_at   timestamptz NOT NULL,
  UNIQUE (tenant_id, external_id)
);
CREATE INDEX adsets_campaign_idx ON pulse.adsets (tenant_id, campaign_id);
SELECT platform.enable_tenant_rls('pulse.adsets');

CREATE TABLE pulse.ads (
  id           uuid PRIMARY KEY,
  tenant_id    uuid NOT NULL REFERENCES platform.tenants(id),
  campaign_id  uuid NOT NULL REFERENCES pulse.campaigns(id) ON DELETE CASCADE,
  adset_id     uuid REFERENCES pulse.adsets(id) ON DELETE SET NULL,
  external_id  text NOT NULL CHECK (length(external_id) BETWEEN 1 AND 128),
  name         text NOT NULL DEFAULT '',
  post_id      text NOT NULL DEFAULT '',                                       -- boosted post, for comment/chat attribution
  status       text NOT NULL DEFAULT 'active' CHECK (status IN ('active','paused','archived')),
  created_at   timestamptz NOT NULL,
  updated_at   timestamptz NOT NULL,
  UNIQUE (tenant_id, external_id)
);
CREATE INDEX ads_campaign_idx ON pulse.ads (tenant_id, campaign_id);
SELECT platform.enable_tenant_rls('pulse.ads');

-- One row per ad per Dhaka day. spend_minor is in the ad account's currency; spend_base_minor is the same
-- spend in the reporting currency (BDT) after the fx_rates setting (equal when the account bills in BDT).
CREATE TABLE pulse.ad_spend_daily (
  id               uuid PRIMARY KEY,
  tenant_id        uuid NOT NULL REFERENCES platform.tenants(id),
  ad_account_id    uuid NOT NULL REFERENCES pulse.ad_accounts(id) ON DELETE CASCADE,
  campaign_id      uuid NOT NULL REFERENCES pulse.campaigns(id) ON DELETE CASCADE,
  ad_id            uuid NOT NULL REFERENCES pulse.ads(id) ON DELETE CASCADE,
  date             date NOT NULL,
  spend_minor      bigint NOT NULL CHECK (spend_minor >= 0),
  currency         char(3) NOT NULL DEFAULT 'BDT',
  spend_base_minor bigint NOT NULL CHECK (spend_base_minor >= 0),
  impressions      bigint NOT NULL DEFAULT 0 CHECK (impressions >= 0),
  clicks           bigint NOT NULL DEFAULT 0 CHECK (clicks >= 0),
  messages         bigint NOT NULL DEFAULT 0 CHECK (messages >= 0),            -- messaging conversations started
  synced_at        timestamptz NOT NULL,
  UNIQUE (tenant_id, ad_id, date)
);
CREATE INDEX ad_spend_date_idx ON pulse.ad_spend_daily (tenant_id, date);
CREATE INDEX ad_spend_campaign_idx ON pulse.ad_spend_daily (tenant_id, campaign_id, date);
SELECT platform.enable_tenant_rls('pulse.ad_spend_daily');

CREATE TABLE pulse.sync_runs (
  id             uuid PRIMARY KEY,
  tenant_id      uuid NOT NULL REFERENCES platform.tenants(id),
  ad_account_id  uuid REFERENCES pulse.ad_accounts(id) ON DELETE CASCADE,
  trigger        text NOT NULL DEFAULT 'schedule' CHECK (trigger IN ('schedule','manual','action','seed')),
  from_date      date NOT NULL,
  to_date        date NOT NULL,                                                 -- inclusive
  status         text NOT NULL CHECK (status IN ('ok','failed')),
  rows           int NOT NULL DEFAULT 0,
  spend_base_minor bigint NOT NULL DEFAULT 0,
  error          text,
  started_at     timestamptz NOT NULL,
  finished_at    timestamptz NOT NULL
);
CREATE INDEX sync_runs_idx ON pulse.sync_runs (tenant_id, started_at DESC);
SELECT platform.enable_tenant_rls('pulse.sync_runs');

-- ---------------------------------------------------------------------------------------------
-- Conversations, touches and attributions
-- ---------------------------------------------------------------------------------------------

-- Every non-sandbox conversation closer started (funnel top). ad_ref / campaign_ref are Meta ids when known.
CREATE TABLE pulse.conversations (
  id               uuid PRIMARY KEY,
  tenant_id        uuid NOT NULL REFERENCES platform.tenants(id),
  conversation_id  uuid NOT NULL,                                               -- closer.conversations.id (no FK across schemas)
  contact_id       uuid,
  channel          text NOT NULL DEFAULT '',
  source           text NOT NULL DEFAULT 'organic',
  ad_ref           text NOT NULL DEFAULT '',
  campaign_ref     text NOT NULL DEFAULT '',
  started_at       timestamptz NOT NULL,
  started_on       date NOT NULL,
  seeded           boolean NOT NULL DEFAULT false,                               -- demo funnel top created by `owletly seed`
  UNIQUE (tenant_id, conversation_id)
);
CREATE INDEX conversations_day_idx ON pulse.conversations (tenant_id, started_on);
SELECT platform.enable_tenant_rls('pulse.conversations');

-- Checkout links issued for a cart (checkout.link.issued, purpose = order): funnel step between a conversation
-- and an order. One row per link (jti); opened / completed timestamps arrive with their own events.
CREATE TABLE pulse.carts (
  id               uuid PRIMARY KEY,
  tenant_id        uuid NOT NULL REFERENCES platform.tenants(id),
  jti              uuid NOT NULL,
  purpose          text NOT NULL DEFAULT 'order',
  channel          text NOT NULL DEFAULT '',
  conversation_id  uuid,
  contact_id       uuid,
  order_id         uuid,
  amount_minor     bigint,
  currency         char(3) NOT NULL DEFAULT 'BDT',
  issued_at        timestamptz NOT NULL,
  issued_on        date NOT NULL,
  opened_at        timestamptz,
  completed_at     timestamptz,
  seeded           boolean NOT NULL DEFAULT false,
  UNIQUE (tenant_id, jti)
);
CREATE INDEX carts_day_idx ON pulse.carts (tenant_id, issued_on);
SELECT platform.enable_tenant_rls('pulse.carts');

-- An ad touch: a conversation (or customer) reached us through an ad. Orders are attributed from these.
CREATE TABLE pulse.touches (
  id               uuid PRIMARY KEY,
  tenant_id        uuid NOT NULL REFERENCES platform.tenants(id),
  conversation_id  uuid NOT NULL,
  contact_id       uuid,
  channel          text NOT NULL DEFAULT '',
  ad_ref           text NOT NULL DEFAULT '',
  campaign_ref     text NOT NULL DEFAULT '',
  source           text NOT NULL DEFAULT 'ad',
  touched_at       timestamptz NOT NULL,
  UNIQUE (tenant_id, conversation_id, ad_ref, campaign_ref),
  CHECK (ad_ref <> '' OR campaign_ref <> '')
);
CREATE INDEX touches_contact_idx ON pulse.touches (tenant_id, contact_id, touched_at);
CREATE INDEX touches_conversation_idx ON pulse.touches (tenant_id, conversation_id);
SELECT platform.enable_tenant_rls('pulse.touches');

-- At most one attribution per order. model ref_code = the order itself carried the ad reference.
-- ad_id / campaign_id resolve ad_ref / campaign_ref against the synced ads (NULL until Meta is synced).
CREATE TABLE pulse.attributions (
  id               uuid PRIMARY KEY,
  tenant_id        uuid NOT NULL REFERENCES platform.tenants(id),
  order_id         uuid NOT NULL,
  conversation_id  uuid,
  contact_id       uuid,
  ad_ref           text NOT NULL DEFAULT '',
  campaign_ref     text NOT NULL DEFAULT '',
  ad_id            uuid REFERENCES pulse.ads(id) ON DELETE SET NULL,
  campaign_id      uuid REFERENCES pulse.campaigns(id) ON DELETE SET NULL,
  model            text NOT NULL CHECK (model IN ('ref_code','last_touch','first_touch')),
  touched_at       timestamptz NOT NULL,
  order_on         date NOT NULL,                                               -- Dhaka day the order was created (spend allocation key)
  weight_bp        int NOT NULL DEFAULT 10000 CHECK (weight_bp BETWEEN 1 AND 10000),
  created_at       timestamptz NOT NULL,
  updated_at       timestamptz NOT NULL,
  UNIQUE (tenant_id, order_id),
  CHECK (ad_ref <> '' OR campaign_ref <> '')
);
CREATE INDEX attributions_campaign_idx ON pulse.attributions (tenant_id, campaign_id, order_on);
CREATE INDEX attributions_ad_idx ON pulse.attributions (tenant_id, ad_id);
CREATE INDEX attributions_ref_idx ON pulse.attributions (tenant_id, ad_ref, campaign_ref);
CREATE INDEX attributions_contact_idx ON pulse.attributions (tenant_id, contact_id);
SELECT platform.enable_tenant_rls('pulse.attributions');

-- ---------------------------------------------------------------------------------------------
-- Order economics (inputs from sales / shield / stock events + derived columns)
-- ---------------------------------------------------------------------------------------------

-- Cost facts reported by shield (courier) and stock; kept apart from the order row so events can arrive
-- in any order (handlers are commutative). forward_fee_rank: 1 booked, 2 delivered, 3 settled (higher wins).
CREATE TABLE pulse.order_costs (
  id                 uuid PRIMARY KEY,
  tenant_id          uuid NOT NULL REFERENCES platform.tenants(id),
  order_id           uuid NOT NULL,
  courier            text NOT NULL DEFAULT '',
  forward_fee_minor  bigint CHECK (forward_fee_minor IS NULL OR forward_fee_minor >= 0),
  forward_fee_rank   smallint NOT NULL DEFAULT 0,
  return_fee_minor   bigint CHECK (return_fee_minor IS NULL OR return_fee_minor >= 0),
  cod_fee_minor      bigint CHECK (cod_fee_minor IS NULL OR cod_fee_minor >= 0),     -- courier COD charge, from settlement
  advances           jsonb NOT NULL DEFAULT '{}',                                      -- {advance_fee_id: amount_minor} paid
  advance_refunds    jsonb NOT NULL DEFAULT '{}',                                      -- {advance_fee_id: amount_minor} refunded
  updated_at         timestamptz NOT NULL,
  UNIQUE (tenant_id, order_id)
);
SELECT platform.enable_tenant_rls('pulse.order_costs');

-- stock.move.completed for orders (outgoing / return), one row per stock operation (idempotent).
CREATE TABLE pulse.stock_moves (
  id            uuid PRIMARY KEY,
  tenant_id     uuid NOT NULL REFERENCES platform.tenants(id),
  operation_id  uuid NOT NULL,
  order_id      uuid NOT NULL,
  kind          text NOT NULL CHECK (kind IN ('outgoing','return')),
  cost_minor    bigint NOT NULL,
  done_at       timestamptz NOT NULL,
  UNIQUE (tenant_id, operation_id)
);
CREATE INDEX stock_moves_order_idx ON pulse.stock_moves (tenant_id, order_id);
SELECT platform.enable_tenant_rls('pulse.stock_moves');

CREATE TABLE pulse.order_economics (
  id                     uuid PRIMARY KEY,
  tenant_id              uuid NOT NULL REFERENCES platform.tenants(id),
  order_id               uuid NOT NULL,
  number                 text NOT NULL DEFAULT '',
  status                 text NOT NULL,                                           -- latest known sales status
  stage                  smallint NOT NULL DEFAULT 0 CHECK (stage BETWEEN 0 AND 4), -- furthest funnel stage: 0 cart, 1 placed, 2 verified, 3 dispatched, 4 delivered
  channel                text NOT NULL DEFAULT '',
  contact_id             uuid,
  conversation_id        uuid,
  currency               char(3) NOT NULL DEFAULT 'BDT',
  payment_method         text NOT NULL DEFAULT 'cod',
  delivery_zone          text NOT NULL DEFAULT '',
  source                 text NOT NULL DEFAULT 'organic',                         -- sales attribution.source: ad | organic | live | referral
  ad_ref                 text NOT NULL DEFAULT '',                                -- ad / campaign / post the order itself carries (ref_code attribution)
  campaign_ref           text NOT NULL DEFAULT '',
  post_id                text NOT NULL DEFAULT '',
  order_version          int NOT NULL DEFAULT 0,
  seeded                 boolean NOT NULL DEFAULT false,
  -- inputs (sales)
  total_minor            bigint NOT NULL DEFAULT 0,
  tax_minor              bigint NOT NULL DEFAULT 0,
  delivery_charge_minor  bigint NOT NULL DEFAULT 0,
  discount_minor         bigint NOT NULL DEFAULT 0,
  prepaid_minor          bigint NOT NULL DEFAULT 0,                               -- paid before delivery (wallet / advance)
  cod_collected_minor    bigint,
  lines                  jsonb NOT NULL DEFAULT '[]',                             -- [{product_id, sku, qty, unit_cost_minor, line_total_minor}]
  lines_cost_minor       bigint NOT NULL DEFAULT 0,                               -- Σ unit cost x qty over lines with a known cost
  lines_cost_complete    boolean NOT NULL DEFAULT true,
  catalog_cost_minor     bigint,                                                  -- fallback cost from the catalog (set when lines carry no cost)
  -- derived (rebuildable from the inputs + settings; see pulse.rebuild_economics)
  revenue_ex_vat_minor   bigint NOT NULL DEFAULT 0,
  cogs_minor             bigint NOT NULL DEFAULT 0,
  forward_shipping_minor bigint NOT NULL DEFAULT 0,
  return_shipping_minor  bigint NOT NULL DEFAULT 0,
  cod_fee_minor          bigint NOT NULL DEFAULT 0,
  gateway_fee_minor      bigint NOT NULL DEFAULT 0,
  packaging_minor        bigint NOT NULL DEFAULT 0,
  ad_cost_allocated_minor bigint NOT NULL DEFAULT 0,
  net_profit_minor       bigint NOT NULL DEFAULT 0,
  cogs_source            text NOT NULL DEFAULT 'none' CHECK (cogs_source IN ('none','stock','order_lines','catalog')),
  shipping_source        text NOT NULL DEFAULT 'none' CHECK (shipping_source IN ('none','estimate','booked','delivered','settled')),
  -- timeline (events are facts: merged with COALESCE, never moved backwards)
  created_at             timestamptz NOT NULL,
  placed_at              timestamptz,
  verified_at            timestamptz,
  dispatched_at          timestamptz,
  delivered_at           timestamptz,
  failed_at              timestamptz,                                             -- refused or returned
  cancelled_at           timestamptz,
  created_on             date NOT NULL,
  placed_on              date,
  verified_on            date,
  dispatched_on          date,
  delivered_on           date,
  failed_on              date,
  cancelled_on           date,
  updated_at             timestamptz NOT NULL,
  UNIQUE (tenant_id, order_id)
);
CREATE INDEX order_econ_created_idx ON pulse.order_economics (tenant_id, created_on);
CREATE INDEX order_econ_placed_idx ON pulse.order_economics (tenant_id, placed_on);
CREATE INDEX order_econ_dispatched_idx ON pulse.order_economics (tenant_id, dispatched_on);
CREATE INDEX order_econ_delivered_idx ON pulse.order_economics (tenant_id, delivered_on);
CREATE INDEX order_econ_failed_idx ON pulse.order_economics (tenant_id, failed_on);
CREATE INDEX order_econ_contact_idx ON pulse.order_economics (tenant_id, contact_id);
CREATE INDEX order_econ_conversation_idx ON pulse.order_economics (tenant_id, conversation_id);
CREATE INDEX order_econ_list_idx ON pulse.order_economics (tenant_id, created_at DESC, id DESC);
SELECT platform.enable_tenant_rls('pulse.order_economics');

-- ---------------------------------------------------------------------------------------------
-- Pre-aggregated KPIs (one row per Dhaka day; rebuildable) and alerts
-- ---------------------------------------------------------------------------------------------

CREATE TABLE pulse.daily_kpis (
  id                 uuid PRIMARY KEY,
  tenant_id          uuid NOT NULL REFERENCES platform.tenants(id),
  date               date NOT NULL,
  currency           char(3) NOT NULL DEFAULT 'BDT',
  carts              int NOT NULL DEFAULT 0,                                      -- checkout links issued that day (pulse.carts)
  orders             int NOT NULL DEFAULT 0,                                      -- orders placed (customer confirmed) that day
  delivered          int NOT NULL DEFAULT 0,                                      -- delivered that day
  refused            int NOT NULL DEFAULT 0,                                      -- refused / returned that day
  cancelled          int NOT NULL DEFAULT 0,
  gmv_minor          bigint NOT NULL DEFAULT 0,                                   -- Σ total of orders placed that day (incl. VAT, delivery)
  net_revenue_minor  bigint NOT NULL DEFAULT 0,                                   -- Σ revenue ex VAT of orders delivered that day
  cogs_minor         bigint NOT NULL DEFAULT 0,                                   -- … cost of goods of those
  ad_spend_minor     bigint NOT NULL DEFAULT 0,                                   -- Σ Meta spend that day (reporting currency)
  shipping_minor     bigint NOT NULL DEFAULT 0,                                   -- forward courier fees of parcels dispatched that day
  rto_cost_minor     bigint NOT NULL DEFAULT 0,                                   -- return courier fees of parcels refused/returned that day
  fees_minor         bigint NOT NULL DEFAULT 0,                                   -- COD fees (delivered) + gateway fees (placed)
  packaging_minor    bigint NOT NULL DEFAULT 0,                                   -- packaging of parcels dispatched that day
  net_profit_minor   bigint NOT NULL DEFAULT 0,
  conversations      int NOT NULL DEFAULT 0,
  conversion_bp      int NOT NULL DEFAULT 0,                                      -- orders / conversations in basis points (0 when no conversations)
  computed_at        timestamptz NOT NULL,
  UNIQUE (tenant_id, date)
);
SELECT platform.enable_tenant_rls('pulse.daily_kpis');

-- Days whose daily_kpis row must be recomputed. Event handlers only mark days (cheap, same transaction as the
-- change); a debounced job and the overview endpoint flush them (DELETE ... RETURNING claims a day exactly once).
CREATE TABLE pulse.kpi_dirty (
  tenant_id  uuid NOT NULL REFERENCES platform.tenants(id),
  date       date NOT NULL,
  marked_at  timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, date)
);
SELECT platform.enable_tenant_rls('pulse.kpi_dirty');

CREATE TABLE pulse.alerts (
  id           uuid PRIMARY KEY,
  tenant_id    uuid NOT NULL REFERENCES platform.tenants(id),
  kind         text NOT NULL CHECK (kind IN ('roas_below_threshold','spend_spike','negative_profit')),
  campaign_id  uuid REFERENCES pulse.campaigns(id) ON DELETE CASCADE,
  date         date NOT NULL,
  detail       jsonb NOT NULL DEFAULT '{}',
  raised_at    timestamptz NOT NULL,
  UNIQUE NULLS NOT DISTINCT (tenant_id, kind, campaign_id, date)
);
CREATE INDEX alerts_idx ON pulse.alerts (tenant_id, raised_at DESC);
SELECT platform.enable_tenant_rls('pulse.alerts');
