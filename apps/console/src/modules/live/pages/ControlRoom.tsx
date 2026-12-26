import { useEffect, useMemo, useState, type ReactNode } from 'react'
import { Link, useNavigate, useParams } from 'react-router'
import { CircleStop, Ellipsis, ListRestart, Play, Settings2, Trash2, Wifi, WifiOff } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { live, liveKeys, type LiveClaim, type LiveComment, type LiveSession } from '@owletly/sdk/modules/live'
import { useOwletlyClient, useOwletlyMutation } from '@owletly/sdk/react'
import { Button, Checkbox, ConfirmDialog, DateTime, IconButton, Menu, Skeleton, Spinner, Tooltip, buttonClass, cn, useToast } from '@owletly/ui'
import { LIVE_BUTTON, LivePage, SessionsCrumb } from '../components/LivePage'
import { Counters, perMinute } from '../components/Counters'
import { FeedList } from '../components/Feed'
import { HoldsList } from '../components/Holds'
import { ManualClaimDialog } from '../components/ManualClaim'
import { ProductsBoard } from '../components/ProductsBoard'
import { Simulator } from '../components/Simulator'
import { SessionStatusBadge } from '../components/bits'
import { PLATFORM_LABEL } from '../lib/labels'
import { NO_PERMISSION, PERM, usePermissions } from '../lib/permissions'
import { ProblemNotice, problemMessage } from '../lib/problem'
import { useFeaturedStock, useInvalidateLive, useSession } from '../lib/queries'
import { useLiveRoom, type StreamStatus } from '../lib/stream'
import { clock } from '../lib/format'
import { useNow } from '../../../lib/hooks'

type Panel = 'feed' | 'holds' | 'products'

/** Panel height on large screens: the room fits one screen and each panel scrolls on its own. */
const ROOM_H = 'min(calc(100dvh - var(--topbar-h) - 250px), 900px)'

function StreamIndicator({ status, failure, lastEventAt, onRetry }: { status: StreamStatus; failure: number | null; lastEventAt: number | null; onRetry: () => void }) {
  const now = useNow(5000, status === 'open')
  if (status === 'ended') return null
  if (status === 'failed') {
    return (
      <span className="inline-flex items-center gap-1.5 text-xs text-down">
        <WifiOff className="size-3.5" aria-hidden="true" />
        Live updates stopped{failure ? ` (HTTP ${failure})` : ''}
        <button type="button" onClick={onRetry} className="font-medium underline underline-offset-2 hover:text-fg">
          Reconnect
        </button>
      </span>
    )
  }
  if (status === 'reconnecting' || status === 'connecting') {
    return (
      <span className="inline-flex items-center gap-1.5 text-xs text-fg-muted" role="status">
        <Spinner className="size-3" />
        {status === 'connecting' ? 'Connecting to live updates' : 'Connection dropped, reconnecting'}
      </span>
    )
  }
  const ago = lastEventAt ? Math.max(0, Math.round((now - lastEventAt) / 1000)) : null
  return (
    <span className="inline-flex items-center gap-1.5 text-xs text-fg-muted" title="Comments, holds and numbers arrive as they happen">
      <Wifi className="size-3.5 text-ok" aria-hidden="true" />
      Live updates on{ago !== null && ago >= 10 ? `, last change ${ago < 60 ? `${ago} s` : `${Math.round(ago / 60)} min`} ago` : ''}
    </span>
  )
}

function OnAirClock({ startedAt }: { startedAt: string | null }) {
  const now = useNow(1000)
  if (!startedAt) return null
  return (
    <span className="text-sm text-fg-muted">
      On air <span className="font-medium tabular-nums text-fg">{clock((now - Date.parse(startedAt)) / 1000)}</span>
    </span>
  )
}

function PanelHead({ title, count, hint, children }: { title: string; count?: number; hint?: ReactNode; children?: ReactNode }) {
  return (
    <div className="flex min-h-11 items-center gap-2 border-b border-line px-4 py-2">
      <h2 className="font-display text-sm font-medium text-fg">{title}</h2>
      {count !== undefined ? <span className="text-xs tabular-nums text-fg-subtle">{count.toLocaleString('en-IN')}</span> : null}
      {hint ? <span className="ml-auto truncate text-xs text-fg-subtle">{hint}</span> : null}
      {children}
    </div>
  )
}

