# Load scenarios (k6)

The performance evidence of [deploy.md §4.2](../../../kb/runbooks/deploy.md#42-measured-and-when-to-move-up) (beta
E18): seven k6 scripts and a runner, for a running copy of Owletly — the dev core on `:8080` or the rehearsal stack of
[deploy.md §7](../../../kb/runbooks/deploy.md#7-rehearsal-on-a-workstation). Never production, never the alpha: the
checkout scenario creates orders, and the rates are chosen for an empty stack, not a shared one.

| Script | What it measures | Default rate |
|---|---|---|
| `login.js` | `POST /public/v1/identity/auth/login`, rotating through the load accounts (argon2id: CPU-bound) | 0.4/s (24 per minute; 0.15/s on the rehearsal) |
| `inbox.js` | `GET /v1/closer/conversations?status=open&limit=50`, the console's inbox list | 5/s |
| `quote.js` | `POST /v1/sales/quote`, a priced one-line order (QuotePrice: seasonal pricing, tax, delivery) | 5/s |
| `assess.js` | `POST /v1/shield/simulate`, a full shield assessment of a would-be COD order, not persisted | 2/s |
| `checkout.js` | the shopper's page (`GET …/links/{token}` + `POST …/quote`) and the submit (`POST …/submit`: an order, its assessment, its events); setup creates the links through the staff API, one per submit | page 2/s; submit 0.5/s (0.05/s on the rehearsal) |
| `webhooks.js` | a burst at `POST /hooks/payments/simulator`, signed as the simulators sign, about payments the workspace does not have: each verified event is recorded (one `payments.webhook_events` row, finished `ignored`), so a 60 s run adds about 1,000 rows to the workspace; the event ids carry a per-run nonce, so every run is a first delivery and never the `duplicate` answer; one event in ten with a bad signature (refused 401 before parsing) | ramp to 15/s, hold, ramp down |
| `saturate.js` | a ramp of the inbox list and the quote (3:1) from 10/s to `OWLETLY_LOAD_SATURATE_MAX` (100) in six equal windows, each window its own p95 and its own mean rate (requests tagged from the scenario's clock, `exec.scenario.startTime`; the rate is the window's count over its length): where one core starts to queue. Run alone | ramp |

The rates stay under the edge limits of
[security.md §2.1](../../../kb/architecture/security.md#21-appsconsole-merchant-spa) and core's per-IP buckets so the
numbers are the application's latency, not a limiter's: sign-in 30 per minute per client at the edge and 10 per minute
per address in core, checkout submit 30 per 10 minutes per client at the edge, `/public/v1` 300 per minute per client
(burst 60) and `/hooks` 1,200 per minute (burst 300) in core — `httpx.DefaultPublicRate` and `DefaultHookRate` in
`services/core/internal/platform/httpx/router.go`; the 60 per minute that security.md §9's table gives for `/public/v1`
is the older figure. Each script carries a p95 threshold (the "acceptable" line the alert proposal in §4.2 is tuned from)
and a 1 % failure bound (`saturate.js`: 5 %, since the ramp's purpose is to see where errors begin); a breach is
reported, not hidden.

## Run

```bash
make run && make seed                                   # the dev core and the demo workspace (dhaka-threads)
OWLETLY_LINK_SECRET=… deploy/prod/load/run.sh dev       # six scenarios, 60 s each; the secret only for webhooks.js
deploy/prod/load/run.sh dev inbox quote                 # some
OWLETLY_LOAD_DURATION=2m deploy/prod/load/run.sh dev saturate

deploy/prod/rehearse.sh up && deploy/prod/rehearse.sh e2e   # the rehearsal stack and its e2e accounts
deploy/prod/load/run.sh rehearsal                           # through Caddy (api.owletly.test on 127.0.0.1:18443)
```

k6 runs from `grafana/k6:2.4.0` (docker; `OWLETLY_LOAD_IMAGE`, the tag the compile test pins too) on the host's
network as the calling user; the scripts are mounted read-only. Accounts, the target and the link secret reach k6
through a mode-600 env file removed after the run — never on a command line (`run.test.sh` checks). The dev profile
samples the `owletly-core` process that listens on the target's port (`ss`; by name when `ss` shows no owner, with a
warning when several processes carry the name — an e2e run or the gate keeps an api/worker pair up — and
`OWLETLY_LOAD_PID` overrides): CPU over each 2 s interval and RSS from `/proc`; the rehearsal samples its `core-api`
and `postgres` containers with `docker stats`. Results:
`<scenario>.json` (the compact summary), `.log` (k6), `.stats` (the samples) and `summary.md` — the table for
deploy.md — under `deploy/prod/rehearsal/load/<profile>-<time>` (gitignored) or `OWLETLY_LOAD_OUT`.

Exit 0: every scenario within its thresholds. 2: a threshold breached (the table says which). 1: a scenario could not
run (the target down, a sign-in refused, a setup failure, a wrong argument). The probe before a run is `/healthz`, the
one liveness route every target serves — `api.` keeps `/readyz` private (404), so a readiness probe through Caddy
would refuse every rehearsal run.

Knobs: `OWLETLY_LOAD_RATE_<LOGIN|INBOX|QUOTE|ASSESS|CHECKOUT_PAGE|CHECKOUT_SUBMIT|WEBHOOKS>` (per second),
`OWLETLY_LOAD_SATURATE_MAX`, `OWLETLY_LOAD_DURATION`, `OWLETLY_LOAD_EMAIL/_PASSWORD/_TENANT/_EMAILS` (a workspace member
without two-step login who may read the inbox, quote and create checkout links: owner or sales),
`OWLETLY_LOAD_PRODUCT_ID` (otherwise the first orderable product of the workspace), `OWLETLY_LOAD_BASE_URL` (dev
profile), `OWLETLY_LOAD_IMAGE`, `OWLETLY_LOAD_PID`.

## Tests

`deploy/prod/tests/run.sh` compiles every script in the k6 image with no network (`k6 inspect`), checks that the lint
reaches them (`deploy/eslint.config.js`: the recommended JavaScript rules and k6's globals for `prod/load/*.js`; run
when the workspace's eslint is installed, as CI's `npx eslint deploy` does), runs `run.test.sh` (a fake docker and a
fake curl that, like Caddy, answers 404 to `/readyz`: profiles, the probe, the env file, mounts, the table, exit codes)
and `lighthouse.test.sh` (a fake lighthouse: runs, the median, the preset, failures), and shellchecks the scripts.

## Lighthouse

`lighthouse.sh <url>…` runs Lighthouse (headless Chrome, three runs per URL, the median by performance score) against
the built checkout and console served by `vite preview` (`npm run build -w @owletly/checkout && npm run preview -w
@owletly/checkout`, the same for the console on :5173) and prints the scores and the field metrics as a table;
deploy.md §4.2 records them. It needs Chrome and `lighthouse` on PATH (`npm i -g lighthouse`, or
`OWLETLY_LH_BIN="npx lighthouse"`); `OWLETLY_LH_FORM_FACTOR=desktop` for the console.
