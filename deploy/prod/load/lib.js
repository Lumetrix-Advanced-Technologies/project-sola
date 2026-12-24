// Shared pieces of the k6 load scenarios (kb/runbooks/deploy.md §4.2; beta E18). Every scenario imports from here:
// the target, the accounts, the sign-in, the request helpers, the per-scenario thresholds and the summary that
// run.sh turns into a table. Nothing here is imported from the network: the scripts compile with --network none
// (deploy/prod/tests/run.sh, "k6 inspect") and the only remote host a run ever talks to is the API under test.
//
// Environment (run.sh sets these; a bare `k6 run` takes the defaults, the dev core on :8080):
//   OWLETLY_LOAD_BASE_URL      http://127.0.0.1:8080 | https://api.owletly.test:18443 (the rehearsal, through Caddy)
//   OWLETLY_LOAD_EMAIL/PASSWORD/TENANT  the account the authenticated scenarios sign in with (a workspace member who
//                              may read the inbox, quote orders and create checkout links: owner or sales)
//   OWLETLY_LOAD_EMAILS        comma-separated accounts sharing the password, rotated by the login scenario so that
//                              no address exceeds its own per-minute budget (identity: 10 per minute per address)
//   OWLETLY_LOAD_DURATION      how long each constant-rate scenario runs (default 60s)
//   OWLETLY_LOAD_RATE_<NAME>   requests per second of one scenario (defaults below, chosen to stay under the edge
//                              limits of security.md §2.1 and core's per-IP buckets, httpx.DefaultPublicRate and
//                              DefaultHookRate, so the test measures latency, not the limiter)
//   OWLETLY_LOAD_SUMMARY       where handleSummary writes the compact JSON (default: none, stdout only)
import http from 'k6/http';
import { check, fail } from 'k6';

export const BASE = (__ENV.OWLETLY_LOAD_BASE_URL || 'http://127.0.0.1:8080').replace(/\/+$/, '');
export const DURATION = __ENV.OWLETLY_LOAD_DURATION || '60s';
export const TENANT = __ENV.OWLETLY_LOAD_TENANT || 'dhaka-threads';
export const PASSWORD = __ENV.OWLETLY_LOAD_PASSWORD || 'owletly-dev-password'; // the dev seed's DEV ONLY password
export const EMAIL = __ENV.OWLETLY_LOAD_EMAIL || 'sales@dhakathreads.test';
export const EMAILS = (__ENV.OWLETLY_LOAD_EMAILS ||
  'owner@dhakathreads.test,accounts@dhakathreads.test,sales@dhakathreads.test,warehouse@dhakathreads.test')
  .split(',').map((s) => s.trim()).filter(Boolean);

// rate(name, dflt): OWLETLY_LOAD_RATE_<NAME> in requests per second, or the scenario's default.
export function rate(name, dflt) {
  const v = Number(__ENV['OWLETLY_LOAD_RATE_' + name.toUpperCase()]);
  return Number.isFinite(v) && v > 0 ? v : dflt;
}

// constantRate(name, rps, exec): a constant-arrival-rate scenario; k6 wants integers per timeUnit, so a rate below one
// per second is expressed per minute.
export function constantRate(name, rps, exec) {
  const perMinute = rps < 1;
  const n = perMinute ? Math.max(1, Math.round(rps * 60)) : Math.round(rps);
  return {
    executor: 'constant-arrival-rate',
    exec,
    rate: n,
    timeUnit: perMinute ? '1m' : '1s',
    duration: DURATION,
    preAllocatedVUs: Math.max(2, Math.ceil(rps * 2)),
    maxVUs: Math.max(10, Math.ceil(rps * 10)),
    tags: { scenario: name },
  };
}

// TREND_STATS: what the summary keeps of a latency trend (k6's default stops at p95).
export const TREND_STATS = ['avg', 'min', 'med', 'max', 'p(90)', 'p(95)', 'p(99)'];

// thresholds(limits): a p95 bound per scenario (sub-metrics by the scenario tag, so the summary carries each
// scenario's own percentiles) plus the global failure bound. limits: { name: ms }. The count threshold on http_reqs
// exists only so that k6 exports the scenario's own request count and rate (a sub-metric is kept when something
// names it).
export function thresholds(limits) {
  const t = { http_req_failed: ['rate<0.01'], checks: ['rate>0.99'] };
  for (const [name, ms] of Object.entries(limits)) {
    t[`http_req_duration{scenario:${name}}`] = [`p(95)<${ms}`];
    t[`http_reqs{scenario:${name}}`] = ['count>0'];
  }
  return t;
}

export const JSON_HEADERS = { 'Content-Type': 'application/json', Accept: 'application/json' };

export function params(extra, tags) {
  return { headers: Object.assign({}, JSON_HEADERS, extra || {}), tags: tags || {} };
}

export function authed(token, tags) {
  return params({ Authorization: 'Bearer ' + token }, tags);
}

// problem(res): one line naming what came back, for a failed check.
export function problem(res) {
  let code = '';
  try {
    code = res.json('code') || '';
  } catch (_e) {
    // not JSON (an edge 429, a 502 page): the status alone
  }
  return `${res.status} ${code}`.trim();
}

// login(email, password, tenant): POST /public/v1/identity/auth/login; the session or a failed test. Two-step accounts
// are refused here on purpose: a load account has no second factor (D-1682: optional).
export function login(email, password, tenant, tags) {
  const res = http.post(`${BASE}/public/v1/identity/auth/login`,
    JSON.stringify({ email, password, tenant_slug: tenant }), params({}, tags));
  const ok = check(res, {
    'login 200': (r) => r.status === 200,
    'login has a token': (r) => r.status === 200 && !!r.json('access_token'),
  });
  if (!ok) {
    if (res.status === 200 && res.json('mfa_required')) {
      fail(`login: ${email} has two-step login on; the load account must not`);
    }
    fail(`login as ${email}: ${problem(res)}`);
  }
  return res.json();
}