function useSessionActions(session: LiveSession | null, onSession: (s: LiveSession) => void) {
  const qc = useQueryClient()
  const invalidate = useInvalidateLive()
  const { toast } = useToast()
  const after = (s: LiveSession) => {
    qc.setQueryData(liveKeys.session(s.id), s)
    onSession(s)
    invalidate(s.id)
  }
  const start = useOwletlyMutation((c) => live.startSession(c, session!.id), {
    onSuccess: (s) => {
      after(s)
      toast({ title: 'You are live', description: 'Comments are read and stock is held as they arrive.', tone: 'ok' })
    },
    onError: (e) => toast({ title: 'Could not go live', description: problemMessage(e), tone: 'down' }),
  })
  const end = useOwletlyMutation((c, release: boolean) => live.endSession(c, session!.id, { release_locked: release }), {
    onSuccess: (r) => {
      after(r.session)
      toast({
        title: 'Session ended',
        description: r.released_claim_ids.length ? `${r.released_claim_ids.length} holds were released.` : 'Holds still waiting keep their timers.',
        tone: 'ok',
      })
    },
  })
  const setCode = useOwletlyMutation((c, code: string) => live.updateSession(c, session!.id, { current_code: code }), {
    onSuccess: after,
    onError: (e) => toast({ title: 'Could not switch the product', description: problemMessage(e), tone: 'down' }),
  })
  const replay = useOwletlyMutation((c) => live.replayComments(c, session!.id, {}), {
    onSuccess: (r) =>
      toast({
        title: r.processed ? `${r.processed} comments read again` : 'Nothing to read again',
        description: r.processed ? `${r.claimed} now hold stock.${r.truncated ? ' More remain: run it again.' : ''}` : 'Every comment already has an outcome.',
        tone: 'ok',
      }),
    onError: (e) => toast({ title: 'Could not read comments again', description: problemMessage(e), tone: 'down' }),
  })
  const remove = useOwletlyMutation((c) => live.deleteSession(c, session!.id))
  return { start, end, setCode, replay, remove }
}

