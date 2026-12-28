# Runbook — Hosting the web apps (console, ops, checkout) and owletly.com

> Status: **Living** · Owner: Platform / Frontend · Created 2026-12-05 · Design: [ADR-0016](../adr/0016-frontend-react-vite-three-apps.md)
> (three static SPAs), [ADR-0018](../adr/0018-edge-and-ingress.md) (thin edge: TLS, routing, HSTS) ·
> Policy and threat model: [`security.md`](../architecture/security.md) §2.1.1 · Code: `deploy/web/`

The three apps are static Vite builds (`apps/<app>/dist`); so is the owletly.com site (`apps/site`, §1.1, added
2026-12-07). What a host must add is a set of **response headers**:
the CSP (with `frame-ancestors`, which a meta tag cannot carry), the opener policy, nosniff, referrer and
permissions policies and HSTS. The headers are host-agnostic: one source of truth, rendered for each kind of host.

**Where each part runs (2026-12-21).** The marketing site and the demo go to **Vercel** (§3.2); the real console, ops, checkout
and the whole backend stay on the one Singapore server behind Caddy ([deploy](deploy.md), ADR-0026). Set up, **not yet
deployed**: no Vercel project exists and no DNS record points at one. This departs from ADR-0026 for the site only (it
puts everything on the server) and has no decision-log entry yet.

**The front end apart from the back end (2026-12-28, [ADR-0034](../adr/0034-front-end-and-back-end-hosted-apart.md)).** The
web apps are also a deployment of their own, the **web stack** (`deploy/web/stack/`, §3.4): the same files on an edge
of their own, on another server or as a second compose project on the API's host, pointed at the API at deploy time.
Until a server runs it, the default above holds: the API server's edge serves every app.

Contents: 1 What each app sends · 2 Where the headers come from · 3 Build and pick a host (3.1 Validate the host
configs, 3.2 Vercel, 3.3 one build, any API, 3.4 the web stack) · 4 Verify a deploy · 5 Change a policy · 6 The console's
service worker (the POS app) · 7 Limitations · 8 Change a web app's origin

---

## 1. What each app sends

| | console (`app.owletly.com`) | ops (`ops.owletly.com`) | checkout (`pay.owletly.com`, shopper pages) |
|---|---|---|---|
| CSP | `apps/console/src/csp.ts` (Meta's JS SDK for live Meta connect; images from Meta's media CDN for customer photos in the inbox) | same-origin, Google Fonts | merchant images and 3D assets over https, `'wasm-unsafe-eval'` + blob: workers (model-viewer) |
| `frame-ancestors` / `X-Frame-Options` | `'none'` / `DENY` | `'none'` / `DENY` | `'none'` / `DENY`: opened from chats as top-level pages, never embedded; a framed "Confirm order" is a clickjacking target |
| `Cross-Origin-Opener-Policy` | **`same-origin-allow-popups`**: Facebook Login for Business and WhatsApp Embedded Signup open Meta's dialog in a popup that must keep its opener. **Never `same-origin`.** | `same-origin` | `same-origin` (payments leave by top-level redirect, never a popup) |
| `Referrer-Policy` | `strict-origin-when-cross-origin` | `same-origin` | `no-referrer` (the link token is in the path) |
| `Permissions-Policy` | microphone, location, payment, devices, topics off; `camera=(self)` and `usb=(self)` for the POS app's barcode scanning and its ESC/POS receipt printer (`/pos`, track B4; Web Bluetooth needs no entry, its default is the origin itself) | camera off too | camera off too, `xr-spatial-tracking=(self)` for the try page's AR |
| also | `X-Content-Type-Options: nosniff`; HSTS `max-age=31536000; includeSubDomains` (production only) | + `X-Robots-Tag: noindex, nofollow` | + `X-Robots-Tag: noindex, nofollow` |
| caching | `/assets/*` (content-hashed): `public, max-age=31536000, immutable`; everything else (index.html, deep links): `no-cache` (revalidates on every use) | same | same |

Caching is the same on every host config (`ASSET_CACHE`, `HTML_CACHE` in `deploy/web/headers.ts`), with one exception:
Netlify and Cloudflare Pages join the values of every `_headers` rule that matches a path, and a rule cannot leave
`/assets/` out, so `_headers` sets Cache-Control on `/assets/*` only and index.html keeps the host's default,
`public, max-age=0, must-revalidate`, which revalidates on every use too. Where the config serves the files itself
(nginx, Caddy), a missing hashed file is a plain 404: never index.html, and the 404 is not cached.

The API (`api.owletly.com`, owletly-core) sets its own headers; this runbook is only the static apps.

### 1.1 The owletly.com site (`apps/site`)

Founders' NEW-2 puts the public site on the apex (`owletly.com`, `www.` redirects to it): a short landing page and the
legal pages at `/legal/<page>/`, rendered **at build time** from `kb/legal/drafts/*.md` (terms, privacy, acceptable use,
data deletion; the alpha tester agreement too, unlisted and `noindex`). Every legal page shows a "Draft for review" note
and carries `noindex` while its draft's status line says Draft. Drafting notes (`<!-- NOTE … -->`) never reach a page;
`**[A] (publish once …)**` paragraphs are left out and `**[B] (publish until …)**` ones published (`apps/site/src/markdown.ts`).

| | site (`owletly.com`) |
|---|---|
| CSP | `default-src 'none'`; its own stylesheet, self-hosted Poppins (`font-src 'self'`) and images (`img-src 'self' data:`); **no script at all**, no `connect-src`, `form-action 'none'` (the waitlist is an email to support@), `base-uri 'none'` |
| `frame-ancestors` / `X-Frame-Options` | `'none'` / `DENY` |
| `Cross-Origin-Opener-Policy` | `same-origin` |
| `Referrer-Policy` | `strict-origin-when-cross-origin` |
| `Permissions-Policy` | every powerful feature off |
| also | nosniff; HSTS (production); **indexed** (no `X-Robots-Tag`); `robots.txt` blocks nothing: the unlisted tester agreement, the legal drafts and a proposed pricing page stay out of search through their `noindex` meta, which a crawler reads only if it may fetch the page (a `Disallow` would hide the `noindex` and let the bare URL be indexed from outside links) |
| serving | **static pages, not a single-page app** (`SERVING` in `deploy/web/hosts.ts`): a path is a file or a directory with an `index.html`; anything else is `404.html` with status **404**, never the landing page with 200. `/legal/terms` redirects to `/legal/terms/` |

