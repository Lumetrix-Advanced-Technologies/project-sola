import { useState } from 'react'
import { Link } from 'react-router'
import { useQueries, useQueryClient } from '@tanstack/react-query'
import { BookOpen, ExternalLink, KeyRound, OctagonX, Rows3, ShieldAlert } from 'lucide-react'
import { ops, opsKeys, type FlagDetail } from '@owletly/sdk/modules/ops'
import { useOwletlyClient } from '@owletly/sdk/react'
import { Badge, Button, Card, CardBody, CardHeader, DateTime, StatTile, Switch, Tooltip, buttonClass, cn, useToast } from '@owletly/ui'
import { BarList } from '../../components/BarList'
import { ProblemNotice, SectionTitle } from '../../components/QueryState'
import { NO_PERMISSION, useCan } from '../../lib/access'
import { emptySummary, gateCodes, platformFlagKey, platformLook, summarizePlatforms, type PlatformSummary } from '../../lib/connect'
import { KIND_LABEL, connectKeys, platformInfos, secretState, type AppCredentialView, type PlatformInfo } from '../../lib/connectReads'
import { count, plural, seconds } from '../../lib/format'
import { useAppCredentials, usePlatforms, usePrivacyReviews } from './data'
import { Fact, PlatformTile, ReasonDialog, type ConnectCtx } from './shared'

/** The events worth a glance across every workspace, in plain words. */
const ACTIVITY: { type: string; label: string; bad?: boolean }[] = [
  { type: 'connect.order.imported', label: 'Orders imported' },
  { type: 'connect.payout.recorded', label: 'Payouts recorded' },
  { type: 'connect.listing.linked', label: 'Listings linked' },
  { type: 'connect.sync.failed', label: 'Syncs failed', bad: true },
  { type: 'connect.oversell.detected', label: 'Oversells detected', bad: true },
  { type: 'connect.listing.push_failed', label: 'Listing pushes refused', bad: true },
  { type: 'connect.connection.connected', label: 'Connections made' },
  { type: 'connect.connection.disconnected', label: 'Connections removed' },
]

/** A platform flag change: on, off, or null = remove the global override (back to the manifest default). */
type Pending = { key: string; platform: string; name: string; gate: string | null; def: boolean; to: boolean | null } | null

