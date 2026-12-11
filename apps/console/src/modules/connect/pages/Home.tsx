import { useEffect, useMemo, useRef, useState } from 'react'
import { Link, useLocation, useNavigate } from 'react-router'
import { BellRing, Eye, FlaskConical, Plus, Settings2, X } from 'lucide-react'
import { parseConsentConfirm, type ConnectReturn, type Connection, type PlatformView } from '@owletly/sdk/modules/connect'
import { metaNeedsAttention, type MetaConnectStatus, type MetaKind } from '@owletly/sdk/modules/connectMeta'
import { Badge, Button, EmptyState, IconButton, Skeleton, SuccessBurst, buttonClass } from '@owletly/ui'
import { useConnectAccess, READ_ONLY_NOTE, NO_PERMISSION } from '../lib/access'
import { HEALTH_RANK, channelHealth } from '../lib/health'
import { GROUPS, PLATFORM_INFO, PLATFORM_ORDER, connectionName, infoOf, metaGateLine } from '../lib/platforms'
import { useAlerts, useConnections, useDisconnected, useMetaStatus, usePlatforms } from '../lib/queries'
import { readReturn, stripReturn } from '../lib/returns'
import { ProblemNotice, problemMessage } from '../lib/problem'
import { ConnectPage, Notice } from '../components/bits'
import { ConnectionRow, GalleryCard, PlatformCard } from '../components/Cards'
import { AssistRequests, DecisionQueues } from '../components/Queues'
import { ConnectDialog } from '../components/ConnectDialog'
import { ConsentConfirmDialog, confirmedReturn } from '../components/ConsentConfirmDialog'
import { MetaOutcome, WhatsAppPinDialog, useMetaConnect, useMetaReturn, type MetaConnectApi } from '../components/MetaFlow'

