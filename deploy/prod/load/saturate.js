// Saturation: where does one owletly-core start to queue? A ramp of the two cheapest read-mostly calls a busy shop
// makes all day — the inbox list and a price quote, three to one — from 10 per second up to OWLETLY_LOAD_SATURATE_MAX
// (default 100) over the run, in six equal windows. Every request is tagged with its window (w1 … w6), each window
// has its own p95 sub-metric, so the summary shows latency against load: the knee is the first window whose p95 is
// several times the first's, or whose failures appear. The runner samples the process (CPU, memory) alongside.
//
// Authenticated routes only (no /public bucket in the way; the per-key limits inside /v1 are per minute and far
// above these rates). Run it alone, never together with the other scenarios, and never against production.
import http from 'k6/http';
import { check } from 'k6';
import { BASE, DURATION, signIn, orderableProduct, authed, problem, phone, ADDRESS, TREND_STATS, summary } from './lib.js';
import exec from 'k6/execution';

const MAX = Math.max(10, Math.round(Number(__ENV.OWLETLY_LOAD_SATURATE_MAX) || 100));
const WINDOWS = 6;

// windowDuration(): DURATION split into WINDOWS equal stages (k6 durations as strings).
function windowSeconds() {
  let total = 0;
  for (const m of DURATION.matchAll(/(\d+(?:\.\d+)?)(h|m|s|ms)/g)) {
    total += Number(m[1]) * { h: 3600, m: 60, s: 1, ms: 0.001 }[m[2]];
  }
  return Math.max(5, Math.round((total || 60) / WINDOWS));
}

const WINDOW_S = windowSeconds();
const stages = [];
for (let i = 1; i <= WINDOWS; i++) {
  stages.push({ target: Math.round(10 + ((MAX - 10) * i) / WINDOWS), duration: `${WINDOW_S}s` });
}

const thresholds = { http_req_failed: ['rate<0.05'], checks: ['rate>0.95'] };
for (let i = 1; i <= WINDOWS; i++) {
  thresholds[`http_req_duration{stage:w${i}}`] = ['p(95)<5000']; // the sub-metric is what matters; the bound only flags a stall
  thresholds[`http_reqs{stage:w${i}}`] = ['count>0']; // so the summary carries each window's count and rate
}

export const options = {
  scenarios: {
    saturate: {
      executor: 'ramping-arrival-rate',
      exec: 'mix',
      startRate: 10,
      timeUnit: '1s',
      preAllocatedVUs: 20,
      maxVUs: Math.max(50, MAX * 4),
      stages,
      tags: { scenario: 'saturate' },
    },
  },
  thresholds,
  summaryTrendStats: TREND_STATS,
};

export function setup() {
  const token = signIn().access_token;
  return { token, product: orderableProduct(token) };
}

// handleSummary: each window's rate is its count over its own length, which the summary cannot know on its own (the
// run's duration also holds setup and the graceful stop).
export function handleSummary(data) {
  return summary(data, { windowSeconds: WINDOW_S });
}

export function mix(data) {
  const n = exec.scenario.iterationInTest;
  // the window from the scenario's own clock: the stages are measured from its start, while the instance clock
  // (currentTestRunDuration) also counts setup, so the last requests of each window were once tagged with the next
  const elapsed = (Date.now() - exec.scenario.startTime) / 1000;
  const w = Math.min(WINDOWS, Math.floor(elapsed / WINDOW_S) + 1);
  const tags = { stage: `w${w}` };
  if (n % 4 === 3) {
    const body = {
      channel: 'manual', customer: { name: 'Load Test', phone: phone(n) }, shipping_address: ADDRESS,
      lines: [{ product_id: data.product.id, qty: '1' }], currency: data.product.currency || 'BDT', payment_method: 'cod',
    };
    const res = http.post(`${BASE}/v1/sales/quote`, JSON.stringify(body), authed(data.token, Object.assign({ name: 'sales quote' }, tags)));
    check(res, { 'quote 200': (r) => r.status === 200 }) || console.warn(`quote: ${problem(res)}`);
  } else {
    const res = http.get(`${BASE}/v1/closer/conversations?status=open&limit=50`, authed(data.token, Object.assign({ name: 'inbox list' }, tags)));
    check(res, { 'inbox 200': (r) => r.status === 200 }) || console.warn(`inbox: ${problem(res)}`);
  }
}
