import { useState, type ReactNode } from 'react'
import { Link } from 'react-router'
import { ArrowRightLeft, CirclePause, CirclePlay, PackageCheck, RefreshCw, ShieldAlert, Unplug, Webhook } from 'lucide-react'
import { Badge, Button, Checkbox, DateTime, Dialog, Drawer, EmptyState, Field, KeyValue, Select, Skeleton, TabList, TabPanel, Tabs, Textarea, Tooltip, cn, useToast } from '@owletly/ui'
import { ProblemNotice } from '../../components/QueryState'
import { NO_PERMISSION, useCan } from '../../lib/access'
import { STATUS_LABEL, errorCodeText, platformLook, type VerdictedRow } from '../../lib/connect'
import { actorName } from '../../lib/connectJson'
import {
  privacyReviewOverdue,
  type ConnectionCounts,
  type GlobalConnection,
  type OpsConnection,
} from '../../lib/connectConnections'
import { count, plural, seconds, shortId } from '../../lib/format'
import { useTenantLookup } from '../../lib/tenants'
import { useConnectionDetail, useDeadLetters } from './data'
import { ResolveReviewDialog, ReviewActions, type ReviewChoice } from './PrivacyReview'
import { LevelPill, OutcomeLine, PlatformTile, ReasonDialog, useRunAction, type ConnectCtx, type Outcome } from './shared'
import { DeadLetters, OrderImports, SyncRuns, WebhookInbox } from './ConnectionLists'

const STREAMS = [
  { id: 'orders', label: 'Orders', help: 'Imported idempotently: a full resync never duplicates.' },
  { id: 'inventory', label: 'Stock', help: 'Pushes Owletly’s available − buffer to every linked listing.' },
  { id: 'catalog', label: 'Listings', help: 'Reads the channel’s listings and links them.' },
  { id: 'payouts', label: 'Payouts', help: 'Imported by external id; booked only when paid.' },
] as const

type Confirm = 'kill' | 'resume' | 'disconnect' | 'move' | null

/**
 * A row of the Connections table: the health counters and verdict, plus the connection itself when one workspace was
 * read, or the cross-workspace list's entry for a connection the health check does not report (a disconnected one).
 */
export type ConnEntry = VerdictedRow & { conn?: OpsConnection; global?: GlobalConnection }

/**
 * One connection, for an operator: its verdict, what connect knows about it (account, credentials as hints, last error,
 * counts), the levers (resync, push stock, re-register webhooks, its own kill switch, disconnect, a privacy review) and
 * its sync runs, order imports (dismiss a failed one), webhook inbox and dead letters. Every read here is a read of the
 * workspace's data: each one is recorded in that workspace's audit log with the operator's access reason.
 */
export function ConnectionDrawer({
  ctx,
  entry,
  rows,
  missingId,
  scoped = false,
  onClose,
}: {
  ctx: ConnectCtx
  entry: ConnEntry | null
  rows?: readonly ConnEntry[]
  missingId: string | null
  /** The list came from one workspace's read (disconnected connections included). */
  scoped?: boolean
  onClose: () => void
}) {
  const open = entry !== null || missingId !== null
  const { byId } = useTenantLookup()
  const c = entry?.row
  const tenant = c ? byId.get(c.tenant_id) : undefined
  const name = c ? platformLook(c.platform).short : 'Connection'
  return (
    <Drawer
      open={open}
      onClose={onClose}
      width={720}
      title={c ? `${name} · ${tenant?.name ?? shortId(c.tenant_id)}` : 'Connection'}
      description={c ? 'Each section below reads the workspace’s data: every read is recorded in its audit log with your access reason.' : undefined}
    >
      {entry && c ? (
        <Body key={c.connection_id} ctx={ctx} entry={entry} rows={rows ?? []} tenantName={tenant?.name ?? null} tenantSlug={tenant?.slug ?? null} />
      ) : missingId ? (
        <div className="p-5">
          <EmptyState
            size="sm"
            title={scoped ? 'This workspace has no such connection' : 'This connection is not in the health report'}
            description={
              scoped
                ? 'The link may be for another workspace.'
                : 'Nor among the 500 newest connections of every workspace, disconnected ones included. The link may be wrong: choose its workspace in the filters to read that workspace’s connections.'
            }
          />
        </div>
      ) : null}
    </Drawer>
  )
}

