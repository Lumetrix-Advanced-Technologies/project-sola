import { useEffect, useState, type ReactNode } from 'react'
import { NavLink, Outlet, useParams } from 'react-router'
import { ArrowLeft, CloudOff, Download, Printer, RefreshCw, TriangleAlert } from 'lucide-react'
import { useSession } from '@owletly/sdk/react'
import { Badge, ConfirmDialog, IconButton, cn, formatDateTime } from '@owletly/ui'
import { PrinterDialog } from '../components/PrinterDialog'
import { LanguageSwitch } from '../components/LanguageSwitch'
import { usePosCopy } from '../lib/i18n'
import { restorePrinter, usePrinter } from '../lib/printer'
import { applyUpdate, useUpdateReady } from '../lib/sw'
import { TillProvider, useTill, type Till } from '../till'

/** A register's screens, with the till's state (TillProvider) and its bar: the register, the session, the sync. */
export function Component() {
  const { registerId = '' } = useParams()
  return (
    <TillProvider key={registerId} registerId={registerId}>
      <TillFrame />
    </TillProvider>
  )
}

const HOUR = 60 * 60 * 1000

/** The age in whole hours of the oldest sale still waiting, once it is past half of max_offline_hours (else 0). */
export function staleHours(t: Pick<Till, 'queue' | 'meta'>, now = Date.now()): number {
  const max = t.meta?.maxOfflineHours ?? 72
  const oldest = t.queue
    .filter((q) => q.status === 'pending')
    .reduce((min, q) => Math.min(min, Date.parse(q.receipt.soldAt || q.input.sold_at || q.createdAt)), Infinity)
  if (!Number.isFinite(oldest)) return 0
  const hours = Math.floor((now - oldest) / HOUR)
  return hours >= max / 2 ? hours : 0
}

/** The till's bar over its screens (children: the route's screen by default). */
export function TillFrame({ children }: { children?: ReactNode }) {
  const t = useTill()
  const c = usePosCopy()
  const b = c.bar
  const update = useUpdateReady()
  const { settings: printer, link } = usePrinter()
  const [printing, setPrinting] = useState(false)
  const [updating, setUpdating] = useState(false)
  useEffect(() => {
    void restorePrinter() // a USB printer Chrome remembers comes back by itself
  }, [])
  const pending = t.queue.filter((q) => q.status === 'pending').length
  const held = t.queue.filter((q) => q.status === 'held').length
  const stale = staleHours(t)
  const signedIn = useSession() !== null // a sign-in that ran out offline keeps the till selling (RequireTillAuth)
  const base = `/pos/r/${t.registerId}`
  const tab = ({ isActive }: { isActive: boolean }) =>
    cn('rounded-md px-2.5 py-1 text-sm font-medium', isActive ? 'bg-inverse text-on-inverse' : 'text-fg-muted hover:bg-sunken')
  const problem = t.problem
    ? t.problem.code === 'server'
      ? t.problem.detail
      : t.problem.code === 'offline'
        ? b.offlineProblem
        : t.problem.code === 'waiting'
          ? b.waitingProblem
          : b.refreshProblem
    : ''
  return (
    <div className="flex min-h-dvh flex-col">
      <header className="flex flex-wrap items-center gap-x-4 gap-y-2 border-b border-line bg-surface px-4 py-2">
        <NavLink to="/pos" className="text-fg-muted hover:text-fg" aria-label={b.allRegisters}>
          <ArrowLeft className="size-5" />
        </NavLink>
        <div className="min-w-0">
          <p className="truncate font-display font-semibold">{t.register?.name ?? b.register}</p>
          <p className="truncate text-xs text-fg-subtle">
            {t.branch?.name}
            {t.session ? b.openSince(formatDateTime(t.session.opened_at, 'time'), t.session.opened_by_name) : b.noSession}
          </p>
        </div>
        <nav aria-label={b.nav} className="flex flex-wrap gap-1">
          <NavLink to={base} end className={tab}>
            {b.sell}
          </NavLink>
          <NavLink to={`${base}/returns`} className={tab}>
            {b.returns}
          </NavLink>
          {t.session && (
            <NavLink to={`${base}/sessions/${t.session.id}`} className={tab}>
              {b.report}
            </NavLink>
          )}
          {t.session && t.can('pos.session.manage') && (
            <NavLink to={`${base}/close`} className={tab}>
              {b.close}
            </NavLink>
          )}
          {t.can('pos.session.manage') && (
            <NavLink to={`${base}/manager`} className={tab}>
              {b.manager}
              {held > 0 ? ` (${held})` : ''}
            </NavLink>
          )}
        </nav>
        <div className="ml-auto flex flex-wrap items-center gap-2" role="status" aria-live="polite">
          {!t.online && (
            <Badge tone="degraded" icon={<CloudOff />}>
              {c.common.offline}
            </Badge>
          )}
          {held > 0 && (
            <Badge tone="down" icon={<TriangleAlert />}>
              {b.held(held)}
            </Badge>
          )}
          <Badge tone={pending > 0 ? 'info' : 'ok'}>{pending > 0 ? b.toSync(pending) : b.synced}</Badge>
          <IconButton size="sm" variant="ghost" aria-label={b.syncNow} disabled={!t.online || t.syncing} onClick={() => void t.refresh()}>
            <RefreshCw className={t.syncing ? 'animate-spin' : undefined} />
          </IconButton>
          <IconButton
            size="sm"
            variant="ghost"
            aria-label={b.printer}
            className={printer.kind !== 'dialog' && !link ? 'text-degraded' : undefined}
            onClick={() => setPrinting(true)}
          >
            <Printer />
          </IconButton>
          {update && (
            <IconButton size="sm" variant="ghost" aria-label={b.update} className="text-accent" onClick={() => setUpdating(true)}>
              <Download />
            </IconButton>
          )}
          <LanguageSwitch />
        </div>
      </header>
      {!t.store.durable && (
        <p role="alert" className="bg-degraded/10 px-4 py-2 text-sm text-degraded">
          {b.notDurable}
        </p>
      )}
      {!signedIn && (
        <p role="alert" className="bg-degraded/10 px-4 py-2 text-sm text-degraded">
          {b.signInLapsed}
        </p>
      )}
      {stale > 0 && (
        <p role="alert" className="bg-degraded/10 px-4 py-2 text-sm text-degraded">
          {b.stale(stale, t.meta?.maxOfflineHours ?? 72)}
        </p>
      )}
      {problem && <p className="px-4 pt-2 text-sm text-fg-subtle">{problem}</p>}
      <div className="flex min-h-0 flex-1 flex-col">{t.ready ? (children ?? <Outlet />) : null}</div>
      <PrinterDialog open={printing} onClose={() => setPrinting(false)} widthMm={t.register?.receipt_width_mm === 58 ? 58 : 80} />
      <ConfirmDialog
        open={updating}
        onClose={() => setUpdating(false)}
        title={b.update}
        description={b.updateConfirm}
        confirmLabel={c.picker.updateNow}
        onConfirm={() => {
          setUpdating(false)
          applyUpdate()
        }}
      />
    </div>
  )
}
