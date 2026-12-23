// Shield Assess: POST /v1/shield/simulate — the full assessment of a would-be COD order (the score, the network's
// history of the hashed phone, the decision and any advance fee) without persisting it: the same path
// contracts.Risk.Assess takes for a real order, minus the write. One session, a different phone number every time
// so the network lookups are not one cached row, 2 requests per second.
import http from 'k6/http';
import { check } from 'k6';
import { BASE, signIn, authed, problem, phone, ADDRESS, rate, constantRate, thresholds, TREND_STATS } from './lib.js';
import exec from 'k6/execution';

export { handleSummary } from './lib.js';

export const options = {
  scenarios: { assess: constantRate('assess', rate('assess', 2), 'assess') },
  thresholds: thresholds({ assess: 300 }),
  summaryTrendStats: TREND_STATS,
};

export function setup() {
  return { token: signIn().access_token };
}

export function assess(data) {
  const n = exec.scenario.iterationInTest;
  const amount = 50000 + (n % 20) * 10000;
  const body = {
    phone: phone(n * 7919),
    amount_minor: amount,
    total_minor: amount,
    delivery_charge_minor: 7000,
    currency: 'BDT',
    district: ADDRESS.district,
    address: ADDRESS,
    channel: 'manual',
    prepaid: false,
  };
  const res = http.post(`${BASE}/v1/shield/simulate`, JSON.stringify(body), authed(data.token, { name: 'shield simulate' }));
  check(res, { 'assess 200': (r) => r.status === 200, 'assess decided': (r) => r.status === 200 && !!r.json('assessment.decision') }) ||
    console.warn(`assess: ${problem(res)}`);
}