function Body({ ctx, entry, rows, tenantName, tenantSlug }: { ctx: ConnectCtx; entry: ConnEntry; rows: readonly ConnEntry[]; tenantName: string | null; tenantSlug: string | null }) {
  const { row: c, verdict } = entry
  const can = useCan()
  const canRun = can('ops.action.run')
  const run = useRunAction('connect')
  const { toast } = useToast()
  const detail = useConnectionDetail(c.tenant_id, c.connection_id)
  const conn = detail.data?.connection ?? entry.conn ?? null
  const counts = detail.data?.counts ?? null
  // the tab count covers both halves of Dead letters: dead webhooks (counted by the detail read) and dead jobs (only the
  // dead-letters read lists them; the tab reuses this cached answer, so opening it reads nothing again)
  const deadLetters = useDeadLetters(c.tenant_id, c.connection_id)
  const deadCount = (counts?.webhooks.dead ?? deadLetters.data?.webhooks.length ?? 0) + (deadLetters.data?.jobs.length ?? 0)
  const [outcome, setOutcome] = useState<Outcome>(null)
  const [busy, setBusy] = useState<string | null>(null)
  const [resyncOpen, setResyncOpen] = useState(false)
  const [confirm, setConfirm] = useState<Confirm>(null)
  const [review, setReview] = useState<ReviewChoice | null>(null)
  const [tab, setTab] = useState('runs')
  const name = platformLook(c.platform).short
  const status = conn?.status ?? c.status
  const disconnected = status === 'disconnected'
  const blocked = !canRun ? NO_PERMISSION : disconnected ? 'Disconnected: there is nothing left to sync. The owner connects the account again.' : undefined

  const quick = async (key: 'connect.rebuild_inventory_push' | 'connect.ensure_webhooks', label: string) => {
    setBusy(key)
    setOutcome(null)
    try {
      const res = await run(key, { input: { connection_id: c.connection_id }, tenant_id: c.tenant_id })
      const r = (res.result ?? {}) as Record<string, unknown>
      const text =
        key === 'connect.ensure_webhooks'
          ? typeof r.skipped === 'string'
            ? `Webhooks not registered: ${r.skipped}.`
            : r.webhooks_error
              ? `The platform refused the registration: ${String(r.webhooks_error)}`
              : `Webhooks registered${r.webhooks_url ? ` at ${String(r.webhooks_url)}` : ''}.`
          : 'Stock push queued: every linked listing gets Owletly’s quantity again.'
      setOutcome({ tone: r.webhooks_error ? 'down' : 'ok', text })
      toast({ tone: 'ok', title: label, description: `${name}, ${tenantName ?? 'workspace'}` })
    } catch (e) {
      setOutcome({ tone: 'down', text: `${label} failed.`, error: e })
    } finally {
      setBusy(null)
    }
  }

  return (
    <div className="flex flex-col gap-6 p-5">
      <section aria-label="Health" className="flex flex-col gap-3">
        <div className="flex flex-wrap items-center gap-2">
          <PlatformTile platform={c.platform} size={28} />
          <LevelPill verdict={verdict} />
          <Badge tone={status === 'active' ? 'ok' : status === 'error' ? 'down' : 'neutral'}>{STATUS_LABEL[status] ?? status}</Badge>
          {(conn?.ops_killed ?? c.ops_killed) ? <Badge tone="down">Stopped by ops</Badge> : null}
          <Badge tone={c.mode === 'simulator' ? 'info' : 'accent'}>{c.mode === 'simulator' ? 'Simulator' : c.mode || 'Unknown mode'}</Badge>
          {conn?.credential_kind === 'api_key' ? <Badge>Pasted API key</Badge> : null}
        </div>
        {verdict.reasons.length ? (
          <ul className="flex list-disc flex-col gap-1 pl-5 text-sm text-fg">
            {verdict.reasons.map((r) => (
              <li key={r}>{r}</li>
            ))}
          </ul>
        ) : (
          <p className="text-sm text-fg-muted">Syncing normally.</p>
        )}

        {conn?.privacy_review ? (
          <div role="status" className="flex flex-col gap-2 rounded-md border border-degraded/40 bg-degraded/6 px-3 py-2.5 text-sm">
            <p className="flex items-start gap-2 text-fg">
              <ShieldAlert className="mt-0.5 size-4 shrink-0 text-degraded" aria-hidden="true" />
              <span>
                <span className="font-medium">Waiting for your privacy review.</span>{' '}
                <span className="text-fg-muted">
                  The person who connected it asked Meta to delete their data (request <span className="font-mono">{conn.privacy_review.ref}</span>
                  {conn.privacy_review.at ? (
                    <>
                      , flagged <DateTime value={conn.privacy_review.at} format="relative" />
                    </>
                  ) : null}
                  ).
                  {conn.privacy_review.disconnected_at ? (
                    <>
                      {' '}
                      The catalog was disconnected automatically <DateTime value={conn.privacy_review.disconnected_at} format="date" />; the owner can reconnect it.
                    </>
                  ) : null}
                  {conn.privacy_review.due_at ? (
                    <>
                      {' '}
                      {privacyReviewOverdue(conn.privacy_review, ctx.now) ? 'Overdue: the decision was due' : 'Decide by'} <DateTime value={conn.privacy_review.due_at} format="date" />.
                    </>
                  ) : null}
                </span>
              </span>
            </p>
            <ReviewActions review={{ tenant_id: c.tenant_id, connection_id: c.connection_id, platform: c.platform, ref: conn.privacy_review.ref }} onPick={setReview} />
          </div>
        ) : null}

        {conn?.account_move_until && Date.parse(conn.account_move_until) > ctx.now ? (
          <p role="status" className="flex items-start gap-2 rounded-md border border-info/40 bg-info/6 px-3 py-2.5 text-sm text-fg">
            <ArrowRightLeft className="mt-0.5 size-4 shrink-0 text-info" aria-hidden="true" />
            <span>
              <span className="font-medium">Account move allowed</span> until <DateTime value={conn.account_move_until} format="datetime" />: the owner’s next reconnect may sign in to
              another {name} account. Listings, orders, payouts and books stay with the connection.
            </span>
          </p>
        ) : null}
        {conn?.moved_from_account ? (
          <p className="text-xs text-fg-subtle">
            Moved from account <span className="font-mono">{conn.moved_from_account}</span> (NEW-35).
          </p>
        ) : null}

        {detail.isError ? <ProblemNotice error={detail.error} onRetry={() => void detail.refetch()} retrying={detail.isFetching} compact /> : null}
        <KeyValue columns={2} items={facts(c, conn, ctx, tenantName)} />
        {counts ? <CountsLine counts={counts} onShowFailed={() => setTab('imports')} /> : detail.isPending ? <Skeleton className="h-10" /> : null}
      </section>

      <section aria-labelledby="cx-levers" className="flex flex-col gap-3">
        <h3 id="cx-levers" className="text-sm font-medium text-fg">
          Controls
        </h3>
        <div className="flex flex-wrap gap-2">
          <Tooltip content={blocked}>
            <span className="inline-flex">
              <Button size="sm" variant="primary" icon={<RefreshCw />} disabled={Boolean(blocked)} onClick={() => setResyncOpen(true)}>
                Resync…
              </Button>
            </span>
          </Tooltip>
          <Tooltip content={blocked}>
            <span className="inline-flex">
              <Button size="sm" variant="secondary" icon={<PackageCheck />} disabled={Boolean(blocked)} loading={busy === 'connect.rebuild_inventory_push'} onClick={() => void quick('connect.rebuild_inventory_push', 'Stock push queued')}>
                Push stock again
              </Button>
            </span>
          </Tooltip>
          <Tooltip content={blocked ?? 'Shopify and WooCommerce register webhooks per shop; the tick also does it when the callback origin changes.'}>
            <span className="inline-flex">
              <Button size="sm" variant="secondary" icon={<Webhook />} disabled={Boolean(blocked)} loading={busy === 'connect.ensure_webhooks'} onClick={() => void quick('connect.ensure_webhooks', 'Webhooks registered again')}>
                Register webhooks again
              </Button>
            </span>
          </Tooltip>
          <Tooltip content={blocked}>
            <span className="inline-flex">
              {(conn?.ops_killed ?? c.ops_killed) ? (
                <Button size="sm" variant="secondary" icon={<CirclePlay />} disabled={Boolean(blocked)} onClick={() => setConfirm('resume')}>
                  Resume syncing
                </Button>
              ) : (
                <Button size="sm" variant="secondary" icon={<CirclePause />} disabled={Boolean(blocked)} onClick={() => setConfirm('kill')}>
                  Stop syncing
                </Button>
              )}
            </span>
          </Tooltip>
          <Tooltip content={!canRun ? NO_PERMISSION : 'NEW-35: let the owner’s next reconnect sign in to another account of this platform (a shop sold or re-registered).'}>
            <span className="inline-flex">
              <Button size="sm" variant="secondary" icon={<ArrowRightLeft />} disabled={!canRun} onClick={() => setConfirm('move')}>
                Allow account move…
              </Button>
            </span>
          </Tooltip>
          <Tooltip content={blocked}>
            <span className="inline-flex">
              <Button size="sm" variant="danger" icon={<Unplug />} disabled={Boolean(blocked)} onClick={() => setConfirm('disconnect')}>
                Disconnect…
              </Button>
            </span>
          </Tooltip>
        </div>
        <OutcomeLine outcome={outcome} />
      </section>

      <Tabs value={tab} onValueChange={setTab}>
        <TabList
          aria-label="Connection activity"
          items={[
            { value: 'runs', label: 'Sync runs' },
            // the count is the failed imports (the panel lists every state on request)
            { value: 'imports', label: 'Imports', count: counts?.order_links.failed || undefined },
            { value: 'inbox', label: 'Webhook inbox' },
            { value: 'dead', label: 'Dead letters', count: deadCount || undefined },
          ]}
        />
        <div className="pt-4">
          <TabPanel value="runs">
            <SyncRuns tenantId={c.tenant_id} connectionId={c.connection_id} />
          </TabPanel>
          <TabPanel value="imports">
            <OrderImports c={c} tenantName={tenantName} />
          </TabPanel>
          <TabPanel value="inbox">
            <WebhookInbox tenantId={c.tenant_id} connectionId={c.connection_id} rows={rows} />
          </TabPanel>
          <TabPanel value="dead">
            <DeadLetters tenantId={c.tenant_id} connectionId={c.connection_id} rows={rows} />
          </TabPanel>
        </div>
      </Tabs>

      <ResyncDialog
        open={resyncOpen}
        onClose={() => setResyncOpen(false)}
        title={`Resync ${name} for ${tenantName ?? 'this workspace'}`}
        onRun={async (input, reason) => {
          const res = await run('connect.resync_connection', { input: { connection_id: c.connection_id, ...input }, tenant_id: c.tenant_id, reason: reason || undefined })
          const queued = ((res.result as { queued?: unknown } | undefined)?.queued ?? []) as string[]
          setOutcome({ tone: 'ok', text: queued.length ? `Queued now: ${queued.join(', ')}. A stream that is running runs once more right after. Its runs appear under Sync runs.` : 'Nothing was queued (no stream is switched on for this connection).' })
          toast({ tone: 'ok', title: 'Resync queued', description: `${name}, ${tenantName ?? 'workspace'}` })
          setTab('runs')
        }}
      />

      <ReasonDialog
        open={confirm === 'kill' || confirm === 'resume'}
        onClose={() => setConfirm(null)}
        tone={confirm === 'kill' ? 'danger' : 'default'}
        title={confirm === 'kill' ? `Stop syncing this ${name} connection?` : `Resume this ${name} connection?`}
        description={
          confirm === 'kill'
            ? 'Every sync of this one connection stops (cursors kept, nothing lost) until operations resume it. The owner sees it as paused by Owletly. Other connections are not affected.'
            : 'Its syncs start again from where they stopped.'
        }
        reasonRequired={confirm === 'kill'}
        confirmLabel={confirm === 'kill' ? 'Stop syncing' : 'Resume syncing'}
        onConfirm={async (reason) => {
          const killed = confirm === 'kill'
          await run('connect.kill_connection', { input: { connection_id: c.connection_id, killed, ...(reason ? { reason } : {}) }, tenant_id: c.tenant_id, reason: reason || undefined })
          setOutcome({ tone: 'ok', text: killed ? 'Stopped. Nothing syncs until you resume it.' : 'Resumed. Syncing starts again.' })
          toast({ tone: killed ? 'degraded' : 'ok', title: killed ? 'Connection stopped' : 'Connection resumed', description: `${name}, ${tenantName ?? 'workspace'}` })
          setConfirm(null)
        }}
      />

      <ReasonDialog
        open={confirm === 'disconnect'}
        onClose={() => setConfirm(null)}
        tone="danger"
        title={`Disconnect ${name} from ${tenantName ?? 'this workspace'}?`}
        description="Owletly revokes its token where the platform allows, deletes the sealed credentials and the stored webhook bodies, stops every push and queues the disconnect erasure (buyers who came only from this channel are erased from the contacts). Orders, payouts and books entries stay. The owner has to connect again to sell there through Owletly."
        requireText={tenantSlug ?? c.platform}
        reasonRequired
        confirmLabel="Disconnect"
        reasonPlaceholder="Owner asked by email, ticket #1234"
        onConfirm={async (reason) => {
          await run('connect.disconnect_connection', { input: { connection_id: c.connection_id, reason }, tenant_id: c.tenant_id, confirm: true, reason })
          setOutcome({ tone: 'ok', text: 'Disconnected. The erasure of channel-only buyers is queued (Privacy requests in the console).' })
          toast({ tone: 'down', title: 'Connection disconnected', description: `${name}, ${tenantName ?? 'workspace'}` })
          setConfirm(null)
        }}
      />

      <AccountMoveDialog
        open={confirm === 'move'}
        onClose={() => setConfirm(null)}
        platform={name}
        tenantName={tenantName}
        tenantSlug={tenantSlug}
        onRun={async (hours, reason) => {
          await run('connect.allow_account_move', { input: { connection_id: c.connection_id, reason, hours }, tenant_id: c.tenant_id, confirm: true, reason })
          setOutcome({ tone: 'ok', text: `Account move allowed for ${hours} hours. The owner was told: Reconnect, then sign in to the other account.` })
          toast({ tone: 'ok', title: 'Account move allowed', description: `${name}, ${tenantName ?? 'workspace'}` })
          setConfirm(null)
        }}
      />

      <ResolveReviewDialog choice={review} onClose={() => setReview(null)} />
    </div>
  )
}