Build: `OWLETLY_EDGE_DOMAIN=owletly.com OWLETLY_EDGE_OUT=/tmp/edge npm run build -w @owletly/site` (the domain sets the
canonical links and the console link `https://app.<domain>/`). The entry script only carries the CSS through Vite (hashed,
with the fonts); the plugin (`apps/site/prerender/plugin.ts`) drops the JS chunk and writes every page. `npm run dev -w
@owletly/site` (port 5176) renders the same pages per request, so an edit to a legal draft shows on reload.

**The pricing page** (`/pricing/`, alpha-plan P2b; founders P2-05, P2-14, B-10) is built from owletly-core's public
catalogue, `GET /public/v1/billing/catalog?currency=BDT|USD|AUD`, read **once per build**: from the API named by
`OWLETLY_PRICING_API` when it is set (a local preview; a failed read stops the build), otherwise from the committed
snapshot `apps/site/src/pricing/catalog.snapshot.json`. **The release builds from the committed snapshot**
(`deploy/prod/web.Dockerfile` sets no `OWLETLY_PRICING_API`), and ops → Pricing compares its catalogue with that same
snapshot (it is built into the same image from the same commit). Visitors fetch nothing. Since
2026-12-11 the page shows **pricing v2** (ADR-0027, founders D-1121 and D-1124; the v1 module prices the endpoint still
carries are not read): for each product a table like the founder's owlKEEPER table (Free start, Pay as you go, the
monthly plans: price and what each includes: tokens and what they buy, seats, limits, what it adds), what each metered
action costs in tokens and money per market (coming-soon actions marked), the token packs with their price per 1,000,
the bundles of plans, what never uses tokens and what happens at zero, and the token rules (a prepayment for Owletly's
own services: not money, not transferable, no cash value; tax charged when tokens are bought; how long packs last, the
refund window of an untouched pack and the plan-token rollover, all three from the catalogue: `packs[].expiry_days`,
`token.pack_refund_business_days`, `token.plan_rollover`, N-11). On a narrow screen each table becomes cards, each cell
named by its column, below the width where it fits beside the page's gutters, so nothing scrolls sideways (N-01): the
product tables up to 40rem, the packs up to 34rem, the actions up to 50rem (their names do not wrap; the "Coming soon"
badge sits under the name, BUG-0984, so the table needs its 40rem, 642px measured; up to 50rem the cards are no taller
than the table would be; `npm run demo:smoke` checks 375, 545, 720 and 801px, and a longer action name means measuring
again, `page.test.ts`). The founder's equivalents
("1,000 AI chats and 50 confirmation calls …") are shown in taka; other currencies get a plain count of AI chats. The
page is HTML and CSS only (the policy allows no script): the currency is a radio group and a generated stylesheet
(`assets/pricing-<hash>.css`) shows the chosen currency's prices using `:has()` (a browser without it sees taka); the
console's plan picker quotes a selection live. owlEDU is listed as free and optional. While the catalogue's
`pricing_status` is `proposal` the page says "Proposed prices" and carries `noindex`,
like the legal drafts; the page loses the note and is indexed only from the release whose snapshot carries the
founders' approval. The per-market tax note comes from each catalogue's own label: "includes VAT 5%" / "includes GST
10%" where the price carries the tax (P2-05), and for the international (USD) view a GST-free export to a business,
which accounts for its own country's VAT or GST itself (reverse charge, founders P1-07, terms of service 5.2); the page
never claims a customer's own country tax is included. `robots.txt` blocks nothing, so crawlers can read each page's
`noindex`.

**Pricing snapshot refresh** (review 2: the public page used to fall behind the catalogue invisibly). A price change or
the founders' approval recorded in ops → Pricing changes what the console quotes at once, but owletly.com/pricing only
with a site release. Ops → Pricing shows a card "owletly.com/pricing" with the date and status of the snapshot this
release was built from, "Matches these prices" or "Behind these prices", and what differs. To publish:

1. `OWLETLY_PRICING_API=https://api.owletly.com npm run pricing:snapshot -w @owletly/site` (the answer is parsed with the
   page's own rules before anything is written, so a broken answer never replaces a good snapshot; the snapshot's
   `source` is the endpoint's path, never the API origin, since ops and the demo bundle the file: N-07);
2. review the diff of `catalog.snapshot.json`, commit, and release (`owletly-web`);
3. `OWLETLY_PRICING_API=https://api.owletly.com npm run pricing:check -w @owletly/site` lists what the committed
   snapshot shows differently from production and exits 1 while anything does. **The release runs it** (2026-12-08):
   `.github/workflows/release.yml` job `pricing` compares the snapshot with the API named by the repository variable
   `OWLETLY_PRICING_API`, and the image builds (`images`) need it, so a release whose public pricing page would differ
   from production's catalogue stops before any image is built or signed. Until that variable is set (once production
   answers) the job is skipped with a notice. `deploy/prod/web.Dockerfile` clears `OWLETLY_PRICING_API` for the site
   build and refuses an image without `/pricing/`, so the page is always the reviewed, committed snapshot.

The single-server edge (`deploy/prod/caddy/Caddyfile`) serves the apex from `/srv/owletly/site` with
`import /etc/caddy/apps/site/site.caddy`: `deploy/prod/web.Dockerfile` builds `@owletly/site` with `kb/legal/drafts/` in its
build context (since 2026-12-07; the hand-written placeholder `deploy/prod/site/` is gone). `deploy/prod/smoke.sh` checks
the landing, the alpha tester agreement and a real 404.

## 2. Where the headers come from

`deploy/web/headers.ts` is the **one source of truth** (`POLICIES`, `securityHeaders(app, {stage, apiOrigin})`):

