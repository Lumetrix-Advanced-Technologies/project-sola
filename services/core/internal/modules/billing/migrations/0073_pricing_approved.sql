-- owletly billing 0073 (2026-12-11; founders' answers Q-T1 to Q-T7, D-1130 to D-1136: the v2 catalogue is approved).
--
--   payment_refunds.reason   + 'pack_unused': an untouched token pack refunded on the owner's request within 3 business
--                            days of its purchase (D-1133). The money goes back to the wallet or card that paid, like a
--                            duplicate payment (job billing.refund; Nagad by an operator in its panel).
--   subscription_items       + quantity (default 1): the modular envelope now also carries product TIERS bought by a
--                            workspace (ADR-0027 §3, one item per tier), and an add-on is bought in a number (extra seats,
--                            POS outlets).
--   stored settings          a `pricing` override saved in a billing settings layer before this migration (in Ops →
--                            Pricing while v2 was a proposal) is superseded by the founders' approved catalogue (the
--                            default, kb/product/pricing-v2.json v2.1): the key is removed from the layer, and the removed
--                            value is kept in the audit log (action billing.settings.pricing_superseded, before = the old
--                            value) so an operator can re-apply an edit deliberately. Idempotent; returns the number of
--                            layers changed (SELECT billing.supersede_pricing_overrides();).
--
-- Applied migrations are never edited.

ALTER TABLE billing.payment_refunds DROP CONSTRAINT payment_refunds_reason_check;
ALTER TABLE billing.payment_refunds ADD CONSTRAINT payment_refunds_reason_check
  CHECK (reason IN ('duplicate_subscription', 'closed_invoice', 'pack_unused'));

ALTER TABLE billing.subscription_items
  ADD COLUMN quantity integer NOT NULL DEFAULT 1 CHECK (quantity BETWEEN 1 AND 1000);

CREATE FUNCTION billing.supersede_pricing_overrides() RETURNS int
LANGUAGE plpgsql AS $$
DECLARE
  n int := 0;
  r record;
BEGIN
  FOR r IN SELECT module_id, tenant_id, data -> 'pricing' AS pricing FROM platform.module_settings
           WHERE module_id = 'billing' AND data ? 'pricing' FOR UPDATE
  LOOP
    INSERT INTO platform.audit_log (id, tenant_id, actor_type, actor_id, actor_name, action, resource, resource_id, before, after, at)
    VALUES (gen_random_uuid(), r.tenant_id, 'system', 'migration:billing/0073_pricing_approved', 'migration',
            'billing.settings.pricing_superseded', 'platform.module_settings',
            'billing:' || coalesce(r.tenant_id::text, 'global'),
            jsonb_build_object('pricing', r.pricing),
            jsonb_build_object('pricing', 'default (kb/product/pricing-v2.json v2.1, approved by the founders 2026-12-11, D-1130 to D-1136)'),
            now());
    UPDATE platform.module_settings s
       SET data = s.data - 'pricing', version = s.version + 1,
           updated_by = 'migration:billing/0073_pricing_approved', updated_at = now()
     WHERE s.module_id = r.module_id AND s.tenant_id IS NOT DISTINCT FROM r.tenant_id;
    n := n + 1;
  END LOOP;
  RETURN n;
END
$$;
SELECT billing.supersede_pricing_overrides();
