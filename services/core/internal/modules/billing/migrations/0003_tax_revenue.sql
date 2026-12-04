-- owletly billing 0003: tax on Owletly's own subscription invoices per market (country-locked, founders' request of
-- 2026-12-02; research kb/legal/tax-per-market.md) and revenue reporting by holder account.
--
--   invoices (new columns)  the tax snapshot each invoice was issued with: net + tax = total; legacy rows keep
--                           tax_status 'legacy' (net_minor NULL = net equals the total, tax 0) and are never rewritten
--   credit_notes            refunds recorded against paid invoices (Mushak-6.7 fields for BD), gapless numbers
--   tax_profiles            the workspace's buyer details and declarations (BIN / ABN / tax id, business status,
--                           VAT withholding entity, Australian establishment) used as tax evidence
--   fx_rates                platform FX table for the reporting-currency revenue total (dated, operator-edited,
--                           audited); platform-level like invoice_sequences: no tenant_id, no RLS, no tenant data
--   provider_tax_rates      the provider-side tax rate ids (Stripe txr_…) billing created, reused per rate
--                           (platform-level, no tenant data)

ALTER TABLE billing.invoices
  ADD COLUMN net_minor          bigint CHECK (net_minor IS NULL OR net_minor >= 0),
  ADD COLUMN tax_minor          bigint NOT NULL DEFAULT 0 CHECK (tax_minor >= 0),
  ADD COLUMN tax_status         text NOT NULL DEFAULT 'legacy'
    CHECK (tax_status IN ('legacy', 'computed', 'not_registered', 'unconfigured', 'provider')),
  ADD COLUMN tax_regime         text CHECK (tax_regime IS NULL OR tax_regime ~ '^[A-Z][A-Z0-9_]{1,30}$'),
  ADD COLUMN tax_country        char(2) CHECK (tax_country IS NULL OR tax_country ~ '^[A-Z]{2}$'),
  ADD COLUMN customer_country   char(2) CHECK (customer_country IS NULL OR customer_country ~ '^[A-Z]{2}$'),
  ADD COLUMN tax_code           text CHECK (tax_code IS NULL OR tax_code ~ '^[A-Z][A-Z0-9_]{1,19}$'),
  ADD COLUMN tax_rate_bps       integer CHECK (tax_rate_bps IS NULL OR tax_rate_bps BETWEEN 0 AND 10000),
  ADD COLUMN tax_inclusive      boolean,
  ADD COLUMN tax                jsonb NOT NULL DEFAULT '{}'::jsonb,
  ADD COLUMN vds_withheld_minor bigint NOT NULL DEFAULT 0 CHECK (vds_withheld_minor >= 0),
  ADD COLUMN vds_status         text NOT NULL DEFAULT 'none' CHECK (vds_status IN ('none', 'pending', 'received')),
  ADD COLUMN vds_certificate    text CHECK (vds_certificate IS NULL OR length(vds_certificate) BETWEEN 1 AND 80),
  ADD COLUMN vds_certificate_date date,
  ADD CONSTRAINT invoices_tax_adds_up CHECK (net_minor IS NULL OR net_minor + tax_minor = amount_minor),
  ADD CONSTRAINT invoices_vds_within_tax CHECK (vds_withheld_minor <= tax_minor),
  ADD CONSTRAINT invoices_vds_certificate CHECK (vds_status <> 'received' OR (vds_certificate IS NOT NULL AND vds_certificate_date IS NOT NULL));

-- Revenue and tax reports scan by holder account (rail) and date across tenants (platform read transaction).
CREATE INDEX invoices_rail_issued_idx ON billing.invoices (rail, issued_at);
CREATE INDEX invoices_rail_paid_idx ON billing.invoices (rail, paid_at) WHERE paid_at IS NOT NULL;

