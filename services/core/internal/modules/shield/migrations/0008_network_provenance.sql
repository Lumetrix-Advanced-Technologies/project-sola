-- owletly shield (P2v, 2026-12-07; D-746, NEW-13): the shared network learns only from orders taken on Owletly's own
-- surfaces (closer conversations, checkout links, live sessions, POS, manual and web orders) and, when the merchant
-- shows the network notice on it, the merchant's own WooCommerce shop. Outcomes and placements of orders imported from
-- Shopify, Daraz, Amazon, the Meta catalog, Whop, Google or any other platform channel stay merchant-local: the
-- platforms' terms (Shopify API terms 2026-02-27, Amazon's data-protection policy, Meta's platform terms) let their
-- data serve that merchant only. Before this migration shield contributed every participating tenant's outcomes with no
-- channel filter.
--
-- shield.order_origins records, per order shield learned from (an outcome or an assessment), where the order came from
-- and whether it may reach the network. A row is written with every new outcome or assessment; orders recorded before
-- this migration are classified by the job shield.network_provenance (hourly, and once at start-up), which asks sales
-- for the order and withdraws the network rows of every order that may not be there (shield.net_withdraw_orders). The
-- network keys orders by HMAC(pepper, order id), which SQL cannot compute, so the withdrawal runs in Go.

CREATE TABLE shield.order_origins (
  tenant_id     uuid NOT NULL REFERENCES platform.tenants(id),
  order_id      uuid NOT NULL,                       -- sales order (no FK across schemas, D-048)
  origin        text NOT NULL CHECK (origin ~ '^[a-z][a-z0-9_]{0,39}$'), -- 'owletly' or the platform id ('shopify', ...); 'unknown' when sales no longer has it
  network       boolean NOT NULL,                    -- may this order's outcome and placement reach the network
  classified_by text NOT NULL CHECK (classified_by IN ('event','assessment','backfill','provenance','seed')),
  withdrawn     bigint NOT NULL DEFAULT 0,           -- network rows withdrawn for this order (provenance job)
  created_at    timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, order_id)
);
SELECT platform.enable_tenant_rls('shield.order_origins');
COMMENT ON TABLE shield.order_origins IS 'Provenance of the orders shield learned from: only Owletly-native (and noticed WooCommerce) orders reach the network (P2v, D-746).';

-- Withdraws one contributor's network rows (outcomes and placements) of the given orders. Ids and counts only.
CREATE FUNCTION shield.net_withdraw_orders(p_contributor text, p_order_keys text[])
RETURNS bigint
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE a bigint; b bigint;
BEGIN
  DELETE FROM shield.network_outcomes WHERE contributor_hmac = p_contributor AND order_key = ANY(p_order_keys); GET DIAGNOSTICS a = ROW_COUNT;
  DELETE FROM shield.network_orders WHERE contributor_hmac = p_contributor AND order_key = ANY(p_order_keys); GET DIAGNOSTICS b = ROW_COUNT;
  RETURN a + b;
END $$;
REVOKE ALL ON FUNCTION shield.net_withdraw_orders(text, text[]) FROM PUBLIC;

-- Workspaces holding outcomes or network-recorded assessments whose order is not classified yet (the provenance job's
-- work list). Tenant ids and counts only.
CREATE FUNCTION shield.provenance_due()
RETURNS TABLE (tenant_id uuid, pending bigint)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET app.bypass_rls = 'on' AS $$
  SELECT t.tenant_id, count(*) FROM (
    SELECT o.tenant_id, o.order_id FROM shield.local_outcomes o
     WHERE NOT EXISTS (SELECT 1 FROM shield.order_origins g WHERE g.tenant_id = o.tenant_id AND g.order_id = o.order_id)
    UNION
    SELECT a.tenant_id, a.order_id FROM shield.assessments a
     WHERE a.trigger IN ('order','port')
       AND NOT EXISTS (SELECT 1 FROM shield.order_origins g WHERE g.tenant_id = a.tenant_id AND g.order_id = a.order_id)
  ) t GROUP BY t.tenant_id ORDER BY t.tenant_id
$$;
REVOKE ALL ON FUNCTION shield.provenance_due() FROM PUBLIC;
-- EXECUTE for owletly_app is granted by the migration runner (GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA shield).
