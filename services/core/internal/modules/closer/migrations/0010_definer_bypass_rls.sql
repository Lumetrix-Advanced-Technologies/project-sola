-- closer, 2026-12-07 (alpha rehearsal, BUG-0015 follow-up): the Meta connect helpers read tables with FORCED row-level
-- security. In production they belong to the non-superuser owner role, which forced RLS binds too, so without
-- app.bypass_rls they found nothing: Meta's TEST consent page answered "this consent link expired" and the Meta
-- health sweep and ops panel saw no assets. They now set it like the payments and connect helpers (ids and counters
-- only, as before). Forward-only.
ALTER FUNCTION closer.meta_session_route(text, timestamptz) SET app.bypass_rls = 'on';
ALTER FUNCTION closer.meta_due_tenants(timestamptz, int) SET app.bypass_rls = 'on';
ALTER FUNCTION closer.meta_health(timestamptz) SET app.bypass_rls = 'on';
