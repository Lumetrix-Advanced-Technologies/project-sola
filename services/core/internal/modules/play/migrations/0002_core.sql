-- owletly play: campaigns, prizes, play links, plays and vouchers.
-- Forward-only. Money is bigint minor units + currency. No DB-side now(): every timestamp comes from the
-- application clock so tests (and replays) are deterministic. Cross-module ids (contact_id, order_id,
-- gift_product_id) are soft references: no foreign keys outside schema play.

-- ---------------------------------------------------------------------------------------------------
-- campaigns
-- ---------------------------------------------------------------------------------------------------
CREATE TABLE play.campaigns (
  id                    uuid        PRIMARY KEY,
  tenant_id             uuid        NOT NULL,
  kind                  text        NOT NULL CHECK (kind IN ('spin_wheel', 'scratch_card')),
  name                  text        NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
  name_bn               text        NOT NULL DEFAULT '' CHECK (length(name_bn) <= 120),
  status                text        NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'active', 'paused', 'ended')),
  starts_at             timestamptz,
  ends_at               timestamptz,
  -- Expected-cost budget (NULL = unlimited, 0 = free prizes only). spent_minor is the sum of the expected
  -- cost of every prize awarded (see play.prizes cost columns), not of redeemed discounts.
  budget_minor          bigint      CHECK (budget_minor IS NULL OR budget_minor >= 0),
  spent_minor           bigint      NOT NULL DEFAULT 0 CHECK (spent_minor >= 0),
  currency              char(3)     NOT NULL DEFAULT 'BDT',
  max_plays_per_contact int         NOT NULL DEFAULT 1 CHECK (max_plays_per_contact BETWEEN 1 AND 100),
  eligibility           jsonb       NOT NULL DEFAULT '{}'::jsonb,   -- {segment_id?, new_customers_only, tags_any[]}
  theme                 jsonb       NOT NULL DEFAULT '{}'::jsonb,   -- public look & feel (validated in Go)
  plays_count           int         NOT NULL DEFAULT 0 CHECK (plays_count >= 0),
  awards_count          int         NOT NULL DEFAULT 0 CHECK (awards_count >= 0),
  started_at            timestamptz,                                -- window actually opened (play.campaign.started)
  ended_at              timestamptz,                                -- play.campaign.ended
  version               int         NOT NULL DEFAULT 1,
  created_by            uuid,
  created_at            timestamptz NOT NULL,
  updated_at            timestamptz NOT NULL,
  CHECK (ends_at IS NULL OR starts_at IS NULL OR ends_at > starts_at)
);
CREATE INDEX campaigns_tenant_status_idx ON play.campaigns (tenant_id, status, created_at DESC, id);
CREATE INDEX campaigns_tenant_created_idx ON play.campaigns (tenant_id, created_at DESC, id);
SELECT platform.enable_tenant_rls('play.campaigns');

