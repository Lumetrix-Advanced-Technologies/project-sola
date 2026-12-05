import { useEffect, useId, useRef, useState, type KeyboardEvent, type ReactNode } from 'react'
import { Check } from 'lucide-react'
import { cn } from '../lib/cn'

export type MenuEntry =
  | {
      type?: 'item'
      id: string
      label: ReactNode
      description?: ReactNode
      icon?: ReactNode
      checked?: boolean
      danger?: boolean
      disabled?: boolean
      onSelect: () => void
    }
  | { type: 'separator'; id: string }
  | { type: 'label'; id: string; label: ReactNode }

export interface MenuTriggerProps {
  'aria-haspopup': 'menu'
  'aria-expanded': boolean
  'aria-controls': string
  onClick: () => void
  onKeyDown: (e: KeyboardEvent) => void
}

export interface MenuProps {
  trigger: (props: MenuTriggerProps) => ReactNode
  items: MenuEntry[]
  align?: 'start' | 'end'
  side?: 'bottom' | 'top'
  width?: number
  className?: string
}

/** Dropdown menu: click/keyboard, arrow navigation, Esc + outside click close, focus returns. */
export function Menu({ trigger, items, align = 'start', side = 'bottom', width = 240, className }: MenuProps) {
  const [open, setOpen] = useState(false)
  const id = useId()
  const wrap = useRef<HTMLDivElement>(null)
  const list = useRef<HTMLDivElement>(null)

  useEffect(() => {
    if (!open) return
    const onDown = (e: PointerEvent) => {
      if (!wrap.current?.contains(e.target as Node)) setOpen(false)
    }
    document.addEventListener('pointerdown', onDown)
    requestAnimationFrame(() => list.current?.querySelector<HTMLButtonElement>('[role="menuitem"]:not([disabled]),[role="menuitemradio"]:not([disabled])')?.focus())
    return () => document.removeEventListener('pointerdown', onDown)
  }, [open])

  function close(refocus = true) {
    setOpen(false)
    if (refocus) wrap.current?.querySelector<HTMLElement>('[aria-haspopup="menu"]')?.focus()
  }

  function onListKey(e: KeyboardEvent) {
    const els = Array.from(list.current?.querySelectorAll<HTMLButtonElement>('button:not([disabled])') ?? [])
    const i = els.indexOf(document.activeElement as HTMLButtonElement)
    if (e.key === 'ArrowDown') {
      e.preventDefault()
      els[(i + 1) % els.length]?.focus()
    } else if (e.key === 'ArrowUp') {
      e.preventDefault()
      els[(i - 1 + els.length) % els.length]?.focus()
    } else if (e.key === 'Home') {
      e.preventDefault()
      els[0]?.focus()
    } else if (e.key === 'End') {
      e.preventDefault()
      els[els.length - 1]?.focus()
    } else if (e.key === 'Escape' || e.key === 'Tab') {
      e.preventDefault()
      close()
    }
  }

  return (
    <div ref={wrap} className={cn('relative inline-flex', className)}>
      {trigger({
        'aria-haspopup': 'menu',
        'aria-expanded': open,
        'aria-controls': id,
        onClick: () => setOpen((o) => !o),
        onKeyDown: (e) => {
          if (e.key === 'ArrowDown' || e.key === 'Enter' || e.key === ' ') {
            e.preventDefault()
            setOpen(true)
          }
        },
      })}
      {open ? (
        <div
          ref={list}
          id={id}
          role="menu"
          onKeyDown={onListKey}
          style={{ width, ['--pop-origin' as string]: `${side === 'bottom' ? 'top' : 'bottom'} ${align === 'start' ? 'left' : 'right'}` }}
          // absolute! — page frames that position every `.owletly-scroll` descendant ([&_.owletly-scroll]:relative, a
          // higher-specificity selector) would otherwise turn this popup into an in-flow box that pushes the layout
          className={cn(
            'owletly-pop owletly-scroll absolute! z-50 max-h-[min(420px,70vh)] overflow-y-auto rounded-lg border border-line bg-surface p-1 shadow-popover',
            side === 'bottom' ? 'top-full mt-1.5' : 'bottom-full mb-1.5',
            align === 'start' ? 'left-0' : 'right-0',
          )}
        >
          {items.map((item) => {
            if (item.type === 'separator') return <div key={item.id} role="separator" className="my-1 h-px bg-line" />
            if (item.type === 'label')
              return (
                <div key={item.id} className="px-2.5 pb-1 pt-2 text-xs text-fg-subtle">
                  {item.label}
                </div>
              )
            const isRadio = item.checked !== undefined
            return (
              <button
                key={item.id}
                type="button"
                role={isRadio ? 'menuitemradio' : 'menuitem'}
                aria-checked={isRadio ? item.checked : undefined}
                disabled={item.disabled}
                onClick={() => {
                  item.onSelect()
                  close()
                }}
                className={cn(
                  'flex w-full items-start gap-2.5 rounded-md px-2.5 py-1.5 text-left text-sm outline-none',
                  'hover:bg-surface-2 focus-visible:bg-surface-2 focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-focus disabled:opacity-50 [&_svg]:size-4',
                  item.danger ? 'text-down' : 'text-fg',
                )}
              >
                {item.icon ? <span className="mt-0.5 shrink-0 text-fg-subtle">{item.icon}</span> : null}
                <span className="min-w-0 flex-1">
                  <span className="block truncate">{item.label}</span>
                  {item.description ? <span className="block truncate text-xs text-fg-subtle">{item.description}</span> : null}
                </span>
                {isRadio && item.checked ? <Check className="mt-0.5 shrink-0 text-fg" aria-hidden="true" /> : null}
              </button>
            )
          })}
        </div>
      ) : null}
    </div>
  )
}
