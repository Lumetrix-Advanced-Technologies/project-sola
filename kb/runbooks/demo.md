# Runbook — The shareable demo (Netlify)

> Status: **Living** · Owner: Frontend / Platform · Created 2026-12-11 · Asked by the founders on 2026-12-11: "host a
> demo on Netlify for now to share with the rest of the dev team" while the Singapore server is set up · Code:
> `apps/demo/`, `netlify.toml` · Related: [`web-hosting.md`](web-hosting.md) (the apps' security headers),
> [`local-dev.md`](local-dev.md) (the dev seed the demo is recorded from)

The demo is **one static site** with the four web parts of owletly on it, each on its own path. There is no server
behind it: every app answers its own API from a **recording** made on a scratch stack, inside the page (a Mock Service
Worker). It shows the "Dhaka Threads" sample shop and nothing else, nobody signs in with a password, and nothing anyone
does on it is saved. It is not the alpha (that runs on the production system, [`alpha.md`](alpha.md)) and not for
testers or shops; it is for the team to click through the product while the server is being set up.

Contents: 1 What is on the site · 2 How it works · 3 Build and check it locally · 4 Deploy (4.1 Netlify UI, 4.2
Netlify CLI, 4.3 Verify) · 5 Refresh the recording · 6 Privacy and security · 7 Limitations · 8 Troubleshooting ·
9 Take it down

---

## 1. What is on the site

| Path | What | Signed in as |
|---|---|---|
| `/` | owletly.com (`apps/site`): the landing page, **`/pricing/`** (the committed price snapshot, the approved prices) and the **draft legal pages** under `/legal/` | nobody (static pages, no script) |
| `/app/` | the merchant console (`apps/console`) | **Nusrat Jahan**, owner of *Dhaka Threads Ltd.* (Growth plan), a fake session |
| `/ops/` | the ops console (`apps/ops`) | **Owletly Ops**, the platform operator, a fake session (no two-step login) |
| `/pay/` | the public checkout (`apps/checkout`): opens the **demo payment link**, the shopper's form; placing the order shows the order status page | nobody (shopper pages are public) |

Every page carries the banner **"Owletly demo — sample data, nothing is saved"** with links to the four parts. The
shopper pages' own paths work too: `/o/<token>`, `/try/<token>` and `/play/<token>` redirect into `/pay/` (§2.3).

Besides the dev seed, the recording holds a little sample activity the recorder adds through the API before it walks
the apps (§5): in the console's inbox, customer conversations labelled **Auto-reply** (answered by templates only) and
**AI chat** (one upgraded from an auto-reply when the AI replied, one answered by the AI from the start), the same
labels in the token statement; under **Plan & billing**, a token pack whose first bKash attempt was declined (the
dunning history), a pack refunded on request (Refunds) and the shop's tax details (left blank, so the page shows what
is missing). The prices everywhere are the approved ones (no "Proposed prices", no "Prices under review"). The console
shows the shop's own currency (taka): the BDT / USD / AUD switch is on `/pricing/`, and ops' revenue page switches its
reporting currency (AUD, USD, BDT).

## 2. How it works

### 2.1 The mock API

`npm run demo:build` builds each app exactly as for production, plus one guarded line in its entry file
(`apps/{console,ops,checkout}/src/main.tsx`): when the build has `VITE_OWLETLY_DEMO=1`, the app loads
`@owletly/demo/<app>` (`apps/demo/src/runtime/`) before it renders. Any other build drops that line at compile time
and never contains the demo code (checked: no `owl-demo`, `msw` or `mockServiceWorker` string in a normal build).

The demo code starts [msw](https://mswjs.io) with the app's fixture file (`apps/demo/fixtures/<app>.json`, a hashed
asset of the build) and answers every request to owletly-core's API (`/v1/`, `/public/`, `/ops/v1/`, `/hooks/`,
`/mcp`) as follows (`src/fixtures.ts`, `src/runtime/start.ts`):

