import { lazy, Suspense, useEffect, useRef, useState } from 'react'
import { Link, useLocation, useNavigate, useParams, useSearchParams } from 'react-router'
import { ArrowLeft, ArrowRightLeft, Ellipsis, Pause, Play, PlugZap, RefreshCw, ShieldAlert, Unplug, X } from 'lucide-react'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { can, connect, parseConnectReturn, parseConsentConfirm, type Connection, type ConnectReturn, type PlatformView } from '@owletly/sdk/modules/connect'
import { Button, EmptyState, IconButton, Menu, OwlLoader, Skeleton, SuccessBurst, TabList, TabPanel, Tabs, buttonClass, formatDateTime, useToast, type MenuEntry } from '@owletly/ui'
import { NO_PERMISSION, READ_ONLY_NOTE, useConnectAccess } from '../lib/access'
import { channelHealth, reconnectWhy } from '../lib/health'
import { connectionName, infoOf } from '../lib/platforms'
import { isNotFound, problemMessage, ProblemNotice } from '../lib/problem'
import { useAlerts, useConnection, usePlatforms, usePutConnection } from '../lib/queries'
import { stripReturn } from '../lib/returns'
import { ConnectPage, HealthPill, ModeBadge, Notice, PlatformTile } from '../components/bits'
import { DisconnectDialog } from '../components/DisconnectDialog'
import { accountLabel, accountMoveOpen, ReconnectDialog } from '../components/ReconnectDialog'
import { ConsentConfirmDialog, confirmedReturn } from '../components/ConsentConfirmDialog'
import { OverviewTab } from './detail/Overview'
import type { DetailProps } from './detail/types'

const ListingsTab = lazy(() => import('./detail/Listings'))
const OrdersTab = lazy(() => import('./detail/Orders'))
const AlertsTab = lazy(() => import('./detail/Alerts'))
const RunsTab = lazy(() => import('./detail/Runs'))
const MoneyTab = lazy(() => import('./detail/Money'))
const PrivacyTab = lazy(() => import('./detail/Privacy'))
const SourcingTab = lazy(() => import('./detail/Sourcing'))
const SettingsTab = lazy(() => import('./detail/Settings'))
const ChannelStockTab = lazy(() => import('./detail/ChannelStock'))

export type TabId = 'overview' | 'listings' | 'orders' | 'alerts' | 'runs' | 'money' | 'privacy' | 'sourcing' | 'settings' | 'channel_stock'

/** Marketplaces that can hold the merchant's stock in their own warehouses (Amazon FBA, Daraz FBD; NEW-23). */
export const CHANNEL_HELD_PLATFORMS = new Set(['amazon', 'daraz'])

/** Which tabs a connection has: by what its platform can do, and what the role may see. Exported for tests. */
export function tabsFor(c: Pick<Connection, 'capabilities' | 'platform'>, p: Pick<PlatformView, 'collects_payment'> | undefined, canManage: boolean): TabId[] {
  const tabs: TabId[] = ['overview']
  if (can(c, 'catalog.read') || can(c, 'catalog.write') || can(c, 'inventory.write')) tabs.push('listings')
  if (can(c, 'orders.read')) tabs.push('orders')
  if (can(c, 'inventory.write')) tabs.push('alerts')
  if (CHANNEL_HELD_PLATFORMS.has(c.platform)) tabs.push('channel_stock')
  if (can(c, 'sourcing')) tabs.push('sourcing')
  if (can(c, 'payouts.read') || p?.collects_payment) tabs.push('money')
  tabs.push('runs')
  // privacy requests (Shopify's compliance requests, the disconnect erasure) are for managers only (the API answers 403)
  if (canManage) tabs.push('privacy')
  tabs.push('settings')
  return tabs
}