// signIn(): the authenticated scenarios' session (setup: once per run).
export function signIn() {
  return login(EMAIL, PASSWORD, TENANT, { name: 'setup login' });
}

// orderableProduct(token): the first product a customer can order (a leaf: no variants of its own, not archived),
// from GET /v1/stock/products — or OWLETLY_LOAD_PRODUCT_ID when set.
export function orderableProduct(token) {
  if (__ENV.OWLETLY_LOAD_PRODUCT_ID) {
    return { id: __ENV.OWLETLY_LOAD_PRODUCT_ID, list_price_minor: 0, currency: 'BDT' };
  }
  const res = http.get(`${BASE}/v1/stock/products?limit=50`, authed(token, { name: 'setup products' }));
  if (res.status !== 200) {
    fail(`list products: ${problem(res)}`);
  }
  const rows = res.json('data') || [];
  const p = rows.find((r) => !r.archived_at && !(r.variant_count > 0));
  if (!p) {
    fail('no orderable product in the workspace (seed it: make seed, or OWLETLY_LOAD_PRODUCT_ID)');
  }
  return p;
}

// A Bangladeshi mobile number that is valid in form (01 + an operator digit + 8 digits), derived from n so that the
// scenarios never repeat one customer; nobody is called or texted: both targets run in simulator mode.
export function phone(n) {
  return '+88015' + String(10000000 + (n % 89999999)).padStart(8, '0');
}

export const ADDRESS = { line1: 'House 1, Road 2', area: 'Banani', district: 'Dhaka', country: 'BD' };

// ── summary ──────────────────────────────────────────────────────────────────────────────────────────────────────
// summary(data, opts): the compact rows run.sh reads — one per scenario sub-metric and one for the whole run — and a
// plain table on stdout; handleSummary(data) is what the constant-rate scenarios export. k6 prints nothing else once
// handleSummary exists, and the jslib text summary would be a network import, so the table is made here.
// opts.windowSeconds: the length of each `stage` window of a ramp (saturate.js), for the per-window rate — the run's
// own duration also holds setup and the graceful stop, so dividing it by the number of windows was slightly off.
function ms(v) {
  return v === undefined || v === null ? '-' : v.toFixed(1);
}

function row(name, m, reqs, failedRate, checksRate, seconds) {
  const v = (m && m.values) || {};
  const c = (reqs && reqs.values) || {};
  return {
    scenario: name,
    requests: c.count || 0,
    // k6's counter rate is per second of the whole run; a window's own rate is its count over its own length
    rps: seconds ? +((c.count || 0) / seconds).toFixed(2) : c.rate ? +c.rate.toFixed(2) : 0,
    p50_ms: v.med, p90_ms: v['p(90)'], p95_ms: v['p(95)'], p99_ms: v['p(99)'], max_ms: v.max, avg_ms: v.avg,
    failed_rate: failedRate, checks_rate: checksRate,
  };
}

export function summary(data, opts) {
  const windowSeconds = (opts && opts.windowSeconds) || 0;
  const durationSec = (data.state && data.state.testRunDurationMs ? data.state.testRunDurationMs : 0) / 1000;
  const failed = data.metrics.http_req_failed ? data.metrics.http_req_failed.values.rate : null;
  const checks = data.metrics.checks ? data.metrics.checks.values.rate : null;
  const rows = [];
  const keys = Object.keys(data.metrics).map((k) => /^http_req_duration\{(scenario|stage):([^}]+)\}$/.exec(k)).filter(Boolean);
  for (const mt of keys) {
    const perWindow = mt[1] === 'stage' ? windowSeconds : 0; // a `stage` window's own length; 0 = k6's rate over the run
    rows.push(row(mt[2], data.metrics[mt[0]], data.metrics[`http_reqs{${mt[1]}:${mt[2]}}`], null, null, perWindow));
  }
  rows.sort((a, b) => (a.scenario < b.scenario ? -1 : 1));
  rows.push(row('all', data.metrics.http_req_duration, data.metrics.http_reqs, failed, checks));
  const breached = [];
  for (const [k, m] of Object.entries(data.metrics)) {
    for (const [expr, t] of Object.entries(m.thresholds || {})) {
      if (t.ok === false) {
        breached.push(`${k}: ${expr}`);
      }
    }
  }
  const out = { base_url: BASE, duration_s: +durationSec.toFixed(1), rows, thresholds_breached: breached };
  let text = `\n${BASE} (${out.duration_s}s)\n`;
  text += 'scenario            requests   rps     p50 ms   p95 ms   p99 ms   max ms\n';
  for (const r of rows) {
    text += `${r.scenario.padEnd(18)} ${String(r.requests).padStart(9)} ${String(r.rps).padStart(6)} ` +
      `${ms(r.p50_ms).padStart(8)} ${ms(r.p95_ms).padStart(8)} ${ms(r.p99_ms).padStart(8)} ${ms(r.max_ms).padStart(8)}\n`;
  }
  text += `failed ${failed === null ? '-' : (failed * 100).toFixed(2) + '%'}, checks ${checks === null ? '-' : (checks * 100).toFixed(2) + '%'}` +
    (breached.length ? `\nthresholds breached: ${breached.join('; ')}` : '\nthresholds met') + '\n';
  const files = { stdout: text };
  if (__ENV.OWLETLY_LOAD_SUMMARY) {
    files[__ENV.OWLETLY_LOAD_SUMMARY] = JSON.stringify(out, null, 1);
  }
  return files;
}

export function handleSummary(data) {
  return summary(data);
}