export function Component() {
  const { sessionId } = useParams()
  const navigate = useNavigate()
  const client = useOwletlyClient()
  const qc = useQueryClient()
  const { toast } = useToast()
  const perms = usePermissions()
  const canManage = perms.can(PERM.manage)
  const canStock = perms.can(PERM.stockRead)
  const rest = useSession(sessionId)
  const [streamKey, setStreamKey] = useState(0)
  const { state, dispatch } = useLiveRoom(sessionId, Boolean(sessionId) && !(rest.error?.status === 404), streamKey)
  const session: LiveSession | null = state.session ?? rest.data ?? null
  const status = session?.status
  const isLive = status === 'live'
  const ended = status === 'ended'
  const actions = useSessionActions(session, (s) => dispatch({ type: 'session', session: s }))
  const [panel, setPanel] = useState<Panel>('feed')
  const [confirmEnd, setConfirmEnd] = useState(false)
  const [releaseOnEnd, setReleaseOnEnd] = useState(false)
  const [confirmDelete, setConfirmDelete] = useState(false)
  const [releasing, setReleasing] = useState<LiveClaim | null>(null)
  const [claiming, setClaiming] = useState<LiveComment | null>(null)
  const [older, setOlder] = useState<{ cursor: string | null; done: boolean; loading: boolean }>({ cursor: null, done: false, loading: false })

  // The REST copy answers first; the stream takes over once its snapshot lands.
  useEffect(() => {
    if (state.session) qc.setQueryData(liveKeys.session(state.session.id), state.session)
  }, [qc, state.session])

  // The stream closes as soon as it sees the session end, which can be a moment before the holds released by the
  // end are committed: read the final state once more so the record on screen is complete.
  useEffect(() => {
    if (state.status !== 'ended' || !sessionId) return
    const t = setTimeout(() => {
      live
        .feed(client, sessionId)
        .then((f) => dispatch({ type: 'event', event: { type: 'snapshot', id: f.cursor, data: f }, at: Date.now() }))
        .catch(() => {})
    }, 1500)
    return () => clearTimeout(t)
  }, [state.status, sessionId, client, dispatch])

  const featured = useMemo(() => session?.featured ?? [], [session?.featured])
  const stock = useFeaturedStock(featured, canStock && !ended, isLive ? 15_000 : false)

  // Stock left changes whenever a hold is made or let go: refresh the board then, not only on the timer.
  const claimsSignature = state.claims.map((c) => `${c.id}:${c.status}`).join('|')
  useEffect(() => {
    if (!claimsSignature) return
    void qc.invalidateQueries({ queryKey: ['live', 'stock'] })
  }, [qc, claimsSignature])

  const now = useNow(5_000, isLive)
  const rate = useMemo(() => perMinute(state.comments, now), [state.comments, now])
  const locked = state.claims.filter((c) => c.status === 'locked').length

  async function loadOlder() {
    if (!sessionId || older.loading) return
    setOlder((o) => ({ ...o, loading: true }))
    try {
      const page = await live.listComments(client, sessionId, { limit: 100, cursor: older.cursor, order: 'desc' })
      dispatch({ type: 'merge', comments: page.data, older: true })
      setOlder({ cursor: page.next_cursor ?? null, done: !page.next_cursor, loading: false })
    } catch (e) {
      setOlder((o) => ({ ...o, loading: false }))
      toast({ title: 'Could not load earlier comments', description: problemMessage(e), tone: 'down' })
    }
  }

  if (!sessionId) return null
  if (!session) {
    return (
      <LivePage title="Control room" crumbs={<SessionsCrumb>Session</SessionsCrumb>} nav={false}>
        {rest.isError ? (
          <ProblemNotice error={rest.error} onRetry={() => void rest.refetch()} />
        ) : (
          <div className="flex flex-col gap-4" aria-busy="true">
            <Skeleton className="h-24 w-full" />
            <div className="grid gap-4 lg:grid-cols-2">
              <Skeleton className="h-96 w-full" />
              <Skeleton className="h-96 w-full" />
            </div>
          </div>
        )}
      </LivePage>
    )
  }

  const hasOlder = !older.done && (state.stats?.comments ?? session.counts?.comments ?? 0) > state.comments.length
  const noVideo = !session.external_video_id

  const headerActions = (
    <>
      <Link to={`/live/sessions/${session.id}/setup`} className={buttonClass({ variant: 'secondary' })}>
        <Settings2 aria-hidden="true" />
        {ended || !canManage ? 'Setup' : 'Edit setup'}
      </Link>
      {status === 'scheduled' ? (
        <Tooltip content={NO_PERMISSION} disabled={canManage || perms.loading}>
          <span>
            <Button
              variant="primary"
              className={LIVE_BUTTON}
              icon={<Play />}
              disabled={!canManage || featured.length === 0}
              loading={actions.start.isPending}
              onClick={() => actions.start.mutate()}
            >
              Go live
            </Button>
          </span>
        </Tooltip>
      ) : null}
      {isLive ? (
        <Tooltip content={NO_PERMISSION} disabled={canManage || perms.loading}>
          <span>
            <Button variant="secondary" icon={<CircleStop />} disabled={!canManage} onClick={() => setConfirmEnd(true)}>
              End session
            </Button>
          </span>
        </Tooltip>
      ) : null}
      {canManage && !ended ? (
        <Menu
          align="end"
          trigger={(p) => (
            <IconButton aria-label="More session actions" variant="secondary" {...p}>
              <Ellipsis />
            </IconButton>
          )}
          items={[
            {
              id: 'replay',
              label: 'Read comments again',
              description: 'After fixing codes or products: comments without a hold are parsed again.',
              icon: <ListRestart />,
              disabled: !isLive && status !== 'scheduled',
              onSelect: () => actions.replay.mutate(),
            },
            ...(status === 'scheduled'
              ? [
                  { type: 'separator' as const, id: 'sep' },
                  {
                    id: 'delete',
                    label: 'Delete session',
                    description: 'Only while nobody has commented.',
                    icon: <Trash2 />,
                    danger: true,
                    onSelect: () => setConfirmDelete(true),
                  },
                ]
              : []),
          ]}
        />
      ) : null}
    </>
  )

  const meta = (
    <>
      <SessionStatusBadge status={session.status} />
      <span className="text-sm text-fg-muted">{PLATFORM_LABEL[session.platform]}</span>
      {isLive ? <OnAirClock startedAt={session.started_at} /> : null}
      {status === 'scheduled' && session.scheduled_at ? (
        <span className="text-sm text-fg-muted">
          Planned for <DateTime value={session.scheduled_at} />
        </span>
      ) : null}
      {ended ? (
        <span className="text-sm text-fg-muted">
          Ended <DateTime value={session.ended_at} />
        </span>
      ) : null}
      <span className="text-sm text-fg-muted">
        Holds last <span className="tabular-nums text-fg">{session.effective_lock_ttl_minutes || session.lock_ttl_minutes || 15}</span> min
      </span>
      <StreamIndicator status={state.status} failure={state.failure} lastEventAt={state.lastEventAt} onRetry={() => setStreamKey((k) => k + 1)} />
    </>
  )

  const panelClass = (p: Panel) => cn('min-h-0 flex-col overflow-hidden', panel === p ? 'flex' : 'hidden lg:flex')

  return (
    <LivePage title={session.title} crumbs={<SessionsCrumb>{session.title}</SessionsCrumb>} meta={meta} actions={headerActions} nav={false}>
      {status === 'scheduled' ? (
        <p className="rounded-lg border border-line bg-surface-2 px-4 py-3 text-sm text-fg-muted">
          Not live yet. Rehearse below: previews show what each comment would do, and nothing is held until you press{' '}
          <span className="font-medium text-fg">Go live</span>.
          {featured.length === 0 ? ' Feature at least one product first.' : ''}
          {noVideo ? ' No live video id is set, so only simulated comments arrive.' : ''}
        </p>
      ) : null}
      {isLive && noVideo ? (
        <p className="rounded-lg border border-line bg-surface-2 px-4 py-3 text-sm text-fg-muted">
          No live video id is set, so real Facebook comments cannot reach this session. Simulated comments work as usual.{' '}
          {canManage ? (
            <Link to={`/live/sessions/${session.id}/setup`} className="font-medium text-fg underline underline-offset-2">
              Add the video id
            </Link>
          ) : null}
        </p>
      ) : null}
      {ended ? (
        <p className="rounded-lg border border-line bg-surface-2 px-4 py-3 text-sm text-fg-muted">
          This session has ended. The numbers below are its record
          {locked > 0 ? `; ${locked} ${locked === 1 ? 'hold is' : 'holds are'} still waiting, and orders placed from them still count.` : '.'}
        </p>
      ) : null}

      <Counters stats={state.stats} rate={rate} live={isLive} />

      <div role="tablist" aria-label="Control room panels" className="flex gap-1 rounded-lg border border-line bg-surface p-1 lg:hidden">
        {(
          [
            ['feed', 'Comments', state.stats?.comments ?? state.comments.length],
            ['holds', 'Holds', locked],
            ['products', 'Products', featured.length],
          ] as const
        ).map(([value, label, count]) => (
          <button
            key={value}
            type="button"
            role="tab"
            aria-selected={panel === value}
            onClick={() => setPanel(value)}
            className={cn(
              'flex h-10 flex-1 items-center justify-center gap-1.5 rounded-md text-sm outline-none focus-visible:ring-2 focus-visible:ring-[var(--live-ink)]',
              panel === value ? 'bg-inverse font-medium text-on-inverse' : 'text-fg-muted',
            )}
          >
            {label}
            <span className="tabular-nums opacity-70">{count}</span>
          </button>
        ))}
      </div>

      <div
        className="grid gap-4 lg:grid-cols-[minmax(0,1.3fr)_minmax(0,1fr)] xl:grid-cols-[minmax(0,1.45fr)_minmax(0,1fr)_minmax(0,0.95fr)]"
        style={{ ['--room-h' as string]: ROOM_H }}
      >
        <section
          aria-label="Comments"
          className={cn(panelClass('feed'), 'max-h-[78dvh] rounded-lg border border-line bg-surface lg:row-span-2 lg:h-[var(--room-h)] lg:max-h-none xl:row-span-1')}
        >
          <PanelHead title="Comments" count={state.stats?.comments ?? state.comments.length} hint={isLive ? 'Newest first' : undefined} />
          <Simulator session={session} canManage={canManage} />
          <FeedList
            comments={state.comments}
            fresh={state.fresh}
            canClaim={canManage && isLive}
            onClaim={setClaiming}
            loading={state.snapshotAt === null && state.status !== 'failed'}
            hasOlder={hasOlder}
            loadingOlder={older.loading}
            onLoadOlder={() => void loadOlder()}
            emptyHint={
              isLive
                ? 'Comments on the live video appear here as viewers write them. Try the simulator above.'
                : status === 'scheduled'
                  ? 'Comments arrive once the session is live.'
                  : 'Nobody commented during this session.'
            }
          />
        </section>

        <section
          aria-label="Holds"
          className={cn(panelClass('holds'), 'max-h-[78dvh] rounded-lg border border-line bg-surface lg:h-[calc((var(--room-h)-1rem)/2)] lg:max-h-none xl:h-[var(--room-h)]')}
        >
          <PanelHead title="Holds" count={locked} hint={locked ? 'Soonest to expire first' : undefined} />
          <HoldsList claims={state.claims} fresh={state.fresh} canManage={canManage && !ended} onRelease={setReleasing} running={isLive || locked > 0} />
        </section>

        <section
          aria-label="Featured products"
          className={cn(panelClass('products'), 'max-h-[78dvh] rounded-lg border border-line bg-surface lg:h-[calc((var(--room-h)-1rem)/2)] lg:max-h-none xl:h-[var(--room-h)]')}
        >
          <PanelHead title="Products" count={featured.length} hint={canStock && isLive ? 'Stock refreshes on every hold' : ended ? 'What sold in this session' : undefined} />
          <div className="owletly-scroll min-h-0 flex-1 overflow-y-auto">
            <ProductsBoard
              featured={featured}
              currentCode={session.current_code}
              claims={state.claims}
              stats={state.stats}
              stock={stock}
              canStock={canStock}
              canManage={canManage}
              live={isLive}
              ended={ended}
              switching={actions.setCode.isPending ? (actions.setCode.variables ?? null) : null}
              onShow={(code) => actions.setCode.mutate(code)}
            />
          </div>
        </section>
      </div>

      {state.status === 'failed' ? (
        <ProblemNotice
          error={new Error(
            state.failure === 403
              ? 'Your role cannot follow this session live.'
              : state.failure === 404
                ? 'This session does not exist in this workspace.'
                : `The live updates were refused (HTTP ${state.failure ?? '?'}). The numbers above may be out of date.`,
          )}
          onRetry={() => setStreamKey((k) => k + 1)}
          compact
        />
      ) : null}

      <ManualClaimDialog
        comment={claiming}
        featured={featured}
        currentCode={session.current_code}
        onClose={() => setClaiming(null)}
        onDone={(r) => {
          dispatch({ type: 'merge', comments: [r.comment], claims: r.claim ? [r.claim] : [] })
          setClaiming(null)
          toast({ title: r.claim ? `Held ${r.claim.code} for ${r.claim.author_name || 'the viewer'}` : 'Comment updated', tone: 'ok' })
        }}
      />

      <ConfirmDialog
        open={Boolean(releasing)}
        onClose={() => setReleasing(null)}
        title={releasing ? `Release ${releasing.code} held for ${releasing.author_name || 'this viewer'}?` : 'Release hold?'}
        description="The checkout link stops working and the stock goes back on sale straight away."
        confirmLabel="Release hold"
        tone="danger"
        onConfirm={async () => {
          if (!releasing) return
          try {
            const c = await live.releaseClaim(client, releasing.id, { reason: 'released_by_staff' })
            dispatch({ type: 'merge', claims: [c] })
            toast({ title: `${c.code} released`, description: 'The stock is back on sale.', tone: 'ok' })
          } catch (e) {
            throw new Error(problemMessage(e), { cause: e })
          }
        }}
      />

      <ConfirmDialog
        open={confirmEnd}
        onClose={() => setConfirmEnd(false)}
        title="End this live session?"
        description="New comments stop being read. The numbers are frozen as the session's record."
        confirmLabel="End session"
        tone="danger"
        onConfirm={async () => {
          try {
            await actions.end.mutateAsync(releaseOnEnd)
          } catch (e) {
            throw new Error(problemMessage(e), { cause: e })
          }
        }}
      >
        {locked > 0 ? (
          <Checkbox
            checked={releaseOnEnd}
            onChange={(e) => setReleaseOnEnd(e.target.checked)}
            label={`Also release the ${locked} ${locked === 1 ? 'hold' : 'holds'} still waiting`}
            description="Left unticked, viewers can still order until their timers run out."
          />
        ) : null}
      </ConfirmDialog>

      <ConfirmDialog
        open={confirmDelete}
        onClose={() => setConfirmDelete(false)}
        title="Delete this session?"
        description="The session and its product list are removed. This cannot be undone."
        confirmLabel="Delete session"
        tone="danger"
        onConfirm={async () => {
          try {
            await actions.remove.mutateAsync()
            void qc.invalidateQueries({ queryKey: ['live', 'sessions'] })
            toast({ title: 'Session deleted', tone: 'ok' })
            navigate('/live')
          } catch (e) {
            throw new Error(problemMessage(e), { cause: e })
          }
        }}
      />
    </LivePage>
  )
}
