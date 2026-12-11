import { createErrorTrail } from '@owletly/sdk/modules/notify'

/**
 * The console's recent errors, sent with a feedback report (D-1127: the automatic triage attaches context): the last
 * ten failed API calls (codes, request ids, paths; never a query string or a body) and uncaught script errors. The
 * API client's fetch goes through it (app/owletly.ts); the window's errors are recorded from start-up.
 */
export const errorTrail = createErrorTrail(10)

if (typeof window !== 'undefined') errorTrail.listen(window)
