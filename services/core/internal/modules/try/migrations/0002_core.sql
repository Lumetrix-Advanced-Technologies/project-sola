-- owletly try: assets, share links and viewer sessions.
-- Conventions (data-model §3): uuid v7 keys generated in Go, tenant_id right after id, every tenant table
-- enrolled in forced RLS, timestamps written from Deps.Clock (no DB defaults, so fixed-clock tests are exact).
-- product_id / contact_id point into stock / crm: no cross-schema foreign keys (contract §4 rule 2).

-- ---------------------------------------------------------------------------------------------------
-- assets: one row per 3D model / 360 image / overlay of a product (URL-based; the file lives on the
-- merchant's CDN). status: processing -> ready | failed (URL probe, see jobs.go); ready <-> failed on re-check.
-- ---------------------------------------------------------------------------------------------------
CREATE TABLE try.assets (
  id            uuid PRIMARY KEY,
  tenant_id     uuid        NOT NULL,
  product_id    uuid        NOT NULL,
  kind          text        NOT NULL
                CHECK (kind IN ('glb', 'usdz', 'image360', 'face_overlay', 'wrist_overlay', 'ear_overlay')),
  name          text        NOT NULL DEFAULT '' CHECK (length(name) <= 120),
  url           text        NOT NULL CHECK (length(url) BETWEEN 12 AND 2048),
  poster_url    text        CHECK (poster_url IS NULL OR length(poster_url) BETWEEN 12 AND 2048),
  metadata      jsonb       NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(metadata) = 'object'),
  status        text        NOT NULL DEFAULT 'processing' CHECK (status IN ('ready', 'processing', 'failed')),
  status_reason text        NOT NULL DEFAULT '' CHECK (length(status_reason) <= 300),
  size_bytes    bigint      CHECK (size_bytes IS NULL OR size_bytes >= 0),
  content_type  text        NOT NULL DEFAULT '' CHECK (length(content_type) <= 120),
  position      integer     NOT NULL DEFAULT 0 CHECK (position >= 0),
  checked_at    timestamptz,
  created_by    text        NOT NULL DEFAULT '',
  version       integer     NOT NULL DEFAULT 1,
  created_at    timestamptz NOT NULL,
  updated_at    timestamptz NOT NULL
);
CREATE INDEX assets_product_idx ON try.assets (tenant_id, product_id, position, created_at, id);
CREATE INDEX assets_status_idx  ON try.assets (tenant_id, status, created_at, id);
-- the same file may serve two kinds (a glb can also be a face overlay), but never twice as the same kind
CREATE UNIQUE INDEX assets_url_uq ON try.assets (tenant_id, product_id, kind, md5(url));
SELECT platform.enable_tenant_rls('try.assets');

-- ---------------------------------------------------------------------------------------------------
-- share_links: the signed public links customers open (/try/<token>). The token is a pure function of
-- (id, tenant, expires_at) and OWLETLY_LINK_SECRET and is never stored; token_hash is a defence-in-depth check.
-- ---------------------------------------------------------------------------------------------------
CREATE TABLE try.share_links (
  id             uuid PRIMARY KEY,
  tenant_id      uuid        NOT NULL,
  product_id     uuid        NOT NULL,
  contact_id     uuid,
  token_hash     text        NOT NULL CHECK (length(token_hash) = 64),
  label          text        NOT NULL DEFAULT '' CHECK (length(label) <= 200),
  channel        text        NOT NULL DEFAULT 'web',
  expires_at     timestamptz NOT NULL,
  revoked_at     timestamptz,
  revoked_reason text        NOT NULL DEFAULT '' CHECK (length(revoked_reason) <= 200),
  opened_at      timestamptz,
  last_viewed_at timestamptz,
  views_count    integer     NOT NULL DEFAULT 0 CHECK (views_count >= 0),
  created_by     text        NOT NULL DEFAULT '',
  created_at     timestamptz NOT NULL,
  updated_at     timestamptz NOT NULL
);
CREATE UNIQUE INDEX share_links_token_uq ON try.share_links (tenant_id, token_hash);
CREATE INDEX share_links_created_idx ON try.share_links (tenant_id, created_at DESC, id DESC);
CREATE INDEX share_links_product_idx ON try.share_links (tenant_id, product_id, created_at DESC, id DESC);
CREATE INDEX share_links_contact_idx ON try.share_links (tenant_id, contact_id) WHERE contact_id IS NOT NULL;
CREATE INDEX share_links_expiry_idx  ON try.share_links (tenant_id, expires_at);
SELECT platform.enable_tenant_rls('try.share_links');

-- ---------------------------------------------------------------------------------------------------
-- sessions: one row per viewing visit of a share link (analytics). No PII: the device class and OS come
-- from the User-Agent, the IP is never stored. link_id has no foreign key on purpose: purging old links
-- must not erase the analytics of the product (sessions have their own retention).
-- ---------------------------------------------------------------------------------------------------
CREATE TABLE try.sessions (
  id            uuid PRIMARY KEY,
  tenant_id     uuid        NOT NULL,
  link_id       uuid        NOT NULL,
  product_id    uuid        NOT NULL,
  started_at    timestamptz NOT NULL,
  last_event_at timestamptz NOT NULL,
  duration_ms   integer     NOT NULL DEFAULT 0 CHECK (duration_ms >= 0),
  ar_launched   boolean     NOT NULL DEFAULT false,
  ar_launches   integer     NOT NULL DEFAULT 0 CHECK (ar_launches >= 0),
  rotations     integer     NOT NULL DEFAULT 0 CHECK (rotations >= 0),
  cta_clicked   boolean     NOT NULL DEFAULT false,
  cta_clicks    integer     NOT NULL DEFAULT 0 CHECK (cta_clicks >= 0),
  converted     boolean     NOT NULL DEFAULT false,
  converted_at  timestamptz,
  device        text        NOT NULL DEFAULT 'unknown' CHECK (device IN ('mobile', 'tablet', 'desktop', 'unknown')),
  os            text        NOT NULL DEFAULT 'other' CHECK (os IN ('ios', 'android', 'windows', 'macos', 'linux', 'other'))
);
CREATE INDEX sessions_started_idx ON try.sessions (tenant_id, started_at DESC, id DESC);
CREATE INDEX sessions_product_idx ON try.sessions (tenant_id, product_id, started_at DESC);
CREATE INDEX sessions_link_idx    ON try.sessions (tenant_id, link_id, started_at DESC);
-- conversion attribution looks for the latest session of a link that clicked the CTA and has not converted yet
CREATE INDEX sessions_open_cta_idx ON try.sessions (tenant_id, link_id, started_at DESC) WHERE cta_clicked AND NOT converted;
SELECT platform.enable_tenant_rls('try.sessions');
