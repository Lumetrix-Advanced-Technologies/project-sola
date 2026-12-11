import { useEffect, useMemo } from 'react'
import { Link, useLocation, useSearchParams } from 'react-router'
import { BookOpen, FlaskConical, LayoutGrid, Radio } from 'lucide-react'
import { ops, opsKeys } from '@owletly/sdk/modules/ops'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { Badge, PageContainer, PageHeader, TabList, TabPanel, Tabs, Wordmark, buttonClass } from '@owletly/ui'
import { productStyle } from '../../components/ModuleName'
import { PageSkeleton, ProblemNotice } from '../../components/QueryState'
import { connectionVerdict, lagLimitSeconds, parseConnectHealth, LEVEL_RANK } from '../../lib/connect'
import { ModuleHealthPill } from '../../lib/status'
import { AppCredentialsTab } from './AppCredentialsTab'
import { ConnectionsTab } from './ConnectionsTab'
import { MetaTab } from './MetaTab'
import { OpenPlatformTab } from './OpenPlatformTab'
import { OverviewTab } from './OverviewTab'
import { QueuesTab } from './QueuesTab'
import { usePrivacyReviews } from './data'
import { useModule, type ConnectCtx } from './shared'

const TABS = ['overview', 'connections', 'queues', 'apps', 'meta', 'open-platform'] as const
export type ConnectTab = (typeof TABS)[number]

/**
 * ops → Connect: owletly connect across every workspace (ADR-0025). Platforms with their live gates and flags, the
 * connections and their health, the queues of decisions left with a person (alpha Phase 2: Meta deletion reviews,
 * assist me, dismissals, account moves, settlements), owletly's own app at each platform, Meta (closer) and the open
 * platform. The overview
 * comes from the generic control plane (module health, flags, actions); the details from connect's ops read APIs
 * (connect.md §7.1), every read of one workspace's data audited with the operator's access reason. Every change is an
 * audited flag write or a manifest action, the same ones the Modules pages run.
 */