/**
 * NEW-35 (D-1117, connect.allow_account_move, dangerous): a window of 1 to 72 hours in which the owner's reconnect may
 * sign in to ANOTHER account of the same platform. The connection keeps its id, links, orders, payouts and books; the
 * old account is kept as moved_from_account. Typed confirmation with the workspace's address.
 */
function AccountMoveDialog({
  open,
  onClose,
  platform,
  tenantName,
  tenantSlug,
  onRun,
}: {
  open: boolean
  onClose: () => void
  platform: string
  tenantName: string | null
  tenantSlug: string | null
  onRun: (hours: number, reason: string) => Promise<void>
}) {
  const [hours, setHours] = useState('24')
  return (
    <ReasonDialog
      open={open}
      onClose={() => {
        setHours('24')
        onClose()
      }}
      tone="danger"
      title={`Allow ${tenantName ?? 'this workspace'} to move ${platform} to another account?`}
      description={`Until the window closes, the owner’s Reconnect may sign in to a different ${platform} account (a shop that was sold or registered again). The connection keeps its listings, orders, payouts and books; the old account is recorded. The owner is told. An account already connected to another workspace is refused.`}
      requireText={tenantSlug ?? undefined}
      reasonRequired
      reasonPlaceholder="Store sold to the owner’s new company, ticket #1234"
      reasonHelp="Recorded in the audit log and kept on the connection."
      confirmLabel="Allow the move"
      onConfirm={async (reason) => onRun(Number(hours), reason)}
    >
      <Field label="Window">
        <Select
          size="sm"
          value={hours}
          onChange={(e) => setHours(e.target.value)}
          options={[
            { value: '6', label: '6 hours' },
            { value: '24', label: '24 hours' },
            { value: '48', label: '48 hours' },
            { value: '72', label: '72 hours (the most)' },
          ]}
        />
      </Field>
    </ReasonDialog>
  )
}