| Where | What | Code |
|---|---|---|
| `npm run dev -w @owletly/<app>` | every response carries the headers; the CSP is the production one plus `'unsafe-inline'` script (React Fast Refresh's preamble) and `ws:` / `wss:` (HMR). `OWLETLY_DEV_CSP=off` drops only the dev CSP | `deploy/web/vite.ts` |
| `npm run build -w @owletly/<app>` | the CSP as `<meta http-equiv>` in `index.html` (a host without headers still gets a strict policy) and **`dist/_headers`** (Netlify / Cloudflare Pages) with the production set | `deploy/web/vite.ts`, `hosts.ts` |
| `OWLETLY_EDGE_OUT=<dir>` at build time | also writes `<dir>/<app>/{_headers,nginx.conf,Caddyfile,envoy.yaml}` for **this** build (its API origin); `OWLETLY_EDGE_DOMAIN` overrides the host name | `deploy/web/vite.ts` |
| every build of the console, ops and checkout | **`dist/owletly-config.json`**, the runtime configuration (`apiUrl`, `consoleUrl`, `siteUrl`, `checkoutUrl`) the app reads before it creates its API client (§3.3) | `deploy/web/vite.ts`, `packages/sdk/src/runtime.ts` |
| `node deploy/web/configure.mjs <dist> --api-url …` on a host | rewrites `owletly-config.json`, the meta CSP in `index.html`, `dist/_headers`, the console's `sw.js` precache entry and (`--hosts`) the host configs, for another API without a rebuild (§3.3) | `deploy/web/configure.mjs`; checked by `deploy/web/configure.test.ts` |
| `npm run preview -w @owletly/<app>` | the production set without HSTS (plain http) | `deploy/web/vite.ts` |
| `deploy/web/hosts/<app>/` | reference configs for the production hosts: the console and the checkout with the API on `https://api.owletly.com` (cross-origin), ops same-origin with `/ops`, `/v1` and `/public` forwarded to an upstream (`OWLETLY_OPS_API_UPSTREAM` in Caddy, the `upstream` block in nginx, the cluster `owletly-ops-api` in Envoy; `hosts.ts` `REFERENCE_API`, `OPS_API_PROXY`) | generated; checked by `deploy/web/headers.test.ts` |

Browsers enforce the meta policy **and** the header policy, so the header CSP must stay the meta CSP plus
`frame-ancestors`: `deploy/web/headers.test.ts` (run with the ops workspace's tests) fails if they drift apart, if an
app's `vite.config.ts` sets a policy of its own, if `frame-ancestors` or the COOP of an app changes, or if a reference
file in `deploy/web/hosts/` no longer matches the generator. `deploy/web/configure.test.ts` holds the same line for a
configured build: a build for origin A configured for B carries exactly the policy a build for B carries (the generated
text for every app and origin, and real `vite build` output of the console, ops and checkout).

## 3. Build and pick a host

1. Take the release's archive (`owletly-web-<app>-<tag>.tar.gz`, §3.3), or build with the production API origin (it
   goes into the console's and the checkout's `connect-src` and into `owletly-config.json`):
   `VITE_OWLETLY_API_URL=https://api.owletly.com OWLETLY_EDGE_OUT=/tmp/edge npm run build -w @owletly/console`
   (the same for `@owletly/checkout`). **Not ops**: `api.<domain>` answers 404 for `/ops`, so ops is built without
   `VITE_OWLETLY_API_URL` and served by a host that forwards its API (step 3; hosting-topology WEB-3, EDGE-4, DEP-5).
   Without `VITE_OWLETLY_API_URL` an app calls the API on its own origin (`/v1`, `/public`, `/ops`), so the host must
   route those paths to owletly-core. The value is an origin
   with no path (the API sits at the root of its own origin); a build with a path stops. For another API than the one
   the build names, run `configure.mjs` on the files (§3.3) instead of building again.
2. Publish `apps/<app>/dist` and add the headers with **one** of:

| Host | What to do |
|---|---|
| **Cloudflare Pages** | publish `dist/` as it is: `_headers` is read, never served; the SPA fallback to `index.html` is automatic |
| **Netlify** | publish `dist/`; `_headers` is read. Add a `_redirects` line `/*  /index.html  200` for the SPA's deep links |
| **Vercel** | `vercel.json` in the app's folder (Vercel ignores `_headers`): §3.2. The demo has its own: [demo §4.4](demo.md#44-vercel-the-chosen-host) |
| **nginx** | `nginx.conf` from `OWLETLY_EDGE_OUT` (or `deploy/web/hosts/<app>/nginx.conf`): one `server` block; point `root` at the dist and the certificate lines at yours. Headers are set once at server level with `always`; never add an `add_header` inside a `location` (nginx would drop the inherited ones). Cache-Control is a server-level `add_header` too, of `$owletly_cache_control`, which each `location` sets (`expires` cannot write `immutable`) |
| **Caddy** | `Caddyfile` (one site per app; Caddy gets the certificate itself) |
| **Envoy** (ADR-0018 edge) | `envoy.yaml`: one virtual host to paste under `route_config.virtual_hosts`; define the cluster `owletly-<app>-static` (object storage, a CDN or nginx serving `dist/` with the SPA fallback, but a 404 for a missing file under `/assets/`: the `/assets/` route adds the year-long Cache-Control to whatever the cluster answers) |
| **Object storage + CDN** (S3 + CloudFront, GCS + Cloud CDN) | a response-headers policy with the values of `dist/_headers`, `index.html` as the 404 / SPA document, and Cache-Control `no-cache` on everything outside `/assets/` |

3. **Ops is same-origin only** (A-13): its host forwards `/ops/`, `/v1/` and `/public/` to owletly-core over the private
   network, or to the API server's gated `ops-api.<domain>` (the reference `nginx.conf`, `Caddyfile` and `envoy.yaml`
   of `deploy/web/hosts/ops/` do; point their upstream at it), and stays behind the sign-in gate, the VPN, a
   zero-trust proxy or an IP allow-list (ADR-0018); the headers do not replace that. A static host or a CDN can do
   neither, so ops never goes there: it runs on the API server's edge (the default) or on the web stack (§3.4).

### 3.1 Validate the host configs

`deploy/web/validate.sh` checks the generated nginx, Caddy and Envoy configs with the servers themselves, each in its
official docker image (needs docker and openssl; nothing is served, the containers run with `--network none`). With the
four apps' `site.caddy` in the directory it also validates the web stack's edge (`deploy/web/stack/Caddyfile`, §3.4) with
them imported, as the remote layout and as the local one, and its formatting (19 checks on the reference configs,
2026-12-28):