-- ---------------------------------------------------------------------------------------------------
-- prizes (the wheel segments / scratch-card outcomes)
-- ---------------------------------------------------------------------------------------------------
CREATE TABLE play.prizes (
  id                 uuid        PRIMARY KEY,
  tenant_id          uuid        NOT NULL,
  campaign_id        uuid        NOT NULL REFERENCES play.campaigns (id) ON DELETE CASCADE,
  label              text        NOT NULL CHECK (length(label) BETWEEN 1 AND 60),
  label_bn           text        NOT NULL DEFAULT '' CHECK (length(label_bn) <= 60),
  type               text        NOT NULL CHECK (type IN ('percent_off', 'amount_off', 'free_delivery', 'gift_product', 'nothing')),
  -- percent_off: basis points (1000 = 10%); amount_off: minor units; gift_product: cost of the gift (minor
  -- units, for budget accounting); free_delivery / nothing: 0.
  value              bigint      NOT NULL DEFAULT 0 CHECK (value >= 0),
  weight             int         NOT NULL CHECK (weight BETWEEN 0 AND 1000000),   -- relative; 0 = never drawn
  max_awards         int         CHECK (max_awards IS NULL OR max_awards >= 0),  -- NULL = unlimited stock
  awarded_count      int         NOT NULL DEFAULT 0 CHECK (awarded_count >= 0),
  min_order_minor    bigint      NOT NULL DEFAULT 0 CHECK (min_order_minor >= 0),
  validity_days      int         CHECK (validity_days IS NULL OR validity_days BETWEEN 1 AND 365),  -- NULL = setting default
  gift_product_id    uuid,
  max_discount_minor bigint      CHECK (max_discount_minor IS NULL OR max_discount_minor > 0),      -- cap for percent_off
  cost_minor         bigint      CHECK (cost_minor IS NULL OR cost_minor >= 0),                    -- expected-cost override
  color              text        NOT NULL DEFAULT '' CHECK (length(color) <= 9),
  sort_order         int         NOT NULL DEFAULT 0,
  active             boolean     NOT NULL DEFAULT true,
  created_at         timestamptz NOT NULL,
  updated_at         timestamptz NOT NULL,
  CHECK (
       (type = 'percent_off'   AND value BETWEEN 1 AND 10000)
    OR (type = 'amount_off'    AND value > 0)
    OR (type IN ('free_delivery', 'nothing') AND value = 0)
    OR (type = 'gift_product'  AND gift_product_id IS NOT NULL)
  )
);
CREATE INDEX prizes_campaign_idx ON play.prizes (tenant_id, campaign_id, sort_order, id);
SELECT platform.enable_tenant_rls('play.prizes');

-- ---------------------------------------------------------------------------------------------------
-- play_links: the signed public link a customer opens. The token itself is a pure function of
-- (id, tenant, expiry) and OWLETLY_LINK_SECRET and is never stored; only its sha256.
-- ---------------------------------------------------------------------------------------------------
CREATE TABLE play.play_links (
  id             uuid        PRIMARY KEY,
  tenant_id      uuid        NOT NULL,
  campaign_id    uuid        NOT NULL REFERENCES play.campaigns (id) ON DELETE CASCADE,
  contact_id     uuid,                                   -- NULL = shareable link (setting allow_anonymous_play)
  token_hash     text        NOT NULL,
  expires_at     timestamptz NOT NULL,
  opened_at      timestamptz,
  last_played_at timestamptz,
  plays_count    int         NOT NULL DEFAULT 0 CHECK (plays_count >= 0),
  revoked_at     timestamptz,
  issued_via     text        NOT NULL DEFAULT 'api',      -- api | port | seed
  created_by     uuid,
  created_at     timestamptz NOT NULL
);
CREATE UNIQUE INDEX play_links_token_idx ON play.play_links (tenant_id, token_hash);
CREATE INDEX play_links_contact_idx ON play.play_links (tenant_id, campaign_id, contact_id) WHERE contact_id IS NOT NULL;
SELECT platform.enable_tenant_rls('play.play_links');

