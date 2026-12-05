-- owletly connect 0007 (follow-up 2026-12-04): stable catalog landing links. Meta catalog and Google Merchant Center
-- products link to the shop's own checkout (offsite checkout). A checkout link is single-use and expires (checkout's
-- max_link_ttl_hours, 90 days), so publishing one into a public catalog broke after the first buyer (later shoppers
-- saw that buyer's order page) and after 90 days. A landing link is a stable, non-expiring URL per (connection,
-- product) — /public/v1/connect/l/<slug>?v=<variant> — that issues a fresh checkout link for each visitor.
CREATE TABLE connect.landing_links (
  id                  uuid PRIMARY KEY,
  tenant_id           uuid NOT NULL REFERENCES platform.tenants(id),
  connection_id       uuid NOT NULL REFERENCES connect.connections(id),
  product_id          uuid NOT NULL, -- the template / standalone product (stock; no FK, D-048)
  slug                text NOT NULL UNIQUE CHECK (slug ~ '^[A-Za-z0-9_-]{22}$'), -- 128 random bits; public, not a credential
  external_listing_id text NOT NULL DEFAULT '',
  published_at        timestamptz,  -- the channel accepted a listing carrying this link
  visits              bigint NOT NULL DEFAULT 0 CHECK (visits >= 0),
  last_visit_at       timestamptz,
  created_at          timestamptz NOT NULL,
  UNIQUE (tenant_id, connection_id, product_id)
);
CREATE INDEX landing_links_listing_idx ON connect.landing_links (connection_id, external_listing_id);
SELECT platform.enable_tenant_rls('connect.landing_links');
COMMENT ON TABLE connect.landing_links IS 'Stable catalog landing links (Meta catalog, Google): each visit gets its own checkout link';

-- The public landing route knows only the slug: its tenant, connection and product (ids only).
CREATE FUNCTION connect.route_landing(p_slug text)
RETURNS TABLE (tenant_id uuid, connection_id uuid, product_id uuid)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
  SELECT l.tenant_id, l.connection_id, l.product_id FROM connect.landing_links l WHERE l.slug = p_slug
$$;

-- Listings published to a landing-link platform that do not carry a published landing link yet (published before
-- 2026-12-04 with a single-use checkout link): the sweep re-publishes them (ids only).
CREATE FUNCTION connect.landing_due(p_platforms text[], p_limit int)
RETURNS TABLE (tenant_id uuid, connection_id uuid, product_id uuid)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
  SELECT DISTINCT ON (l.connection_id, l.external_listing_id) l.tenant_id, l.connection_id, l.product_id
    FROM connect.listing_links l JOIN connect.connections c ON c.id = l.connection_id
   WHERE c.platform = ANY(p_platforms) AND c.status = 'active' AND NOT c.ops_killed
     AND l.status = 'linked' AND l.match_method = 'published' AND l.product_id IS NOT NULL
     AND NOT EXISTS (SELECT 1 FROM connect.landing_links k WHERE k.connection_id = l.connection_id
                       AND k.external_listing_id = l.external_listing_id AND k.published_at IS NOT NULL)
   ORDER BY l.connection_id, l.external_listing_id, l.created_at
   LIMIT p_limit
$$;
REVOKE ALL ON FUNCTION connect.route_landing(text) FROM PUBLIC;
REVOKE ALL ON FUNCTION connect.landing_due(text[], int) FROM PUBLIC;
-- EXECUTE for owletly_app is granted by the migration runner (GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA connect).