/** Platforms: every commerce platform with its flag (kill switch and live gate), mode, connections and their health. */
export function OverviewTab({ ctx }: { ctx: ConnectCtx }) {
  const client = useOwletlyClient()
  const qc = useQueryClient()
  const { toast } = useToast()
  const can = useCan()
  const canFlag = can('ops.flag.write')
  const profiles = usePlatforms()
  const creds = useAppCredentials()
  const reviews = usePrivacyReviews()
  const [pending, setPending] = useState<Pending>(null)
  const { health, module: m } = ctx

  // connect's own profiles (name, gate, pinned API version, live adapter, app, flag); the manifest's flags if unreadable
  const infos = platformInfos(profiles.data ?? null, m.flags ?? [], health.liveAdapters)
  const summaries = summarizePlatforms(health.connections, { now: ctx.now, lagLimit: ctx.lagLimit, disabled: health.platformsDisabled })
  const flagKeys = infos.flatMap((i) => (i.flag ? [i.flag.key] : []))
  // Each platform flag's tenant overrides (GET /flags/{key}).
  const details = useQueries({
    queries: flagKeys.map((key) => ({ queryKey: opsKeys.flag(key), queryFn: ({ signal }: { signal: AbortSignal }) => ops.getFlag(client, key, { signal }), staleTime: 15_000 })),
  })
  const overrides = new Map<string, FlagDetail>()
  for (const d of details) if (d.data) overrides.set(d.data.key, d.data)
  const reviewCount = reviews.data?.length ?? 0

  const down = ctx.rows.filter((r) => r.verdict.level === 'down').length
  const degraded = ctx.rows.filter((r) => r.verdict.level === 'degraded').length
  const paused = ctx.rows.filter((r) => r.verdict.level === 'paused').length
  const tenants = new Set(health.connections.map((c) => c.tenant_id)).size
  const globalKill = m.kill_switches.find((k) => k.tenant_id === null)
  const tenantKills = m.kill_switches.filter((k) => k.tenant_id !== null).length
  const published = m.event_stats?.published_24h_by_type ?? {}
  const live = health.mode === 'live'
  // a change that stops a platform, or opens a real platform API, needs a reason (and, to go live, the key typed)
  const stopping = pending !== null && !resultOf(pending)
  const opening = pending !== null && live && resultOf(pending)

  return (
    <div className="flex flex-col gap-8">
      <ModeNotice mode={health.mode} />

      {reviewCount ? (
        <div role="status" className="flex flex-wrap items-center gap-x-4 gap-y-2 rounded-lg border border-degraded/40 bg-degraded/6 px-4 py-3 text-sm">
          <ShieldAlert className="size-4 shrink-0 text-degraded" aria-hidden="true" />
          <p className="min-w-0 flex-1 text-fg">
            <span className="font-medium">{plural(reviewCount, 'connection waits', 'connections wait')} for your privacy review.</span>{' '}
            <span className="text-fg-muted">A person asked Meta to delete their data and they had connected a shop’s Meta catalog. Disconnect it or keep it.</span>
          </p>
          <Link to="/connect?tab=meta#cx-meta-reviews" className={buttonClass({ variant: 'secondary', size: 'sm' })}>
            Review
          </Link>
        </div>
      ) : null}

      <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
        <StatTile label="Connections" value={count(health.counts.connections)} hint={plural(tenants, 'workspace')} />
        <StatTile label="Need attention" value={count(down + degraded)} hint={down ? `${count(down)} down, ${count(degraded)} degraded` : degraded ? `${count(degraded)} degraded` : 'None down'} />
        <StatTile label="Paused" value={count(paused)} hint="Owner, kill switch or flag" />
        <StatTile label="Dead webhooks" value={count(health.counts.dead_webhooks)} hint={`${count(health.counts.rate_limited)} rate-limited now`} />
      </div>

      <div
        className={cn(
          'flex flex-wrap items-center gap-x-4 gap-y-2 rounded-lg border px-4 py-3 text-sm',
          globalKill ? 'border-down/40 bg-down/6' : tenantKills ? 'border-degraded/40 bg-degraded/6' : 'border-line bg-surface',
        )}
      >
        <OctagonX className={cn('size-4 shrink-0', globalKill ? 'text-down' : 'text-fg-subtle')} aria-hidden="true" />
        <p className="min-w-0 flex-1 text-fg">
          {globalKill ? (
            <>
              <span className="font-medium">connect is killed for every workspace</span>
              <span className="text-fg-muted">
                {' '}
                since <DateTime value={globalKill.engaged_at} format="relative" />: “{globalKill.reason}”. Platform hooks answer 503 so platforms retry later.
              </span>
            </>
          ) : tenantKills ? (
            <span>connect is killed for {plural(tenantKills, 'workspace')}; everyone else runs.</span>
          ) : (
            <span className="text-fg-muted">The connect module kill switch is off: everything below runs. Platform flags stop one platform; a connection’s own switch stops one connection.</span>
          )}
        </p>
        <Link to="/modules/connect?tab=kill-switch" className={buttonClass({ variant: 'secondary', size: 'sm' })}>
          Module kill switch
        </Link>
      </div>

      <section aria-labelledby="cx-platforms">
        <SectionTitle
          id="cx-platforms"
          description={
            live
              ? 'Each flag opens the real platform API for every workspace. Switch one on only after its gate is cleared and Owletly’s app credentials are set.'
              : 'Each flag is that platform’s kill switch: off refuses new connections and pauses every sync of its connections (cursors are kept, nothing is lost).'
          }
          aside={
            <Link to="/modules/connect?tab=flags" className={buttonClass({ variant: 'link', size: 'sm' })}>
              Per-workspace overrides
            </Link>
          }
        >
          Platforms
        </SectionTitle>
        {profiles.isError ? (
          <ProblemNotice
            error={profiles.error}
            onRetry={() => void profiles.refetch()}
            retrying={profiles.isFetching}
            compact
            className="mb-4"
          />
        ) : null}
        <div className="grid grid-cols-1 gap-4 xl:grid-cols-2">
          {infos.map((info) => (
            <PlatformCard
              key={info.platform}
              info={info}
              detail={info.flag ? (overrides.get(info.flag.key) ?? null) : null}
              summary={summaries.get(info.platform) ?? emptySummary(info.platform)}
              live={live}
              profilesPending={profiles.isPending}
              cred={creds.data?.byPlatform.get(info.platform) ?? null}
              credsLoading={creds.isPending}
              currentKey={creds.data?.vaultKeyId ?? health.vaultKeyId}
              canFlag={canFlag}
              onToggle={(to) => info.flag && setPending({ key: info.flag.key, platform: info.platform, name: info.name, gate: info.gate, def: info.flag.default, to })}
              onReset={() => info.flag && setPending({ key: info.flag.key, platform: info.platform, name: info.name, gate: info.gate, def: info.flag.default, to: null })}
            />
          ))}
        </div>
      </section>

      <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
        <Card>
          <CardHeader title="Last 24 hours, every workspace" description="Events connect published." />
          <CardBody>
            <BarList
              label="connect events in the last 24 hours"
              max={ACTIVITY.length}
              items={ACTIVITY.map((a) => ({ key: a.type, label: a.label, value: published[a.type] ?? 0 }))}
              empty="Nothing happened in the last 24 hours."
            />
          </CardBody>
        </Card>
        <Card>
          <CardHeader
            title="Background jobs"
            description="connect’s queue by status (every workspace)."
            actions={
              <Link to="/modules/connect?tab=jobs" className={buttonClass({ variant: 'link', size: 'sm' })}>
                Open the jobs
              </Link>
            }
          />
          <CardBody>
            <BarList
              label="connect jobs by status"
              items={Object.entries(m.jobs ?? {}).map(([k, v]) => ({ key: k, label: k === 'dead' ? 'Dead (gave up)' : k === 'failed' ? 'Failed, retrying' : k[0]?.toUpperCase() + k.slice(1), value: v }))}
              empty="No jobs waiting or failed."
            />
          </CardBody>
        </Card>
      </div>

      <ReasonDialog
        open={pending !== null}
        onClose={() => setPending(null)}
        tone={stopping || opening ? 'danger' : 'default'}
        title={pending ? (pending.to === null ? `Put ${pending.name} back to its default?` : `${pending.to ? 'Switch on' : 'Switch off'} ${pending.name} for every workspace?`) : ''}
        description={pending ? flagChangeText(pending, live, summaries.get(pending.platform)) : undefined}
        requireText={pending && opening ? pending.platform : undefined}
        reasonRequired={stopping || opening}
        confirmLabel={pending?.to === null ? 'Back to default' : pending?.to ? 'Switch on' : 'Switch off'}
        reasonPlaceholder={stopping ? 'INC-0007: Daraz API failing' : 'Drill over, INC-0007'}
        onConfirm={async (reason) => {
          if (!pending) return
          if (pending.to === null) await ops.clearFlag(client, pending.key, null, reason || undefined)
          else await ops.putFlag(client, { key: pending.key, value: pending.to, tenant_id: null, reason: reason || undefined })
          await qc.invalidateQueries({ queryKey: opsKeys.module('connect'), exact: true })
          void qc.invalidateQueries({ queryKey: connectKeys.platforms() })
          void qc.invalidateQueries({ queryKey: ['ops', 'flags'] })
          void qc.invalidateQueries({ queryKey: ['ops', 'audit'] })
          const on = resultOf(pending)
          toast({
            tone: on ? 'ok' : 'degraded',
            title: pending.to === null ? `${pending.name} back to its default (${on ? 'on' : 'off'})` : `${pending.name} switched ${on ? 'on' : 'off'}`,
            description: 'For every workspace without its own override. Audited.',
          })
          setPending(null)
        }}
      >
        {opening ? <GateLine gate={pending.gate} /> : null}
      </ReasonDialog>
    </div>
  )
}

