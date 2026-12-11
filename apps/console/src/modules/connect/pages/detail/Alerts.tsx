import { useMemo, useState } from 'react'
import { Link } from 'react-router'
import { CheckCheck, PlayCircle } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { connect, connectKeys, type Alert, type Link as ListingLink } from '@owletly/sdk/modules/connect'
import { Badge, Button, DateTime, EmptyState, SkeletonText, cn, useToast } from '@owletly/ui'
import { NO_PERMISSION } from '../../lib/access'
import { infoOf } from '../../lib/platforms'
import { problemMessage, ProblemNotice } from '../../lib/problem'
import { productLabel, useAlerts, useCatalog, useLinks } from '../../lib/queries'
import type { DetailProps } from './types'

const SOURCE: Record<Alert['source'], { title: string; text: (name: string) => string }> = {
  import: {
    title: 'Oversold',
    text: () => 'A channel sold more than Owletly had. The order was still recorded; every listing of the product was paused on every channel so it cannot sell again.',
  },
  push: {
    title: 'Stock push keeps failing',
    text: (name) => `${name} refused the stock update again and again, so Owletly paused this one listing. The product keeps selling everywhere else.`,
  },
  push_failed: {
    title: 'Stock push refused',
    text: (name) => `${name} refused the stock update for good (the listing was removed or its id is wrong). Owletly paused this one listing; fix or relink it on ${name}.`,
  },
}

/** Which alerts concern this connection: its own, its listings', and oversells of products it sells (exported for tests). */
export function alertsFor(alerts: readonly Alert[], connectionId: string, links: readonly ListingLink[]): Alert[] {
  const linkIds = new Set(links.map((l) => l.id))
  const products = new Set(links.filter((l) => l.product_id).map((l) => l.product_id!))
  return alerts.filter((a) => a.connection_id === connectionId || (a.link_id && linkIds.has(a.link_id)) || (a.source === 'import' && products.has(a.product_id)))
}

/** Oversell and push-failure alerts with the actions the API offers: resume the paused listings, resolve. */
export default function AlertsTab({ connection: c, canManage }: DetailProps) {
  const [status, setStatus] = useState<'open' | 'resolved'>('open')
  const alerts = useAlerts(status)
  const links = useLinks(c.id)
  const catalog = useCatalog()
  const qc = useQueryClient()
  const { toast } = useToast()
  const name = infoOf(c.platform).short
  const rows = useMemo(() => alertsFor(alerts.data?.data ?? [], c.id, links.data?.data ?? []), [alerts.data, links.data, c.id])

  const pausedHere = (a: Alert) => (links.data?.data ?? []).filter((l) => l.paused && (a.link_id ? l.id === a.link_id : l.product_id === a.product_id))
  const resume = useOwletlyMutation(
    async (cl, a: Alert) => {
      for (const l of pausedHere(a)) await connect.updateLink(cl, l.id, { paused: false })
      return a
    },
    {
      onSuccess: () => {
        toast({ tone: 'ok', title: 'Listing resumed', description: `It shows Owletly’s stock on ${name} again.` })
        void qc.invalidateQueries({ queryKey: connectKeys.all })
      },
      onError: (e) => toast({ tone: 'down', title: 'Not resumed', description: problemMessage(e) }),
    },
  )
  const resolve = useOwletlyMutation((cl, a: Alert) => connect.resolveAlert(cl, a.id), {
    onSuccess: () => {
      toast({ tone: 'neutral', title: 'Alert resolved' })
      void qc.invalidateQueries({ queryKey: connectKeys.all })
    },
    onError: (e) => toast({ tone: 'down', title: 'Not resolved', description: problemMessage(e) }),
  })

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <p className="max-w-prose text-sm text-fg-muted">Owletly pauses listings to stop a product selling twice. Check the stock, resume the listings, then resolve the alert.</p>
        <div role="group" aria-label="Show alerts" className="flex gap-1">
          {(['open', 'resolved'] as const).map((s) => (
            <button
              key={s}
              type="button"
              aria-pressed={status === s}
              onClick={() => setStatus(s)}
              className={cn(
                'owl-press inline-flex h-8 items-center rounded-full border px-3 text-sm outline-none focus-visible:ring-2 focus-visible:ring-focus',
                status === s ? 'border-accent bg-accent-soft font-medium text-fg' : 'border-line text-fg-muted hover:border-line-strong hover:text-fg',
              )}
            >
              {s === 'open' ? 'Open' : 'Resolved'}
            </button>
          ))}
        </div>
      </div>
      {alerts.isError ? (
        <ProblemNotice error={alerts.error} title="Alerts could not be loaded" onRetry={() => void alerts.refetch()} />
      ) : alerts.isPending || links.isPending ? (
        <SkeletonText lines={4} label="Loading alerts" />
      ) : rows.length === 0 ? (
        <div className="rounded-xl border border-dashed border-line-strong">
          <EmptyState
            size="sm"
            title={status === 'open' ? 'No open alerts' : 'No resolved alerts yet'}
            description={status === 'open' ? `Nothing oversold and every stock push to ${name} is going through.` : 'Alerts you resolve are kept here.'}
          />
        </div>
      ) : (
        <ul className="flex flex-col gap-3">
          {rows.map((a) => {
            const src = SOURCE[a.source] ?? { title: a.source, text: () => '' }
            const product = catalog.byId.get(a.product_id)
            const paused = pausedHere(a)
            return (
              <li key={a.id} className="rounded-xl border border-line bg-surface p-4">
                <div className="flex flex-wrap items-start gap-3">
                  <div className="min-w-0 flex-1 basis-72">
                    <div className="flex flex-wrap items-center gap-2">
                      <Badge tone={a.status === 'open' ? 'down' : 'neutral'}>{src.title}</Badge>
                      <span className="text-sm font-medium text-fg">{productLabel(product)}</span>
                    </div>
                    <p className="mt-1.5 text-sm text-fg">{a.detail}</p>
                    <p className="mt-1 text-sm text-fg-muted">{src.text(name)}</p>
                    <p className="mt-1.5 text-xs text-fg-subtle">
                      Opened <DateTime value={a.created_at} />
                      {a.links_paused ? ` · ${a.links_paused} ${a.links_paused === 1 ? 'listing' : 'listings'} paused` : ''}
                      {a.order_id ? (
                        <>
                          {' · '}
                          <Link to={`/sales/orders/${a.order_id}`} className="text-accent-strong underline-offset-2 hover:underline">
                            the order
                          </Link>
                        </>
                      ) : null}
                      {a.resolved_at ? (
                        <>
                          {' · resolved '}
                          <DateTime value={a.resolved_at} format="relative" />
                        </>
                      ) : null}
                    </p>
                  </div>
                  {a.status === 'open' ? (
                    <div className="flex flex-wrap gap-2">
                      {paused.length ? (
                        <Button
                          size="sm"
                          icon={<PlayCircle />}
                          disabled={!canManage || resume.isPending}
                          title={!canManage ? NO_PERMISSION : undefined}
                          onClick={() => resume.mutate(a)}
                        >
                          Resume {paused.length === 1 ? 'listing' : `${paused.length} listings`} on {name}
                        </Button>
                      ) : null}
                      <Button size="sm" variant="secondary" icon={<CheckCheck />} disabled={!canManage || resolve.isPending} title={!canManage ? NO_PERMISSION : undefined} onClick={() => resolve.mutate(a)}>
                        Resolve
                      </Button>
                    </div>
                  ) : null}
                </div>
              </li>
            )
          })}
        </ul>
      )}
    </div>
  )
}