| File | Check | How |
|---|---|---|
| `nginx.conf` | `nginx -t` (`nginx:1.30-alpine`) | the server block as `conf.d/default.conf`; a throwaway self-signed certificate is mounted at its `ssl_certificate` / `ssl_certificate_key` paths |
| `Caddyfile` | `caddy validate` (`caddy:2.11-alpine`) | adapts and provisions the site; `caddy fmt` must leave the file unchanged |
| `envoy.yaml` | `envoy --mode validate` (`envoyproxy/envoy:v1.40-latest`) | the virtual host inside a minimal bootstrap: one listener, a static cluster for each cluster its routes name |

```bash
deploy/web/validate.sh              # the reference configs in deploy/web/hosts/<app>/
deploy/web/validate.sh /tmp/edge    # what OWLETLY_EDGE_OUT=/tmp/edge wrote for a build
OWLETLY_VALIDATE_VERBOSE=1 deploy/web/validate.sh   # every tool's full output
```

It prints one `ok` or `FAIL` line per check and exits 1 when any fails. A warning fails too (the three servers exit 0
on one; a generated config should need none). `OWLETLY_NGINX_IMAGE`, `OWLETLY_CADDY_IMAGE` and `OWLETLY_ENVOY_IMAGE`
pick other images, e.g. the version the production host runs. Run it after every policy change (§5) and before
deploying configs from `OWLETLY_EDGE_OUT`. On 2026-12-05 all 12 checks passed for `deploy/web/hosts/` (nginx 1.30.8,
Caddy 2.11.9, Envoy 1.40.2), with no warning. After the caching fix the same day all 12 passed again, and the nginx and
Caddy reference configs of all three apps were also served from those images over a throwaway dist: `/`, a deep link
and `/index.html` sent `no-cache`, a hashed file `public, max-age=31536000, immutable`, a missing hashed file and
`/_headers` a 404 with no Cache-Control, and every response the full §1 header set (by hand; validate.sh does not
serve, §6). On 2026-12-07, with the site added, all 16 checks passed (`site/` included), and the site's Caddy
config served a built `apps/site/dist` from `caddy:2.11-alpine`: `/` and `/legal/terms/` 200 with `no-cache`, `/legal/terms`
308 to `/legal/terms/`, `/nope` 404 with the site's 404 page and no Cache-Control, a hashed CSS year-long, `/assets/missing.css`
and `/_headers` 404, every response with the §1.1 header set.

### 3.2 Vercel

Vercel hosts static builds here, never the backend: owletly-core and its workers, owletly-brain, Postgres, Redis and NATS
run all the time and stay on the server.

**Vercel then sees the gate's cookie.** The gate's session cookie is set on `owletly.com`, so browsers send it to the apex
and `www.` too, admins' two-factor sessions included. Whoever controls the Vercel project (its team members, its
deploy hooks) could replay one against `mon.` and `ops.`. Keep that project's membership to the same named people as
the API server, with two-factor sign-in, or give the admin names a domain of their own first (the founders' DEP-7
decision; [security](../architecture/security.md), "The web server is inside the admin trust boundary").