/** Whether the platform ends up on after the change (a reset falls back to the manifest default). */
function resultOf(p: NonNullable<Pending>): boolean {
  return p.to === null ? p.def : p.to
}

function flagChangeText(p: NonNullable<Pending>, live: boolean, s: PlatformSummary | undefined): string {
  const name = p.name
  const n = s?.connections ?? 0
  if (p.to === null) {
    if (!resultOf(p)) return `The global override is removed: every workspace without its own override follows the default, which is off. ${name} syncs pause until it is switched on.`
    return live
      ? `The global override is removed: every workspace without its own override follows the default, which is on. That opens the real ${name} API: only after its gate is cleared.`
      : `The global override is removed: every workspace without its own override follows the default, which is on in simulator mode.`
  }
  if (!p.to)
    return n
      ? `New ${name} connections are refused and every sync of its ${plural(n, 'connection')} pauses. Cursors are kept and nothing is lost; owners see the connection as paused by Owletly. Workspaces with their own override are not affected.`
      : `New ${name} connections are refused (no workspace has one yet). Workspaces with their own override are not affected.`
  if (live) return `This opens the real ${name} API for every workspace without its own override. Only do it once the platform’s gate is cleared and Owletly’s app credentials are set.`
  return `${name} connections sync again on the simulator, and owners can connect new ones.`
}

