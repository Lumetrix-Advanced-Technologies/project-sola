import { cloneElement, isValidElement, useEffect, useId, useState, type ReactElement, type ReactNode, type SyntheticEvent } from 'react'
import { createPortal } from 'react-dom'

export interface TooltipProps {
  content: ReactNode
  /** A single focusable element. */
  children: ReactElement<Record<string, unknown>>
  side?: 'top' | 'bottom' | 'right'
  delay?: number
  disabled?: boolean
}

/** Lightweight tooltip: hover/focus, aria-describedby, portal-positioned, no dependencies. */
export function Tooltip({ content, children, side = 'top', delay = 250, disabled }: TooltipProps) {
  const id = useId()
  // Where the tooltip would sit; it becomes visible after `delay` (the effect owns the timer).
  const [anchor, setAnchor] = useState<{ x: number; y: number } | null>(null)
  const [visible, setVisible] = useState(false)
  useEffect(() => {
    if (!anchor) return
    const t = setTimeout(() => setVisible(true), delay)
    return () => clearTimeout(t)
  }, [anchor, delay])
  if (!isValidElement(children) || disabled || !content) return children
  const pos = visible ? anchor : null

  function show(e: SyntheticEvent) {
    const r = (e.currentTarget as HTMLElement).getBoundingClientRect()
    if (side === 'right') setAnchor({ x: r.right + 8, y: r.top + r.height / 2 })
    else if (side === 'bottom') setAnchor({ x: r.left + r.width / 2, y: r.bottom + 6 })
    else setAnchor({ x: r.left + r.width / 2, y: r.top - 6 })
  }
  function hide() {
    setAnchor(null)
    setVisible(false)
  }
  const p = children.props as Record<string, ((e: SyntheticEvent) => void) | undefined>
  const chain = (name: string, fn: (e: SyntheticEvent) => void) => (e: SyntheticEvent) => {
    p[name]?.(e)
    fn(e)
  }
  const transform = side === 'right' ? 'translate(0,-50%)' : side === 'bottom' ? 'translate(-50%,0)' : 'translate(-50%,-100%)'
  return (
    <>
      {cloneElement(children, {
        'aria-describedby': pos ? id : undefined,
        onMouseEnter: chain('onMouseEnter', show),
        onMouseLeave: chain('onMouseLeave', hide),
        onFocus: chain('onFocus', show),
        onBlur: chain('onBlur', hide),
        onKeyDown: chain('onKeyDown', (e) => {
          if ((e as unknown as KeyboardEvent).key === 'Escape') hide()
        }),
      })}
      {pos && typeof document !== 'undefined'
        ? createPortal(
            <div
              id={id}
              role="tooltip"
              style={{ left: Math.max(8, Math.min(pos.x, window.innerWidth - 8)), top: pos.y, transform }}
              className="owletly-pop pointer-events-none fixed z-[110] max-w-64 rounded-md bg-inverse px-2 py-1 text-xs font-medium text-on-inverse shadow-popover"
            >
              {content}
            </div>,
            document.body,
          )
        : null}
    </>
  )
}