/** The facts an operator looks at first: the account, what went wrong last, the credentials (hints) and the history. */
function facts(c: VerdictedRow['row'], conn: OpsConnection | null, ctx: ConnectCtx, tenantName: string | null) {
  const items: { label: ReactNode; value: ReactNode; mono?: boolean; copy?: string }[] = [
    { label: 'Workspace', value: <Link to={`/tenants/${c.tenant_id}`} className="underline-offset-2 hover:underline">{tenantName ?? shortId(c.tenant_id)}</Link> },
    { label: 'Connection id', value: c.connection_id, mono: true, copy: c.connection_id },
  ]
  if (conn) {
    items.push({
      label: 'Account',
      value: (
        <span className="flex flex-col">
          <span>{conn.external_account_name || conn.display_name || '—'}</span>
          {conn.shop_domain ? <span className="break-all font-mono text-2xs text-fg-subtle">{conn.shop_domain}</span> : null}
        </span>
      ),
    })
    items.push({ label: 'API version', value: conn.api_version || '—', mono: true })
  }
  items.push({ label: 'Last good sync', value: c.last_success_at ? <><DateTime value={c.last_success_at} format="datetime" />{c.lag_seconds !== null ? ` (${seconds(c.lag_seconds)} ago)` : ''}</> : 'Never' })
  items.push({ label: 'Failures in a row', value: count(c.consecutive_failures) })
  items.push({
    label: 'Last error',
    value:
      conn?.last_error || c.last_error_code ? (
        <span className="flex flex-col gap-0.5">
          {c.last_error_code ? <span className="font-mono text-xs">{c.last_error_code}</span> : null}
          {conn?.last_error ? <span className="text-xs text-fg-muted">{conn.last_error}</span> : errorCodeText(c.last_error_code) ? <span className="text-xs text-fg-muted">{errorCodeText(c.last_error_code)}</span> : null}
          {conn?.last_error_at ? (
            <span className="text-2xs text-fg-subtle">
              <DateTime value={conn.last_error_at} format="relative" />
            </span>
          ) : null}
        </span>
      ) : (
        'None'
      ),
  })
  items.push({ label: 'Syncs, 24 h', value: `${plural(c.runs_24h, 'run')}, ${count(c.failed_24h)} failed (${Math.round(c.error_rate * 1000) / 10} %)` })
  items.push({ label: 'Rate-limited until', value: c.rate_limited_until && Date.parse(c.rate_limited_until) > ctx.now ? <DateTime value={c.rate_limited_until} format="datetime" /> : 'Not limited' })
  if (conn?.credentials) {
    const cr = conn.credentials
    items.push({
      label: 'Access token',
      value: (
        <span className="flex flex-col">
          <span className="font-mono text-xs">{cr.token_hint ?? '—'}</span>
          <span className="text-2xs text-fg-subtle">
            {cr.expires_at ? (
              <>
                {Date.parse(cr.expires_at) < ctx.now ? 'Expired ' : 'Expires '}
                <DateTime value={cr.expires_at} format="date" />
                {cr.refreshable ? ', renewed by itself' : ', the owner reconnects'}
              </>
            ) : (
              'Does not expire'
            )}
            {cr.key_id ? ` · sealed with ${cr.key_id}` : ''}
          </span>
        </span>
      ),
    })
  }
  if (conn) {
    items.push({
      label: 'Connected',
      value: (
        <span className="flex flex-col">
          <span>{conn.connected_at ? <DateTime value={conn.connected_at} format="date" /> : '—'}{actorName(conn.connected_by) ? ` by ${actorName(conn.connected_by)}` : ''}</span>
          {conn.reconnected_at ? (
            <span className="text-2xs text-fg-subtle">
              Reconnected in place <DateTime value={conn.reconnected_at} format="relative" />
            </span>
          ) : null}
          {conn.disconnected_at ? (
            <span className="text-2xs text-fg-subtle">
              Disconnected <DateTime value={conn.disconnected_at} format="relative" />
              {conn.pause_reason ? `: ${conn.pause_reason}` : ''}
            </span>
          ) : conn.ops_killed_reason ? (
            <span className="text-2xs text-fg-subtle">Stopped by ops: {conn.ops_killed_reason}</span>
          ) : conn.pause_reason && conn.status === 'paused' ? (
            <span className="text-2xs text-fg-subtle">Paused: {conn.pause_reason}</span>
          ) : null}
        </span>
      ),
    })
    items.push({
      label: 'Platform webhooks',
      value:
        conn.status === 'disconnected' ? (
          <span className="text-xs text-fg-subtle">Not in use: the connection is disconnected</span>
        ) : conn.webhooks_error ? (
          <span className="text-xs text-down">{conn.webhooks_error}</span>
        ) : conn.webhooks_at ? (
          <span className="text-xs">
            Registered <DateTime value={conn.webhooks_at} format="relative" />
            {conn.webhooks_url ? <span className="block break-all font-mono text-2xs text-fg-subtle">{hostOf(conn.webhooks_url)}</span> : null}
          </span>
        ) : (
          <span className="text-xs text-fg-subtle">Not registered (polling only)</span>
        ),
    })
  }
  return items
}