function GateLine({ gate }: { gate: string | null }) {
  if (!gate) return null
  return (
    <p className="rounded-md border border-line bg-surface-2/60 px-3 py-2 text-sm text-fg">
      <span className="text-fg-subtle">Gate to clear first: </span>
      {gate}
    </p>
  )
}

function ModeNotice({ mode }: { mode: string }) {
  if (mode === 'live') {
    return (
      <p role="note" className="rounded-lg border border-accent/40 bg-accent-soft px-4 py-3 text-sm text-fg">
        <span className="font-medium">Live mode.</span> Platform flags open the real platform APIs. A platform should be on only after its gate is cleared and Owletly’s app credentials
        are set (App credentials tab).
      </p>
    )
  }
  if (mode !== 'simulator') return null
  return (
    <p role="note" className="rounded-lg border border-dashed border-line-strong bg-surface px-4 py-3 text-sm text-fg-muted">
      <span className="font-medium text-fg">Simulator mode.</span> Every connection talks to Owletly’s commerce simulator; nothing reaches Shopify, Daraz or any real platform, and no
      platform credentials exist yet. The switches below still decide what owners can connect and whether their connections sync, so they are safe to drill with.
    </p>
  )
}

function PlatformCard({
  info,
  detail,
  summary: s,
  live,
  profilesPending,
  cred,
  credsLoading,
  currentKey,
  canFlag,
  onToggle,
  onReset,
}: {
  info: PlatformInfo
  detail: FlagDetail | null
  summary: PlatformSummary
  live: boolean
  profilesPending: boolean
  cred: AppCredentialView | null
  credsLoading: boolean
  currentKey: string | null
  canFlag: boolean
  onToggle: (to: boolean) => void
  onReset: () => void
}) {
  const { platform, name, flag } = info
  const look = platformLook(platform)
  const on = flag?.effective ?? false
  const tenantOverrides = detail?.overrides.filter((o) => o.tenant_id) ?? []
  const switchId = `cx-flag-${platform}`
  const errorRate = s.runs24h ? Math.round((s.failed24h / s.runs24h) * 1000) / 10 : 0
  const secret = cred?.client_secret ? secretState(cred.client_secret, currentKey) : null

  return (
    <Card className={cn(!on && 'border-dashed')}>
      <div className="flex items-start gap-3 px-5 pb-3 pt-4">
        <PlatformTile platform={platform} size={36} />
        <div className="min-w-0 flex-1">
          <h3 className="font-display text-[15px] font-medium leading-6 text-fg">{name}</h3>
          <p className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-fg-subtle">
            {info.kind ? <span>{KIND_LABEL[info.kind] ?? info.kind}</span> : null}
            <span className="break-all font-mono">{flag?.key ?? platformFlagKey(platform)}</span>
            {flag && flag.global !== null ? (
              <>
                <Badge tone="accent">Global override</Badge>
                {canFlag ? (
                  <Button variant="link" size="sm" className="text-xs" onClick={onReset}>
                    Back to default ({flag.default ? 'on' : 'off'})
                  </Button>
                ) : null}
              </>
            ) : null}
            {tenantOverrides.length ? (
              <Link to={`/modules/connect?tab=flags`} className="underline underline-offset-2 hover:text-fg">
                {plural(tenantOverrides.length, 'workspace override')}
              </Link>
            ) : null}
          </p>
        </div>
        <div className="flex shrink-0 items-center gap-2 pt-0.5">
          <label htmlFor={switchId} className={cn('text-sm font-medium', on ? 'text-fg' : 'text-fg-muted')}>
            {on ? 'On' : 'Off'}
          </label>
          <Tooltip content={!flag ? 'This platform has no flag in the manifest.' : canFlag ? `${on ? 'Switch off' : 'Switch on'} for every workspace` : NO_PERMISSION}>
            <span className="inline-flex">
              <Switch id={switchId} aria-label={`${name}: enabled for every workspace`} checked={on} disabled={!flag || !canFlag} onCheckedChange={(v) => onToggle(v)} />
            </span>
          </Tooltip>
        </div>
      </div>
      <CardBody className="flex flex-col gap-4 pt-0">
        {info.gate ? (
          <p className="text-sm text-fg-muted">
            <span className="text-fg-subtle">Live gate: </span>
            {info.gate}
            {gateCodes(info.gate).map((c) => (
              <Badge key={c} className="ml-1.5 align-middle font-mono">
                {c}
              </Badge>
            ))}
          </p>
        ) : null}
        <dl className="grid grid-cols-2 gap-x-4 gap-y-3 sm:grid-cols-3">
          <Fact
            label="Mode"
            value={
              info.liveAdapter === null ? (
                <span className="text-fg-subtle">{profilesPending ? 'Reading…' : 'Unknown'}</span>
              ) : live ? (
                info.liveAdapter ? (
                  on ? (
                    <span className="text-fg">Live API</span>
                  ) : (
                    'Live adapter ready, flag off'
                  )
                ) : (
                  <span className="text-down">No live adapter</span>
                )
              ) : (
                <>Simulator{info.liveAdapter ? <span className="block text-xs text-fg-subtle">Live adapter registered</span> : <span className="block text-xs text-fg-subtle">No live adapter yet</span>}</>
              )
            }
          />
          <Fact
            label="API version"
            value={
              info.apiVersion ? (
                <>
                  <span className="font-mono text-xs">{info.apiVersionOverride ?? info.apiVersion}</span>
                  <span className="block text-xs text-fg-subtle">{info.apiVersionOverride ? `Override; pinned ${info.apiVersion}` : 'Pinned by the adapter'}</span>
                </>
              ) : (
                <span className="text-fg-subtle">{profilesPending ? 'Reading…' : '—'}</span>
              )
            }
          />
          <Fact
            label="Connections"
            value={
              s.connections ? (
                <>
                  {count(s.connections)} in {plural(s.tenants, 'workspace')}
                  <span className="block text-xs text-fg-subtle">
                    {[s.active ? `${s.active} active` : '', s.paused ? `${s.paused} paused` : '', s.killed ? `${s.killed} stopped` : '', s.errored ? `${s.errored} in error` : ''].filter(Boolean).join(', ') || 'none active'}
                  </span>
                </>
              ) : (
                <span className="text-fg-subtle">None yet</span>
              )
            }
          />
          <Fact
            label="Errors, 24 h"
            value={
              s.runs24h ? (
                <span className={cn(errorRate > 20 && 'text-down')}>
                  {count(s.failed24h)} of {count(s.runs24h)} syncs ({errorRate} %)
                  {s.degraded ? <span className="block text-xs text-degraded">{plural(s.degraded, 'connection')} degraded</span> : null}
                </span>
              ) : (
                <span className="text-fg-subtle">No syncs</span>
              )
            }
          />
          <Fact
            label="Slowest"
            value={
              s.maxLagSeconds !== null ? (
                <span className={cn(s.lagging && 'text-degraded')}>
                  {seconds(s.maxLagSeconds)} since a good sync
                  {s.lagging ? <span className="block text-xs">{plural(s.lagging, 'connection')} lagging</span> : null}
                </span>
              ) : (
                <span className="text-fg-subtle">—</span>
              )
            }
          />
          <Fact
            label="Webhooks and limits"
            value={
              <>
                {s.deadWebhooks ? <span className="text-down">{plural(s.deadWebhooks, 'dead webhook')}</span> : 'No dead webhooks'}
                <span className="block text-xs text-fg-subtle">{s.rateLimited ? `${s.rateLimited} rate-limited now` : 'Not rate-limited'}</span>
              </>
            }
          />
          <Fact
            label="Owletly’s app"
            className="col-span-2 sm:col-span-3"
            value={
              credsLoading ? (
                <span className="text-fg-subtle">Reading…</span>
              ) : cred?.configured ? (
                <>
                  <span className="break-all font-mono text-xs">{cred.client_id}</span>
                  {secret ? (
                    <span className={cn('block text-xs', secret.tone === 'ok' || secret.tone === 'neutral' ? 'text-fg-subtle' : secret.tone === 'down' ? 'text-down' : 'text-degraded')}>
                      Secret {cred.client_secret.hint ?? 'not set'}. {secret.text}
                    </span>
                  ) : null}
                </>
              ) : (
                <span className={cn(live ? 'text-degraded' : 'text-fg-subtle')}>{live ? 'Not set: live connections cannot start' : 'Not set (not needed on the simulator)'}</span>
              )
            }
          />
        </dl>
        {info.rateLimit ? (
          <p className="text-xs text-fg-subtle">
            <span className="text-fg-muted">Platform limits: </span>
            {info.rateLimit}
          </p>
        ) : null}
        <div className="flex flex-wrap items-center gap-2 border-t border-line pt-3">
          <Link to={`/connect?tab=connections&platform=${platform}`} className={buttonClass({ variant: 'secondary', size: 'sm' })}>
            <Rows3 aria-hidden="true" />
            Connections
          </Link>
          <Link to={`/connect?tab=apps#app-${platform}`} className={buttonClass({ variant: 'ghost', size: 'sm' })}>
            <KeyRound aria-hidden="true" />
            App credentials
          </Link>
          <Link to={`/kb/${look.doc}`} className={buttonClass({ variant: 'ghost', size: 'sm' })}>
            <BookOpen aria-hidden="true" />
            Adapter document
          </Link>
          {info.docs && /^https:\/\//.test(info.docs) ? (
            <a href={info.docs} target="_blank" rel="noreferrer noopener" aria-label={`${name} API docs (opens in a new tab)`} className={buttonClass({ variant: 'ghost', size: 'sm' })}>
              <ExternalLink aria-hidden="true" />
              API docs
            </a>
          ) : null}
        </div>
      </CardBody>
    </Card>
  )
}
