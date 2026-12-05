import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { CircleCheck, CircleX, Info, TriangleAlert, X } from 'lucide-react'
import { cn } from '../lib/cn'
import { OwlMark } from '../brand/OwlMark'
import { prefersReducedMotion } from '../motion/reducedMotion'

export type ToastTone = 'neutral' | 'ok' | 'down' | 'degraded' | 'info'

export interface ToastInput {
  title: ReactNode
  description?: ReactNode
  tone?: ToastTone
  /** ms; 0 keeps it until dismissed. Default 5000 (errors 8000). */
  duration?: number
  /**
   * Show the owl instead of the tone icon. Default: the owl for "ok" (blinking, with a small success tick) and
   * "neutral" (blinking); down / degraded / info keep their icon (meaning is never carried by the owl's mood alone).
   */
  owl?: boolean
  /**
   * A rare win (the first order, the first payout, setup finished): the owl hops once. Never for routine saves or
   * for money, risk and error moments (kb/brand/motion.md §1, §5); without it an "ok" owl only blinks.
   */
  celebrate?: boolean
  action?: { label: string; onClick: () => void }
}

interface ToastItem extends ToastInput {
  id: string
  leaving?: boolean
}

/** Exit transition length (motion.css .owl-toast[data-leaving]). */
const LEAVE_MS = 160

interface ToastApi {
  toast: (t: ToastInput) => string
  dismiss: (id: string) => void
}

const ToastContext = createContext<ToastApi | null>(null)

let counter = 0

export function ToastProvider({ children }: { children: ReactNode }) {
  const [items, setItems] = useState<ToastItem[]>([])
  // Leave through the bottom (160 ms), then unmount. Reduced motion: unmount at once.
  const dismiss = useCallback((id: string) => {
    if (prefersReducedMotion()) {
      setItems((xs) => xs.filter((x) => x.id !== id))
      return
    }
    setItems((xs) => xs.map((x) => (x.id === id ? { ...x, leaving: true } : x)))
    setTimeout(() => setItems((xs) => xs.filter((x) => x.id !== id)), LEAVE_MS)
  }, [])
  const toast = useCallback((t: ToastInput) => {
    const id = `t${++counter}`
    setItems((xs) => [...xs.slice(-4), { ...t, id }])
    return id
  }, [])
  const api = useMemo(() => ({ toast, dismiss }), [toast, dismiss])
  const region = useRef<HTMLDivElement>(null)
  // Modal <dialog>s live in the browser's top layer, above any z-index. Showing the toast region as a
  // manual popover puts it in the top layer too; re-showing on each new toast keeps it above dialogs
  // opened since. Browsers without the Popover API fall back to the fixed z-index stack.
  useEffect(() => {
    const el = region.current
    if (!el || typeof el.showPopover !== 'function') return
    try {
      if (el.matches(':popover-open')) el.hidePopover()
      if (items.length > 0) el.showPopover()
    } catch {
      /* not supported (e.g. jsdom) */
    }
  }, [items.length])
  return (
    <ToastContext.Provider value={api}>
      {children}
      {typeof document !== 'undefined'
        ? createPortal(
            <div
              ref={region}
              popover="manual"
              aria-live="polite"
              // --owletly-toast-lift: the height of a sticky action bar on screen (useToastClearance)
              style={{ inset: 'auto 16px calc(16px + var(--owletly-toast-lift, 0px)) auto' }}
              className="pointer-events-none fixed z-[100] m-0 flex w-[min(380px,calc(100vw-32px))] flex-col gap-2 overflow-visible border-0 bg-transparent p-0 [&:not(:popover-open)]:flex"
            >
              {items.map((t) => (
                <ToastCard key={t.id} item={t} onDismiss={() => dismiss(t.id)} />
              ))}
            </div>,
            document.body,
          )
        : null}
    </ToastContext.Provider>
  )
}

const ICON = { neutral: null, ok: CircleCheck, down: CircleX, degraded: TriangleAlert, info: Info }
const ICON_COLOR = { neutral: '', ok: 'text-ok', down: 'text-down', degraded: 'text-degraded', info: 'text-info' }