CREATE TABLE billing.credit_notes (
  id               uuid PRIMARY KEY,
  tenant_id        uuid NOT NULL,
  invoice_id       uuid NOT NULL REFERENCES billing.invoices (id),
  number           text NOT NULL CHECK (number ~ '^[A-Z][A-Z0-9-]{1,19}-[0-9]{4}-[0-9]{6,}$'),
  rail             text NOT NULL CHECK (rail IN ('bkash', 'stripe', 'simulator')),
  currency         char(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
  amount_minor     bigint NOT NULL CHECK (amount_minor > 0),
  net_minor        bigint NOT NULL CHECK (net_minor >= 0),
  tax_minor        bigint NOT NULL CHECK (tax_minor >= 0),
  reason           text NOT NULL CHECK (length(reason) BETWEEN 3 AND 300),
  reference        text NOT NULL CHECK (length(reference) BETWEEN 3 AND 160),
  refunded_at      timestamptz NOT NULL,
  tax              jsonb NOT NULL DEFAULT '{}'::jsonb, -- the original invoice's regime, code, rate and the VAT/GST effect
  created_by       text NOT NULL DEFAULT '',
  created_at       timestamptz NOT NULL,
  CONSTRAINT credit_notes_adds_up CHECK (net_minor + tax_minor = amount_minor)
);
CREATE UNIQUE INDEX credit_notes_number_uq ON billing.credit_notes (number);
CREATE UNIQUE INDEX credit_notes_reference_uq ON billing.credit_notes (tenant_id, invoice_id, reference);
CREATE INDEX credit_notes_invoice_idx ON billing.credit_notes (tenant_id, invoice_id);
CREATE INDEX credit_notes_rail_refunded_idx ON billing.credit_notes (rail, refunded_at);
SELECT platform.enable_tenant_rls('billing.credit_notes');

CREATE TABLE billing.tax_profiles (
  id                     uuid PRIMARY KEY,
  tenant_id              uuid NOT NULL,
  legal_name             text NOT NULL DEFAULT '' CHECK (length(legal_name) <= 200),
  address                text NOT NULL DEFAULT '' CHECK (length(address) <= 500),
  tax_id                 text NOT NULL DEFAULT '' CHECK (length(tax_id) <= 60),
  business_status        text NOT NULL DEFAULT 'unknown' CHECK (business_status IN ('unknown', 'business', 'consumer')),
  withholding_entity     boolean NOT NULL DEFAULT false, -- BD: deducts VAT at source (VDS, s.49)
  australian_establishment boolean NOT NULL DEFAULT false, -- outside AU: the service is provided to an entity in Australia
  declared_at            timestamptz,
  operator_reviewed_at   timestamptz,
  operator_reviewed_by   text,
  operator_note          text CHECK (operator_note IS NULL OR length(operator_note) <= 500),
  version                integer NOT NULL DEFAULT 1,
  created_at             timestamptz NOT NULL,
  updated_at             timestamptz NOT NULL,
  CONSTRAINT tax_profiles_one_per_tenant UNIQUE (tenant_id)
);
SELECT platform.enable_tenant_rls('billing.tax_profiles');

-- 1 from_currency = rate to_currency, as of a date (the report uses the latest rate on or before its end date).
CREATE TABLE billing.fx_rates (
  id            uuid PRIMARY KEY,
  from_currency char(3) NOT NULL CHECK (from_currency ~ '^[A-Z]{3}$'),
  to_currency   char(3) NOT NULL CHECK (to_currency ~ '^[A-Z]{3}$'),
  rate          numeric(18,8) NOT NULL CHECK (rate > 0),
  as_of         date NOT NULL,
  source        text NOT NULL CHECK (length(source) BETWEEN 2 AND 200),
  note          text CHECK (note IS NULL OR length(note) <= 500),
  created_by    text NOT NULL DEFAULT '',
  created_at    timestamptz NOT NULL,
  updated_at    timestamptz NOT NULL,
  CONSTRAINT fx_rates_pair_differs CHECK (from_currency <> to_currency),
  CONSTRAINT fx_rates_uq UNIQUE (from_currency, to_currency, as_of)
);

CREATE TABLE billing.provider_tax_rates (
  provider       text NOT NULL CHECK (length(provider) BETWEEN 1 AND 40),
  mode           text NOT NULL CHECK (mode IN ('simulator', 'test', 'live')),
  key            text NOT NULL CHECK (length(key) BETWEEN 3 AND 200),
  provider_id    text NOT NULL CHECK (length(provider_id) BETWEEN 1 AND 255),
  created_at     timestamptz NOT NULL,
  PRIMARY KEY (provider, mode, key)
);
