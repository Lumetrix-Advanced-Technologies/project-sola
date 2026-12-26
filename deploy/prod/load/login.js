// Sign-in: POST /public/v1/identity/auth/login at a modest constant rate, rotating through the load accounts. The
// cost is argon2id (64 MiB, per attempt), so this is the one route whose latency is dominated by CPU, not the
// database: the p95 here sizes the sign-in alert and the gate's memory (deploy.md §4.2).
//
// Rate: 0.4 per second (24 per minute) by default — under the edge's 30 per minute per client (security.md §2.1) and,
// spread over four addresses, under identity's 10 per minute per address. Raise OWLETLY_LOAD_RATE_LOGIN only with more
// addresses in OWLETLY_LOAD_EMAILS. Wrong passwords are never sent: they would count toward the lockout (beta E6).
import { login, EMAILS, PASSWORD, TENANT, rate, constantRate, thresholds, TREND_STATS } from './lib.js';
import exec from 'k6/execution';

export { handleSummary } from './lib.js';

export const options = {
  scenarios: { login: constantRate('login', rate('login', 0.4), 'signIn') },
  thresholds: thresholds({ login: 1500 }),
  summaryTrendStats: TREND_STATS,
};

export function signIn() {
  const email = EMAILS[exec.scenario.iterationInTest % EMAILS.length];
  login(email, PASSWORD, TENANT, { name: 'login' });
}