-- ---------------------------------------------------------------------------------------------------
-- vouchers (codes are bearer secrets: never in events, masked for read-only roles)
-- ---------------------------------------------------------------------------------------------------
CREATE TABLE play.vouchers (
  id                 uuid        PRIMARY KEY,
  tenant_id          uuid        NOT NULL,
  code               text        NOT NULL CHECK (length(code) BETWEEN 6 AND 16),
  contact_id         uuid,                                  -- NULL = bearer voucher (anonymous play)
  campaign_id        uuid        NOT NULL REFERENCES play.campaigns (id),
  prize_id           uuid        REFERENCES play.prizes (id) ON DELETE SET NULL,
  play_id            uuid,                                  -- soft link (plays.voucher_id is the FK)
  type               text        NOT NULL CHECK (type IN ('percent_off', 'amount_off', 'free_delivery', 'gift_product')),
  value              bigint      NOT NULL DEFAULT 0 CHECK (value >= 0),
  min_order_minor    bigint      NOT NULL DEFAULT 0 CHECK (min_order_minor >= 0),
  max_discount_minor bigint      CHECK (max_discount_minor IS NULL OR max_discount_minor > 0),
  gift_product_id    uuid,
  currency           char(3)     NOT NULL DEFAULT 'BDT',
  issued_at          timestamptz NOT NULL,
  expires_at         timestamptz NOT NULL,
  redeemed_at        timestamptz,
  order_id           uuid,
  discount_minor     bigint      CHECK (discount_minor IS NULL OR discount_minor >= 0),  -- applied discount (from the sales order)
  released_count     int         NOT NULL DEFAULT 0,        -- times freed after an order cancel
  voided_at          timestamptz,
  void_reason        text        NOT NULL DEFAULT '',
  voided_by          uuid,
  expiry_notified_at timestamptz,                           -- play.voucher.expired emitted
  created_at         timestamptz NOT NULL,
  updated_at         timestamptz NOT NULL,
  CHECK ((redeemed_at IS NULL) = (order_id IS NULL)),
  CHECK (expires_at > issued_at)
);
CREATE UNIQUE INDEX vouchers_code_idx ON play.vouchers (tenant_id, code);
CREATE INDEX vouchers_contact_idx ON play.vouchers (tenant_id, contact_id, expires_at) WHERE contact_id IS NOT NULL;
CREATE INDEX vouchers_campaign_idx ON play.vouchers (tenant_id, campaign_id, created_at DESC, id);
CREATE INDEX vouchers_order_idx ON play.vouchers (tenant_id, order_id) WHERE order_id IS NOT NULL;
CREATE INDEX vouchers_expiry_idx ON play.vouchers (tenant_id, expires_at)
  WHERE redeemed_at IS NULL AND voided_at IS NULL AND expiry_notified_at IS NULL;
SELECT platform.enable_tenant_rls('play.vouchers');

-- ---------------------------------------------------------------------------------------------------
-- plays: one row per play, the deterministic audit trail (what was drawable, the roll, the result).
-- ---------------------------------------------------------------------------------------------------
CREATE TABLE play.plays (
  id                      uuid        PRIMARY KEY,
  tenant_id               uuid        NOT NULL,
  campaign_id             uuid        NOT NULL REFERENCES play.campaigns (id),
  link_id                 uuid        REFERENCES play.play_links (id) ON DELETE SET NULL,
  contact_id              uuid,
  prize_id                uuid        REFERENCES play.prizes (id) ON DELETE SET NULL,
  voucher_id              uuid        REFERENCES play.vouchers (id) ON DELETE SET NULL,
  outcome                 text        NOT NULL CHECK (outcome IN ('win', 'nothing')),
  expected_cost_minor     bigint      NOT NULL DEFAULT 0 CHECK (expected_cost_minor >= 0),
  currency                char(3)     NOT NULL DEFAULT 'BDT',
  client_fingerprint_hash text        NOT NULL DEFAULT '',
  audit                   jsonb       NOT NULL DEFAULT '{}'::jsonb,  -- {algo, roll, total_weight, candidates[], excluded[]}
  played_at               timestamptz NOT NULL,
  created_at              timestamptz NOT NULL
);
CREATE INDEX plays_campaign_idx ON play.plays (tenant_id, campaign_id, played_at DESC, id);
CREATE INDEX plays_contact_idx ON play.plays (tenant_id, campaign_id, contact_id) WHERE contact_id IS NOT NULL;
CREATE INDEX plays_fingerprint_idx ON play.plays (tenant_id, client_fingerprint_hash, played_at)
  WHERE client_fingerprint_hash <> '';
CREATE INDEX plays_day_idx ON play.plays (tenant_id, played_at);
SELECT platform.enable_tenant_rls('play.plays');