/** Apps & channels: what is connected (with health) on top, everything that can be connected below. */
export function Component() {
  const location = useLocation()
  const navigate = useNavigate()
  const access = useConnectAccess()
  const platforms = usePlatforms()
  const connections = useConnections({ refetchInterval: 30_000 })
  const alerts = useAlerts('open')
  const meta = useMetaStatus()
  const disconnected = useDisconnected()
  const metaApi = useMetaConnect()
  const [connecting, setConnecting] = useState<PlatformView | null>(null)

  // the consent round trip's answer, read once; the URL is cleaned so a refresh does not replay it
  const [ret] = useState(() => readReturn(location.search))
  // an approval that came back to another browser: the signed-in starter confirms it here (consent binding)
  const [confirmRet, setConfirmRet] = useState(() => parseConsentConfirm(location.search))
  const cleaned = useRef(false)
  useEffect(() => {
    if (cleaned.current || (!ret.connect && ret.meta.result === 'none' && !confirmRet)) return
    cleaned.current = true
    navigate({ pathname: location.pathname, search: stripReturn(location.search) }, { replace: true })
  }, [ret, confirmRet, navigate, location.pathname, location.search])
  useMetaReturn(ret.meta, metaApi)
  const [showReturn, setShowReturn] = useState(true)
  // once the starter confirms, the return reads as "connected"
  const [connectRet, setConnectRet] = useState<ConnectReturn>(ret.connect)

  const list = useMemo(
    () => [...(connections.data?.data ?? [])].sort((a, b) => HEALTH_RANK[channelHealth(a).key] - HEALTH_RANK[channelHealth(b).key] || a.platform.localeCompare(b.platform)),
    [connections.data],
  )
  const byPlatform = useMemo(() => new Map((platforms.data?.data ?? []).map((p) => [p.platform, p])), [platforms.data])
  const openAlerts = alerts.data?.data ?? []
  const metaAssets = (meta.data?.assets ?? []).filter((a) => a.status !== 'disconnected')
  const simulator = platforms.data?.mode === 'simulator'

  return (
    <ConnectPage
      title="Apps & channels"
      description="Every place you sell, run from one place. Owletly keeps stock right on every channel; orders and money come back here."
      meta={
        simulator ? (
          <Badge tone="degraded" icon={<FlaskConical />}>
            Test mode
          </Badge>
        ) : undefined
      }
    >
      {!access.loading && !access.canManage ? (
        <Notice icon={<Eye />} title="View only">
          {READ_ONLY_NOTE}
        </Notice>
      ) : null}

      {confirmRet ? (
        <ConsentConfirmDialog
          ret={confirmRet}
          onConfirmed={(r) => {
            setConfirmRet(null)
            setConnectRet(confirmedReturn(r))
            setShowReturn(true)
          }}
          onClose={() => setConfirmRet(null)}
        />
      ) : null}
      {showReturn && connectRet ? (
        <ConnectReturnBanner ret={connectRet} connections={connections.data?.data} onDismiss={() => setShowReturn(false)} onRetry={(p) => setConnecting(byPlatform.get(p as PlatformView['platform']) ?? null)} />
      ) : null}
      <MetaOutcome api={metaApi} denied={ret.meta.result === 'denied' ? ret.meta.kind : null} />

      {simulator ? (
        <Notice icon={<FlaskConical />} title="Everything here runs in test mode">
          Each platform is played by Owletly’s simulator: you approve on a TEST page, and orders, payouts and stock move between Owletly and
          a pretend account. No real store, marketplace or Meta page is touched. A platform goes live once its own approval (shown on its
          card) is done.
        </Notice>
      ) : null}

      {openAlerts.length > 0 ? <AlertsStrip alerts={openAlerts} connections={connections.data?.data ?? []} /> : null}

      <section aria-labelledby="connected-h" className="flex flex-col gap-3">
        <h2 id="connected-h" className="text-lg font-semibold text-fg">
          Connected
        </h2>
        {connections.isPending ? (
          <ul className="flex flex-col gap-2" aria-busy="true" aria-label="Loading connected channels">
            {[0, 1, 2].map((i) => (
              <li key={i}>
                <Skeleton className="h-16 rounded-xl" />
              </li>
            ))}
          </ul>
        ) : connections.isError ? (
          <ProblemNotice error={connections.error} title="Connected channels could not be loaded" onRetry={() => void connections.refetch()} />
        ) : list.length === 0 && metaAssets.length === 0 ? (
          <div className="rounded-xl border border-dashed border-line-strong bg-surface/60">
            <EmptyState
              title="No channels connected yet"
              description="Connect the first place you sell below. Orders come into Owletly and your stock stays right everywhere."
              size="sm"
            />
          </div>
        ) : (
          <ul className="flex flex-col gap-2">
            {list.map((c) => (
              <ConnectionRow key={c.id} connection={c} />
            ))}
            {metaAssets.length ? <MetaRow status={meta.data!} /> : null}
          </ul>
        )}
        {disconnected.rows.length ? (
          <details className="group">
            <summary className="cursor-pointer text-sm text-fg-muted outline-none hover:text-fg focus-visible:rounded-xs focus-visible:ring-2 focus-visible:ring-focus">
              {disconnected.rows.length} disconnected {disconnected.rows.length === 1 ? 'channel' : 'channels'}: their orders, payouts and privacy requests stay here
            </summary>
            <ul className="mt-2 flex flex-col gap-2">
              {disconnected.rows.map((c) => (
                <ConnectionRow key={c.id} connection={c} />
              ))}
            </ul>
          </details>
        ) : null}
      </section>

      <DecisionQueues />
      <AssistRequests canManage={access.canManage} />

      <section aria-labelledby="add-h" className="flex flex-col gap-5">
        <div>
          <h2 id="add-h" className="text-lg font-semibold text-fg">
            Add a channel
          </h2>
          <p className="text-sm text-fg-muted">Official platform connections only: Owletly never asks for your passwords and never scrapes a seller centre.</p>
        </div>
        {platforms.isError ? <ProblemNotice error={platforms.error} title="Platforms could not be loaded" onRetry={() => void platforms.refetch()} /> : null}
        {GROUPS.map((g) => {
          const items = g.id === 'chat' ? [] : PLATFORM_ORDER.filter((p) => PLATFORM_INFO[p].group === g.id)
          if (g.id !== 'chat' && !platforms.isPending && !items.some((p) => byPlatform.has(p))) return null
          return (
            <div key={g.id} className="flex flex-col gap-3">
              <div>
                <h3 className="text-sm font-semibold text-fg">{g.title}</h3>
                <p className="text-xs text-fg-subtle">{g.blurb}</p>
              </div>
              <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-3">
                {g.id === 'chat' ? (
                  <MetaCards status={meta.data} error={meta.error} canManage={access.canManage} api={metaApi} />
                ) : platforms.isPending ? (
                  items.map((p) => <Skeleton key={p} className="h-56 rounded-xl" />)
                ) : (
                  items
                    .map((p) => byPlatform.get(p))
                    .filter((p): p is PlatformView => Boolean(p))
                    .map((p) => <PlatformCard key={p.platform} platform={p} canManage={access.canManage} onConnect={setConnecting} />)
                )}
              </div>
            </div>
          )
        })}
      </section>

      <ConnectDialog platform={connecting} onClose={() => setConnecting(null)} onConnected={(id) => navigate(`/apps/connections/${id}`)} />
      <WhatsAppPinDialog api={metaApi} />
    </ConnectPage>
  )
}

