// QuotePrice: POST /v1/sales/quote — a priced preview of a one-line order (seasonal pricing, event overlays, tax,
// delivery; contracts.Catalog.QuotePrice behind sales), what closer and the console's new-order form call before an
// order exists. One session, the first orderable product of the workspace, 5 requests per second. Nothing is written.
import http from 'k6/http';
import { check } from 'k6';
import { BASE, signIn, orderableProduct, authed, problem, phone, ADDRESS, rate, constantRate, thresholds, TREND_STATS } from './lib.js';
import exec from 'k6/execution';

export { handleSummary } from './lib.js';

export const options = {
  scenarios: { quote: constantRate('quote', rate('quote', 5), 'quote') },
  thresholds: thresholds({ quote: 300 }),
  summaryTrendStats: TREND_STATS,
};

export function setup() {
  const token = signIn().access_token;
  return { token, product: orderableProduct(token) };
}

export function quote(data) {
  const n = exec.scenario.iterationInTest;
  const body = {
    channel: 'manual',
    customer: { name: 'Load Test', phone: phone(n) },
    shipping_address: ADDRESS,
    lines: [{ product_id: data.product.id, qty: String(1 + (n % 3)) }],
    currency: data.product.currency || 'BDT',
    payment_method: 'cod',
  };
  const res = http.post(`${BASE}/v1/sales/quote`, JSON.stringify(body), authed(data.token, { name: 'sales quote' }));
  check(res, { 'quote 200': (r) => r.status === 200, 'quote has totals': (r) => r.status === 200 && r.json('total_minor') !== undefined }) ||
    console.warn(`quote: ${problem(res)}`);
}
