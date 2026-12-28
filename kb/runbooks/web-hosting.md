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

Contents: 1 What each app sends · 2 Where the headers come from · 3 Build and pick a host (3.1 Validate the host
configs, 3.2 Vercel) · 4 Verify a deploy · 5 Change a policy · 6 The console's service worker (the POS app) · 7 Limitations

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
| `npm run preview -w @owletly/<app>` | the production set without HSTS (plain http) | `deploy/web/vite.ts` |
| `deploy/web/hosts/<app>/` | reference configs for the production hosts with the API on `https://api.owletly.com` | generated; checked by `deploy/web/headers.test.ts` |

Browsers enforce the meta policy **and** the header policy, so the header CSP must stay the meta CSP plus
`frame-ancestors`: `deploy/web/headers.test.ts` (run with the ops workspace's tests) fails if they drift apart, if an
app's `vite.config.ts` sets a policy of its own, if `frame-ancestors` or the COOP of an app changes, or if a reference
file in `deploy/web/hosts/` no longer matches the generator.

## 3. Build and pick a host

1. Build with the production API origin (it goes into the console's and ops' `connect-src`):
   `VITE_OWLETLY_API_URL=https://api.owletly.com OWLETLY_EDGE_OUT=/tmp/edge npm run build -w @owletly/console`
   (the same for `@owletly/ops` and `@owletly/checkout`). Without `VITE_OWLETLY_API_URL` the apps call the API on their
   own origin (`/v1`, `/public`, `/ops`), so the host must route those paths to owletly-core.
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

3. The ops host stays behind the VPN / zero-trust proxy / IP allow-list (ADR-0018); the headers do not replace that.

### 3.1 Validate the host configs

`deploy/web/validate.sh` checks the generated nginx, Caddy and Envoy configs with the servers themselves, each in its
official docker image (needs docker and openssl; nothing is served, the containers run with `--network none`):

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

| Part | Root Directory | Domains | State |
|---|---|---|---|
| owletly.com (`apps/site`) | `apps/site` | `owletly.com`, `www.owletly.com` | config committed; project to be created |
| the demo (`apps/demo`) | `apps/demo` | `demo.owletly.com` | config committed; project to be created ([demo §4.4](demo.md#44-vercel-the-chosen-host)) |
| console, checkout | — | — | stay on the server; what a move needs is below |
| ops | — | — | **never** on public hosting: it stays behind the sign-in gate (ADR-0018, A-13) |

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
  console, `OWLETLY_WEB_META=off` in the environment goes with `meta: false` in the render;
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
  owletly-core's own access list ([alpha §5](alpha.md#5-the-console-access-list-a-14)) would then keep others out;
- provider webhooks on the API host (`https://api.owletly.com/hooks/…`), since `pay.` would no longer reach core.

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
| Navigations | Answered from the precache **under `/pos` only** (`navigateFallbackAllowlist`, `directoryIndex: null`). Every other console path, `/` too, goes to the network and gets the host's current `index.html` (`no-cache`, §1): a deploy reaches the console at once, whether or not the browser ever opened the till |
| `/assets/*` | Precached files from the precache; any other hashed file from the network, then from a runtime cache (`owletly-assets`, cache-first, 400 entries) |
| API, hooks, MCP | Never cached (no route; `/v1`, `/public`, `/hooks`, `/mcp` are denied the navigation fallback) |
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
