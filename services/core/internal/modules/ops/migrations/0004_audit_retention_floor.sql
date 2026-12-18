-- owletly ops 0004 (2026-12-12, BUG-0132): audit_retention_days is at least 7 years (2555 days; security.md §6.3).
-- The schema used to allow 30..3650, and platform.prune_audit_log never deletes rows younger than 7 years. A stored ops
-- layer holding a shorter value would make EVERY later write of the layer fail validation (422 settings_invalid on
-- audit_retention_days), PUT /ops/v1/maintenance included, since it merges into the same layer; and the console would
-- show a retention that is not applied. Such a value is raised to 2555 here (the module also reads anything shorter as
-- 2555), and the old value is kept in the audit log (action ops.settings.audit_retention_raised, before = the old
-- value). ops has no tenant layers (putSettings refuses them); any layer of module ops is covered anyway. Idempotent;
-- returns the number of layers changed (re-runnable: SELECT ops.raise_audit_retention_floor();).
CREATE FUNCTION ops.raise_audit_retention_floor() RETURNS int
LANGUAGE plpgsql AS $$
DECLARE
  n int := 0;
  r record;
BEGIN
  FOR r IN SELECT tenant_id, data -> 'audit_retention_days' AS days FROM platform.module_settings
           WHERE module_id = 'ops'
             AND jsonb_typeof(data -> 'audit_retention_days') = 'number'
             AND (data ->> 'audit_retention_days')::numeric < 2555
           FOR UPDATE
  LOOP
    INSERT INTO platform.audit_log (id, tenant_id, actor_type, actor_id, actor_name, action, resource, resource_id, before, after, at)
    VALUES (gen_random_uuid(), r.tenant_id, 'system', 'migration:ops/0004_audit_retention_floor', 'migration',
            'ops.settings.audit_retention_raised', 'platform.module_settings',
            'ops:' || coalesce(r.tenant_id::text, 'global'),
            jsonb_build_object('audit_retention_days', r.days),
            jsonb_build_object('audit_retention_days', 2555,
                               'reason', 'audit log is kept at least 7 years (security.md §6.3, BUG-0132)'),
            now());
    UPDATE platform.module_settings s
       SET data = jsonb_set(s.data, '{audit_retention_days}', '2555'::jsonb), version = s.version + 1,
           updated_by = 'migration:ops/0004_audit_retention_floor', updated_at = now()
     WHERE s.module_id = 'ops' AND s.tenant_id IS NOT DISTINCT FROM r.tenant_id;
    n := n + 1;
  END LOOP;
  RETURN n;
END
$$;
SELECT ops.raise_audit_retention_floor();