const hostOf = (u: string) => {
  try {
    return new URL(u).host
  } catch {
    return u
  }
}

/** The connection's records at a glance (counts only). */
function CountsLine({ counts: n, onShowFailed }: { counts: ConnectionCounts; onShowFailed: () => void }) {
  const parts = (m: Record<string, number>, labels: Record<string, string>) =>
    Object.entries(labels)
      .filter(([k]) => m[k])
      .map(([k, l]) => `${count(m[k] ?? 0)} ${l}`)
      .join(', ')
  const orders = parts(n.order_links, { imported: 'imported', failed: 'failed', skipped: 'skipped' })
  const listings = parts(n.listing_links, { linked: 'linked', proposed: 'proposed', unmatched: 'unmatched', ignored: 'ignored' })
  const hooks = parts(n.webhooks, { processed: 'processed', ignored: 'ignored', received: 'waiting', failed: 'failed', dead: 'dead' })
  return (
    <dl className="grid grid-cols-1 gap-x-4 gap-y-2 rounded-md border border-line px-3 py-2.5 text-sm sm:grid-cols-2">
      <div className="min-w-0">
        <dt className="text-xs text-fg-subtle">Channel orders</dt>
        <dd className={cn(n.order_links.failed ? 'text-degraded' : 'text-fg')}>{orders || 'None yet'}</dd>
      </div>
      <div className="min-w-0">
        <dt className="text-xs text-fg-subtle">Listings</dt>
        <dd className="text-fg">{listings || 'None yet'}</dd>
      </div>
      <div className="min-w-0">
        <dt className="text-xs text-fg-subtle">Webhooks received</dt>
        <dd className={cn(n.webhooks.dead ? 'text-down' : 'text-fg')}>{hooks || 'None'}</dd>
      </div>
      <div className="min-w-0">
        <dt className="text-xs text-fg-subtle">Open</dt>
        <dd className={cn(n.open_alerts || n.privacy_requests_open ? 'text-degraded' : 'text-fg')}>
          {plural(n.open_alerts, 'oversell alert')}, {plural(n.privacy_requests_open, 'privacy request')}
        </dd>
      </div>
      {n.order_links.failed ? (
        <p className="text-xs text-fg-muted sm:col-span-2">
          Failed imports wait for the owner to link the listing or fix the product, or to dismiss one in Apps &amp; channels; a resync with “Retry failed imports” pulls them again. At the owner’s request ops dismisses one under{' '}
          <button type="button" onClick={onShowFailed} className="rounded-sm font-medium text-fg underline decoration-line-strong underline-offset-2 outline-none hover:decoration-fg focus-visible:ring-2 focus-visible:ring-focus">
            Imports
          </button>
          .
        </p>
      ) : null}
    </dl>
  )
}

