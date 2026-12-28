/**
 * Host configs rendered from deploy/web/headers.ts (the one source of truth), so every host sends the same headers:
 *
 *  - `_headers` for Netlify and Cloudflare Pages: `vite build` writes it into each app's dist/ (deploy/web/vite.ts);
 *  - an nginx server block, a Caddy site and an Envoy virtual host (ADR-0018: Envoy or a managed load balancer at the
 *    edge). deploy/web/hosts/<app>/ holds them for the production hosts (checked by deploy/web/headers.test.ts, so
 *    they never drift); `OWLETLY_EDGE_OUT=<dir> npm run build -w @owletly/<app>` writes them for that exact build.
 *
 * Caching is part of serving a Vite app: /assets/* (content-hashed) is sent with exactly ASSET_CACHE, everything else
 * with HTML_CACHE (a stale index.html would point at chunks that no longer exist after a deploy); `_headers` leaves the
 * HTML to the host's default, PAGES_DEFAULT_CACHE. Where the config serves the files itself (nginx, Caddy), a missing
 * hashed file is a plain 404: never index.html under a year-long cache, and the 404 itself is not cached.
 */
import { ASSET_CACHE, ASSET_PATH, HTML_CACHE, PAGES_DEFAULT_CACHE, securityHeaders, type HeaderOptions, type WebApp } from './headers.js'

/**
 * The production hosts (ADR-0018: app. for the console, ops., pay. for the shopper pages; the API on api.; founders'
 * NEW-2: the owletly.com site on the apex).
 */
export const PRODUCTION_DOMAINS: Record<WebApp, string> = {
  console: 'app.owletly.com',
  ops: 'ops.owletly.com',
  checkout: 'pay.owletly.com',
  site: 'owletly.com',
}

/**
 * How an app's files are served. `spa`: a single-page app; any path that is not a file gets index.html (deep links).
 * `static`: pre-rendered pages (apps/site): a path is a file or a directory with an index.html, anything else is the
 * site's 404.html with status 404 (never the landing page with 200).
 */
type Serving = 'spa' | 'static'
export const SERVING: Record<WebApp, Serving> = { console: 'spa', ops: 'spa', checkout: 'spa', site: 'static' }
/** A static app's not-found page (apps/site writes it into dist/). */
export const NOT_FOUND_PAGE = '/404.html'
const PRODUCTION_API = 'https://api.owletly.com'

/**
 * The API a host forwards to for a same-origin app: the paths it calls on its own origin, and where they go. In nginx
 * an `upstream` block, in Caddy the environment variable (with a default), in Envoy a cluster: the one place to point at
 * owletly-core, or at the API server's gated `ops-api.<domain>` (kb/runbooks/deploy.md §1.10).
 */
export interface ApiProxy {
  /** Path prefixes, each ending in a slash (`/ops/`). */
  paths: readonly string[]
  /** The nginx upstream and Envoy cluster name. */
  name: string
  /** The Caddy environment variable holding the upstream, and its default. */
  variable: string
  fallback: string
}

interface HostTarget {
  app: WebApp
  /** The public host name, e.g. app.owletly.com. */
  domain: string
  /** Where the app's dist/ is on the server (nginx, Caddy). */
  root: string
  /** The Envoy cluster that serves the app's static files. */
  cluster: string
  /** The production header set (HSTS included). */
  headers: [string, string][]
  /** Same-origin API paths this host forwards (the standalone configs only; site.caddy's importer routes them itself). */
  proxy?: ApiProxy
}

export function hostTarget(app: WebApp, opts: Omit<HeaderOptions, 'stage'> & { domain?: string; proxy?: ApiProxy } = {}): HostTarget {
  return {
    app,
    domain: opts.domain || PRODUCTION_DOMAINS[app],
    root: `/srv/owletly/${app}`,
    cluster: `owletly-${app}-static`,
    headers: securityHeaders(app, { apiOrigin: opts.apiOrigin, meta: opts.meta, stage: 'production' }),
    ...(opts.proxy ? { proxy: opts.proxy } : {}),
  }
}

