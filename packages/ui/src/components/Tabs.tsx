import { createContext, useContext, useId, useLayoutEffect, useRef, type KeyboardEvent, type ReactNode } from 'react'
import { cn } from '../lib/cn'

interface TabsCtx {
  value: string
  onValueChange: (v: string) => void
  base: string
}
const Ctx = createContext<TabsCtx | null>(null)
function useTabs(): TabsCtx {
  const c = useContext(Ctx)
  if (!c) throw new Error('Tabs components must be used inside <Tabs>')
  return c
}

export interface TabsProps {
  value: string
  onValueChange: (value: string) => void
  children: ReactNode
  className?: string
}

export function Tabs({ value, onValueChange, children, className }: TabsProps) {
  const base = useId()
  return (
    <Ctx.Provider value={{ value, onValueChange, base }}>
      <div className={className}>{children}</div>
    </Ctx.Provider>
  )
}

export interface TabItem {
  value: string
  label: ReactNode
  count?: number
  disabled?: boolean
}

export interface TabListProps {
  items: TabItem[]
  'aria-label'?: string
  className?: string
}

/**
 * Underline tabs with roving focus (arrow keys, Home/End). One indicator slides to the selected tab with a soft
 * spring (transform only); a change made from the keyboard moves it instantly — keyboard actions never animate.
 */
export function TabList({ items, className, ...rest }: TabListProps) {
  const { value, onValueChange, base } = useTabs()
  const listRef = useRef<HTMLDivElement>(null)
  const indicatorRef = useRef<HTMLSpanElement>(null)
  const viaKeyboard = useRef(false)
  const placed = useRef(false)
  const enabled = items.filter((i) => !i.disabled)
  useLayoutEffect(() => {
    const list = listRef.current
    const bar = indicatorRef.current
    if (!list || !bar) return
    const place = () => {
      const sel = typeof CSS !== 'undefined' && typeof CSS.escape === 'function' ? CSS.escape(value) : value.replace(/["\\]/g, '\\$&')
      const tab = list.querySelector<HTMLButtonElement>(`[data-value="${sel}"]`)
      if (!tab || tab.offsetWidth === 0) {
        bar.style.opacity = '0'
        return
      }
      // first placement and keyboard moves are instant
      if (!placed.current || viaKeyboard.current) bar.setAttribute('data-instant', '')
      else bar.removeAttribute('data-instant')
      bar.style.opacity = '1'
      bar.style.transform = `translateX(${tab.offsetLeft}px) scaleX(${tab.offsetWidth})`
      placed.current = true
      viaKeyboard.current = false
    }
    place()
    if (typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(() => {
      viaKeyboard.current = true // re-measuring after a resize or font swap should not glide
      place()
    })
    ro.observe(list)
    return () => ro.disconnect()
  }, [value, items])
  function onKeyDown(e: KeyboardEvent) {
    const idx = enabled.findIndex((i) => i.value === value)
    let next: TabItem | undefined
    if (e.key === 'ArrowRight') next = enabled[(idx + 1) % enabled.length]
    else if (e.key === 'ArrowLeft') next = enabled[(idx - 1 + enabled.length) % enabled.length]
    else if (e.key === 'Home') next = enabled[0]
    else if (e.key === 'End') next = enabled[enabled.length - 1]
    if (!next) return
    e.preventDefault()
    viaKeyboard.current = true
    onValueChange(next.value)
    listRef.current?.querySelector<HTMLButtonElement>(`[data-value="${CSS.escape(next.value)}"]`)?.focus()
  }
  return (
    <div
      ref={listRef}
      role="tablist"
      aria-label={rest['aria-label']}
      onKeyDown={onKeyDown}
      className={cn('owletly-scroll relative flex gap-5 overflow-x-auto overflow-y-hidden border-b border-line', className)}
    >
      <span ref={indicatorRef} aria-hidden="true" className="owl-tab-indicator" style={{ opacity: 0 }} />
      {items.map((item) => {
        const selected = item.value === value
        return (
          <button
            key={item.value}
            type="button"
            role="tab"
            id={`${base}-tab-${item.value}`}
            aria-controls={`${base}-panel-${item.value}`}
            aria-selected={selected}
            tabIndex={selected ? 0 : -1}
            disabled={item.disabled}
            data-value={item.value}
            onClick={() => onValueChange(item.value)}
            className={cn(
              'owl-press -mb-px flex h-10 shrink-0 items-center gap-1.5 border-b-2 border-transparent text-sm outline-none',
              'rounded-t-sm focus-visible:text-fg focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-focus disabled:opacity-40',
              selected ? 'font-medium text-fg' : 'text-fg-subtle hover:text-fg',
            )}
          >
            {item.label}
            {item.count !== undefined ? (
              <span className={cn('rounded-sm px-1 text-2xs tabular-nums', selected ? 'bg-fg/8 text-fg' : 'bg-fg/5 text-fg-subtle')}>
                {item.count}
              </span>
            ) : null}
          </button>
        )
      })}
    </div>
  )
}

export function TabPanel({ value, children, className }: { value: string; children: ReactNode; className?: string }) {
  const { value: current, base } = useTabs()
  if (current !== value) return null
  return (
    <div role="tabpanel" id={`${base}-panel-${value}`} aria-labelledby={`${base}-tab-${value}`} tabIndex={0} className={cn('rounded-sm', className)}>
      {children}
    </div>
  )
}