/** The commerce consent's answer: SuccessBurst and the way in, or what went wrong in words. */
function ConnectReturnBanner({
  ret,
  connections,
  onDismiss,
  onRetry,
}: {
  ret: NonNullable<ConnectReturn>
  connections: Connection[] | undefined
  onDismiss: () => void
  onRetry: (platform: string) => void
}) {
  const info = infoOf(ret.platform)
  if (ret.result === 'connected') {
    const c = connections?.find((x) => x.id === ret.connectionId)
    const label = c ? connectionName(c) : info.short
    return (
      <section aria-live="polite" className="flex flex-wrap items-center gap-4 rounded-xl border border-ok/30 bg-ok/6 px-4 py-3">
        <SuccessBurst size={48} label={`${info.short} is ${ret.reconnected ? 'reconnected' : 'connected'}.`} />
        <div className="min-w-0 flex-1 basis-60 text-sm">
          <p className="font-medium text-fg">
            {label} is {ret.reconnected ? 'reconnected' : 'connected'}
          </p>
          <p className="text-fg-muted">
            {ret.reconnected
              ? 'Owletly has fresh access. Listings, settings, orders and customers are as they were; it is catching up now.'
              : 'Owletly is reading its listings and orders now. Check the listings it matched, then publish the rest.'}
          </p>
        </div>
        <Link
          to={ret.reconnected ? `/apps/connections/${ret.connectionId}` : `/apps/connections/${ret.connectionId}?tab=listings`}
          className={buttonClass({ variant: 'primary', size: 'sm' })}
        >
          {ret.reconnected ? 'Open the channel' : 'Review listings'}
        </Link>
        <IconButton aria-label="Dismiss" size="sm" variant="ghost" onClick={onDismiss}>
          <X />
        </IconButton>
      </section>
    )
  }
  // a refused reconnect names the connection it was for: nothing changed there, and "Try again" belongs on its page
  const c = ret.connectionId ? connections?.find((x) => x.id === ret.connectionId) : undefined
  return (
    <div role="alert" className="flex flex-wrap items-center gap-3 rounded-xl border border-down/25 bg-down/6 px-4 py-3 text-sm">
      <div className="min-w-0 flex-1 basis-60">
        <p className="font-medium text-fg">
          {ret.connectionId ? `${c ? connectionName(c) : info.short} was not reconnected` : `${info.short} was not connected`}
        </p>
        <p className="text-fg-muted">{problemMessage(ret.code)}</p>
        <p className="mt-0.5 text-xs text-fg-subtle">Code: {ret.code}</p>
      </div>
      {ret.connectionId ? (
        <Link to={`/apps/connections/${ret.connectionId}`} className={buttonClass({ variant: 'secondary', size: 'sm' })}>
          Open the channel
        </Link>
      ) : (
        <Button size="sm" variant="secondary" onClick={() => onRetry(ret.platform)}>
          Try again
        </Button>
      )}
      <IconButton aria-label="Dismiss" size="sm" variant="ghost" onClick={onDismiss}>
        <X />
      </IconButton>
    </div>
  )
}

/** Open oversell and push-failure alerts, each linked to its channel's Alerts tab. */
function AlertsStrip({ alerts, connections }: { alerts: { id: string; connection_id?: string; detail: string; source: string }[]; connections: Connection[] }) {
  const names = new Map(connections.map((c) => [c.id, connectionName(c)]))
  const first = alerts.slice(0, 3)
  return (
    <section aria-labelledby="alerts-h" className="rounded-xl border border-down/25 bg-down/6 px-4 py-3">
      <h2 id="alerts-h" className="flex items-center gap-2 text-sm font-semibold text-fg">
        <BellRing className="size-4 text-down" aria-hidden="true" />
        {alerts.length} open {alerts.length === 1 ? 'alert' : 'alerts'}
      </h2>
      <ul className="mt-1.5 flex flex-col gap-1 text-sm">
        {first.map((a) => (
          <li key={a.id} className="flex flex-wrap gap-x-2">
            <span className="text-fg-muted">{a.source === 'import' ? 'Oversold' : 'Stock push failing'}:</span>
            <span className="min-w-0 flex-1 truncate text-fg">{a.detail}</span>
            {a.connection_id ? (
              <Link to={`/apps/connections/${a.connection_id}?tab=alerts`} className="text-accent-strong underline-offset-2 hover:underline">
                {names.get(a.connection_id) ?? 'Open'}
              </Link>
            ) : null}
          </li>
        ))}
      </ul>
      {alerts.length > first.length ? <p className="mt-1 text-xs text-fg-subtle">And {alerts.length - first.length} more, on each channel’s Alerts tab.</p> : null}
    </section>
  )
}

