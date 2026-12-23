// A webhook burst: POST /hooks/payments/simulator, the payment simulators' signed webhook endpoint (simulator mode;
// 404 on a live stack), the way a provider retries a backlog after an outage — a ramp to the peak, a plateau, a
// ramp down. Every event is signed the way the simulators sign (X-Owletly-Signature: t=<unix>,v1=HMAC-SHA256 over
// "<t>.<body>" with the key derived from OWLETLY_LINK_SECRET, payment.SimulatorWebhookKey) and names a payment the
// workspace does not know, so core verifies, routes to the tenant, records the event (one payments.webhook_events
// row, "received"), looks for the payment, finds none, marks the row "ignored" (a second tenant transaction) and
// answers 200 {"status":"ignored"} — the full path of a first delivery. Every verified event therefore leaves a row
// behind: a 60 s run at the default peak adds about 1,000 rows to the workspace (test data; never run this against a
// real shop). The event ids carry a nonce chosen in setup(), because an id the database already holds is answered
// "duplicate" from the existing row (ON CONFLICT, payments.ingest) and a re-run would then measure the idempotency
// path, not a delivery; the check below insists on "ignored". One event in ten carries a wrong signature and must be
// refused with 401 before anything is parsed (the rejection's cost is part of the picture).
//
// Peak 15 per second by default (OWLETLY_LOAD_RATE_WEBHOOKS), under core's /hooks per-IP bucket (1,200 per minute =
// 20 per second, burst 300). Needs OWLETLY_LOAD_LINK_SECRET (run.sh passes it from the environment or the rehearsal's
// env file, never on a command line) and a sign-in to learn the workspace id.
import http from 'k6/http';
import { check, fail } from 'k6';
import crypto from 'k6/crypto';
import { BASE, DURATION, signIn, params, problem, rate, thresholds, TREND_STATS } from './lib.js';
import exec from 'k6/execution';

export { handleSummary } from './lib.js';

const PEAK = Math.max(1, Math.round(rate('webhooks', 15)));

export const options = {
  scenarios: {
    webhooks: {
      executor: 'ramping-arrival-rate',
      exec: 'deliver',
      startRate: 1,
      timeUnit: '1s',
      preAllocatedVUs: Math.max(5, PEAK),
      maxVUs: PEAK * 10,
      stages: [
        { target: PEAK, duration: '10s' },
        { target: PEAK, duration: DURATION },
        { target: 0, duration: '10s' },
      ],
      tags: { scenario: 'webhooks' },
    },
  },
  thresholds: thresholds({ webhooks: 200 }),
  summaryTrendStats: TREND_STATS,
};

export function setup() {
  const secret = __ENV.OWLETLY_LOAD_LINK_SECRET || '';
  if (!secret) {
    fail('webhooks: OWLETLY_LOAD_LINK_SECRET is not set (the stack\'s OWLETLY_LINK_SECRET; run.sh passes it)');
  }
  const s = signIn();
  const tenant = s.tenant && s.tenant.id;
  if (!tenant) {
    fail('webhooks: the session names no workspace');
  }
  // new ids for this run (see the header): the time and a random tail, so two runs a moment apart never collide
  const nonce = `${Date.now().toString(36)}${Math.floor(Math.random() * 0xffffff).toString(36)}`;
  return { key: crypto.hmac('sha256', secret, 'owletly/payment-simulator/webhook/v1', 'hex'), tenant, nonce };
}

export function deliver(data) {
  const n = exec.scenario.iterationInTest;
  const body = JSON.stringify({
    id: `evt_k6_${data.nonce}_${exec.vu.idInTest}_${n}`,
    type: 'payment.succeeded',
    provider: 'bkash',
    tenant_id: data.tenant,
    reference: `k6-${data.nonce}-${n}`,
    payment_id: `TRX_K6_${data.nonce}_${n}`,
    status: 'succeeded',
    amount: { minor: 100000 + (n % 50) * 1000, currency: 'BDT' },
  });
  const t = Math.floor(Date.now() / 1000);
  const bad = n % 10 === 9;
  const sig = bad ? 'deadbeef'.repeat(8) : crypto.hmac('sha256', data.key, `${t}.${body}`, 'hex');
  const p = params({ 'X-Owletly-Simulator': 'bkash', 'X-Owletly-Signature': `t=${t},v1=${sig}` }, { name: bad ? 'webhook refused' : 'webhook' });
  if (bad) {
    p.responseCallback = http.expectedStatuses(401); // the refusal is the expected answer, not a failed request
  }
  const res = http.post(`${BASE}/hooks/payments/simulator`, body, p);
  if (bad) {
    check(res, { 'bad signature 401': (r) => r.status === 401 }) || console.warn(`webhook (bad signature): ${problem(res)}`);
  } else {
    // "ignored" is the first delivery of an event about an unknown payment; "duplicate" means the id already existed
    check(res, { 'webhook 200': (r) => r.status === 200, 'webhook ignored (a first delivery)': (r) => r.status === 200 && r.json('status') === 'ignored' }) ||
      console.warn(`webhook: ${problem(res)}${res.status === 200 ? ` status=${res.json('status')}` : ''}`);
  }
}
