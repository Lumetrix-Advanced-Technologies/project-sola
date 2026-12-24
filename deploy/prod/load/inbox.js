// The closer inbox list: GET /v1/closer/conversations?status=open&limit=50, what the console's inbox asks for on
// every open and every refresh (packages/sdk closer.conversations). One session (setup), 5 requests per second.
import http from 'k6/http';
import { check } from 'k6';
import { BASE, signIn, authed, problem, rate, constantRate, thresholds, TREND_STATS } from './lib.js';

export { handleSummary } from './lib.js';

export const options = {
  scenarios: { inbox: constantRate('inbox', rate('inbox', 5), 'list') },
  thresholds: thresholds({ inbox: 300 }),
  summaryTrendStats: TREND_STATS,
};

export function setup() {
  return { token: signIn().access_token };
}

export function list(data) {
  const res = http.get(`${BASE}/v1/closer/conversations?status=open&limit=50`, authed(data.token, { name: 'inbox list' }));
  check(res, { 'inbox 200': (r) => r.status === 200, 'inbox has rows': (r) => r.status === 200 && Array.isArray(r.json('data')) }) ||
    console.warn(`inbox: ${problem(res)}`);
}
