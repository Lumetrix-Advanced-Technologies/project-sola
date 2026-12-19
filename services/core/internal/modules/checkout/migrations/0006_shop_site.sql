-- owletly checkout: the shop's own content on its shopper pages (BUG-0600, founders' default of 2026-12-18 for Q73).
-- SSLCommerz's website review binds the page where its payment is offered: the seller's legal name, address and
-- contacts, terms and conditions, a refund and return policy, a privacy policy, delivery times and an unchecked consent
-- checkbox before the order (kb/architecture/integrations/sslcommerz.md §3.3). The merchant writes every text (or starts
-- from a plain template it must review); nothing is invented on its behalf. Module doc: checkout.md §3.7.
-- Conventions: kb/architecture/data-model.md §3 (tenant first, forced RLS, no FKs to other modules' schemas — D-048).

-- One row per workspace: who the seller is, as the shopper pages show it ('' = not given; the console's setup
-- checklist lists what is missing). The trading name is checkout's merchant_name (else the workspace's name) and the
-- business identity number is shield's merchant_identity_type / _number: neither is repeated here.
CREATE TABLE checkout.shop_details (
  tenant_id   uuid PRIMARY KEY REFERENCES platform.tenants(id),
  legal_name  text NOT NULL DEFAULT '' CHECK (length(legal_name) <= 200),
  address     text NOT NULL DEFAULT '' CHECK (length(address) <= 400),
  phone       text NOT NULL DEFAULT '' CHECK (length(phone) <= 40),
  email       text NOT NULL DEFAULT '' CHECK (length(email) <= 254),
  updated_by  text NOT NULL DEFAULT '',
  updated_at  timestamptz NOT NULL
);
SELECT platform.enable_tenant_rls('checkout.shop_details');
COMMENT ON TABLE checkout.shop_details IS 'The seller as the shop''s checkout pages present it (legal name, address, phone, e-mail; BUG-0600)';

-- Every published version of each policy, append-only: a consent names the versions the shopper agreed to, so a later
-- edit never changes what an earlier shopper accepted. The current policy of a kind is its highest version; a
-- 'withdrawn' version (empty body) takes the policy off the pages.
CREATE TABLE checkout.shop_policies (
  tenant_id     uuid NOT NULL REFERENCES platform.tenants(id),
  kind          text NOT NULL CHECK (kind IN ('terms', 'refund', 'privacy', 'delivery')),
  version       integer NOT NULL CHECK (version > 0),
  body          text NOT NULL CHECK (length(body) <= 20000),
  source        text NOT NULL CHECK (source IN ('own', 'template', 'withdrawn')),
  published_by  text NOT NULL DEFAULT '',
  published_at  timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, kind, version),
  CHECK ((source = 'withdrawn') = (body = ''))
);
SELECT platform.enable_tenant_rls('checkout.shop_policies');
COMMENT ON TABLE checkout.shop_policies IS 'The shop''s terms, refund, privacy and delivery policies, every published version (BUG-0600)';

-- A shopper's consent before paying online (the unchecked checkbox): the policy versions agreed to, with the link, the
-- order and the submission it came with. Kept as the dispute record: a link with a consent is never purged.
CREATE TABLE checkout.consents (
  id              uuid PRIMARY KEY,
  tenant_id       uuid NOT NULL REFERENCES platform.tenants(id),
  link_id         uuid NOT NULL REFERENCES checkout.links(id),
  submission_id   uuid REFERENCES checkout.submissions(id),
  order_id        uuid,                                    -- sales order (plain uuid, D-048)
  context         text NOT NULL CHECK (context IN ('checkout_submit', 'advance_pay')),
  payment_method  text NOT NULL DEFAULT '' CHECK (length(payment_method) <= 40),
  policies        jsonb NOT NULL,                          -- [{kind, version}] agreed to
  ip              text NOT NULL DEFAULT '',
  user_agent      text NOT NULL DEFAULT '',
  created_at      timestamptz NOT NULL
);
SELECT platform.enable_tenant_rls('checkout.consents');
CREATE INDEX consents_link_idx ON checkout.consents (tenant_id, link_id, created_at DESC);
CREATE INDEX consents_order_idx ON checkout.consents (tenant_id, order_id) WHERE order_id IS NOT NULL;
COMMENT ON TABLE checkout.consents IS 'Shoppers'' consent to the shop''s terms, refund and privacy policies before paying online (BUG-0600)';
