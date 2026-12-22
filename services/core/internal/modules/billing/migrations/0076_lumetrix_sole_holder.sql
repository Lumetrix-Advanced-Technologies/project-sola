-- owletly billing 0076 (2026-12-22, D-1675, ADR-0028): Lumetrix is Owletly's sole owner, seller of record and invoice
-- issuer in every market. The holder entity `patihash` (D-545 to D-548: the bKash and Nagad merchant accounts' holder and
-- the Bangladesh rail's issuer) no longer exists in the model: every settlement account (bkash, nagad, stripe) belongs to
-- the ONE holder `lumetrix`. This file moves the stored data, forward-only and in one transaction:
--
--   token_buckets.holder         patihash -> lumetrix (the deferred-revenue owner of paid packs, ADR-0027 §9)
--   invoices.legal_issuer.entity patiHash -> Lumetrix (the internal entity of the invoice snapshot; the public name on the
--                                snapshot, "Lumetrix · Owletly team", was never patiHash: B-01)
--   revenue_months.totals        the closed-month snapshots' holder / holder_entity values (a closed month is history: its
--                                rows are relabelled, never merged or recomputed; account rows and the total are unchanged)
--   module_settings (billing)    issuer_bd.entity / issuer_intl.entity patiHash -> Lumetrix in every stored layer
--   token_buckets CHECK          holder IN ('lumetrix')
--
-- The counts are logged (RAISE NOTICE) and, when anything moved, written to one platform.audit_log row (action
-- billing.holder.lumetrix_sole_owner, after = the counts), so the deploy log and the audit trail both say how many rows
-- moved. The audit log itself is append-only: past events keep the holder values they were written with. The helper
-- function exists only for the duration of this file (dropped at the end: nothing callable is left behind). Idempotent:
-- re-running the file moves nothing and writes no audit row. Applied migrations are never edited.

CREATE OR REPLACE FUNCTION billing.adopt_sole_holder_lumetrix() RETURNS jsonb
LANGUAGE plpgsql AS $$
DECLARE
  n_buckets  int;
  n_invoices int;
  n_months   int;
  n_layers   int;
  counts     jsonb;
BEGIN
  UPDATE billing.token_buckets SET holder = 'lumetrix', updated_at = now() WHERE holder = 'patihash';
  GET DIAGNOSTICS n_buckets = ROW_COUNT;

  UPDATE billing.invoices
     SET legal_issuer = jsonb_set(legal_issuer, '{entity}', '"Lumetrix"'::jsonb, false), updated_at = now()
   WHERE lower(coalesce(legal_issuer ->> 'entity', '')) = 'patihash';
  GET DIAGNOSTICS n_invoices = ROW_COUNT;

  -- jsonb renders a pair as "key": "value"; both spellings of the holder are replaced wherever they occur in the snapshot
  UPDATE billing.revenue_months
     SET totals = replace(replace(totals::text, '"holder": "patihash"', '"holder": "lumetrix"'),
                          '"holder_entity": "patiHash"', '"holder_entity": "Lumetrix"')::jsonb
   WHERE totals::text LIKE '%"holder": "patihash"%' OR totals::text LIKE '%"holder_entity": "patiHash"%';
  GET DIAGNOSTICS n_months = ROW_COUNT;

  UPDATE platform.module_settings s
     SET data = CASE WHEN lower(coalesce(s.data #>> '{issuer_bd,entity}', '')) = 'patihash'
                     THEN jsonb_set(s.data, '{issuer_bd,entity}', '"Lumetrix"'::jsonb, false) ELSE s.data END,
         version = s.version + 1, updated_by = 'migration:billing/0076_lumetrix_sole_holder', updated_at = now()
   WHERE s.module_id = 'billing'
     AND (lower(coalesce(s.data #>> '{issuer_bd,entity}', '')) = 'patihash'
          OR lower(coalesce(s.data #>> '{issuer_intl,entity}', '')) = 'patihash');
  GET DIAGNOSTICS n_layers = ROW_COUNT;
  UPDATE platform.module_settings s
     SET data = jsonb_set(s.data, '{issuer_intl,entity}', '"Lumetrix"'::jsonb, false)
   WHERE s.module_id = 'billing' AND lower(coalesce(s.data #>> '{issuer_intl,entity}', '')) = 'patihash';

  counts := jsonb_build_object('token_buckets', n_buckets, 'invoices', n_invoices, 'revenue_months', n_months,
                               'settings_layers', n_layers, 'holder', 'lumetrix');
  RAISE NOTICE 'billing 0076: holder patihash -> lumetrix: token_buckets %, invoices %, revenue_months %, settings layers % (D-1675)',
    n_buckets, n_invoices, n_months, n_layers;
  IF n_buckets + n_invoices + n_months + n_layers > 0 THEN
    INSERT INTO platform.audit_log (id, tenant_id, actor_type, actor_id, actor_name, action, resource, resource_id, before, after, at)
    VALUES (gen_random_uuid(), NULL, 'system', 'migration:billing/0076_lumetrix_sole_holder', 'migration',
            'billing.holder.lumetrix_sole_owner', 'billing.holder', 'lumetrix',
            jsonb_build_object('holders', jsonb_build_array('patihash', 'lumetrix')), counts, now());
  END IF;
  RETURN counts;
END
$$;
SELECT billing.adopt_sole_holder_lumetrix();
DROP FUNCTION billing.adopt_sole_holder_lumetrix();

-- the only holder (0072 allowed patihash | lumetrix); the inline column CHECK of 0072 is named by PostgreSQL
DO $$
DECLARE
  c text;
BEGIN
  SELECT conname INTO c FROM pg_constraint
   WHERE conrelid = 'billing.token_buckets'::regclass AND contype = 'c' AND pg_get_constraintdef(oid) LIKE '%holder%patihash%';
  IF c IS NOT NULL THEN
    EXECUTE format('ALTER TABLE billing.token_buckets DROP CONSTRAINT %I', c);
  END IF;
END $$;
ALTER TABLE billing.token_buckets DROP CONSTRAINT IF EXISTS token_buckets_holder_check;
ALTER TABLE billing.token_buckets ADD CONSTRAINT token_buckets_holder_check CHECK (holder IS NULL OR holder IN ('lumetrix'));