/** Facebook & Instagram and WhatsApp as one row among the connected channels. */
function MetaRow({ status }: { status: MetaConnectStatus }) {
  const assets = status.assets.filter((a) => a.status !== 'disconnected')
  const attention = assets.filter((a) => metaNeedsAttention(a)).length
  const pages = assets.filter((a) => a.channel === 'messenger').length
  const ig = assets.filter((a) => a.channel === 'instagram').length
  const wa = assets.filter((a) => a.channel === 'whatsapp').length
  const parts = [pages && `${pages} ${pages === 1 ? 'page' : 'pages'}`, ig && `${ig} Instagram`, wa && `${wa} WhatsApp ${wa === 1 ? 'number' : 'numbers'}`].filter(Boolean)
  return (
    <li>
      <Link
        to="/apps/meta"
        className="group flex flex-wrap items-center gap-x-4 gap-y-2 rounded-xl border border-line bg-surface p-3 outline-none transition-colors duration-150 hover:border-line-strong focus-visible:ring-2 focus-visible:ring-focus sm:flex-nowrap"
      >
        <span className="flex -space-x-2">
          {(['facebook', 'whatsapp'] as const).map((k) => (
            <span key={k} aria-hidden="true" className="inline-flex size-9 items-center justify-center rounded-lg text-sm font-semibold ring-2 ring-surface" style={{ background: PLATFORM_INFO[k].bg, color: PLATFORM_INFO[k].fg }}>
              {PLATFORM_INFO[k].monogram}
            </span>
          ))}
        </span>
        <div className="min-w-0 flex-1 basis-40">
          <p className="truncate font-medium text-fg">Facebook, Instagram and WhatsApp</p>
          <p className="truncate text-xs text-fg-subtle">{parts.join(' · ')} in your owlKEEPER inbox</p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {status.mode === 'simulator' ? <Badge tone="degraded" icon={<FlaskConical />}>TEST</Badge> : null}
          {attention ? <Badge tone="down">{attention} need attention</Badge> : <Badge tone="ok">Healthy</Badge>}
        </div>
      </Link>
    </li>
  )
}

/** "Connect Facebook & Instagram" and "Connect WhatsApp". */
function MetaCards({ status, error, canManage, api }: { status: MetaConnectStatus | undefined; error: unknown; canManage: boolean; api: MetaConnectApi }) {
  if (error && !status) return <ProblemNotice error={error} title="Facebook, Instagram and WhatsApp could not be loaded" className="sm:col-span-2" />
  const live = (status?.assets ?? []).filter((a) => a.status !== 'disconnected')
  const pages = live.filter((a) => a.channel === 'messenger').length
  const ig = live.filter((a) => a.channel === 'instagram').length
  const wa = live.filter((a) => a.channel === 'whatsapp').length
  const available = Boolean(status?.enabled && (status.mode === 'simulator' || status.app_ready))
  const gate = metaGateLine(status)
  const card = (kind: MetaKind, connected: number, label: string, syncs: string[]) => {
    const info = PLATFORM_INFO[kind]
    const busy = api.starting === kind
    return (
      <GalleryCard
        key={kind}
        channel={kind}
        name={info.short}
        mode={status?.mode ?? 'simulator'}
        pitch={info.pitch}
        syncs={syncs}
        gate={gate}
        gateTone={available ? 'muted' : 'warn'}
        connected={connected}
        connectedLabel={label}
        action={
          <Button
            size="sm"
            variant={connected ? 'secondary' : 'primary'}
            icon={<Plus />}
            loading={busy}
            disabled={!canManage || !available || Boolean(api.starting && !busy)}
            title={!canManage ? NO_PERMISSION : !available ? gate : undefined}
            onClick={() => api.start(kind)}
          >
            {kind === 'facebook' ? (connected ? 'Add or reconnect pages' : 'Connect Facebook & Instagram') : connected ? 'Add a number' : 'Connect WhatsApp'}
          </Button>
        }
        secondary={
          connected ? (
            <Link to="/apps/meta" className={buttonClass({ variant: 'ghost', size: 'sm' })}>
              <Settings2 className="size-4" aria-hidden="true" />
              Manage
            </Link>
          ) : null
        }
      />
    )
  }
  return (
    <>
      {card('facebook', pages + ig, `${pages} ${pages === 1 ? 'page' : 'pages'}, ${ig} Instagram`, ['Messenger chats', 'Instagram DMs', 'Comment replies', 'AI agent answers'])}
      {card('whatsapp', wa, `${wa} ${wa === 1 ? 'number' : 'numbers'}`, ['WhatsApp chats', 'Broadcasts', 'AI agent answers'])}
    </>
  )
}