/**
 * The ops console is same-origin only (A-13; hosting-topology WEB-3, EDGE-4, DEP-5): it calls /ops/v1, /v1 and /public
 * on its own origin, and api.<domain> refuses /ops. Its host must forward those paths to owletly-core over the private
 * network (or to the API server's gated ops-api.<domain>) and sit behind the sign-in gate, a VPN or an IP allow-list.
 */
export const OPS_API_PROXY: ApiProxy = { paths: ['/ops/', '/v1/', '/public/'], name: 'owletly-ops-api', variable: 'OWLETLY_OPS_API_UPSTREAM', fallback: '127.0.0.1:8080' }

/**
 * The production reference, per app (hosting-topology WEB-3, DEP-5): the console and the checkout call the API on its
 * own origin, https://api.owletly.com (the checkout on a static host or a CDN: the bundled edge builds it same-origin,
 * and configure.mjs moves it), so their configs serve files only; ops calls its own origin and its configs forward the
 * ops API (OPS_API_PROXY); the site calls nothing.
 */
export const REFERENCE_API: Record<WebApp, string> = { console: PRODUCTION_API, ops: '', checkout: PRODUCTION_API, site: PRODUCTION_API }
export const referenceTarget = (app: WebApp) =>
  hostTarget(app, { apiOrigin: REFERENCE_API[app], ...(app === 'ops' ? { proxy: OPS_API_PROXY } : {}) })

const GENERATED = 'Generated by deploy/web from headers.ts, the one source of truth: do not edit (kb/runbooks/web-hosting.md).'