| Request | Answer |
|---|---|
| recorded (method, path and sorted query, cache busters dropped) | the recorded answer |
| same path, a query nobody recorded (a date range of today, an unclicked filter) | the recording of that path whose query matches best (a different filter value counts against it) |
| a further page (`cursor`) nobody recorded | an empty last page `{data: [], next_cursor: null}`, so "load all pages" loops end |
| a write (POST, PUT, PATCH, DELETE) that was recorded (signing in, the shopper's order) | the recorded answer |
| any other write | **202** `{demo: true, saved: false, …}` and a toast **"Demo: changes are not saved."** |
| any other read | the problem **404 `not_in_demo`** ("This part of Owletly is not in the demo yet …"), which the app shows as its error message, and a toast **"Not in the demo"** once per screen |
| live updates (server-sent events) | 204 (EventSource stops reconnecting) |

Recorded answers are brought to life when served: the session-token placeholder becomes the demo's fake token, the
origin placeholder becomes the site's own origin (links to `/o/…` point at this site), and **every date moves forward
by the whole days since the recording**, so "2 hours ago" stays recent and a link's `expires_at` stays in the future.

### 2.2 Signing in

There is no password anywhere. The console and ops store a JWT-shaped token with the recorded claims (user, workspace,
roles; ops: the operator flag), header `alg: none` and the signature `demo` (`src/runtime/session.ts`). The apps only
decode a token, they never verify one, and no real owletly-core would accept it. Every visit starts signed in; signing
out shows the sign-in page, and submitting it (any email and password) answers with the recorded sign-in, so it signs
the demo user in again.

### 2.3 One site, four parts

The apps are built with `--base /app/`, `/ops/` and `/pay/`; the console's and ops' routers are rebuilt with that
basename by the demo layer before the first render (their production hosts are `app.` and `ops.` subdomains, so the
routers have no basename of their own). Each app's service worker is served from its own path and controls only that
path; the site has none.

The shopper pages live at the origin's root in production (`/o/<token>`, `/try/<token>`, `/play/<token>`,
`/pay/sim/<token>`), but a service worker controls only pages under its own path. So the checkout is served under
`/pay/`, a fresh visit to `/o/<token>` is redirected (302) to `/pay/o/<token>`, and once the page is under the worker's
control the demo layer shows it at `/o/<token>` again (the app's own route). `/pay/` itself opens the demo payment link.

### 2.4 Host rules (generated into `apps/demo/dist`, `apps/demo/scripts/lib/host.ts`)

- **`_headers`**: each app's own production headers (as its build wrote them from `deploy/web/headers.ts`) on its own
  path (`/app/*`, `/ops/*`, `/pay/*`), the site's on the site's own files. Netlify **joins** the values of every rule
  that matches a path, so no Content-Security-Policy may sit on `/*` (the site's script-free policy would stop every
  app): only `X-Robots-Tag: noindex, nofollow` does. The console's policy is built without Meta's origins
  (`OWLETLY_WEB_META=off`): the demo loads no Meta SDK and no third-party script at all (Google Fonts stylesheets only,
  as in production). Hashed assets are cached for a year; the mock workers revalidate on every visit.
- **`_redirects`**: the shopper paths into `/pay/` (302); `/v1/*`, `/public/*`, `/ops/v1/*`, `/hooks/*` and `/mcp`
  answer the `not_in_demo` problem with 404 (a request only reaches the host when no service worker caught it);
  `/app/*`, `/ops/*` and `/pay/*` fall back to their `index.html` (deep links).
- **`robots.txt`** `Disallow: /`, and `<meta name="robots" content="noindex, nofollow">` on every page.
- **`<app>/mockServiceWorker.js`**: msw's worker from the installed package (so it always matches the client), with
  one filter added: only the API goes through it. A request the worker forwards is subject to the worker's own policy
  (the app's CSP, `connect-src 'self'`), which would block the Google Fonts files; pages, assets and fonts therefore
  never pass through the worker.

## 3. Build and check it locally

```bash
npm ci
npm run demo:build      # apps/demo/dist, about 24 MiB (6 MiB of it the recording); seconds per app
npm run demo:serve      # http://localhost:8765, served with Netlify's rules (_redirects, _headers)
npm run demo:smoke      # headless checks of the build (serves it itself; needs Playwright's Chromium)
```

Open `http://localhost:8765/` (service workers need `localhost` or https: not a LAN address). Check: the banner on
every part; `/app/` opens signed in on the home page; `/ops/` opens the overview; `/pay/` opens the payment link;
saving anything in the console shows the "Demo: changes are not saved." toast; a screen outside the recording shows
"Not in the demo". `npm run demo:build` needs the three fixture files (they are committed); it never needs the
backend, Go, Docker or a browser.

## 4. Deploy

Netlify serves `apps/demo/dist` as it is. There is no Netlify login on the build machines: **the founder** connects the
repository once (§4.1, the preferred way: every push to the branch redeploys), or signs in to the CLI and deploys a
local build (§4.2).

### 4.1 Netlify UI: connect the GitHub repository

1. [app.netlify.com](https://app.netlify.com) → **Add new project** → **Import an existing project** → **GitHub**.
   Authorise Netlify for the `SHINO-01` account and give it access to the private repository **`project-sola`** (only
   this repository is enough).
2. **Branch to deploy:** the branch that holds the demo (`feat/alpha` until it is merged, then `master`).
3. **Build settings**, filled in from `netlify.toml` (leave them as they are):

   | Setting | Value |
   |---|---|
   | Base directory | *(empty: the repository root)* |
   | Build command | `npm run demo:build` |
   | Publish directory | `apps/demo/dist` |
   | Functions directory | *(empty)* |
   | Environment | `NODE_VERSION=24`, `PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD=1` (from `netlify.toml`) |

4. **Deploy.** Then **Project configuration → Change project name** → `owletly-demo` (the URL becomes
   `https://owletly-demo.netlify.app`; names are global, so pick another if it is taken).
5. Optional: **Project configuration → Build & deploy → Branches and deploy contexts**: turn off deploy previews for
   pull requests if nobody needs them. Password protection of the whole site needs a paid Netlify plan (the URL is
   unlisted and not indexed, §6).

The build installs the workspaces (`npm ci` at the root, a minute or two), then builds the site and the three apps
(well under a minute). Nothing else on the repository changes Netlify's behaviour: the Go and Python services are not
built.

### 4.2 Netlify CLI: deploy a local build

```bash
npx netlify-cli login                               # the founder, once: opens the browser to authorise the CLI
npm ci && npm run demo:build
npx netlify-cli sites:create --name owletly-demo    # once (choose the team); another name if it is taken
npx netlify-cli deploy --dir apps/demo/dist --prod --site owletly-demo
```

`deploy` without `--prod` publishes a draft URL first (a preview to check before `--prod`). The CLI uploads the
directory as it is, `_headers` and `_redirects` included; it does not run the build.

### 4.3 Verify a deploy

```bash
SITE=https://owletly-demo.netlify.app
curl -sI $SITE/app/ | grep -iE 'content-security-policy|x-robots-tag'     # the console's CSP (no facebook), noindex
curl -sI $SITE/ | grep -i content-security-policy                         # default-src 'none' (the site, no script)
curl -s -o /dev/null -w '%{http_code}\n' $SITE/v1/identity/me              # 404: the API never reaches the host
curl -sI $SITE/o/demo-link-1 | grep -i '^location'                         # /pay/o/demo-link-1
curl -s $SITE/robots.txt                                                   # Disallow: /
```

Or all of it, and more, in a headless browser: `npm run demo:smoke -- --url $SITE` (the banner on every part, the
console and ops signed in on data, the payment link, a write answered 202 with its toast, an unrecorded read answered
`not_in_demo`, no CSP violation, the console's policy without Meta, noindex; and what the recording must show: the
approved prices and the currency switch on `/pricing/`, the inbox's and the token statement's "Auto-reply" and "AI
chat" labels, the token pages, the plans, Plan & billing's refunds, tax details and dunning, ops' Pricing approved and
without Owletly's own costs, ops' revenue in every reporting currency, none of them answering `not_in_demo`; `--shots
DIR` saves screenshots). Then open `/`, `/app/`,
`/ops/` and `/pay/` in a browser (a normal window), as in §3.

## 5. Refresh the recording

Record again when screens or the API change (a screen shows "Not in the demo" where it used to work, or the data
looks wrong). It takes about 45 minutes on a laptop (most of it walking the console's 500 screens) and needs the dev
infrastructure, Go, Playwright's Chromium and the brain's virtualenv:

```bash
make up                          # the dev Postgres and Redis (docker compose); the dev core on :8080 may keep running
npx playwright install chromium  # once per machine
make -C services/brain venv      # once per machine: the scratch brain of the AI chat examples (skipped without it)
npm run demo:record              # writes apps/demo/fixtures/{console,ops,checkout}.json
npm run demo:build && npm run demo:serve
git diff --stat apps/demo/fixtures
```

What `demo:record` does (`apps/demo/scripts/record.ts`, `lib/stack.ts`, `lib/scenes.ts`, `lib/crawl.ts`):

| Step | Detail |
|---|---|
| scratch database | `owletly_demo_rec` on the dev Postgres, migrated, loaded with the dev seed (`owletly seed`: *Dhaka Threads* with its staff, orders, conversations, channel connections in simulator mode, billing on the Growth plan, owlEDU, every module's demo data, and the platform operator) |
| scratch owletly-core | `go build` of the working tree, on **:8099**, `OWLETLY_ENV=dev`, simulator mode, the **in-process event bus** (never the dev NATS stream), **Redis index 13**, random secrets and seed password for the run, an empty knowledge base; first talking to the scratch brain (next row), then restarted on the heuristic brain for the walk (never the brain on :8090) |
| scratch brain | only while the sample activity runs: owletly-brain from `services/brain/.venv` on **:8098**, its only LLM backend the brain package's **fake model server** (`owletly_brain.fakellm`, **:8097**, no model: asked to phrase a reply it returns the brain's own safe draft), each with a random key; the brain's environment is built from scratch, so no provider key of the machine reaches it. Stopped before the walk |
| sample activity | `lib/scenes.ts`, through the API and the simulators only (never the database): three customers write to the shop's simulated WhatsApp number through closer's signed webhook (the simulated Meta app's public secret, accepted in dev simulator mode only) and the agent answers, metered: one with AI replies off (**Auto-reply**), one that starts as an auto-reply and is upgraded when the AI replies (**AI chat**, the difference charged), one answered by the AI from the start (**AI chat**). The AI replies are switched on for the shop by the operator (closer's `llm_enabled`, an audited setting) only for those turns and back to the seed's default afterwards. Then the owner buys token packs with bKash on the payment simulator: the smallest one's first attempt declined (a "payment failed" dunning event), the second paid; the next one paid and refunded on request (Refunds). Without the brain's virtualenv only the auto-reply conversation is added (a warning says so) |
| dev servers | the console, ops and checkout on **:5291, :5292, :5293**, proxied to :8099 |
| walk | Playwright (its own headless browser, a fresh context per app): the console as the owner and ops as the operator (with an access reason stated, so the audited reads of the shop's workspace are recorded), every static screen of their route tables, then every in-app link found (at most 16 screens of one shape, such as order details, in the console and 10 in ops), every tab on a screen; then the shop's open payment links in the checkout, and one shopper order placed end to end (form, quote, order, its status page, then that page opened fresh). Navigation only: no other form is submitted, no button but tabs is pressed |
| scrub and audit | §6; a fixture with any finding is **not written** |
| take down | processes stopped (the scratch brain and fake model server too), the database dropped, Redis index 13 flushed, temporary files removed; also on Ctrl-C |

Options: `--only=console,ops,checkout` (the others keep their files; link tokens are numbered per run, so the console's
payment links open the checkout's recordings only when both were recorded in the same run), `--max-pages=N` (default 500 per app), `--keep` (leave the stack up after recording and
print the run's password; Ctrl-C takes it down). Environment: `OWLETLY_DEMO_DB`, `OWLETLY_DEMO_REDIS_DB`,
`OWLETLY_DEMO_CORE_PORT`, `OWLETLY_DEMO_PORTS` (three ports), `OWLETLY_DEMO_BRAIN_PORTS` (the scratch brain's and the
fake model server's, default `8098,8097`), `OWLETLY_DEMO_BRAIN_PYTHON` (the brain's virtualenv Python),
`OWLETLY_DEMO_BIN_DIR` (prebuilt `owletly` and `owletly-core` instead of `go build`), `OWLETLY_DEMO_BROWSER` (a Chrome or
Chromium executable), `OWLETLY_DEMO_DEBUG_DIR` (a screenshot of the placed order).

The walk also opens ops' revenue page in each reporting currency (`/revenue?currency=USD`, `…=BDT`; AUD is the
default), so its currency switch works in the demo.

The recorder refuses to start when the database name is not `owletly_demo_*`, the Redis index is 0 or holds keys, or
a port is taken. If it was killed hard (`kill -9`), clean up by hand:

```bash
docker compose exec -T postgres psql -U owletly -d postgres -c 'DROP DATABASE IF EXISTS owletly_demo_rec WITH (FORCE)'
docker compose exec -T redis redis-cli -n 13 FLUSHDB
```

A screen the walk never reached answers "Not in the demo": link it from a screen the walk visits, or raise
`--max-pages`. A dialog's own requests (one opened by a button) are not recorded.

## 6. Privacy and security

- **Scrubbing** (`apps/demo/src/scrub.ts`, unit tested): JWTs and bearer tokens → a placeholder the mock fills with
  the demo token; signed link tokens → readable demo tokens (`demo-link-1`, `demo-order-1`, the same in the console's
  list and on the checkout); the stack's origins → the demo's own origin; other localhost URLs, database, cache and bus
  URLs → `demo.invalid`; `owletly_sk_` keys, `whsec_` secrets and provider keys → demo values; **every value under a
  secret-looking field** (`password`, `secret`, `client_secret`, `signing_key`, `api_key`, `access_token`,
  `recovery_codes`, …) → `demo-redacted`; email addresses outside reserved test domains (`.test`, `.example`,
  `.invalid`, `.local`, `example.com`) → `userN@example.test`; **phone numbers** → numbers no operator issues
  (Bangladesh `+880 10…`, elsewhere `+1 202 555 01xx`); IP addresses → `203.0.113.0/24`; home directories → `/srv/owletly`;
  a local URL a preview cut short (an inbox line ending `http://127…`) → the demo's own origin; **Owletly's own costs**
  in an operator's note (the pricing catalogue's "Owletly pays Tk … an SMS, so 5 tokens could lose money", shown on
  ops' Pricing page) → removed, up to the next `;` or `)`. Response headers (cookies included) are never recorded,
  only status, content type and body.
- **Audit**: the finished file is searched for JWTs, bearer tokens, keys, local hosts (whole or cut short), service
  URLs, home directories, Bangladesh mobile numbers, webmail addresses, Owletly's own costs, the run's own secrets and
  the recording machine's user and host name. One finding and the file is not written.
- **No internal knowledge base**: the scratch core serves an empty knowledge base (one README saying so); ops' KB page
  shows only that.
- **Sample activity is made up** (§5): the three customers (Tanvir Hasan, Rumana Akter, Imran Chowdhury) are invented,
  their WhatsApp ids are on Bangladesh's unissued `010` prefix (`8801000000101` …), the payments are the simulator's.
  No model ran: the "AI chat" replies are the brain's own template text returned by the fake model server, so the label
  and the tokens charged are real (billing's meter) while the wording is a template's. The scratch brain gets no
  provider key and reaches nothing outside the machine.
- **What anyone with the URL sees**: the sample shop and the apps' code (the same JavaScript as a production build).
  The URL is unlisted and not indexed (header, meta tag and `robots.txt`), not secret: share it in the team's channel,
  not publicly. Never record from a database with real people's data; the recorder only ever seeds its own.
- **Policies**: each app keeps its production CSP, opener policy, framing and referrer rules (§2.4); the console's
  has no Meta origins. Each service worker controls only its own path.

## 7. Limitations

- Nothing is saved: a save shows the toast and the screen keeps showing the recording.
- Screens and dialogs the walk did not reach say "Not in the demo".
- A query nobody recorded gets the closest recording (a filter may show more rows than it should).
- No live updates; AI replies, live sessions and sync are whatever was recorded.
- The "AI chat" examples were phrased by no model (the fake model server returns the brain's template, §6): they read
  like the auto-replies.
- The console prices plans and packs in the shop's own currency (taka) and has no currency switch: the BDT / USD / AUD
  switch is on `/pricing/`. Picking other plans on the Plans page shows the recorded quote (a quote is a POST: one
  answer per path).
- The sample shop is paid up: its dunning history is the one declined pack payment, never an overdue plan.
- Dates move forward in whole days; totals for "today" or "this month" stay as recorded.
- The try-on page's 3D models load from the seed's asset URLs and may not appear.
- A browser with service workers off (some private windows) cannot run the demo: a toast says so.

## 8. Troubleshooting

| Symptom | Cause and fix |
|---|---|
| Every screen says "Not in the demo" or shows network errors | The service worker did not start: a private window, an `http://` LAN address, or blocked site data. Use a normal window over https (or `localhost`). |
| An app shows a blank page after a new deploy | An old service worker or `index.html` in the cache: reload once (the worker revalidates on every visit). |
| `npm run demo:build` fails: "fixtures … missing" | The fixture files are not in the checkout: run `npm run demo:record` or restore them from git. |
| `npm run demo:build` fails: "mockServiceWorker.js changed shape" | msw was upgraded and its worker changed: update `patchWorker` in `apps/demo/scripts/lib/host.ts`. |
| `demo:record` refuses: "Redis index 13 holds N keys" | Another tool uses that index: `OWLETLY_DEMO_REDIS_DB=<empty index>`. |
| `demo:record` refuses: "port … is in use" | Another dev server: `OWLETLY_DEMO_PORTS=a,b,c`, `OWLETLY_DEMO_CORE_PORT=…`, `OWLETLY_DEMO_BRAIN_PORTS=a,b`. |
| `demo:record`: "no owletly-brain virtualenv … the AI chat examples are skipped" | `make -C services/brain venv` once (Python 3.12+), or `OWLETLY_DEMO_BRAIN_PYTHON=<a python with owletly_brain installed>`; then record again. |
| `demo:record`: "… the agent's reply is flagged […], expected …" | The agent or billing's meter changed how it labels a customer conversation: the message lists the thread; fix `lib/scenes.ts` (or the regression) and record again. |
| `demo:record`: "still holds something private; nothing was written" | The audit found something (§6): read the finding, extend the scrubber in `src/scrub.ts` (with a test), record again. Never relax the audit. |
| `demo:record`: Playwright could not start Chromium | `npx playwright install chromium`, or `OWLETLY_DEMO_BROWSER=/usr/bin/google-chrome`. |
| Netlify build fails on Node | The site needs Node 24 (`NODE_VERSION` in `netlify.toml`): the build script is TypeScript run by Node itself. |

## 9. Take it down

When the alpha server is up, the demo can stay as a click-through for the team or go. To remove it: Netlify →
the project → **Project configuration → General → Delete project** (or `npx netlify-cli sites:delete <site id>`).
Nothing else depends on it; `netlify.toml` and `apps/demo` can stay in the repository.
