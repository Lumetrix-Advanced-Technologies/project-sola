-- Audit retention (BUG-0132, 2026-12-12). platform.audit_log stays append-only: its triggers refuse UPDATE and
-- TRUNCATE for everyone and DELETE for everyone but one path, platform.prune_audit_log(cutoff), which ops'
-- daily ops.audit_retention job and the ops.enforce_audit_retention action call. Rows younger than 7 years are never
-- deleted (security.md §6.3: the audit log is kept 7 years): the function caps the cutoff and the trigger checks every
-- row again, so neither a caller's cutoff nor a direct DELETE by the owner can shorten that.
--
-- The trigger lets a DELETE through only when (1) the transaction runs prune_audit_log (it turns owletly.audit_prune
-- on around its DELETE and off again right after), (2) the deleting role is the table's owner (the SECURITY DEFINER
-- function runs as the owner; owletly_app has no DELETE privilege, and setting the GUC itself does not make it the
-- owner) and (3) the row is older than 7 years.
--
-- The function sets the GUC with set_config in its body, NOT with a `SET owletly.audit_prune = 'on'` clause: since
-- PostgreSQL 15 a non-superuser may put a custom parameter into a function's SET clause only with GRANT SET ON
-- PARAMETER, and production migrates as the non-superuser owletly_owner, which holds that grant for app.bypass_rls only
-- (deploy/prod/postgres/init/10-roles.sh, D-1201). A SET clause stopped core-migrate there (BUG-0132 review;
-- TestMigrationsApplyAsNonSuperuserOwner). set_config of a custom parameter needs no grant.

CREATE OR REPLACE FUNCTION platform.audit_log_immutable() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'DELETE' THEN
    IF pg_catalog.current_setting('owletly.audit_prune', true) = 'on'
       AND current_user = pg_catalog.pg_get_userbyid((SELECT c.relowner FROM pg_catalog.pg_class c WHERE c.oid = TG_RELID))
       AND OLD.at < now() - interval '7 years' THEN
      RETURN OLD;
    END IF;
  END IF;
  RAISE EXCEPTION 'platform.audit_log is append-only';
END
$$;

CREATE OR REPLACE FUNCTION platform.prune_audit_log(p_cutoff timestamptz) RETURNS bigint
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
  n bigint;
BEGIN
  IF p_cutoff IS NULL THEN
    RAISE EXCEPTION 'platform.prune_audit_log: cutoff is required';
  END IF;
  -- transaction-local, and off again before returning: the GUC never outlives this DELETE (an error aborts the
  -- transaction or rolls back the caller's savepoint, which undoes the set_config too)
  PERFORM pg_catalog.set_config('owletly.audit_prune', 'on', true);
  DELETE FROM platform.audit_log WHERE at < least(p_cutoff, now() - interval '7 years');
  GET DIAGNOSTICS n = ROW_COUNT;
  PERFORM pg_catalog.set_config('owletly.audit_prune', 'off', true);
  RETURN n;
END
$$;
COMMENT ON FUNCTION platform.prune_audit_log(timestamptz) IS
  'Deletes audit rows older than the cutoff, never younger than 7 years (BUG-0132; ops.audit_retention)';
REVOKE ALL ON FUNCTION platform.prune_audit_log(timestamptz) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION platform.prune_audit_log(timestamptz) TO owletly_app;
