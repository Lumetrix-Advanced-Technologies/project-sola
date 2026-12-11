-- connect, 2026-12-07 (alpha rehearsal, BUG-0015 follow-up): the landing-link helpers of 0007 read tables with FORCED
-- row-level security without app.bypass_rls, unlike connect's other SECURITY DEFINER helpers, so in production (a
-- non-superuser owner) a landing link resolved to nothing and the landing sweep found no work. Forward-only.
ALTER FUNCTION connect.route_landing(text) SET app.bypass_rls = 'on';
ALTER FUNCTION connect.landing_due(text[], int) SET app.bypass_rls = 'on';
