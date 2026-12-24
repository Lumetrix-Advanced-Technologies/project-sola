// The shopper's checkout, as apps/checkout drives it: the page (GET /public/v1/checkout/links/{token}) and its quote
// (POST …/quote) while the shopper fills the form, then the submit (POST …/submit: an order, its shield assessment
// and the events behind it). Setup signs in once and creates the links through the staff API (POST /v1/checkout/links):
// a handful the "page" scenario browses again and again, and one per planned submit, because a checkout link is spent
// by its order (max_uses 1). Each submit therefore creates one real order in the workspace: run it against the dev
// seed or a rehearsal, never a workspace anyone cares about.
//
// Rates: page 2 per second (a GET and a quote each); submit 0.5 per second by default (30 orders a minute) — the
// rehearsal profile of run.sh lowers it to 0.05, under the edge's 30 submits per 10 minutes per client
// (security.md §2.1). Both share core's /public/v1 per-IP bucket (httpx.DefaultPublicRate: 300 per minute, burst 60;
// the 60 per minute in security.md §9's table is the older figure): 2 × 2 + 0.5 = 4.5 per second = 270 per minute,
// so a higher page rate against one address starts measuring the limiter instead.
import http from 'k6/http';
import { check, fail } from 'k6';
import { BASE, DURATION, signIn, orderableProduct, authed, params, problem, phone, ADDRESS, rate, constantRate, thresholds, TREND_STATS } from './lib.js';
import exec from 'k6/execution';

export { handleSummary } from './lib.js';

const PAGE_RATE = rate('checkout_page', 2);
const SUBMIT_RATE = rate('checkout_submit', 0.5);
const BROWSE_LINKS = 5;

export const options = {
  scenarios: {
    checkout_page: constantRate('checkout_page', PAGE_RATE, 'page'),
    checkout_submit: constantRate('checkout_submit', SUBMIT_RATE, 'submit'),
  },
  thresholds: thresholds({ checkout_page: 300, checkout_submit: 1000 }),
  summaryTrendStats: TREND_STATS,
};

// seconds(d): a k6 duration ("60s", "2m", "1h30m") in seconds.
function seconds(d) {
  let total = 0;
  for (const m of d.matchAll(/(\d+(?:\.\d+)?)(h|m|s|ms)/g)) {
    total += Number(m[1]) * { h: 3600, m: 60, s: 1, ms: 0.001 }[m[2]];
  }
  return total || 60;
}

function createLink(token, product, note) {
  const body = { cart: [{ product_id: product.id, qty: '1' }], channel: 'manual', ttl_minutes: 180, note };
  const res = http.post(`${BASE}/v1/checkout/links`, JSON.stringify(body), authed(token, { name: 'setup create link' }));
  if (res.status !== 201) {
    fail(`create checkout link: ${problem(res)}`);
  }
  const url = res.json('url') || '';
  return url.slice(url.lastIndexOf('/') + 1);
}

export function setup() {
  const token = signIn().access_token;
  const product = orderableProduct(token);
  // one link per planned submit, with a margin for the arrival jitter; capped so a long run cannot flood the table
  const planned = Math.min(500, Math.ceil(SUBMIT_RATE * seconds(DURATION) * 1.2) + 3);
  const browse = [];
  const submit = [];
  for (let i = 0; i < BROWSE_LINKS; i++) {
    browse.push(createLink(token, product, 'k6 load: browsed'));
  }
  for (let i = 0; i < planned; i++) {
    submit.push(createLink(token, product, 'k6 load: submitted'));
  }
  return { product, browse, submit };
}

function order(product, n) {
  return {
    name: 'Load Shopper',
    phone: phone(n * 104729),
    address: ADDRESS,
    lines: [{ product_id: product.id, qty: '1' }],
    payment_method: 'cod',
  };
}

export function page(data) {
  const n = exec.scenario.iterationInTest;
  const token = data.browse[n % data.browse.length];
  const res = http.get(`${BASE}/public/v1/checkout/links/${token}`, params({}, { name: 'checkout page' }));
  check(res, { 'page 200': (r) => r.status === 200 }) || console.warn(`page: ${problem(res)}`);
  const q = http.post(`${BASE}/public/v1/checkout/links/${token}/quote`, JSON.stringify(order(data.product, n)),
    params({}, { name: 'checkout quote' }));
  check(q, { 'quote 200': (r) => r.status === 200, 'quote has a total': (r) => r.status === 200 && r.json('totals.total_minor') > 0 }) ||
    console.warn(`quote: ${problem(q)}`);
}

export function submit(data) {
  const n = exec.scenario.iterationInTest;
  if (n >= data.submit.length) {
    return; // more arrivals than links: the setup's margin was not enough; the table says so (fewer requests)
  }
  const res = http.post(`${BASE}/public/v1/checkout/links/${data.submit[n]}/submit`, JSON.stringify(order(data.product, n)),
    params({}, { name: 'checkout submit' }));
  check(res, { 'submit 201': (r) => r.status === 201, 'submit made an order': (r) => r.status === 201 && !!r.json('order_number') }) ||
    console.warn(`submit: ${problem(res)}`);
}
