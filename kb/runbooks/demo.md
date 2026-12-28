# Runbook — The shareable demo (Vercel or Netlify)

> Status: **Living** · Owner: Frontend / Platform · Created 2026-12-11 · Asked by the founders on 2026-12-11: "host a
> demo on Netlify for now to share with the rest of the dev team" while the Singapore server is set up · Reviewed 2026-12-21 (Vercel chosen as
> the host, §4.4; not yet deployed) · Code: `apps/demo/`, `apps/demo/vercel.json`, `netlify.toml` · Related: [`web-hosting.md`](web-hosting.md) (the apps' security headers),
> [`local-dev.md`](local-dev.md) (the dev seed the demo is recorded from)

The demo is **one static site** with the four web parts of Owletly on it, each on its own path. There is no server
behind it: every app answers its own API from a **recording** made on a scratch stack, inside the page (a Mock Service
Worker). It shows the "Dhaka Threads" sample shop and nothing else, nobody signs in with a password, and nothing anyone
does on it leaves their browser tab: what they create, edit, archive or delete stays in that tab until they reset it
(§2.1). It is not the alpha (that runs on the production system, [`alpha.md`](alpha.md)) and not for testers or shops;
it is for the team to click through the product while the server is being set up.

Contents: 1 What is on the site · 2 How it works · 3 Build and check it locally · 4 Deploy (4.1 Netlify UI, 4.2
Netlify CLI, 4.3 Verify, 4.4 Vercel) · 5 Refresh the recording · 6 Privacy and security · 7 Limitations · 8 Troubleshooting ·
9 Take it down

---

## 1. What is on the site

| Path | What | Signed in as |
|---|---|---|
| `/` | owletly.com (`apps/site`): the landing page, **`/pricing/`** (the committed price snapshot, the approved prices) and the **draft legal pages** under `/legal/` | nobody (static pages, no script) |
| `/app/` | the merchant console (`apps/console`) | **Nusrat Jahan**, owner of *Dhaka Threads Ltd.* (on the owlKEEPER Pro, owlERP, owlCONNECT, owlLIVE and owlXR tiers; a recording made before 2026-12-12 shows the legacy Growth plan), a fake session |
| `/ops/` | the ops console (`apps/ops`) | **Owletly Ops**, the platform operator, a fake session (no two-step login) |
| `/pay/` | the public checkout (`apps/checkout`): opens the **demo payment link**, the shopper's form; placing the order shows the order status page | nobody (shopper pages are public) |

Every page carries the banner **"Owletly demo — sample data, changes stay in this tab only"** (on a phone: "Demo ·
changes stay in this tab") with links to the four parts; in the console, ops and the checkout it also has a **Reset
demo** button that forgets the tab's changes in every part, outlined in amber while the tab holds any (§2.1). The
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
`/mcp`) as follows (`src/fixtures.ts`, `src/runtime/start.ts`, `src/runtime/overlay.ts`):

| Request | Answer |
|---|---|
| recorded (method, path and sorted query, cache busters dropped) | the recorded answer, with the tab's own changes laid over it (below) |
| same path, a query nobody recorded (a search, an unclicked filter, a date range of today, another access reason) | the recording of that path whose query matches best (a different filter value counts against it), **narrowed to what the query asks and that recording did not already carry**: a parameter named like a field of the listed items (`status`, `lifecycle`, `type`, `tags`, …; a comma list or a repeated parameter means any of the values, case ignored) keeps the items with that value, `q` / `search` keeps the items with that text anywhere, `limit` cuts the list. A value ending in `.` (`type=billing.invoice.`) is a prefix. How owletly-core applies each parameter is learnt from the recording (`filterRules`): ops' audit `action` matches by prefix, and incidents' `status=open` (which includes the ones being monitored) is a rule of core's own that the demo never applies. Any other parameter (a date range, `include_archived`, a reporting `currency`, sorting) is left alone |
| a further page (`cursor`) nobody recorded | an empty last page `{data: [], next_cursor: null}`, so "load all pages" loops end |
| a write that makes, edits, archives or deletes a record the recording knows the shape of | **kept in this tab** (below) and answered as owletly-core would: 201 with the new record, 200 with the edited or archived one |
| a write recorded with this very body (a plan's quote, a cart's delivery quote, ops' list actions) | the recorded answer for that body (`writeKey`: the request key plus a hash of the body's canonical JSON), and when it made or changed a record, that change is kept as below; a body nobody recorded gets the path's first recorded answer, unless the write is kept. Signing in and the shopper's order never match by body (the run's password is random, the shopper types their own details): they get the path's recorded answer |
| any other write (an action such as confirm, send or sync; money, messages, providers; a new order) | **202** `{demo: true, saved: false, …}` and a toast **"Demo: done in this tab only — nothing is sent."** Nothing changes on screen |
| any other read | the problem **404 `not_in_demo`** ("This part of Owletly is not in the demo yet …"), which the app shows as its error message, and a toast **"Not in the demo"** once per screen |
| live updates (server-sent events) | 204 (EventSource stops reconnecting) |

**The tab's own changes** (`src/runtime/overlay.ts`; the records it builds and merges in `records.ts`). What someone
creates, edits, archives or deletes stays in their browser tab and shows wherever the recording is served, so the
screens behave like the product within that tab:

- **Create**: a POST to a path whose list is recorded (`POST /v1/crm/contacts`, list `GET /v1/crm/contacts`) builds the
  new record from the newest recorded item of that list (the likeliest still in its first state: a draft, a lead). The
  request body is laid over it, each value in the record's own type. A field the body does not set is emptied as a new
  record has it: empty where some recorded record has it empty; **money** (`…_minor`), **counts and totals**
  (`orders_count`, `plays_count`, …) and every number under its `stats` or `counts` **0**; its own `code`, `sku`, `slug`
  or `…_ref` empty; the sample's own name and words empty; a running number (`SO-2026-…`) moved on to the next. Kinds of
  value (a status, a channel, a currency, a reference to another record and what it shows, such as a `stage_id` with its
  `stage_name`), settings (`max_…`, a VAT rate) and a value most recorded records share (the shop's brand name) keep the
  sample's. Inside a nested object, a member some recorded records go without (a marketplace source) is left out. A list
  of objects the body gives (a product's sizes, a campaign's prizes) is built element by element on a recorded element
  the same way: each element takes the money and references the body gives the record itself (a size its product's price
  and category) and points at the new record, and a count named after the list (`variant_count`) is its length. A
  reference the body picks fills in what it shows: a deal for `contact_id` X gets X's name and phone, a `stage_id` its
  `stage_name`, looked up in the recording. The record gets a new id in the format of the sample's (a time-ordered UUID
  for owletly-core's ids), and `created_at`, `updated_at` and the sample's other past times are now. It answers **201**
  in the shape the collection uses for one record, learnt from the recording: a recorded write of that collection, else
  its recorded item GET (`{data: {…}}` or the bare record; the bare record when neither was recorded). From then on it
  leads that collection's lists, first page only and only where it passes the list's filters; its item GET answers it
  when the collection's item GET was recorded (it was built with that answer's fields too; otherwise the detail stays
  "Not in the demo", so no detail screen gets a record without the fields it reads); and what sits under it answers as a
  new record has it, in the shape of another record's recording: lists empty (`…/contacts/<new id>/timeline`), and a
  single answer (`…/campaigns/<new id>/stats`) with the record's own fields (its status, its budget) from the record and
  every other number 0. A single answer asked about it by its id (`/v1/stock/quote?product_id=<new id>`) is built the
  same way from the answer recorded for another record (its price now is its own list price). A retried request with the
  same `Idempotency-Key` makes nothing twice.
- **Edit**: a PATCH or PUT of an item (a recorded one or one made in the tab) merges the body into it (`version` + 1,
  `updated_at` now; a picked reference fills in as above); a PATCH or PUT of a recorded object that is not a list (a
  settings page) merges into it. Every later read of the item and of its lists shows the change.
- **Archive and delete**: a DELETE (or `…/archive`) of a record that has `archived_at` (contacts, products, deals, …)
  **archives** it, as owletly-core does: its page still opens and shows it archived, the lists leave it out unless they
  ask for archived records too (`include_archived`), and **Restore** (`…/restore`) brings it back. A DELETE of any other
  record leaves it out of every list, and its item GET answers 404 ("Deleted in this demo tab").
- **Never kept, only accepted** (the 202 above): money (payments, refunds, billing, the checkout, invoices, settlements,
  bank statements, stock moves); **records whose money owletly-core works out from their lines** (sales orders, returns,
  purchase orders, journal entries: a body with lines on a record that has a total, or whose lines carry a quantity and
  money) and a body with lines the records do not hold (a stock operation); messages to people (messages, replies,
  broadcasts, notifications, invitations); calls to providers and long jobs (connections, ad and channel accounts,
  webhooks, sync, imports, exports, shipments, couriers, live selling); reports to other shops (shield's blacklist);
  identity (sign-in, API keys, two-step login); the public shopper API and webhooks; actions on a record (`…/confirm`,
  `…/send`, `…/cancel`); and any body that is not a JSON object or shares too few fields with the records. A path is
  matched by its segments and the words in them (`bank-statement-lines`, `token-packs`). The demo makes up no payment,
  message, booking, connected account or order total.
- **Secrets**: a member with a secret-looking name in a body (`password`, `access_token`, `api_key`, a card number, …)
  is dropped before anything is kept, so it never reaches the tab's storage either.
- **Where they live**: the tab's `sessionStorage`, one entry per app (`owl-demo-changes:console`, `…:ops`,
  `…:checkout`), marked with the recording they were made on: a reload keeps them, a new recording deployed starts the
  tab clean, another tab, another browser or another person sees only the recording, and closing the tab forgets them.
  When the browser refuses storage (some private windows) the changes last until the page reloads. **Reset demo** on the
  banner forgets every part's changes and reloads the page. Nothing is ever sent anywhere.
- **Defensive**: whenever a shape is not what the overlay expects (a list that is not a list, a stored change it cannot
  read), it serves the recorded answer unchanged; a screen never breaks on the tab's changes.

Recorded answers are brought to life when served: the session-token placeholder becomes the demo's fake token, the
origin placeholder becomes the site's own origin (links to `/o/…` point at this site), and **every date moves forward
by the whole days since the recording**, so "2 hours ago" stays recent and a link's `expires_at` stays in the future.
The tab's own records carry the real time they were made.

### 2.2 Signing in

There is no password anywhere. The console and ops store a JWT-shaped token with the recorded claims (user, workspace,
roles; ops: the operator flag), header `alg: none` and the signature `demo` (`src/runtime/session.ts`). The apps only
decode a token, they never verify one, and no real owletly-core would accept it. Every visit starts signed in; signing
out shows the sign-in page, and submitting it (any email and password) answers with the recorded sign-in, so it signs
the demo user in again.

### 2.3 One site, four parts

The apps are built with `--base /app/`, `/ops/` and `/pay/`; the console's and ops' routers take that base as their
basename themselves, as every production build does (`deploy/web/runtime.ts`, hosting-topology WEB-7, 2026-12-28), and
each app creates its router after the demo layer has started the recorded API. Each app's service worker is served from
its own path and controls only that path (the console's answers `/app/pos` navigations offline, its rules follow the
base too); the site has none.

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
- **`apps/demo/vercel.json`** says the same for Vercel, which reads neither file (§4.4). It is committed, not built.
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
every part; `/app/` opens signed in on the home page; `/ops/` opens the overview; `/pay/` opens the payment link; a
contact added on **CRM → Contacts** opens on its own page and stays in the list until **Reset demo**; an action such
as cancelling an order shows the "Demo: done in this tab only — nothing is sent." toast; a screen outside the
recording shows "Not in the demo". `npm run demo:build` needs the three fixture files (they are committed); it never
needs the backend, Go, Docker or a browser.

## 4. Deploy

The demo runs on either host. **Vercel is the chosen one** (2026-12-21, §4.4), at `demo.owletly.com`; Netlify (§4.1, §4.2) still
works as set up before. Use one, not both, or two copies drift apart.

Netlify serves `apps/demo/dist` as it is. There is no Netlify login on the build machines: **the founder** connects the
repository once (§4.1, the preferred way: every push to the branch redeploys), or signs in to the CLI and deploys a
local build (§4.2).

### 4.1 Netlify UI: connect the GitHub repository

1. [app.netlify.com](https://app.netlify.com) → **Add new project** → **Import an existing project** → **GitHub**.
   Authorise Netlify for the `Lumetrix-Advanced-Technologies` organisation and give it access to the private repository **`project-sola`** (only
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
SITE=https://demo.owletly.com        # Vercel; on Netlify https://owletly-demo.netlify.app
curl -sI $SITE/app/ | grep -iE 'content-security-policy|x-robots-tag'     # the console's CSP (no facebook), noindex
curl -sI $SITE/ | grep -i content-security-policy                         # default-src 'none' (the site, no script)
curl -s -o /dev/null -w '%{http_code}\n' $SITE/v1/identity/me              # 404: the API never reaches the host
curl -sI $SITE/o/demo-link-1 | grep -i '^location'                         # /pay/o/demo-link-1
curl -s $SITE/robots.txt                                                   # Disallow: /
```

Or all of it, and more, in a headless browser: `npm run demo:smoke -- --url $SITE` (the banner on every part, the
console and ops signed in on data, the payment link, an action answered 202 with its "done in this tab only" toast, a
contact made on CRM → Contacts listed and on its own page, then **Reset demo** marked, and after it the recorded
contacts back and the new one gone; the contacts list narrowed by queries no recording has (`smoke=1` added, so
another recording always answers): a lifecycle and a tag together, a search and a limit; an unrecorded read answered
`not_in_demo`, no CSP violation, the console's policy without Meta, noindex; and what the recording must show: the
approved prices and the currency switch on `/pricing/`, no table there scrolling sideways at 375, 545, 720 or 801 px
(N-01), the inbox's and the token statement's "Auto-reply" and "AI chat" labels, the token pages, the plans, Plan &
billing's refunds, tax details and dunning, ops' Pricing approved and without Owletly's own costs, ops' revenue in
every reporting currency, none of them answering `not_in_demo`; `--shots DIR` saves screenshots). On a
`*.netlify.app` host Netlify injects its own toolbar into every page (`<script async src="/.netlify/scripts/hud?…">`)
and our policy blocks it: the smoke reports that as a **warning**, not a failure, but only while the page's own HTML
(fetched, the injected tag removed) has no inline script and the violation is that script from the page's own host,
or an inline script on a page carrying it (`src/hosted.ts`); any other violation fails. Then open `/`, `/app/`,
`/ops/` and `/pay/` in a browser (a normal window), as in §3.

### 4.4 Vercel (the chosen host)

Vercel reads neither `_headers` nor `_redirects`; `apps/demo/vercel.json` says the same in its terms. It is rendered by
`renderVercel` in `apps/demo/scripts/lib/host.ts` and pinned by `host.test.ts`: regenerate it with `npx vitest run -u` in
`apps/demo`, never by hand.

Someone with the Vercel account creates the project once; every push to the production branch then redeploys:

1. [vercel.com/new](https://vercel.com/new) → **Import Git Repository** → `Lumetrix-Advanced-Technologies/project-sola` (access to this repository
   only; the plan: [web-hosting §3.2](web-hosting.md#32-vercel)).
2. **Root Directory** `apps/demo`, with files outside the root directory included. **Framework Preset** Other. Leave the
   build, output and install fields empty: `vercel.json` sets them. No environment variable or secret is needed.
3. **Node.js version** 24.x and **Production Branch** `dev` (`master` once it is merged), in the project's settings.
   Redeploy if either was changed after the first deploy.
4. **Domains**: add `demo.owletly.com`, then create the record Vercel shows at Spaceship (a CNAME with Host `demo`). The
   server uses no `demo` record, so nothing there changes.
5. Verify (§4.3), with `npm run demo:smoke -- --url https://demo.owletly.com`.

Differences from Netlify:

- An API request that reaches the host gets Vercel's plain 404, not the `not_in_demo` JSON.
- `/app`, `/ops` and `/pay` without the slash are answered with the app's page, as on Netlify, and the page then moves
  itself to the path with the slash (`src/runtime/start.ts`): only there does the service worker control it.

The owletly.com site is a **second project**, with its own config: [web-hosting §3.2](web-hosting.md#32-vercel). The demo's
own copy of the site at `/` carries the demo banner and is never indexed.

## 5. Refresh the recording

Record again when screens or the API change (a screen shows "Not in the demo" where it used to work, or the data
looks wrong). It needs the dev infrastructure, Go, Playwright's Chromium and the brain's virtualenv. The last measured
run took about 45 minutes on a laptop, before the walk looked around screens (below); looking around takes longer, by
how much is not measured yet: the run prints how long each app and the whole run took, so write the number here after
the next recording.

A catalogue change alone (copy, availability, a quote's limits) may be carried into the recordings without recording
again, as the public beta's B1 and the phase 3b follow-ups did (the POS catalogue of B3, B4 and B9: BUG-1317, BUG-1375):
edit only those answers, as core now gives them, and keep `apps/demo/src/recorded-copy.test.ts` (what the recordings must
say of the catalogue) green. Anything a screen shows beyond the catalogue needs a new recording.

```bash
make up                          # the dev Postgres and Redis (docker compose); the dev core on :8080 may keep running
npx playwright install chromium  # once per machine
make -C services/brain venv      # once per machine: the scratch brain of the AI chat examples (skipped without it)
npm run demo:record              # writes apps/demo/fixtures/{console,ops,checkout}.json
npm run demo:build && npm run demo:serve
git diff --stat apps/demo/fixtures
```

What `demo:record` does (`apps/demo/scripts/record.ts`, `lib/stack.ts`, `lib/scenes.ts`, `lib/crawl.ts` with its
guards and capture in `lib/capture.ts`, `lib/quotes.ts`, all unit tested; the walk's guard and blocker also in a real
Chromium when it is installed):

| Step | Detail |
|---|---|
| scratch database | `owletly_demo_rec` on the dev Postgres, migrated, loaded with the dev seed (`owletly seed`: *Dhaka Threads* with its staff, orders, conversations, channel connections in simulator mode, billing on the v2 tiers owlKEEPER Pro, owlERP, owlCONNECT, owlLIVE and owlXR, owlEDU, every module's demo data, and the platform operator) |
| scratch owletly-core | `go build` of the working tree, on **:8099**, `OWLETLY_ENV=dev`, simulator mode, the **in-process event bus** (never the dev NATS stream), **Redis index 13**, random secrets and seed password for the run, an empty knowledge base; first talking to the scratch brain (next row), then restarted on the heuristic brain for the walk (never the brain on :8090) |
| scratch brain | only while the sample activity runs: owletly-brain from `services/brain/.venv` on **:8098**, its only LLM backend the brain package's **fake model server** (`owletly_brain.fakellm`, **:8097**, no model: asked to phrase a reply it returns the brain's own safe draft), each with a random key; the brain's environment is built from scratch, so no provider key of the machine reaches it. Stopped before the walk. Gemma instead of the fake model is an option (below) |
| sample activity | `lib/scenes.ts`, through the API and the simulators only (never the database). Customers write to the shop's simulated WhatsApp number through closer's signed webhook (the simulated Meta app's public secret, accepted in dev simulator mode only) and the agent answers, metered: one with AI replies off (**Auto-reply**); then, a scene of its own, one that starts as an auto-reply and is upgraded when the AI replies (**AI chat**, the difference charged) and one answered by the AI from the start (**AI chat**). The AI replies are switched on for the shop by the operator (closer's `llm_enabled`, an audited setting) only for those turns and back to the seed's default afterwards. The owner buys token packs with bKash on the payment simulator: the smallest one's first attempt declined (a "payment failed" dunning event), the second paid; the next one paid and refunded on request (Refunds). The owner sends two reports with the console's feedback button (an idea and a question, both starting "Sample report:"), so the console's report updates and ops' feedback desk show something, and makes a read-only API key "Spreadsheet export (sample)" (Settings → API keys) whose secret is dropped at once. Without the brain's virtualenv the AI chats are skipped (a warning says so) |
| dev servers | the console, ops and checkout on **:5291, :5292, :5293**, proxied to :8099 |
| walk | Playwright (its own headless browser, a fresh context per app): the console as the owner and ops as the operator (with an access reason stated, so the audited reads of the shop's workspace are recorded), every static screen of their route tables, then every in-app link found (at most 16 screens of one shape, such as order details, in the console and 10 in ops, plus up to 8 more whose row shows a status not seen yet), every tab on a screen; on the first screen of each shape it also looks around with writes held back (below). Every request but the local stack's is refused |
| quotes | the console's plan and module quotes, each choice tried (below) |
| checkout | every payment link the console lists (up to 40) and up to 10 try-on and game links, opened as a shopper opens them; the delivery and payment quotes of the open carts (below); then one shopper order placed end to end on the demo payment link (form, quote, order, its status page, then that page opened fresh) |
| scrub and audit | §6; a write's body key is taken of its scrubbed body (below); a fixture with any finding is **not written** |
| a recording cut short | an app whose walk broke or ran out of time, or a checkout whose demo order was not placed, is written as `fixtures/<app>.partial.json` beside the fixture it would replace, and the run ends with an error (below) |
| take down | processes stopped (the scratch brain, its model server or Gemma too), the database dropped, Redis index 13 flushed, temporary files removed; also when a step fails, on Ctrl-C, SIGTERM or SIGHUP, and on an uncaught error |

Options: `--only=console,ops,checkout` (the others keep their files; link tokens are numbered per run, so the console's
payment links open the checkout's recordings only when both were recorded in the same run), `--max-pages=N` (default
500 per app), `--explore=S` (seconds of looking around per new kind of screen, default 12; `0` walks links and tabs
only), `--minutes=N` (the most one app's walk may take, default 150), `--accept-partial` (write a recording cut short
as the app's fixture anyway, and end without an error), `--keep` (leave the stack up after recording and print the
run's password; Ctrl-C takes it down). Environment: `OWLETLY_DEMO_DB`, `OWLETLY_DEMO_REDIS_DB`,
`OWLETLY_DEMO_CORE_PORT`, `OWLETLY_DEMO_PORTS` (three ports), `OWLETLY_DEMO_BRAIN_PORTS` (the scratch brain's and its
model server's, default `8098,8097`), `OWLETLY_DEMO_BRAIN_PYTHON` (the brain's virtualenv Python), `OWLETLY_DEMO_LLM`
(`gemma`, below), `OWLETLY_DEMO_LLAMA_SERVER` (a `llama-server` binary), `OWLETLY_DEMO_LLM_THREADS` (Gemma's CPU
threads, 2 to 5, default 4), `OWLETLY_MODELS_DIR` (where the Gemma file is, default `deploy/ai/models`),
`OWLETLY_LLM_IMAGE` (the llama.cpp image), `OWLETLY_DEMO_BIN_DIR` (prebuilt `owletly` and `owletly-core` instead of
`go build`), `OWLETLY_DEMO_BROWSER` (a Chrome or Chromium executable), `OWLETLY_DEMO_DEBUG_DIR` (a screenshot of the
placed order).

The walk also opens ops' revenue page in each reporting currency (`/revenue?currency=USD`, `…=BDT`; AUD is the
default), so its currency switch works in the demo.

The recorder refuses to start when the database name is not `owletly_demo_*`, the Redis index is 0 or holds keys, or
a port is taken. If it was killed hard (`kill -9`, or a second Ctrl-C, which leaves before the clean-up is done),
clean up by hand:

```bash
docker compose exec -T postgres psql -U owletly -d postgres -c 'DROP DATABASE IF EXISTS owletly_demo_rec WITH (FORCE)'
docker compose exec -T redis redis-cli -n 13 FLUSHDB
docker rm -f $(docker ps -q --filter name=owletly-demo-llm-)   # only after OWLETLY_DEMO_LLM=gemma
```

A screen the walk never reached answers "Not in the demo": link it from a screen the walk visits, or raise
`--max-pages`. A dialog's, drawer's or row's own requests are recorded only where the walk looks around (the first
screens of each shape) and only behind what it may press.

How the walk looks around, what it holds back, and what happens when a step goes wrong:

- **Looking around.** On the first screen of each shape (and on up to two more whose row showed a status not seen
  yet), the walk opens the screen afresh and presses what a person presses to look, not to change: on its default tab,
  then on up to three of its other tabs, each opened afresh too (a tab that puts itself in the address, such as
  `?tab=parcels`, by that address). First, for up to 12 seconds (`--explore=S`; half that on another tab), up to twelve
  rows of a clickable table, one of each status first: a row's drawer asks for that row's own record, which the demo has
  for no other row. Then, in another 12 seconds shared between them: up to six other options of each of its first four
  selects, up to twelve chips and radios, and up to fourteen buttons that open a menu, dialog or drawer (those that say
  so, `aria-haspopup` or `aria-controls`, first), with up to six items of a menu, one level deep. Everything opened is
  closed again with Escape; a press that left the screen, switched its tab or opened a dialog that will not close is
  undone by opening the screen again. A press that leads to another screen adds that screen to the walk. Only the
  page's `main` is explored (never the header with the account menu). Never pressed: a button that would submit its
  form (a submit button, or a button of a form that has one that is not `type="button"`), a select inside such a form,
  and any button, chip or menu item whose name says save, send, pay, buy, delete, cancel, refund, approve, sign out and
  the like (`risky`). A link a half-built screen makes (`/contacts/undefined`, `?id=null`) is never followed.
- **The write guard.** From the first press until the next screen opens (a draft saved a moment after the last press
  is held too), and while a screen found by pressing is visited, every write is held back in the page: answered 202
  there, never sent to owletly-core, never recorded. Except the ones that only read: the plan, module, order and
  checkout quotes, a segment's preview, a broadcast's audience count, the live-comment parser, shield's what-if score,
  and ops' list actions whose body asks for nothing to be done (not `run: true`, with which `books.tax_rate_changes`
  runs the tax-rate switch, and no confirmation; `readOnlyWrite`). A screen reached by a link sends what a visit sends,
  as before. The guard wraps the page's `fetch` (the apps send every API request with it, a test checks), so nothing
  is intercepted and the browser cache stays on (Playwright's request routing would switch it off and reload every
  module on every screen). Every request but the local stack's goes to a proxy on loopback that refuses it, so no
  font, SDK or provider call leaves the machine; the run lists the hosts it refused. A browser `confirm()` is answered
  "no"; "leave this page?" is answered "yes" (a form the walk touched asks it).
- **Quotes by body.** A write is also recorded under its body (`writeKey`: the request and a hash of its JSON body,
  §2.1), and its first successful answer stays under the plain key as the fallback. The hash is taken of the body as
  scrubbed (§6): the demo's page sends what it was shown, which is the scrubbed recording, so a body carrying a phone
  number or an email address still finds its answer. A body carrying a date does not: the demo moves dates forward
  (§2.1), the page sends other dates and gets the path's first answer. The recorder asks for the quotes a person can
  ask for. On Plan & billing → products: every tier of every product and one or two extra seats, monthly and yearly.
  On the module picker: every bundle and module switched on or off alone, monthly and yearly. On the demo payment
  link: every delivery district with every payment method, and one and two more of the first item. On the next two
  open carts: the first six districts with every payment method. owletly-core lets one shopper ask for 120 quotes an
  hour on a link (checkout's `quote_requests_per_hour`) and the demo link alone takes more, so the recorder raises that
  setting to 10,000 for the shop on the scratch stack, as the operator, for the sweep and puts the default back after.
  A "too many attempts" answer (429) is never kept, and neither is a server error under a body: the run warns, and
  the demo answers that body from the plain key. Token packs have no quote: buying one is a payment, which the walk
  never presses.
- **When a step goes wrong.** Each scene has its own time limit (the auto-reply 3 minutes, the AI chats 10, the packs
  4, the feedback 2, the key 1). A scene that fails or runs out of time is stopped (its requests and waits end there),
  reported and undone where it can be (AI replies switched back off), and the other scenes still run. A screen that
  does not settle within 45 seconds (plus up to a minute and a half of looking around) is given up and the walk goes on
  in a fresh tab; so do three failures in a row. Each quote screen, checkout link and cart is a step of its own: one
  that fails or hangs is reported and the next goes on (in a fresh tab after one that hung), and the demo order is
  placed whatever happened to the quotes. A promise nobody waited for (work on a tab that was given up) is reported
  and the run goes on.
- **A recording cut short.** When an app's walk broke or ran out of time (`--minutes`), or the checkout's demo order
  was not placed, what was captured is scrubbed and audited as usual but written as `fixtures/<app>.partial.json`:
  the committed fixture stays as it was and the run ends with an error that says why. Record again; or move the
  partial file over the fixture to try it (`git checkout apps/demo/fixtures` puts the old one back); or record with
  `--accept-partial` to write a cut-short recording as the fixture. Never commit a `.partial.json`. Every warning is
  listed again at the end of the run: read them, and `git diff --stat apps/demo/fixtures`, before committing.
- **Real AI replies (optional, off by default).** `OWLETLY_DEMO_LLM=gemma npm run demo:record` gives the scratch
  brain a real model: Gemma 4 E2B (`deploy/ai/models/gemma-4-E2B-it-Q4_0.gguf`, the founders' launch choice) on
  llama.cpp's server, on loopback port 8097, with the brain's guardrails and its 12-second reply deadline as in
  production (owletly-core waits a fixed 15 seconds for a reply). It runs a `llama-server` binary
  (`OWLETLY_DEMO_LLAMA_SERVER`, or one on the PATH), else the llama.cpp image `deploy/ai/compose.ai.yml` pins, only if
  that image is already pulled (`docker run --pull never`): nothing is downloaded. Before the first customer writes,
  the brain's own warm-up (the one its scorecard runs) puts both of its system prompts in llama.cpp's prompt cache,
  so a reply only has its own few lines to read. Without the model file or a server, or when Gemma does not answer,
  the recorder says so and uses the fake model server. A reply that misses the deadline or that the guardrails refuse
  falls back to the template, and the AI chats scene fails; the recorder then plays it again on the fake model server
  with two other made-up customers (Farhana Islam, Sabbir Ahmed, WhatsApp ids `8801000000104` and `…105`), so the
  "AI chat" labels are there either way, and the inbox also keeps the Gemma try's conversations. §6 ("No model ran")
  and §7 describe a recording made without this option. The model keeps nothing (D-746). It needs about 3.5 GB of
  free memory while the scenes run. Untested end to end so far.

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
- **What a visitor does stays with them**: the tab's own changes (§2.1) live in that tab's `sessionStorage` and are
  never sent anywhere; the next visitor, and the same person in another tab, sees the recording. A secret typed into
  a form (a password, a provider's token) is never kept, not even there.
- **Policies**: each app keeps its production CSP, opener policy, framing and referrer rules (§2.4); the console's
  has no Meta origins. Each service worker controls only its own path.

## 7. Limitations

- Changes stay in the tab (§2.1): what someone creates, edits, archives or deletes shows in that tab until **Reset
  demo**, the tab closes or a new recording is deployed; other tabs, browsers and people see the recording. Actions
  (confirm, send, sync, cancel), payments, refunds, messages, invitations and provider calls are only accepted: the
  toast says so and the screen does not change.
- **A new sales order, return, purchase order or journal entry is not kept**: only owletly-core prices their lines
  (prices, discounts, VAT, delivery). Saving one shows the toast, and the app then opens a page the demo does not have
  ("Not in the demo"). Editing an order's other fields (its address, its notes) is kept.
- A new record is built from the newest sample record of its list: fields the form does not send are empty, 0 or the
  sample's kind of value (a status, a currency, a setting such as plays per contact). A status the form does not send
  is therefore the newest sample's: usually the first one (a draft, a lead), not always. Its own page opens only where
  the recording has a detail answer for that kind of record (contacts, products, campaigns, …); what sits under it
  (its timeline, its stats) is empty or 0. A new product's sizes carry its price and category, but their SKUs and
  names stay blank (owletly-core derives them) and their own pages say "Not in the demo".
- Only a record archived in this tab can be restored back into the lists; one archived in the recording comes back
  restored on its own page, but its lists stay as recorded.
- Summary numbers (stat tiles, counts, dashboards, reports) stay as recorded: they do not follow the tab's changes.
- Screens and dialogs the walk did not reach say "Not in the demo".
- A query nobody recorded gets the closest recording narrowed by its simple filters (a field of the items, `q` /
  `search`, `limit`; §2.1). A filter on something the items do not carry (a date range, `include_archived`, a related
  record's field), or one owletly-core applies by a rule of its own (incidents' `status=open`), still shows the
  closest recording, and only the recorded first page is filtered.
- No live updates; AI replies, live sessions and sync are whatever was recorded.
- The "AI chat" examples were phrased by no model (the fake model server returns the brain's template, §6): they read
  like the auto-replies.
- The console prices plans and packs in the shop's own currency (taka) and has no currency switch: the BDT / USD / AUD
  switch is on `/pricing/`. A quote is a POST answered per body: a plan the recording quoted shows its own quote, any
  other plan the path's first recorded quote.
- The sample shop is paid up: its dunning history is the one declined pack payment, never an overdue plan.
- Dates move forward in whole days; totals for "today" or "this month" stay as recorded.
- The try-on page's 3D models load from the seed's asset URLs and may not appear.
- A browser with service workers off (some private windows) cannot run the demo: a toast says so.

## 8. Troubleshooting

| Symptom | Cause and fix |
|---|---|
| Every screen says "Not in the demo" or shows network errors | The service worker did not start: a private window, an `http://` LAN address, or blocked site data. Use a normal window over https (or `localhost`). |
| An app shows a blank page after a new deploy | An old service worker or `index.html` in the cache: reload once (the worker revalidates on every visit). |
| Something made or edited in the demo is gone | Changes stay in one tab (§2.1): another tab, a closed tab or another browser shows the recording. In a window that refuses site storage they last only until the page reloads. |
| A screen looks wrong after trying things out | **Reset demo** on the banner (console, ops, checkout) forgets the tab's changes in every part and reloads; closing the tab does too. |
| A save shows "Demo: done in this tab only — nothing is sent." and nothing changes | The write is an action, money, a message or a provider call, a record owletly-core prices from its lines (a new order), or its shape is not in the recording (§2.1): the demo accepts it and keeps nothing, by design. |
| `demo:smoke` warns: "the host's own toolbar, blocked by our policy" | Netlify's toolbar (`/.netlify/scripts/hud`), injected on `*.netlify.app`; our CSP blocks it, as it should. Nothing to fix (the toolbar can be switched off in the Netlify project's settings). If the same check **fails**, the page's own HTML has an inline script or another script was blocked: fix that page. |
| `npm run demo:build` fails: "fixtures … missing" | The fixture files are not in the checkout: run `npm run demo:record` or restore them from git. |
| `npm run demo:build` fails: "mockServiceWorker.js changed shape" | msw was upgraded and its worker changed: update `patchWorker` in `apps/demo/scripts/lib/host.ts`. |
| `demo:record` refuses: "Redis index 13 holds N keys" | Another tool uses that index: `OWLETLY_DEMO_REDIS_DB=<empty index>`. |
| `demo:record` refuses: "port … is in use" | Another dev server: `OWLETLY_DEMO_PORTS=a,b,c`, `OWLETLY_DEMO_CORE_PORT=…`, `OWLETLY_DEMO_BRAIN_PORTS=a,b`. |
| `demo:record`: "no owletly-brain virtualenv … the AI chat examples are skipped" | `make -C services/brain venv` once (Python 3.12+), or `OWLETLY_DEMO_BRAIN_PYTHON=<a python with owletly_brain installed>`; then record again. |
| `demo:record`: "… the agent's reply is flagged […], expected …" | The agent or billing's meter changed how it labels a customer conversation: the message lists the thread; fix `lib/scenes.ts` (or the regression) and record again. |
| `demo:record`: "still holds something private; nothing was written" | The audit found something (§6): read the finding, extend the scrubber in `src/scrub.ts` (with a test), record again. Never relax the audit. |
| `demo:record`: Playwright could not start Chromium | `npx playwright install chromium`, or `OWLETLY_DEMO_BROWSER=/usr/bin/google-chrome`. |
| The Netlify or Vercel build fails on Node | The site needs Node 24 (Netlify: `NODE_VERSION` in `netlify.toml`; Vercel: Node.js version in the project's settings): the build script is TypeScript run by Node itself. |
| Vercel: an app opens blank, or a deep link is a 404 | The project does not use `apps/demo/vercel.json`: check that **Root Directory** is `apps/demo` and that the build, output and install fields are empty. |
| `npm run demo:build` fails on Windows: `"Wheel" is not exported by "src/play/Wheel.ts"` | `apps/checkout/src/play/` holds `Wheel.tsx` and `wheel.ts`, one name on a disk that ignores case. Build on Linux (Vercel and Netlify do) or in WSL. |

## 9. Take it down

When the alpha server is up, the demo can stay as a click-through for the team or go. To remove it: on Vercel, the project →
**Settings** → delete the project, then delete the `demo` record at Spaceship; on Netlify, the project → **Project configuration → General → Delete project** (or `npx netlify-cli sites:delete <site id>`).
Nothing else depends on it; `netlify.toml`, `apps/demo/vercel.json` and `apps/demo` can stay in the repository.