export function ConnectPage() {
  const [params, setParams] = useSearchParams()
  const { hash } = useLocation()
  const raw = params.get('tab') ?? ''
  const tab: ConnectTab = (TABS as readonly string[]).includes(raw) ? (raw as ConnectTab) : 'overview'
  const q = useModule('connect')
  // Global layer only: not a tenant-data read. Used for the lag limit, the callback origin and the open-platform limits.
  const settings = useOwletlyQuery(opsKeys.settings('connect', null), (c, { signal }) => ops.getSettings(c, 'connect', null, { signal }), { staleTime: 60_000 })

  const ctx = useMemo<ConnectCtx | null>(() => {
    if (!q.data) return null
    const health = parseConnectHealth(q.data.health)
    // data present ⇒ dataUpdatedAt is set: the moment the health was read (stable across re-renders)
    const now = q.dataUpdatedAt
    const eff = settings.data?.effective ?? null
    const lagLimit = lagLimitSeconds(typeof eff?.orders_poll_interval_seconds === 'number' ? eff.orders_poll_interval_seconds : null)
    const rows = health.connections
      .map((row) => ({ row, verdict: connectionVerdict(row, { now, lagLimit, platformOff: health.platformsDisabled.includes(row.platform) }) }))
      .sort((a, b) => LEVEL_RANK[a.verdict.level] - LEVEL_RANK[b.verdict.level])
    return { module: q.data, health, now, lagLimit, rows, settings: eff }
  }, [q.data, q.dataUpdatedAt, settings.data])

  // deep links to a section (#app-daraz, #cx-meta-reviews): scroll once the tab has rendered
  const ready = ctx !== null
  useEffect(() => {
    if (!hash || !ready) return
    const id = decodeURIComponent(hash.slice(1))
    const frame = requestAnimationFrame(() => document.getElementById(id)?.scrollIntoView({ block: 'start' }))
    return () => cancelAnimationFrame(frame)
  }, [hash, tab, ready])

  const setTab = (next: string) => {
    const sp = new URLSearchParams(params)
    if (next === 'overview') sp.delete('tab')
    else sp.set('tab', next)
    // filters belong to one tab: leaving it drops them (the tenant scope is shared by the Meta and open platform tabs)
    for (const k of ['platform', 'status', 'health', 'q', 'conn']) sp.delete(k)
    setParams(sp, { replace: true })
  }

  // the review queue's size for the Queues tab (the same cached read the tab shows)
  const reviews = usePrivacyReviews()
  const m = q.data
  const globalKill = m?.kill_switches.find((k) => k.tenant_id === null)
  const attention = ctx ? ctx.rows.filter((r) => r.verdict.level === 'down' || r.verdict.level === 'degraded').length : 0
  const simulator = ctx?.health.mode === 'simulator'

  return (
    <PageContainer width="wide">
      <div style={productStyle('connect')}>
        <Tabs value={tab} onValueChange={setTab}>
          <PageHeader
            crumbs={
              <>
                <Wordmark product="platform" size="xs" className="text-fg" />
                <span aria-hidden="true" className="text-fg-faint">/</span>
                <span>Connect</span>
              </>
            }
            title="Owletly connect"
            description="Every store, marketplace and catalog the businesses sell on, their Meta channels, Owletly’s own app at each platform and the open platform (API keys, webhooks, MCP), across every workspace."
            meta={
              m && ctx ? (
                <>
                  <ModuleHealthPill status={m.health.status} killed={Boolean(globalKill)} />
                  {simulator ? (
                    <Badge tone="info" icon={<FlaskConical />}>
                      Simulator mode
                    </Badge>
                  ) : ctx.health.mode === 'live' ? (
                    <Badge tone="accent" icon={<Radio />}>
                      Live mode
                    </Badge>
                  ) : null}
                  <Badge>v{m.manifest.version}</Badge>
                  <span className="text-xs text-fg-subtle">
                    {ctx.health.counts.connections} {ctx.health.counts.connections === 1 ? 'connection' : 'connections'}
                    {attention ? `, ${attention} ${attention === 1 ? 'needs' : 'need'} attention` : ''}
                  </span>
                </>
              ) : null
            }
            actions={
              <div className="flex flex-wrap items-center gap-2">
                <Link to="/modules/connect" className={buttonClass({ variant: 'secondary', size: 'sm' })}>
                  <LayoutGrid aria-hidden="true" />
                  Module controls
                </Link>
                <Link to="/kb/runbooks/connect.md" className={buttonClass({ variant: 'secondary', size: 'sm' })}>
                  <BookOpen aria-hidden="true" />
                  Runbook
                </Link>
              </div>
            }
          >
            <TabList
              aria-label="Connect sections"
              items={[
                { value: 'overview', label: 'Platforms' },
                { value: 'connections', label: 'Connections', count: ctx?.health.counts.connections },
                { value: 'queues', label: 'Queues', count: reviews.data?.length || undefined },
                { value: 'apps', label: 'App credentials' },
                { value: 'meta', label: 'Meta' },
                { value: 'open-platform', label: 'Open platform' },
              ]}
            />
          </PageHeader>

          {q.isPending ? (
            <PageSkeleton />
          ) : !ctx ? (
            <ProblemNotice error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} />
          ) : (
            <>
              {q.isError ? <ProblemNotice error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} compact className="mb-4" /> : null}
              {ctx.health.error ? <ProblemNotice error={new Error(`connect could not read its own health: ${ctx.health.error}`)} compact className="mb-4" /> : null}
              <TabPanel value="overview">
                <OverviewTab ctx={ctx} />
              </TabPanel>
              <TabPanel value="connections">
                <ConnectionsTab ctx={ctx} />
              </TabPanel>
              <TabPanel value="queues">
                <QueuesTab />
              </TabPanel>
              <TabPanel value="apps">
                <AppCredentialsTab ctx={ctx} />
              </TabPanel>
              <TabPanel value="meta">
                <MetaTab ctx={ctx} />
              </TabPanel>
              <TabPanel value="open-platform">
                <OpenPlatformTab ctx={ctx} />
              </TabPanel>
            </>
          )}
        </Tabs>
      </div>
    </PageContainer>
  )
}
