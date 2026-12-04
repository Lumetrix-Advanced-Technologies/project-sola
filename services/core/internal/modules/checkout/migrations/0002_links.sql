-- owletly checkout: signed public links and customer submissions.
-- Conventions: kb/architecture/data-model.md §3 (tenant_id first after id, forced RLS, tenant-leading
-- indexes, money = bigint minor units + currency, enums as text + CHECK, no FKs to other modules'
-- schemas — D-048). Forward-only: add 0003_*.sql, never edit this file.

-- A link is one signed, expiring, revocable public URL. The token itself is a pure function of
-- (link id, tenant id, expires_at) and OWLETLY_LINK_SECRET (internal/modules/checkout/token.go) and is
-- never stored: token_hash (sha256 hex) is a defence-in-depth check that the presented token is the one issued.
CREATE TABLE checkout.links (
  id               uuid PRIMARY KEY,                       -- UUIDv7 = the link's "jti" in events
  tenant_id        uuid NOT NULL REFERENCES platform.tenants(id),
  token_hash       text NOT NULL,
  kind             text NOT NULL CHECK (kind IN ('order', 'cart')),
  purpose          text NOT NULL CHECK (purpose IN ('checkout', 'live_checkout', 'advance_fee', 'order_status')),
  order_id         uuid,                                   -- sales order (no FK, D-048); set on submit for cart links
  parent_link_id   uuid REFERENCES checkout.links(id) ON DELETE SET NULL, -- the cart link an order_status link was issued from
  cart             jsonb NOT NULL DEFAULT '[]'::jsonb,     -- prefilled lines [{product_id, qty, variant}]
  contact_id       uuid,                                   -- crm contact (no FK)
  channel          text NOT NULL DEFAULT 'web',
  source           jsonb NOT NULL DEFAULT '{}'::jsonb,     -- {conversation_id, live_session_id, ad_id, post_id, campaign_id}
  reservation_ref  text,                                   -- live stock lock the link sells
  amount_minor     bigint CHECK (amount_minor IS NULL OR amount_minor > 0), -- advance fee to collect
  currency         char(3),
  expires_at       timestamptz NOT NULL,
  opened_at        timestamptz,                            -- first open
  last_opened_at   timestamptz,
  open_count       integer NOT NULL DEFAULT 0 CHECK (open_count >= 0),
  submitted_at     timestamptz,                            -- completed (order placed / advance paid)
  revoked_at       timestamptz,
  revoke_reason    text,
  expired_at       timestamptz,                            -- stamped by the expiry sweep (event published once)
  uses             integer NOT NULL DEFAULT 0 CHECK (uses >= 0),
  max_uses         integer NOT NULL DEFAULT 1 CHECK (max_uses >= 1),
  created_by       text NOT NULL DEFAULT 'system',         -- audit actor string ("user:<id>", "system:closer"...)
  seeded           boolean NOT NULL DEFAULT false,
  created_at       timestamptz NOT NULL,
  updated_at       timestamptz NOT NULL,
  CHECK (kind <> 'order' OR order_id IS NOT NULL),
  CHECK (kind <> 'cart' OR jsonb_array_length(cart) > 0),
  CHECK (purpose <> 'advance_fee' OR (amount_minor IS NOT NULL AND currency IS NOT NULL)),
  CHECK (uses <= max_uses)
);
SELECT platform.enable_tenant_rls('checkout.links');
CREATE UNIQUE INDEX links_token_hash_uq ON checkout.links (tenant_id, token_hash);
CREATE INDEX links_created_idx ON checkout.links (tenant_id, created_at DESC, id DESC);
CREATE INDEX links_order_idx ON checkout.links (tenant_id, order_id) WHERE order_id IS NOT NULL;
CREATE INDEX links_reservation_idx ON checkout.links (tenant_id, reservation_ref) WHERE reservation_ref IS NOT NULL;
CREATE INDEX links_contact_idx ON checkout.links (tenant_id, contact_id) WHERE contact_id IS NOT NULL;
-- the expiry sweep only ever looks at links that are still live
CREATE INDEX links_sweep_idx ON checkout.links (tenant_id, expires_at)
  WHERE submitted_at IS NULL AND revoked_at IS NULL AND expired_at IS NULL;
COMMENT ON TABLE checkout.links IS 'Signed, expiring, revocable public links (checkout, live checkout, advance fee, order status)';

-- Every submit attempt of a checkout page: the dispute record (security.md §2.3 "R") and the funnel's
-- last step. payload holds what the customer was shown and sent (prices, quantities, district) but no
-- raw phone number or street address: those live on the order (and crm contact) where retention applies.
CREATE TABLE checkout.submissions (
  id              uuid PRIMARY KEY,
  tenant_id       uuid NOT NULL REFERENCES platform.tenants(id),
  link_id         uuid NOT NULL REFERENCES checkout.links(id),
  outcome         text NOT NULL CHECK (outcome IN ('order_created', 'order_updated', 'rejected')),
  reject_code     text,
  order_id        uuid,
  order_number    text,
  phone_hmac      text,                                    -- HMAC-SHA256(OWLETLY_PII_PEPPER, E.164): same link + same phone = replay
  payment_method  text,
  ip              text,
  user_agent      text,
  payload         jsonb NOT NULL DEFAULT '{}'::jsonb,
  submitted_at    timestamptz NOT NULL,
  CHECK (outcome <> 'rejected' OR reject_code IS NOT NULL),
  CHECK (outcome = 'rejected' OR order_id IS NOT NULL)
);
SELECT platform.enable_tenant_rls('checkout.submissions');
-- at most one accepted submission per link, however many times a flaky phone retries
CREATE UNIQUE INDEX submissions_accepted_uq ON checkout.submissions (tenant_id, link_id) WHERE outcome <> 'rejected';
CREATE INDEX submissions_link_idx ON checkout.submissions (tenant_id, link_id, submitted_at DESC);
CREATE INDEX submissions_time_idx ON checkout.submissions (tenant_id, submitted_at DESC, id DESC);
CREATE INDEX submissions_order_idx ON checkout.submissions (tenant_id, order_id) WHERE order_id IS NOT NULL;
COMMENT ON TABLE checkout.submissions IS 'Checkout page submit attempts (accepted and rejected) with the exact lines and prices shown';