| Part | Root Directory | Domains | State |
|---|---|---|---|
| owletly.com (`apps/site`) | `apps/site` | `owletly.com`, `www.owletly.com` | config committed; project to be created |
| the demo (`apps/demo`) | `apps/demo` | `demo.owletly.com` | config committed; project to be created ([demo §4.4](demo.md#44-vercel-the-chosen-host)) |
| console, checkout | — | — | stay on the server; what a move needs is below |
| ops | — | — | **never** on public hosting: same-origin only, behind the sign-in gate (§3 step 3; ADR-0018, A-13); the API server's edge by default, or the web stack (§3.4) |

**The config.** `renderVercel` (`deploy/web/hosts.ts`) renders `vercel.json` from `headers.ts` like every other host config:
the install and build commands (run from the repository root, for the npm workspaces), the output `dist`, the security
headers on every path, the year-long cache on `/assets/` and, for a single-page app, the deep-link rewrite. An unknown
path on the site gets `404.html`. `apps/site/vercel.json` is **generated, never edited by hand**: `deploy/web/vercel.test.ts`
fails when it is stale (§5 refreshes it).

**Create the site's project** (someone with the Vercel account, once; every push to the production branch then redeploys):

1. [vercel.com/new](https://vercel.com/new) → **Import Git Repository** → `Lumetrix-Advanced-Technologies/project-sola`; give Vercel access to this
   repository only. Vercel's free Hobby plan is for personal, non-commercial use: check the plan before owletly.com goes on it.
2. **Root Directory** `apps/site`, with files outside the root directory included (the build reads `packages/` and the legal
   drafts in `kb/legal/drafts/`). **Framework Preset** Other. Leave the build, output and install fields empty:
   `vercel.json` sets them. No environment variable or secret is needed.
3. **Node.js version** 24.x and **Production Branch** `dev` (where the config is; `master` once it is merged), in the project's
   settings. Redeploy if either was changed after the first deploy.
4. **Domains**: add `owletly.com`, and `www.owletly.com` redirecting to it. Vercel shows the record each one needs.
5. Add those records at Spaceship and leave out the server's own `@` and `www` ([deploy §1.5](deploy.md#15-dns-at-spaceship-d-1127-and-cloudflare-later)).
6. Verify (§4).

Until the server is up, the site's *Tester sign-in* link (`https://app.owletly.com/`) leads nowhere.

**Moving the console or the checkout to Vercel** is possible but not set up. It needs, per app:

- a committed `vercel.json` from `renderVercel(hostTarget(app, { apiOrigin: 'https://api.owletly.com' }))`, pinned by the
  same test, and `VITE_OWLETLY_API_URL=https://api.owletly.com` in the project's environment. Both must name the same
  origin: the build puts it into the page's own policy, `vercel.json` into the header, and browsers enforce both. For the
  console, `OWLETLY_WEB_META=off` in the environment goes with `meta: false` in the render. (A prebuilt deploy of the
  release's archive instead, `vercel deploy --prebuilt`, is not set up: Vercel reads neither `_headers` nor the
  generated host configs, so the header rules would still come from this `vercel.json`, after `configure.mjs`, §3.3);
- on the server: nothing while the host names stay `app.` and `pay.` (the defaults of `deploy/prod/compose.yml`). On any
  other host, one line in `deploy/prod/.env`: `OWLETLY_CONSOLE_URL` for the console or `OWLETLY_PUBLIC_BASE_URL` for the
  checkout ([deploy §1.7](deploy.md#17-public-origins-the-api-the-web-apps-and-cors)); the CORS lists and every link
  follow it, except a module setting an operator set by hand (it wins: reset it to the default, as §1.7 lists; with
  `OWLETLY_CONSOLE_URL` set, the module's health names a console setting on another origin, `stale_console_urls`). A Vercel preview URL is allowed only if it is listed in `OWLETLY_CORS_ORIGINS` (exact origins, no
  wildcard). The checkout is same-origin on the server, so on Vercel
  every shopper request becomes cross-origin (a preflight on phones; owletly-core lets a browser cache each preflight for
  two hours, `Access-Control-Max-Age: 7200`, and every response carries `Vary: Origin` once CORS is configured. A
  shared cache in front of the API that ignores `Vary` (Cloudflare does, for these answers) may cache only the routes
  that go through `httpx.AnyOrigin`: billing's public catalogue and GET quote answer `Access-Control-Allow-Origin: *`
  to every simple request, so one copy is right for everyone. Every other answer depends on the origin, the
  `Cache-Control: public` OAuth metadata included (`/.well-known/oauth-authorization-server` and
  `/.well-known/oauth-protected-resource[/mcp]` echo a listed origin, with credentials for the console's, and `*` only
  to others): leave them, and `/v1`, out of such a cache or key it on `Origin`);
- **a decision on the gate**: `app.` is behind the self-hosted sign-in gate (A-14), which Vercel does not have. Only
  owletly-core's own access list ([alpha §5](alpha.md#5-the-console-access-list-a-14)) would then keep others out. The
  web stack on a server of its own keeps the gate (§3.4), so it is the way to move the console while the gate is on;
- provider webhooks on the API host (`https://api.owletly.com/hooks/…`), since `pay.` would no longer reach core.

### 3.3 One build, any API: the runtime configuration and the release artefacts

Since 2026-12-28 (hosting-topology [WEB-2, WEB-6, DEP-6, WEB-7, WEB-8, WEB-10](../architecture/hosting-topology.md)) a
build of the console, ops or checkout is not tied to one API: it can be built once, promoted from staging to
production, and pointed at any API on the host.

**`owletly-config.json`.** Every build writes it into `dist/`, next to `index.html`:

```json
{
  "apiUrl": "https://api.owletly.com",
  "consoleUrl": "https://app.owletly.com",
  "siteUrl": "https://owletly.com",
  "checkoutUrl": "https://pay.owletly.com"
}
```

The app fetches it (same origin, under its base path, `cache: no-store`, 3 s at most) before it creates its API client
(`src/app/runtime.ts` in the console and ops, `src/main.tsx` in the checkout; `packages/sdk/src/runtime.ts`). Per key,
the file wins, except `apiUrl`, which the page decides (below); a key it lacks, or a value that is not an `http(s)` URL (the API's must be an origin), falls back to the
build's `VITE_OWLETLY_API_URL`, `VITE_OWLETLY_CONSOLE_URL`, `VITE_OWLETLY_SITE_URL` or `VITE_OWLETLY_CHECKOUT_URL`, then
`''`. A host without the file (a 404, or a single-page fallback answering `index.html`) means the build's values. When
the file cannot be fetched at all (a till starting offline, or a host slower than 3 s), the last file this browser read
(localStorage) applies, so an offline start never talks to another API than the one the till synced with. Dev, tests and
the demo read the build's values only.

**The API comes from the page first.** Every build also writes `<meta name="owletly-api-origin" content="<origin>">`
into `index.html`, next to its `<meta http-equiv="Content-Security-Policy">`, and `configure.mjs` moves both. The app
takes `apiUrl` from that tag before the file, the stored file and the build, because it is the one API the page's
policy allows: a configured build never falls back to the API it was built for (still in the bundle, no longer in its
policy) when the file fetch fails. **So the API is changed only with `configure.mjs`**, never by editing the file's
`apiUrl` alone: the page's tag and policy would still name the old API. (An edit by hand is applied by running
`node configure.mjs <dist>` with no flag afterwards: the page, its policies and the host configs then follow the
file.) If a file fetched now names another API than the page, the page keeps its own API and re-reads the host's
`index.html` past the service worker (a `?owletly-page-check=1` query no precache entry matches, `no-store`) to say why:

- the host's page names the file's API: this page is an older copy (a till's precached `index.html` from before the
  API moved), and the console shows *A newer version of this page is available* with Reload (`stale`; recorded as
  `page_older_than_config`);
- the host's page names another API too: the host's file and page disagree (the file was edited without
  `configure.mjs`), which a reload cannot fix. The console shows *This site is not set up correctly* without a Reload
  button (`configMismatch`; recorded as `page_config_mismatch`), and every app logs the fix
  (`run deploy/web/configure.mjs on this site`) to the browser console. `configure.mjs <dist> --check` finds the same
  thing on the host (exit 1: the page would change);
- the host's page cannot be read: a page the service worker served counts as older, any other as a mismatch.

The file holds public addresses only; it is served like `index.html` (`no-cache`, every config here does) and is never
precached by the service worker (§6).

| Key | Used for |
|---|---|
| `apiUrl` | owletly-core's origin (`''` = this page's origin, behind a reverse proxy) |
| `siteUrl` | the console's legal links (sign-in, sign-up, the terms banner); unset: `https://owletly.com`. No longer guessed from `app.<domain>` |
| `checkoutUrl` | the console's game link when the server answers a relative path (play); unset, the dialog says the link is incomplete instead of naming the console's origin |
| `consoleUrl` | kept for the apps' links to the console; the site's *Tester sign-in* link is pre-rendered from `VITE_OWLETLY_CONSOLE_URL` at build time (the site has no script), default `https://app.<OWLETLY_EDGE_DOMAIN>` |

**Point a build at another API** (or change a link) on the host, before or after copying it into place:

```bash
node deploy/web/configure.mjs apps/console/dist --api-url https://api.staging.example --site-url https://staging.example \
  --hosts /tmp/edge/console          # optional: the OWLETLY_EDGE_OUT configs of the same build
node deploy/web/configure.mjs apps/console/dist --check   # exit 1 if a file would still change (a deploy step's assert)
```

It rewrites `owletly-config.json`, moves the API origin (the one the page's `owletly-api-origin` tag names, so a
hand-edited file never leaves the old API in a policy) in every `connect-src` (the meta tag in `index.html`, which
browsers enforce whatever the header says, `dist/_headers`, and `nginx.conf`, `Caddyfile`, `envoy.yaml`, `site.caddy`
and `_headers` under `--hosts`), sets `index.html`'s `owletly-api-origin` tag (it refuses an `index.html` without one, a
build from before the tag) and updates the console's `sw.js` precache entry for `index.html`, so tills fetch the new
policy with the next service worker. A key not given keeps its value; running it twice changes nothing; plain Node, no
dependencies. `--api-url ''` makes the API same-origin. What it writes is what a build against that origin writes
(`configure.test.ts`). Vercel's `vercel.json` is the one header config it does not cover (§3.2).

**Release artefacts.** A tag's release (`.github/workflows/release.yml`) attaches, next to the images,
`owletly-web-<app>-<tag>.tar.gz` for `site`, `console`, `ops` and `checkout`, each with `<app>/dist/`, `<app>/hosts/`
(the host configs of that build for the production names of `OWLETLY_DOMAIN`) and `<app>/configure.mjs` (not the
site's), plus `SHA256SUMS` and a keyless cosign bundle per archive (`<archive>.sigstore.json`). The archives are **the
owletly-web image's own files**, not a second build: job `images` hands job `web-build` the digest of the image it
pushed, and `deploy/web/release.sh <out> --image <ref>@sha256:…` copies `/srv/owletly/<app>` and
`/etc/caddy/apps/<app>` out of a stopped container of it (nothing in it runs, no npm, no Node), so the edge image and
a static host serve the same bytes, built once on the image's pinned Node with the release's version
(`VITE_OWLETLY_BUILD`, which the feedback reports name) and Meta policy. The image records that policy in its label
`org.owletly.web-meta`, and `release.sh` refuses to pack a console whose page or host configs admit Meta's origins
while it says `off` (the image build's NEW-15 guard, applied to the archives). `web-build` holds a read-only token
(contents and packages read); job `web` checks the checksums, signs and uploads without running project code. Locally:
`docker build -f deploy/prod/web.Dockerfile --build-arg VERSION=v1.2.3 -t owletly-web:local . && deploy/web/release.sh
out --image owletly-web:local`. The ops archive serves only an edge that forwards its API: the API server's own, or
the web stack's through the gated `ops-api.<domain>` ([deploy §1.9](deploy.md#19-which-web-apps-the-edge-serves),
[§1.10](deploy.md#110-the-front-end-and-the-back-end-on-separate-servers-the-web-stack)). Verify one before serving it:

```bash
sha256sum -c --ignore-missing SHA256SUMS
cosign verify-blob --bundle owletly-web-console-v1.2.3.tar.gz.sigstore.json \
  --certificate-identity-regexp '^https://github.com/Lumetrix-Advanced-Technologies/project-sola/\.github/workflows/release\.yml@refs/tags/' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com owletly-web-console-v1.2.3.tar.gz
```

A front-end release or rollback is then an upload of `dist/` (and `configure.mjs` if the API differs), without touching
the API's edge: on the server, `OWLETLY_EDGE_<APP>=off` takes that app's host off the bundled Caddy, its probe and
status-page line, its certificate check and its DNS record ([deploy §1.9](deploy.md#19-which-web-apps-the-edge-serves)).
Watch it where it is hosted.

**Under a path.** A build with `--base /app/` (one CDN domain serving `/app/` and `/ops/`, a reverse proxy under a
prefix) works: the console's and ops' routers take the base as their basename (`deploy/web/runtime.ts`), the runtime file
is fetched under it, and the console's service worker answers `/app/pos` navigations and denies the API paths under the
base and at the root (`src/pos/precache.ts` `navigationRules`); its runtime cache of hashed files follows `<base>assets/`
(`isBuildAsset`), and the web manifest's URLs are relative to it. The rendered host configs still assume the root of a
host (`try_files … /index.html`): under a path, point the SPA fallback at `/<base>/index.html` yourself. The API stays at
the root of its own origin. Core's `OWLETLY_CONSOLE_URL` cannot name a path yet, so core's links into a console under a
path (password resets, invitations, approvals) miss the prefix (hosting-topology WEB-7, partly done).

**When the API does not answer this site.** A failed call to a cross-origin API while the browser is online is
`api_unreachable_cross_origin` (status 0, still a network problem; the SDK, `packages/sdk/src/client.ts`), with the API's
origin and a CORS / CSP hint. The person reads *Could not reach the server at <host>. Check your connection; if it works,
this site may not be allowed to call that server.* (online is also a Wi-Fi without internet, a captive portal or an API
restarting, so the connection comes first); the console's error trail records the code for the next feedback report. At start, a console with a cross-origin API asks its `/healthz` once (a plain uncredentialed GET) and,
if that fails while online, shows *The API at <host> is not reachable from this site* at the top, asking to check the
connection first
(`apps/console/src/shell/ApiReachability.tsx`). The usual causes, in order: the console's origin is missing from
`OWLETLY_CORS_ORIGINS` ([deploy §1.7](deploy.md#17-public-origins-the-api-the-web-apps-and-cors)), the page's
`connect-src` names another API (run `configure.mjs`), or the API is down.

### 3.4 The web stack: the apps on an edge of their own

Since 2026-12-28 ([ADR-0034](../adr/0034-front-end-and-back-end-hosted-apart.md); the operator's steps are
[deploy §1.10](deploy.md#110-the-front-end-and-the-back-end-on-separate-servers-the-web-stack)) the console, the checkout
and the site (and ops, when asked) can be served by `deploy/web/stack/`, a compose project of their own, apart from the
API:

- **The files** are the owletly-web image's own (`/srv/owletly/<app>` and each build's host configs in
  `/etc/caddy/apps/<app>`), the bytes of the release's archives (§3.3), never a second build. `stage` (`stage.sh`, in
  that image, no network) copies them into a new `releases/<id>/` of the stack's volume; `configure` (`activate.mjs`,
  in the image build's pinned Node, no network) runs `configure.mjs` on the console (the API's origin), the checkout
  (the API's origin on a server of its own; `''` behind the API's edge on one host) and ops (`''`), checks the result
  with `--check`, and makes the release `current` in one rename (the apps are relative links into it, so no request
  sees a half-written release); three older releases are kept. `edge` (the same image's Caddy) serves `current`
  read-only, with each app's own `site.caddy` (the headers of §1, after `configure.mjs` moved the API in them) and the
  `root.caddy` that `activate.mjs` writes into the release (`root * /srv/owletly/releases/<id>/srv/<app>`, imported
  after it, so it wins). `web.sh` reloads Caddy after the switch. Until then the previous release is served whole, its
  files under its own headers, never the new page under the old policy (review of batch T5; a failed reload:
  [deploy §1.10](deploy.md#110-the-front-end-and-the-back-end-on-separate-servers-the-web-stack)).
- **Two layouts.** `remote`, a server of its own: Caddy on 80 and 443 with its own Let's Encrypt certificates, the
  console and the checkout calling `api.<domain>` cross-origin (a preflight on phones, cached for two hours; the
  checkout's webhooks and payment returns already name `api.`). `local`, the API's host: plain http on the network the
  API stack made for it, behind the API's edge, which keeps the names, the certificates, the gate and the API routes, so
  the checkout and ops stay same-origin there.
- **The gate.** On a server of its own the edge asks the API server's gate over https for `app.` and `ops.`
  (`forward_auth` to `auth.<domain>`; the gate's cookie is set on the parent domain), so the alpha's console keeps its
  gate (A-14) without the API's edge in front of it. Netlify, Vercel, Cloudflare Pages or a CDN cannot do that: only
  the site, an open console (the founders' DEP-7 decision) and the checkout go there.
- **Ops** stays on the API server's edge by default. On the web stack (`OWLETLY_WEB_OPS=on`) it is gated the same way and
  its API is forwarded to the API server's gated `ops-api.<domain>`: same-origin in the browser, no credentialed CORS.
- **Equally on a static host.** The archives of §3.3 and `configure.mjs` are what the web stack runs, so a static host
  or a CDN serves the same apps for the ungated cases: `configure.mjs dist --api-url https://api.<domain>` and the
  host's header config (§3).

`deploy/web/validate.sh` checks the web stack's Caddyfile with the app bodies in both layouts (§3.1);
`deploy/prod/tests/run.sh` runs both stacks for real on one host behind the API's edge, and the remote edge against a
stub gate.

## 4. Verify a deploy

```bash
for h in app.owletly.com ops.owletly.com pay.owletly.com; do echo "== $h"; curl -sI "https://$h/" | grep -iE \
  'content-security-policy|cross-origin-opener-policy|x-frame-options|x-content-type-options|referrer-policy|permissions-policy|strict-transport-security|x-robots-tag'; done
curl -sI https://app.owletly.com/assets/<a hashed file>.js | grep -i cache-control   # public, max-age=31536000, immutable
curl -sI https://app.owletly.com/apps/meta | grep -i cache-control  # no-cache (Netlify / Cloudflare Pages: public, max-age=0, must-revalidate)
curl -so /dev/null -w '%{http_code}\n' https://app.owletly.com/assets/missing.js   # 404 (nginx, Caddy; Envoy: what the cluster answers)
curl -sI https://app.owletly.com/apps/meta | grep -i content-security-policy      # deep links carry the headers too
curl -so /dev/null -w '%{http_code}\n' https://app.owletly.com/_headers            # 404 (nginx, Caddy, Envoy)
```

- The CSP header must equal the `<meta http-equiv="Content-Security-Policy">` in the served `index.html` plus
  `; frame-ancestors 'none'`.
- Console in a browser: sign in, open *Apps & channels*; the console's devtools show **no** CSP violation. With live
  Meta connect, *Connect with Facebook* opens Meta's popup and the console receives the result (COOP keeps the opener).
- Framing the console from another origin is refused (`frame-ancestors 'none'`).

**The site on Vercel:**

```bash
curl -sI https://owletly.com/ | grep -iE 'content-security-policy|strict-transport-security|x-robots-tag'   # default-src 'none', HSTS, no x-robots-tag
curl -so /dev/null -w '%{http_code}\n' https://owletly.com/pricing/       # 200
curl -so /dev/null -w '%{http_code}\n' https://owletly.com/no-such-page   # 404
curl -sI https://www.owletly.com/ | grep -i '^location'                   # https://owletly.com/
```

Locally: `npm run build -w @owletly/console && npm run preview -w @owletly/console`, then `curl -I http://localhost:5173/`.

## 5. Change a policy

1. Edit `deploy/web/headers.ts` (ops, checkout, every non-CSP header) or `apps/console/src/csp.ts` (the console's CSP,
   pinned by `src/csp.test.ts`). Never put a policy into a `vite.config.ts`.
2. `cd apps/ops && npx vitest run ../../deploy/web -u` refreshes `deploy/web/hosts/` and `apps/site/vercel.json`, and
   `cd apps/demo && npx vitest run -u` refreshes `apps/demo/vercel.json`; review that diff like code, and run
   `deploy/web/validate.sh` (§3.1).
3. Rebuild and redeploy every host that serves the app (the `_headers` file travels with `dist/`; Vercel reads the
   committed `vercel.json` on the next push; nginx, Caddy and
   Envoy configs are deployed separately: copy the new ones).
4. Record the change in `security.md` §2.1.1.

Allowing a new third party (a script, a frame, an API) is a security decision: update the threat model first.

## 6. The console's service worker (the POS app)

The console ships a Workbox service worker (`dist/sw.js`, vite-plugin-pwa, `apps/console/vite.config.ts`) so the POS app
(`/pos`, track B4, [pos.md](../architecture/modules/pos.md) §12) starts without the network. Only the POS app registers it,
from `/pos`; its scope is the whole origin, because the shell's scripts live in `/assets/`.

| What | How |
|---|---|
| Precache | `index.html`, the styles, the icons and the scripts the `/pos` tree needs (about 1.5 MB with the zxing reader), versioned by the build: `sw.js` changes with every build that changes them |
| Navigations | Answered from the precache **under `/pos` only** (`navigateFallbackAllowlist`, `directoryIndex: null`; under a base path, `<base>pos`, §3.3). Every other console path, `/` too, goes to the network and gets the host's current `index.html` (`no-cache`, §1): a deploy reaches the console at once, whether or not the browser ever opened the till |
| `/assets/*` | Precached files from the precache; any other hashed file from the network, then from a runtime cache (`owletly-assets`, cache-first, 400 entries; under a base path `<base>assets/`, §3.3) |
| API, hooks, MCP | Never cached (no route; `/v1`, `/public`, `/hooks`, `/mcp` are denied the navigation fallback). `owletly-config.json` is not precached either (§3.3) |
| A new version | Installs in the background and waits. It takes over when the POS app starts and finds it waiting, or when the cashier presses "Update now" (never mid-sale); the till checks hourly. Until then a till runs the build it precached, whole and consistent: its chunks are in its own precache |
| A chunk that is gone | A page left open on an older build that lazily imports a chunk the host no longer serves reloads once to the same URL (`vite:preloadError`, `apps/console/src/app/chunkRecovery.ts`; a waiting worker takes over first); a second failure within a minute shows the route's error page |

**Hosting rules.** Serve `sw.js` like `index.html` (`no-cache`: it is not under `/assets/`, so every config here already does), at
the origin's root, as `application/javascript`. Never put `sw.js` or `/pos` behind a long-lived cache. The shareable demo build
registers no worker (its API is msw's). **Verify** (§4 too): `curl -sI https://app.owletly.com/sw.js` (200, `no-cache`); in Chrome,
open `/pos` online once, then DevTools → Application → Service workers (activated, scope `/`), go offline and reload `/pos` (the
till starts), and open `/` (the browser's offline page, not a stale console). To remove the worker from every browser, deploy a
`sw.js` that calls `self.registration.unregister()`; deleting the file leaves the installed workers running on their precache.

## 7. Limitations

- No CSP violation reports (`report-to`): no endpoint collects them yet.
- HSTS without `preload`: joining the preload list commits every subdomain of `owletly.com` to https; a founders'
  decision.
- `deploy/web/validate.sh` proves the configs load (§3.1), not that a running server sends the headers: that is §4
  against the real host. It is run by hand (no CI yet), and needs docker.
- On Netlify and Cloudflare Pages the SPA fallback also answers a request for a missing file under `/assets/` with
  index.html, which then gets the `/assets/*` rule's year-long Cache-Control. Their deploys are atomic, so a page
  never asks for a chunk its own build lacks; only a tab left open on an older build can (after a deploy or a
  rollback). The nginx and Caddy configs answer it with a 404 instead; behind Envoy it is the cluster's job (§3).
- **Vercel is untested** (2026-12-21): the configs are checked by tests against our reading of Vercel's rules, not by a
  deploy. `validate.sh` does not cover `vercel.json`. The first real deploy proves it, with §4.
- `deploy/` is not an npm workspace: `deploy/web` is type-checked and tested through the ops workspace
  (`apps/ops/tsconfig.json`, `apps/ops/vitest.config.ts`) and linted with `npx eslint --max-warnings=0 deploy`.

## 8. Change a web app's origin

An app's **origin** is its scheme and host name (`https://app.owletly.com`). Moving its files to another server, the web
stack or a CDN **under the same host name** keeps the origin: nothing below applies, and the DNS switch is the whole
move ([deploy §1.10](deploy.md#110-the-front-end-and-the-back-end-on-separate-servers-the-web-stack)). A **new host
name** (a new domain, `console.` instead of `app.`, a CDN's own name) is a new origin, and the browser keeps each
origin's state apart (hosting-topology WEB-9):

| What | Where it lives | On the new origin |
|---|---|---|
| Sign-in | the SDK's session in `localStorage` (`owletly.console.session`, `packages/sdk/src/auth.ts`) | everyone signs in again (acceptable) |
| **The POS app** | its catalogue, open session and **offline queue of unsynced sales** in IndexedDB, its service worker and precache (§6) | **empty**: sales still queued on a till stay on the old origin, where nobody opens them again |
| The runtime file's last copy | `localStorage` (§3.3) | fetched again |
| The checkout's device-check code | browser storage (`apps/checkout/src/lib/networkNotice.ts`) | a new code; shield's `DEVICE_REUSE` signal starts again for that browser |
| The gate's session (alpha) | a cookie on the parent domain | kept while the new name is under the same `<domain>` |

**Steps, for the console** (the order matters; the checkout and the site need only steps 3, 4 and 6):

1. **Drain the tills first.** A till's offline queue lives only in its browser, so the server cannot see it: ask each
   shop with a register to open `/pos` online on every till and wait until it no longer says *Some sales are still
   waiting to be sent*. The POS day (ops → the tenant, `/ops/v1/tenants/{tid}/pos/day`) then shows the day's sales
   complete. A till that is offline at the switch keeps its queue on the old origin.
2. Serve the console on the new origin as well as the old (both names, the same build), and set the new origin in
   `deploy/prod/.env`: `OWLETLY_CONSOLE_URL` (the CORS lists follow; while both are served, list the old one in
   `OWLETLY_CORS_ORIGINS` and `OWLETLY_CORS_CREDENTIAL_ORIGINS` too, [deploy §1.7](deploy.md#17-public-origins-the-api-the-web-apps-and-cors)),
   reset the module settings set by hand (§1.7 lists them) and `compose.sh up -d core-api core-worker caddy`.
3. Point the build at the new names (`configure.mjs --console-url …`, §3.3) and, with the gate on, keep the console at
   `app.<OWLETLY_DOMAIN>`: the gate's rules and its cookie name that host.
4. Keep the old origin serving the console for a **grace period** (two weeks, or until the POS day shows no till on it)
   with a notice to its users: a banner in the console, or a static page with the new address in place of the console
   once the tills are drained.
5. Then redirect the old origin to the new one (`redir https://<new>{uri} permanent` in Caddy, a 301 at the CDN). Never
   redirect while a till may still hold unsynced sales there: a redirect leaves its IndexedDB unreachable.
6. Update the links that name the old origin: the site's *Tester sign-in* link is built in (`VITE_OWLETLY_CONSOLE_URL`,
   a new site release), e-mails already sent keep the old address (the redirect covers them).