const TAB_LABEL: Record<TabId, string> = {
  overview: 'Overview',
  listings: 'Listings',
  orders: 'Orders',
  alerts: 'Alerts',
  runs: 'Sync runs',
  money: 'Money',
  privacy: 'Privacy requests',
  sourcing: 'Supplier orders',
  settings: 'Settings',
  channel_stock: 'Channel-held stock',
}

/** One connected channel: health, listings, orders, alerts, runs, money, privacy, sourcing and settings. */
export function Component() {
  const { connectionId = '' } = useParams()
  const [params, setParams] = useSearchParams()
  const access = useConnectAccess()
  const q = useConnection(connectionId)
  const platforms = usePlatforms()
  const alerts = useAlerts('open')
  const put = usePutConnection()
  const { toast } = useToast()
  const [dialog, setDialog] = useState<'disconnect' | 'reconnect' | null>(null)

  // an in-place reconnect comes back here (?connect=reconnected | error); read once, then cleaned from the URL
  const location = useLocation()
  const navigate = useNavigate()
  const [ret, setRet] = useState<ConnectReturn>(() => reconnectReturnFor(parseConnectReturn(location.search), connectionId))
  // a reconnect approval that came back to another browser: the starter confirms it here (consent binding)
  const [confirmRet, setConfirmRet] = useState(() => {
    const r = parseConsentConfirm(location.search)
    return r && (!r.connectionId || r.connectionId === connectionId) ? r : null
  })
  const cleaned = useRef(false)
  useEffect(() => {
    if (cleaned.current || !new URLSearchParams(location.search).has('connect')) return
    cleaned.current = true
    navigate({ pathname: location.pathname, search: stripReturn(location.search) }, { replace: true })
  }, [navigate, location.pathname, location.search])

  const c = q.data
  const platform = platforms.data?.data.find((p) => p.platform === c?.platform)
  const gone = c?.status === 'disconnected'
  const tabs = c
    ? tabsFor(c, platform, access.canManage).filter((t) => !gone || (t !== 'settings' && t !== 'listings' && t !== 'alerts' && t !== 'sourcing' && t !== 'channel_stock'))
    : (['overview'] as TabId[])
  const requested = (params.get('tab') ?? 'overview') as TabId
  const tab = tabs.includes(requested) ? requested : 'overview'
  const setTab = (t: string) =>
    setParams(
      (p) => {
        const n = new URLSearchParams(p)
        if (t === 'overview') n.delete('tab')
        else n.set('tab', t)
        return n
      },
      { replace: true },
    )

  const sync = useOwletlyMutation((cl) => connect.syncNow(cl, connectionId), {
    onSuccess: (r) =>
      toast({ tone: 'ok', title: 'Sync started', description: r.queued.length ? `Queued: ${r.queued.join(', ')}. Results appear under Sync runs.` : 'Nothing to sync on this channel.' }),
    onError: (e) => toast({ tone: 'down', title: 'Sync did not start', description: problemMessage(e) }),
  })
  const pause = useOwletlyMutation((cl, paused: boolean) => (paused ? connect.pause(cl, connectionId, 'Paused by the owner') : connect.resume(cl, connectionId)), {
    onSuccess: (conn, paused) => {
      put(conn)
      toast({ tone: 'neutral', title: paused ? 'Paused' : 'Resumed', description: paused ? 'Nothing syncs until you resume it. Listings keep their last stock.' : 'Syncing again.' })
    },
    onError: (e) => toast({ tone: 'down', title: 'That did not work', description: problemMessage(e) }),
  })

  if (q.isPending) {
    return (
      <ConnectPage title={<Skeleton className="h-7 w-64" />} crumbs={<BackLink />}>
        <OwlLoader label="Opening the channel…" />
      </ConnectPage>
    )
  }
  if (q.isError || !c) {
    return (
      <ConnectPage title="Channel" crumbs={<BackLink />}>
        {isNotFound(q.error) ? (
          <EmptyState
            title="This channel is not here"
            description="It may have been disconnected, or it belongs to another workspace."
            action={
              <Link to="/apps" className={buttonClass({ variant: 'secondary' })}>
                Back to Apps & channels
              </Link>
            }
          />
        ) : (
          <ProblemNotice error={q.error} title="The channel could not be loaded" onRetry={() => void q.refetch()} />
        )}
      </ConnectPage>
    )
  }

  const h = channelHealth(c)
  const paused = c.status === 'paused'
  // an errored connection comes back only through an in-place reconnect; any other one may renew its access too
  const reconnect = reconnectWhy(c) !== null
  const openAlerts = (alerts.data?.data ?? []).filter((a) => a.connection_id === c.id).length
  const manage = access.canManage
  // a sourcing-only connection (AliExpress) has nothing to sync on a schedule
  const scheduled = ['orders.read', 'inventory.write', 'catalog.read', 'catalog.write', 'payouts.read'].some((cap) => c.capabilities.includes(cap as never))
  const menu: MenuEntry[] = [
    {
      id: 'reconnect',
      label: reconnect ? 'Reconnect' : 'Renew access (reconnect)',
      description: reconnect ? undefined : 'Approve Owletly again; nothing changes',
      icon: <PlugZap />,
      disabled: !manage || c.ops_killed,
      onSelect: () => setDialog('reconnect'),
    },
    paused
      ? { id: 'resume', label: 'Resume syncing', icon: <Play />, disabled: !manage || c.ops_killed, onSelect: () => pause.mutate(false) }
      : { id: 'pause', label: 'Pause syncing', icon: <Pause />, disabled: !manage, onSelect: () => pause.mutate(true) },
    { type: 'separator', id: 's' },
    { id: 'disconnect', label: 'Disconnect…', icon: <Unplug />, danger: true, disabled: !manage, onSelect: () => setDialog('disconnect') },
  ]
  const props: DetailProps = { connection: c, platform, canManage: manage, onTab: setTab }
  const items = tabs.map((t) => ({ value: t, label: TAB_LABEL[t], count: t === 'alerts' && openAlerts ? openAlerts : undefined }))

  return (
    <Tabs value={tab} onValueChange={setTab} className="contents">
      <ConnectPage
        crumbs={<BackLink />}
        title={
          <span className="flex min-w-0 items-center gap-3">
            <PlatformTile platform={c.platform} size={36} />
            <span className="min-w-0 truncate">{connectionName(c)}</span>
          </span>
        }
        description={[c.platform_name, c.shop_domain && c.platform !== 'aliexpress' ? c.shop_domain : null].filter(Boolean).join(' · ')}
        meta={
          <span className="flex flex-wrap items-center gap-2">
            <ModeBadge mode={c.mode} />
            <HealthPill connection={c} />
          </span>
        }
        actions={
          gone ? undefined : (
            <div className="flex items-center gap-2">
              {reconnect ? (
                <Button variant="primary" icon={<PlugZap />} disabled={!manage} title={!manage ? NO_PERMISSION : undefined} onClick={() => setDialog('reconnect')}>
                  Reconnect
                </Button>
              ) : null}
              {scheduled ? (
                <Button
                  icon={<RefreshCw />}
                  loading={sync.isPending}
                  disabled={!manage || paused || c.ops_killed}
                  title={!manage ? NO_PERMISSION : paused ? 'Resume the channel first' : undefined}
                  onClick={() => sync.mutate()}
                >
                  Sync now
                </Button>
              ) : null}
              <Menu
                align="end"
                items={menu}
                trigger={(p) => (
                  <IconButton {...p} aria-label="More actions" variant="secondary">
                    <Ellipsis />
                  </IconButton>
                )}
              />
            </div>
          )
        }
        header={<TabList items={items} aria-label="Channel sections" />}
      >
        {confirmRet ? (
          <ConsentConfirmDialog
            ret={confirmRet}
            onConfirmed={(r) => {
              setConfirmRet(null)
              setRet(confirmedReturn(r))
            }}
            onClose={() => setConfirmRet(null)}
          />
        ) : null}
        {ret ? <ReconnectReturn ret={ret} connection={c} canManage={manage} onRetry={() => setDialog('reconnect')} onDismiss={() => setRet(null)} /> : null}
        {!access.loading && !manage && !gone ? <Notice title="View only">{READ_ONLY_NOTE}</Notice> : null}
        {c.privacy_review?.disconnected_at ? (
          // NEW-16 (P2i): disconnected automatically at once; the owner restores it in one click (same catalog = same channel)
          <Notice
            icon={<ShieldAlert />}
            tone="warn"
            title="Disconnected after a Meta data-deletion request"
            action={
              manage ? (
                <Link to="/apps?connect=meta_catalog" className={buttonClass({ variant: 'primary', size: 'sm' })}>
                  <PlugZap aria-hidden="true" />
                  Reconnect the catalog
                </Link>
              ) : undefined
            }
          >
            The person who connected this catalog asked Meta to delete their data (request {c.privacy_review.ref}), so Owletly erased it and disconnected the catalog on{' '}
            {formatDateTime(c.privacy_review.disconnected_at, 'date')}. Your listings, orders and history are kept: connect the same catalog with an account that manages it
            now and this channel comes back as it was.
            {c.privacy_review.due_at ? ` Owletly’s team also reviews it by ${formatDateTime(c.privacy_review.due_at, 'date')}.` : ''}
          </Notice>
        ) : c.privacy_review && !gone ? (
          <Notice icon={<ShieldAlert />} tone="warn" title="Under a privacy review">
            The Facebook user who connected this catalog asked Meta to delete their data (request {c.privacy_review.ref}). An Owletly operator decides
            {c.privacy_review.due_at ? ` by ${formatDateTime(c.privacy_review.due_at, 'date')}` : ''} whether this connection stays or is disconnected; until then it keeps
            syncing. Nothing is needed from you.
          </Notice>
        ) : null}
        {accountMoveOpen(c) && !gone ? (
          <Notice
            icon={<ArrowRightLeft />}
            title="You may move this channel to another account"
            action={
              manage ? (
                <Button size="sm" variant="primary" icon={<PlugZap />} onClick={() => setDialog('reconnect')}>
                  Reconnect
                </Button>
              ) : undefined
            }
          >
            Owletly’s team allowed it until {formatDateTime(c.account_move_until!, 'datetime')}. Reconnect and sign in to the new {infoOf(c.platform).short} account; orders,
            money and history stay with this channel.
          </Notice>
        ) : c.moved_from_account ? (
          <p className="text-xs text-fg-subtle">Moved from the account {c.moved_from_account} with Owletly’s help.</p>
        ) : null}
        {gone && !c.privacy_review?.disconnected_at ? (
          <Notice title="Disconnected">
            Disconnected{c.disconnected_at ? ` on ${formatDateTime(c.disconnected_at, 'date')}` : ''}. Its orders, payouts and books entries stay here. To sell on it again, connect it from Apps & channels.
          </Notice>
        ) : null}
        {h.key !== 'ok' && h.key !== 'disconnected' && tab !== 'overview' ? (
          <Notice tone={h.key === 'paused' ? 'info' : 'warn'} title={h.label}>
            {h.detail}
          </Notice>
        ) : null}
        <TabPanel value={tab}>
          <Suspense fallback={<OwlLoader label="Loading…" />}>
            {tab === 'overview' ? <OverviewTab {...props} /> : null}
            {tab === 'listings' ? <ListingsTab {...props} /> : null}
            {tab === 'orders' ? <OrdersTab {...props} /> : null}
            {tab === 'alerts' ? <AlertsTab {...props} /> : null}
            {tab === 'runs' ? <RunsTab {...props} /> : null}
            {tab === 'money' ? <MoneyTab {...props} /> : null}
            {tab === 'privacy' ? <PrivacyTab {...props} /> : null}
            {tab === 'sourcing' ? <SourcingTab {...props} /> : null}
            {tab === 'settings' ? <SettingsTab {...props} /> : null}
            {tab === 'channel_stock' ? <ChannelStockTab {...props} /> : null}
          </Suspense>
        </TabPanel>
        <DisconnectDialog connection={c} open={dialog === 'disconnect'} onClose={() => setDialog(null)} />
        <ReconnectDialog connection={c} open={dialog === 'reconnect' && !gone} onClose={() => setDialog(null)} />
      </ConnectPage>
    </Tabs>
  )
}