function ResyncDialog({ open, onClose, title, onRun }: { open: boolean; onClose: () => void; title: string; onRun: (input: { streams?: string[]; full?: boolean; retry_failed?: boolean }, reason: string) => Promise<void> }) {
  const [streams, setStreams] = useState<string[]>(STREAMS.map((s) => s.id))
  const [full, setFull] = useState(false)
  const [retry, setRetry] = useState(false)
  const [reason, setReason] = useState('')
  const [running, setRunning] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const close = () => {
    setError(null)
    onClose()
  }
  return (
    <Dialog
      open={open}
      onClose={close}
      title={title}
      description="Queues the chosen streams now. A stream that is already running runs exactly once more when it ends."
      footer={
        <>
          <Button variant="ghost" onClick={close}>
            Cancel
          </Button>
          <Button
            variant="primary"
            icon={<RefreshCw />}
            loading={running}
            disabled={streams.length === 0}
            onClick={async () => {
              setRunning(true)
              setError(null)
              try {
                // every stream = no list (the action's default); a subset is sent as it is
                await onRun({ ...(streams.length === STREAMS.length ? {} : { streams }), ...(full ? { full: true } : {}), ...(retry ? { retry_failed: true } : {}) }, reason.trim())
                setReason('')
                onClose()
              } catch (e) {
                setError(e)
              } finally {
                setRunning(false)
              }
            }}
          >
            Queue resync
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-4">
        <fieldset className="flex flex-col gap-2">
          <legend className="mb-1 text-sm font-medium text-fg">Streams</legend>
          {STREAMS.map((s) => (
            <Checkbox
              key={s.id}
              label={s.label}
              description={s.help}
              checked={streams.includes(s.id)}
              onChange={(e) => setStreams((cur) => (e.target.checked ? [...cur, s.id] : cur.filter((x) => x !== s.id)))}
            />
          ))}
        </fieldset>
        <fieldset className="flex flex-col gap-2 border-t border-line pt-3">
          <legend className="sr-only">Options</legend>
          <Checkbox label="Start over (full)" description="Resets the cursors of these streams. Safe: orders and payouts are imported idempotently." checked={full} onChange={(e) => setFull(e.target.checked)} />
          <Checkbox label="Retry failed imports" description="Pulls the orders whose import failed again (after their listing was linked, for example)." checked={retry} onChange={(e) => setRetry(e.target.checked)} />
        </fieldset>
        <Field label="Reason" help="Optional. Recorded in the audit log.">
          <Textarea rows={2} value={reason} maxLength={200} onChange={(e) => setReason(e.target.value)} />
        </Field>
        {error ? <ProblemNotice error={error} compact /> : null}
      </div>
    </Dialog>
  )
}