function ToastCard({ item, onDismiss }: { item: ToastItem; onDismiss: () => void }) {
  const tone = item.tone ?? 'neutral'
  const duration = item.duration ?? (tone === 'down' ? 8000 : 5000)
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  const start = useCallback(() => {
    if (duration > 0) timer.current = setTimeout(onDismiss, duration)
  }, [duration, onDismiss])
  const stop = () => clearTimeout(timer.current)
  useEffect(() => {
    start()
    return () => clearTimeout(timer.current)
  }, [start])
  const Icon = ICON[tone]
  const showOwl = item.owl ?? (tone === 'ok' || tone === 'neutral')
  return (
    <div
      role={tone === 'down' ? 'alert' : 'status'}
      onMouseEnter={stop}
      onMouseLeave={start}
      data-leaving={item.leaving || undefined}
      className="owl-toast pointer-events-auto flex items-start gap-3 rounded-lg border border-line bg-surface p-3.5 shadow-popover"
    >
      {showOwl ? (
        <span className="relative -my-0.5 shrink-0">
          <OwlMark size={22} state={tone === 'ok' && item.celebrate ? 'happy-hop' : 'idle-blink'} />
          {tone === 'ok' ? (
            <CircleCheck className="absolute -bottom-0.5 -right-1 size-3 rounded-full bg-surface text-ok" aria-hidden="true" />
          ) : null}
        </span>
      ) : Icon ? (
        <Icon className={cn('mt-0.5 size-4 shrink-0', ICON_COLOR[tone])} aria-hidden="true" />
      ) : null}
      <div className="min-w-0 flex-1">
        <div className="text-sm font-medium text-fg">{item.title}</div>
        {item.description ? <div className="mt-0.5 text-sm text-fg-muted">{item.description}</div> : null}
        {item.action ? (
          <button
            type="button"
            onClick={() => {
              item.action?.onClick()
              onDismiss()
            }}
            className="mt-2 text-sm font-medium text-fg underline decoration-line-strong underline-offset-4 hover:decoration-fg"
          >
            {item.action.label}
          </button>
        ) : null}
      </div>
      <button type="button" aria-label="Dismiss" onClick={onDismiss} className="-m-1 rounded-sm p-1 text-fg-faint hover:text-fg">
        <X className="size-3.5" />
      </button>
    </div>
  )
}

export function useToast(): ToastApi {
  const ctx = useContext(ToastContext)
  if (!ctx) throw new Error('useToast must be used inside <ToastProvider>')
  return ctx
}

/** Sticky bottom bars on screen, by registration, with their height in px. The toast stack sits above the tallest. */
const clearances = new Map<object, number>()

function applyClearance() {
  if (typeof document === 'undefined') return
  const lift = Math.max(0, ...clearances.values())
  if (lift > 0) document.documentElement.style.setProperty('--owletly-toast-lift', `${lift}px`)
  else document.documentElement.style.removeProperty('--owletly-toast-lift')
}

/**
 * Keep toasts off a sticky bottom action bar (a form's "Save changes" bar): while the bar is on screen, the toast stack
 * moves up by its height instead of covering its buttons, so a second save does not wait for the toast to go. Returns
 * the ref callback for the bar; pass `active = false` while it is not sticky.
 */
export function useToastClearance(active = true): (el: HTMLElement | null) => void {
  const [el, setEl] = useState<HTMLElement | null>(null)
  useEffect(() => {
    if (!el || !active) return
    const key = {}
    let onScreen = typeof IntersectionObserver === 'undefined'
    const update = () => {
      if (onScreen) clearances.set(key, Math.ceil(el.getBoundingClientRect().height))
      else clearances.delete(key)
      applyClearance()
    }
    const io =
      typeof IntersectionObserver === 'undefined'
        ? null
        : new IntersectionObserver((entries) => {
            onScreen = entries.some((e) => e.isIntersecting)
            update()
          })
    io?.observe(el)
    const ro = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(update)
    ro?.observe(el)
    update()
    return () => {
      io?.disconnect()
      ro?.disconnect()
      clearances.delete(key)
      applyClearance()
    }
  }, [el, active])
  return setEl
}