function BackLink() {
  return (
    <Link to="/apps" className="inline-flex items-center gap-1 text-sm text-fg-subtle outline-none hover:text-fg focus-visible:rounded-xs focus-visible:ring-2 focus-visible:ring-focus">
      <ArrowLeft className="size-3.5" aria-hidden="true" />
      Apps & channels
    </Link>
  )
}

/** The consent return when it is about this connection (a reconnect), else null. Exported for tests. */
export function reconnectReturnFor(ret: ConnectReturn, connectionId: string): ConnectReturn {
  if (!ret) return null
  if (ret.result === 'connected') return ret.reconnected && ret.connectionId === connectionId ? ret : null
  // a refusal names the connection; one without it (the owner denied on the consent page) came back to this page
  return !ret.connectionId || ret.connectionId === connectionId ? ret : null
}

/** "Reconnected" with the owl's burst, or why nothing changed (another account signed in, the owner said no…). */
function ReconnectReturn({
  ret,
  connection: c,
  canManage,
  onRetry,
  onDismiss,
}: {
  ret: NonNullable<ConnectReturn>
  connection: Connection
  canManage: boolean
  onRetry: () => void
  onDismiss: () => void
}) {
  const name = infoOf(c.platform).short
  if (ret.result === 'connected') {
    return (
      <section aria-live="polite" className="flex flex-wrap items-center gap-4 rounded-xl border border-ok/30 bg-ok/6 px-4 py-3">
        <SuccessBurst size={48} label={`${connectionName(c)} is reconnected.`} />
        <div className="min-w-0 flex-1 basis-60 text-sm">
          <p className="font-medium text-fg">{connectionName(c)} is reconnected</p>
          <p className="text-fg-muted">Owletly has fresh access to {accountLabel(c)}. Listings, settings, orders and customers are as they were; it is catching up on {name} now.</p>
        </div>
        <IconButton aria-label="Dismiss" size="sm" variant="ghost" onClick={onDismiss}>
          <X />
        </IconButton>
      </section>
    )
  }
  const mismatch = ret.code === 'account_mismatch'
  return (
    <div role="alert" className="flex flex-wrap items-center gap-3 rounded-xl border border-down/25 bg-down/6 px-4 py-3 text-sm">
      <div className="min-w-0 flex-1 basis-60">
        <p className="font-medium text-fg">{connectionName(c)} was not reconnected</p>
        <p className="text-fg-muted">
          {mismatch
            ? `You signed in to a different ${name} account. Nothing changed: this channel belongs to ${accountLabel(c)}. Reconnect with that account, or connect the other one as a new channel from Apps & channels.`
            : `${ret.code === 'access_denied' ? 'You chose not to allow access on the consent page.' : problemMessage(ret.code)} Nothing changed on this channel.`}
        </p>
        <p className="mt-0.5 text-xs text-fg-subtle">Code: {ret.code}</p>
      </div>
      {canManage && c.status !== 'disconnected' ? (
        <Button size="sm" variant="secondary" icon={<PlugZap />} onClick={onRetry}>
          Try again
        </Button>
      ) : null}
      <IconButton aria-label="Dismiss" size="sm" variant="ghost" onClick={onDismiss}>
        <X />
      </IconButton>
    </div>
  )
}
