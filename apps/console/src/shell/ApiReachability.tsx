import { useEffect, useState } from 'react'
import { RotateCw, TriangleAlert, WifiOff, X } from 'lucide-react'
import { API_UNREACHABLE_CROSS_ORIGIN, checkApiReachable } from '@owletly/sdk'
import { Button, IconButton } from '@owletly/ui'
import { errorTrail } from '../app/errorTrail'

/**
 * The boot check of a split-host deployment (hosting-topology.md WEB-10): when the API is on another origin and the
 * browser is online, the console asks the API's /healthz once at start. If that fails, every call would fail the same
 * way (the API does not list this console's origin in OWLETLY_CORS_ORIGINS, or this console's Content-Security-Policy
 * does not allow the API in connect-src, or the API is down), so the page says so at the top instead of leaving people
 * with "check your connection" on every screen. It is recorded in the error trail (the next feedback report carries
 * it). A same-origin API, or an offline start (the POS till), is never checked. Dismissible for this page view.
 *
 * `stale` (packages/sdk/src/runtime.ts): the host's owletly-config.json names another API than this page does, so this
 * page is an older copy (a till's precached index.html from before the API moved, hosting-topology.md WEB-2). The
 * console keeps calling the API its page allows; the banner asks for a reload, which on a till lets the waiting
 * service worker take over (src/pos/lib/sw.ts). Also recorded in the trail.
 *
 * `configMismatch`: the host's owletly-config.json names another API than the host's own index.html (the file was
 * edited by hand instead of with deploy/web/configure.mjs). A reload cannot fix that, so the banner does not offer one:
 * it says the console keeps using the server its page allows and that the site's set-up needs fixing. Recorded in the
 * trail as `page_config_mismatch`.
 */
export function ApiReachabilityBanner({
  baseUrl,
  stale = false,
  configMismatch = false,
  check = checkApiReachable,
  reload = () => window.location.reload(),
}: {
  baseUrl: string
  stale?: boolean
  configMismatch?: boolean
  check?: typeof checkApiReachable
  reload?: () => void
}) {
  const [origin, setOrigin] = useState<string | null>(null)
  const [showStale, setShowStale] = useState(stale)
  const [showMismatch, setShowMismatch] = useState(configMismatch)
  useEffect(() => {
    if (stale) errorTrail.record({ kind: 'api', method: 'GET', route: '/owletly-config.json', code: 'page_older_than_config', message: 'the host now names another API than this page' })
  }, [stale])
  useEffect(() => {
    if (configMismatch)
      errorTrail.record({ kind: 'api', method: 'GET', route: '/owletly-config.json', code: 'page_config_mismatch', message: "the host's configuration names another API than its own page" })
  }, [configMismatch])
  useEffect(() => {
    let live = true
    void check(baseUrl).then((r) => {
      if (!live || r.state !== 'unreachable') return
      errorTrail.record({ kind: 'api', method: 'GET', route: '/healthz', code: API_UNREACHABLE_CROSS_ORIGIN, message: 'start-up check: the API did not answer this site' })
      setOrigin(r.origin)
    })
    return () => {
      live = false
    }
  }, [baseUrl, check])
  if (showStale) {
    return (
      <div role="alert" className="flex items-start gap-3 border-b border-info/30 bg-info/8 px-4 py-2.5 text-sm text-fg">
        <RotateCw className="mt-0.5 size-4 shrink-0 text-info" aria-hidden="true" />
        <div className="min-w-0 flex-1">
          <p className="font-medium">A newer version of this page is available.</p>
          <p className="mt-0.5 text-fg-muted">This copy is older than the one the site now serves, and the server it talks to has moved. Reload to update it.</p>
        </div>
        <Button size="sm" variant="secondary" onClick={reload}>
          Reload
        </Button>
        <IconButton size="sm" aria-label="Dismiss" onClick={() => setShowStale(false)}>
          <X className="size-4" />
        </IconButton>
      </div>
    )
  }
  if (showMismatch) {
    const server = baseUrl ? new URL(baseUrl).host : window.location.host
    return (
      <div role="alert" className="flex items-start gap-3 border-b border-down/30 bg-down/8 px-4 py-2.5 text-sm text-fg">
        <TriangleAlert className="mt-0.5 size-4 shrink-0 text-down" aria-hidden="true" />
        <div className="min-w-0 flex-1">
          <p className="font-medium">This site is not set up correctly.</p>
          <p className="mt-0.5 text-fg-muted">
            Its settings name a different server from the one this page may call, so it keeps using {server}. Reloading will not help: please tell support, so the
            site can be set up again.
          </p>
        </div>
        <IconButton size="sm" aria-label="Dismiss" onClick={() => setShowMismatch(false)}>
          <X className="size-4" />
        </IconButton>
      </div>
    )
  }
  if (!origin) return null
  const host = new URL(origin).host
  return (
    <div role="alert" className="flex items-start gap-3 border-b border-down/30 bg-down/8 px-4 py-2.5 text-sm text-fg">
      <WifiOff className="mt-0.5 size-4 shrink-0 text-down" aria-hidden="true" />
      <div className="min-w-0 flex-1">
        <p className="font-medium">The API at {host} is not reachable from this site.</p>
        <p className="mt-0.5 text-fg-muted">
          {host} did not answer this page, so pages that load data will fail until it does. Check your connection first. If it works and this keeps happening, tell support:
          the server may not allow this site (CORS) or this site may not allow the server (Content-Security-Policy), or the server is down.
        </p>
      </div>
      <IconButton size="sm" aria-label="Dismiss" onClick={() => setOrigin(null)}>
        <X className="size-4" />
      </IconButton>
    </div>
  )
}