/** Header values are written inside double quotes by nginx, Caddy and Envoy: they must not need escaping. */
function checkValues(t: Pick<HostTarget, 'headers'>) {
  for (const [name, value] of t.headers) {
    if (/["\\\r\n{}]/.test(value) || !/^[A-Za-z0-9-]+$/.test(name)) throw new Error(`deploy/web: header ${name} cannot be written safely into a host config`)
  }
}

/** Netlify / Cloudflare Pages `_headers` (both hosts read it from the publish directory and never serve it). */
export function renderHeadersFile(t: Pick<HostTarget, 'app' | 'headers'>): string {
  checkValues(t)
  const lines = [
    `# owletly ${t.app}: response headers for Netlify and Cloudflare Pages.`,
    `# ${GENERATED}`,
    '/*',
    ...t.headers.map(([n, v]) => `  ${n}: ${v}`),
    `# Vite's content-hashed files: cached for a year. index.html keeps the host's default (${PAGES_DEFAULT_CACHE}),`,
    '# which revalidates too: both hosts join the values of every rule matching a path, so /* sets no Cache-Control.',
    `${ASSET_PATH}*`,
    `  Cache-Control: ${ASSET_CACHE}`,
  ]
  return `${lines.join('\n')}\n`
}

/**
 * nginx: one server block. The security headers are set once at server level with `always` (error responses too).
 * Cache-Control is one more server-level add_header whose value is a variable each location sets: a location's own
 * add_header would drop every inherited one, and `expires` cannot write ASSET_CACHE (it sends `max-age` alone). Without
 * `always` it goes on successful responses only (200, 204, 206, 304, redirects), so a 404 is never cached for a year.
 */
export function renderNginx(t: HostTarget): string {
  checkValues(t)
  const pad = (n: string) => n.padEnd(Math.max(...t.headers.map(([h]) => h.length)) + 1)
  return `# owletly ${t.app} (${t.domain}): an nginx server block serving apps/${t.app}/dist with its security headers.
# ${GENERATED}
# TLS terminates here or at the edge in front of it (ADR-0018); point the certificate lines at your own files.
${t.proxy ? nginxUpstream(t.proxy) : ''}server {
    listen 443 ssl;
    listen [::]:443 ssl;
    http2 on;
    server_name ${t.domain};
    ssl_certificate     /etc/letsencrypt/live/${t.domain}/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/${t.domain}/privkey.pem;
    server_tokens off;

    # the contents of apps/${t.app}/dist (npm run build -w @owletly/${t.app})
    root ${t.root};
    index index.html;

    # every response, errors included
${t.headers.map(([n, v]) => `    add_header ${pad(n)}"${v}" always;`).join('\n')}

    # caching: set here too (a location's own add_header would drop the headers above), from the value its location
    # picks; successful responses only (no \`always\`), so a 404 is never cached
    set $owletly_cache_control "${HTML_CACHE}";
    add_header Cache-Control $owletly_cache_control;

    # Vite's content-hashed files: cached for a year; a missing one is a 404, never index.html
    location ${ASSET_PATH} {
        set $owletly_cache_control "${ASSET_CACHE}";
        try_files $uri =404;
    }

    # the Netlify / Cloudflare Pages header file in dist/ is not a page
    location = /_headers {
        return 404;
    }

${t.proxy ? nginxProxy(t.proxy) : ''}${SERVING[t.app] === 'static' ? nginxStaticPages() : nginxSpa()}}
`
}

/** What a same-origin app's host must do, as comment lines (`marker` is `#` with its indentation). */
const sameOriginNote = (p: ApiProxy, marker: string, last: string) =>
  [
    `The API is same-origin only (A-13): ${p.paths.join(', ')} go to owletly-core on the private network, or to the`,
    "API server's gated ops-api.<domain>. Keep this host behind the sign-in gate, a VPN or an IP allow-list (core",
    'still requires a platform admin with two-step login, and OWLETLY_OPS_ALLOWED_CIDRS when set).',
    last,
  ]
    .map((l) => `${marker} ${l}`)
    .join('\n')

function nginxUpstream(p: ApiProxy): string {
  return `${sameOriginNote(p, '#', 'Point the server line at core (for https://ops-api.<domain>: proxy_pass https://…, proxy_ssl_server_name on, its Host).')}
upstream ${p.name.replaceAll('-', '_')} {
    server ${p.fallback};
}

`
}

/** One location per API path: the upstream's own Cache-Control (an empty variable adds none) and request bodies up to 16 MB, as the bundled edge allows. */
function nginxProxy(p: ApiProxy): string {
  return p.paths
    .map(
      (path) => `    # ${path}: the API on this origin (the upstream block above)
    location ${path} {
        set $owletly_cache_control "";
        client_max_body_size 16m;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $remote_addr;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_pass http://${p.name.replaceAll('-', '_')};
    }

`,
    )
    .join('')
}

function nginxSpa(): string {
  return `    # the single-page app: unknown paths get index.html, which always revalidates (Cache-Control: ${HTML_CACHE})
    location / {
        try_files $uri $uri/ /index.html;
    }
`
}

function nginxStaticPages(): string {
  return `    # pre-rendered pages: a file, or a directory's index.html (revalidates, Cache-Control: ${HTML_CACHE}); anything else
    # is ${NOT_FOUND_PAGE} with status 404 (not cached: the Cache-Control add_header has no \`always\`)
    error_page 404 ${NOT_FOUND_PAGE};
    location = ${NOT_FOUND_PAGE} {
        internal;
    }
    location / {
        try_files $uri $uri/ =404;
    }
`
}

/**
 * Caddy: one site block (Caddy obtains and renews the certificate itself). Three mutually exclusive `handle` blocks, so
 * the SPA fallback never reaches /assets/: there Caddy's `header` runs before `try_files`, and a missing hashed file
 * would have been answered with index.html under the year-long Cache-Control. Every 404 is a `respond`, not a
 * file_server error: the security header block is deferred (it deletes Server), and Caddy's bare error response skips it.
 */
export function renderCaddy(t: HostTarget): string {
  checkValues(t)
  return `# owletly ${t.app} (${t.domain}): a Caddy site serving apps/${t.app}/dist with its security headers.
# ${GENERATED}
${t.domain} {
${caddySiteBody(t)}${t.proxy ? caddyProxy(t.proxy) : ''}}
`
}

/** The API paths of a same-origin app, to the upstream in the environment variable (Caddy sends an https upstream its own Host). */
function caddyProxy(p: ApiProxy): string {
  return `
${sameOriginNote(p, '\t#', `${p.variable}: host:port of core, or https://ops-api.<domain>.`)}
${p.paths
  .map(
    (path) => `	handle ${path}* {
		reverse_proxy {$${p.variable}:${p.fallback}}
	}
`,
  )
  .join('')}`
}

/**
 * The inside of renderCaddy's site block, as a file a Caddy site imports (`import /etc/caddy/apps/<app>/site.caddy`):
 * the production edge of the single server (deploy/prod/caddy/Caddyfile) wraps it with its own address, sign-in gate
 * and API routes, and still sends exactly the headers and caching of the reference config. A `handle` the importing
 * site adds for a more specific path (/ops/*, /v1/*) wins over this file's catch-all `handle` (Caddy sorts `handle`
 * blocks by path specificity), and this file's `header` block applies to those responses too.
 */
export function renderCaddySite(t: HostTarget): string {
  checkValues(t)
  return `# owletly ${t.app}: the static app and its security headers, imported inside a Caddy site block.
# ${GENERATED}
${caddySiteBody(t)}`
}

function caddySiteBody(t: HostTarget): string {
  return `	# the contents of apps/${t.app}/dist (npm run build -w @owletly/${t.app})
	root * ${t.root}
	encode zstd gzip

	header {
${t.headers.map(([n, v]) => `		${n} "${v}"`).join('\n')}
		-Server
	}

	# the Netlify / Cloudflare Pages header file in dist/ is not a page
	handle /_headers {
		respond 404
	}

	# Vite's content-hashed files: cached for a year; a missing one is a 404 (not cached), never index.html
	handle ${ASSET_PATH}* {
		@hashed file
		header @hashed Cache-Control "${ASSET_CACHE}"
		@missing not file
		respond @missing 404
		file_server
	}

${SERVING[t.app] === 'static' ? caddyStaticPages() : caddySpa()}`
}

function caddySpa(): string {
  return `	# the single-page app: unknown paths get index.html, which always revalidates
	handle {
		header Cache-Control "${HTML_CACHE}"
		try_files {path} /index.html
		file_server
	}
`
}

/**
 * Pre-rendered pages: a missing page is answered by its own `handle` (a named matcher: after the path-matched blocks
 * above, before the bare one), rewritten to the 404 page and served with status 404 as a normal response, so the
 * security headers apply and nothing is cached. A directory without its trailing slash (/legal/terms) is not missing:
 * file_server redirects it to /legal/terms/.
 */
function caddyStaticPages(): string {
  return `	# pre-rendered pages: anything that is neither a file nor a directory with an index.html is the 404 page (not cached)
	@nopage not file {path} {path}/index.html
	handle @nopage {
		rewrite * ${NOT_FOUND_PAGE}
		file_server {
			status 404
		}
	}

	# every page revalidates
	handle {
		header Cache-Control "${HTML_CACHE}"
		file_server
	}
`
}

const q = (s: string) => JSON.stringify(s) // a YAML double-quoted scalar (JSON strings are valid YAML)
const headerOption = (indent: string, name: string, value: string) =>
  `${indent}- header:\n${indent}    key: ${q(name)}\n${indent}    value: ${q(value)}\n${indent}  append_action: OVERWRITE_IF_EXISTS_OR_ADD`

/**
 * Envoy: a YAML list holding one virtual host, to paste under route_config.virtual_hosts. Envoy terminates TLS and
 * routes (ADR-0018); the cluster serves the app's dist/ (object storage, a CDN or nginx) with the SPA fallback, but
 * not under /assets/: route-level headers go on whatever the cluster answers, so index.html there would be cached for
 * a year.
 */
export function renderEnvoy(t: HostTarget): string {
  checkValues(t)
  return `# owletly ${t.app} (${t.domain}): an Envoy virtual host adding the app's security headers to every response.
# ${GENERATED}
# Paste the list item under route_config.virtual_hosts. Define the cluster ${t.cluster}: it serves apps/${t.app}/dist
# (object storage, a CDN or nginx) and ${SERVING[t.app] === 'static' ? `answers a path that is not a page with ${NOT_FOUND_PAGE} and status 404` : 'answers unknown paths with /index.html'}, but a missing file under ${ASSET_PATH} is
# a 404: this virtual host adds the assets' year-long Cache-Control to whatever that route answers.
- name: ${q(`owletly-${t.app}`)}
  domains: [${q(t.domain)}]
  response_headers_to_add:
${t.headers.map(([n, v]) => headerOption('  ', n, v)).join('\n')}
  routes:
  # the Netlify / Cloudflare Pages header file in dist/ is not a page
  - match:
      path: "/_headers"
    direct_response:
      status: 404
${t.proxy ? envoyProxy(t.proxy) : ''}  # Vite's content-hashed files: cached for a year
  - match:
      prefix: ${q(ASSET_PATH)}
    route:
      cluster: ${q(t.cluster)}
    response_headers_to_add:
${headerOption('    ', 'Cache-Control', ASSET_CACHE)}
  # everything else (index.html) revalidates
  - match:
      prefix: "/"
    route:
      cluster: ${q(t.cluster)}
    response_headers_to_add:
${headerOption('    ', 'Cache-Control', HTML_CACHE)}
`
}

/** The API paths of a same-origin app, to their own cluster (the upstream's Cache-Control is kept). */
function envoyProxy(p: ApiProxy): string {
  return `${sameOriginNote(p, '  #', `Define the cluster ${p.name}.`)}
${p.paths
  .map(
    (path) => `  - match:
      prefix: ${q(path)}
    route:
      cluster: ${q(p.name)}
`,
  )
  .join('')}`
}

/** How Vercel builds one project of this monorepo (Root Directory `apps/<app>`; npm workspaces install from the repo root). */
interface VercelBuild {
  installCommand: string
  buildCommand: string
  /** Relative to the project's Root Directory. */
  outputDirectory: string
}

/** One `headers` entry of vercel.json. */
type VercelHeaderRule = { source: string; headers: { key: string; value: string }[] }

const vercelRule = (source: string, headers: [string, string][]): VercelHeaderRule => ({
  source,
  headers: headers.map(([key, value]) => ({ key, value })),
})

/**
 * The vercel.json common to every project: the build, then the rules. JSON has no comments and Vercel refuses unknown
 * keys, so the "generated, do not edit" note lives in the test that pins the file (vercel.test.ts) and the runbook.
 */
function renderVercelJson(build: VercelBuild, rules: Record<string, unknown>): string {
  return `${JSON.stringify(
    {
      $schema: 'https://openapi.vercel.sh/vercel.json',
      framework: null,
      ...build,
      ...rules,
    },
    null,
    2,
  )}\n`
}

/** The Vercel build of one app on its own (kb/runbooks/web-hosting.md §3). */
export const vercelBuildOf = (app: WebApp): VercelBuild => ({
  installCommand: 'cd ../.. && npm ci --no-audit --no-fund',
  buildCommand: `cd ../.. && npm run build -w @owletly/${app}`,
  outputDirectory: 'dist',
})

/**
 * Vercel (vercel.json in the project's Root Directory, apps/<app>). Vercel checks the filesystem before `rewrites`, so
 * the SPA fallback never shadows a real file; a static app (the site) gets the host's 404 for an unknown path, which
 * Vercel answers with dist/404.html. Header rules are disjoint by name: the security set on every path, Cache-Control on
 * /assets/ only (index.html keeps Vercel's default, public, max-age=0, must-revalidate, which revalidates too).
 */
export function renderVercel(t: Pick<HostTarget, 'app' | 'headers'>, build: VercelBuild = vercelBuildOf(t.app)): string {
  checkValues(t)
  const rules: Record<string, unknown> = {
    headers: [vercelRule('/(.*)', t.headers), vercelRule(`${ASSET_PATH}(.*)`, [['Cache-Control', ASSET_CACHE]])],
  }
  if (SERVING[t.app] === 'spa') rules.rewrites = [{ source: '/(.*)', destination: '/index.html' }]
  return renderVercelJson(build, rules)
}

/** Every host config for one app, by file name (what deploy/web/hosts/<app>/ and OWLETLY_EDGE_OUT hold). */
export function renderAll(t: HostTarget): Record<string, string> {
  return { _headers: renderHeadersFile(t), 'nginx.conf': renderNginx(t), Caddyfile: renderCaddy(t), 'envoy.yaml': renderEnvoy(t) }
}
