import { useState } from 'react'
import { Link } from 'react-router'
import { ChevronRight, FlaskConical, Plus, ShieldCheck, Webhook } from 'lucide-react'
import type { WebhookEndpoint } from '@owletly/sdk/modules/developer'
import { Badge, Button, Card, CardBody, CardHeader, CodeBlock, DateTime, EmptyState, Skeleton, StatusPill, cn } from '@owletly/ui'
import { DeveloperPage } from '../components/DeveloperPage'
import { EndpointDialog } from '../components/EndpointDialog'
import { NO_PERMISSION, useDeveloperAccess } from '../lib/access'
import { ProblemNotice } from '../lib/problem'
import { useEndpoints, useEventTypes, useIntegrationsMode } from '../lib/queries'
import { endpointState, splitUrl } from '../lib/webhooks'

/** A receiver's check, Node 20+ (open-platform.md §3.2; the SDK exports the same as verifyWebhookSignature). */
const VERIFY_NODE = `import { verifyWebhookSignature } from '@owletly/sdk/modules/developer'

// Read the RAW body (before JSON.parse), then:
const ok = await verifyWebhookSignature(
  process.env.OWLETLY_WEBHOOK_SECRET,        // the whsec_… secret, shown once
  req.headers['x-owletly-signature'],
  rawBody,
)
if (!ok) return res.status(400).end()
// Answer 2xx within 10 seconds. Retries and re-sends keep the same
// X-Owletly-Event-Id: skip ids you have already handled.`

/** /developer/webhooks: endpoints with their health, the add dialog and how to verify a delivery. */
export function Component() {
  const access = useDeveloperAccess()
  const allowed = access.canReadHooks
  const endpoints = useEndpoints(allowed)
  const types = useEventTypes(allowed)
  const mode = useIntegrationsMode(allowed)
  const [adding, setAdding] = useState(false)
  const list = endpoints.data?.data ?? []

  return (
    <DeveloperPage
      actions={
        <Button variant="primary" icon={<Plus />} disabled={!access.canManageHooks} title={access.canManageHooks ? undefined : NO_PERMISSION} onClick={() => setAdding(true)}>
          Add endpoint
        </Button>
      }
    >
      {!access.loading && !access.canReadHooks ? (
        <EmptyState size="sm" title="Only the owner or an admin manages webhooks" description="Ask them to add an endpoint for your tool." />
      ) : (
        <>
          {endpoints.data && !endpoints.data.enabled ? (
            <div role="status" className="rounded-lg border border-degraded/30 bg-degraded/8 px-4 py-3 text-sm">
              <p className="font-medium text-fg">Webhooks are paused for this workspace</p>
              <p className="mt-0.5 text-fg-muted">The Owletly team switched them off for now. Nothing is lost: events wait and are sent once webhooks are back on.</p>
            </div>
          ) : null}
          {mode === 'simulator' ? (
            <p className="flex items-start gap-2 text-sm text-fg-muted">
              <FlaskConical className="mt-0.5 size-4 shrink-0 text-degraded" aria-hidden="true" />
              <span>
                <span className="font-medium text-fg">Test mode.</span> Owletly also accepts http and local addresses here, so a receiver on your own computer works. In live mode only
                public https addresses do.
              </span>
            </p>
          ) : null}

          <section aria-labelledby="hooks-h" className="flex flex-col gap-3">
            <div>
              <h2 id="hooks-h" className="font-display text-md font-medium text-fg">
                Endpoints
              </h2>
              <p className="text-sm text-fg-muted">
                When something happens in your shop, Owletly sends it to these addresses: Zapier, Make, n8n or your own code. Failed deliveries are retried for about a day.
              </p>
            </div>
            {endpoints.isError ? (
              <ProblemNotice error={endpoints.error} title="Endpoints could not be loaded" onRetry={() => void endpoints.refetch()} />
            ) : endpoints.isPending ? (
              <div className="flex flex-col gap-2" aria-busy="true">
                <Skeleton className="h-16" />
                <Skeleton className="h-16" />
              </div>
            ) : list.length === 0 ? (
              <EmptyState
                size="sm"
                icon={<Webhook />}
                title="No endpoints yet"
                description="Add one to get new orders, stock alerts or channel payouts in your own tools as they happen."
                action={
                  access.canManageHooks ? (
                    <Button variant="primary" icon={<Plus />} onClick={() => setAdding(true)}>
                      Add endpoint
                    </Button>
                  ) : null
                }
              />
            ) : (
              <ul className="flex flex-col divide-y divide-line overflow-hidden rounded-xl border border-line bg-surface">
                {list.map((e) => (
                  <EndpointRow key={e.id} endpoint={e} />
                ))}
              </ul>
            )}
          </section>

          <Card>
            <CardHeader
              title={
                <span className="flex items-center gap-2">
                  <ShieldCheck className="size-4 text-fg-subtle" aria-hidden="true" />
                  Check that a delivery came from Owletly
                </span>
              }
              description={
                types.data ? (
                  <>
                    Every delivery carries <code className="font-mono text-xs">{types.data.signature.header ?? 'X-Owletly-Signature'}</code>:{' '}
                    <code className="font-mono text-xs">{types.data.signature.scheme ?? 't=<unix>,v1=<hex HMAC-SHA256>'}</code>. API version {types.data.api_version}.
                  </>
                ) : (
                  'Every delivery is signed with the endpoint’s secret.'
                )
              }
            />
            <CardBody className="pt-0">
              <CodeBlock code={VERIFY_NODE} language="javascript" />
              <p className="mt-2 text-xs text-fg-subtle">
                After a secret rotation both the old and the new secret sign deliveries for 24 hours. Refuse deliveries older than 5 minutes.
              </p>
            </CardBody>
          </Card>
        </>
      )}
      <EndpointDialog open={adding} onClose={() => setAdding(false)} types={types.data?.data} mode={mode} />
    </DeveloperPage>
  )
}

function EndpointRow({ endpoint: e }: { endpoint: WebhookEndpoint }) {
  const st = endpointState(e)
  const { host, rest } = splitUrl(e.url)
  return (
    <li>
      <Link
        to={`/developer/webhooks/${encodeURIComponent(e.id)}`}
        className="group flex items-center gap-3 px-4 py-3 outline-none transition-colors hover:bg-surface-2/60 focus-visible:bg-surface-2/60 focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-focus"
      >
        <div className="min-w-0 flex-1">
          <p className="flex min-w-0 items-baseline gap-0.5 font-mono text-sm">
            <span className="truncate font-medium text-fg">{host}</span>
            <span className="truncate text-fg-subtle">{rest}</span>
          </p>
          <p className="mt-0.5 truncate text-sm text-fg-muted">{e.description || `${e.event_types.length} ${e.event_types.length === 1 ? 'event' : 'events'}`}</p>
          <p className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-fg-subtle">
            <StatusPill status={st.pill} label={st.label} title={st.detail} />
            {e.description ? <Badge>{e.event_types.length} {e.event_types.length === 1 ? 'event' : 'events'}</Badge> : null}
            <span>
              {e.last_success_at ? (
                <>
                  Last delivered <DateTime value={e.last_success_at} format="relative" />
                </>
              ) : (
                'Nothing delivered yet'
              )}
            </span>
          </p>
          {st.disabled && e.disabled_reason !== 'owner' ? <p className={cn('mt-1 text-xs text-down')}>{st.detail}</p> : null}
        </div>
        <ChevronRight className="size-4 shrink-0 text-fg-faint transition-transform group-hover:translate-x-0.5" aria-hidden="true" />
      </Link>
    </li>
  )
}
