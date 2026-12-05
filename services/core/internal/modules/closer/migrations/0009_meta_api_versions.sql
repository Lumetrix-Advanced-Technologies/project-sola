-- closer, 2026-12-05 minor fixes: Meta API version expiry warnings (meta.md §2). Forward-only, additive.
--
-- The daily job closer.meta_api_versions grades every Meta API version owletly uses (the pin, the platform-wide and
-- workspace settings of closer and pulse, the Meta app's api_version in connect) against Meta's announced or
-- estimated expiry per family (Graph API about 2 years, Marketing API about 12 months). Each threshold it reaches
-- (90, 30, 7 days before; 0 = expired) is announced ONCE: a row here, then the event
-- closer.meta_api_version.expiry_warned (platform-wide). A new expiry date (an estimate replaced by Meta's date) warns
-- again. GLOBAL table (no tenant data): no tenant_id, no RLS.
CREATE TABLE closer.meta_api_version_warnings (
  version      text NOT NULL CHECK (version ~ '^v[0-9]{1,2}\.[0-9]{1,2}$'),
  family       text NOT NULL CHECK (family IN ('graph','marketing')),
  threshold    int  NOT NULL CHECK (threshold IN (0, 7, 30, 90)),
  expires_on   date NOT NULL,
  announced    boolean NOT NULL,             -- Meta's date (true) or owletly's conservative estimate
  days_left    int  NOT NULL,
  sources      text[] NOT NULL DEFAULT '{}', -- which settings use the version (no tenant ids)
  warned_at    timestamptz NOT NULL,
  PRIMARY KEY (version, family, threshold, expires_on)
);
COMMENT ON TABLE closer.meta_api_version_warnings IS 'Meta API version expiry warnings already announced (global; versions and dates only).';
