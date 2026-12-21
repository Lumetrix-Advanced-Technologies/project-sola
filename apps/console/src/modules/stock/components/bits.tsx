import { cloneElement, useState, type ReactElement, type ReactNode } from 'react'
import { Badge, Tooltip, cn } from '@owletly/ui'
import type { Product } from '@owletly/sdk/modules/stock'
import type { StateMeta } from '../lib/labels'
import { NO_PERMISSION } from '../lib/permissions'

const BENGALI = /[ঀ-৿]/

export function hasBengali(s: string | null | undefined): boolean {
  return Boolean(s && BENGALI.test(s))
}

/**
 * Text that may be Bengali: sets lang="bn" so the Bengali font stack applies, and keeps it at the 14 px floor with
 * a 1.6 line height for conjuncts (brand guidelines §5). No letter-spacing, no italics.
 */
export function Bn({ children, className, as: As = 'span' }: { children: string | null | undefined; className?: string; as?: 'span' | 'p' | 'div' }) {
  if (!children) return null
  const bn = hasBengali(children)
  return (
    <As lang={bn ? 'bn' : undefined} className={cn(bn && 'text-[14px] leading-[1.6] tracking-normal', className)}>
      {children}
    </As>
  )
}

/** Status with icon + word, never colour alone. */
export function StateBadge({ meta, className }: { meta: StateMeta; className?: string }) {
  const Icon = meta.icon
  return (
    <Badge tone={meta.tone} icon={<Icon aria-hidden="true" />} className={className}>
      {meta.label}
    </Badge>
  )
}

/**
 * Wraps an action the role cannot perform: the control stays visible but disabled, with the reason on hover and
 * focus (disabled buttons get no pointer events, so the wrapper carries the tooltip and the tab stop).
 */
export function Gate({ allowed, loading, children, reason = NO_PERMISSION }: { allowed: boolean; loading?: boolean; children: ReactElement<{ disabled?: boolean }>; reason?: string }) {
  if (allowed) return children
  const disabled = cloneElement(children, { disabled: true })
  if (loading) return disabled
  return (
    <Tooltip content={reason}>
      <span tabIndex={0} className="inline-flex rounded-md outline-none focus-visible:ring-2 focus-visible:ring-[var(--stock-ink)]">
        {disabled}
      </span>
    </Tooltip>
  )
}

/** Initials for a product without a photo: "Winter Hoodie" → "WH". */
function monogram(name: string): string {
  const words = name
    .replace(/\(.*?\)/g, '')
    .split(/\s+/)
    // letters only: "Eid 2027 Designer Panjabi" → "ED", not "E2"
    .filter((w) => /^[A-Za-z]/.test(w))
  return (
    words
      .slice(0, 2)
      .map((w) => w[0]!.toUpperCase())
      .join('') || name.slice(0, 1)
  )
}

/**
 * Product photo with a calm fallback (the demo seed points at /demo/stock/*.jpg, which nothing serves yet): a
 * hairline tile with the monogram. The monogram is always drawn and the photo fades in over it only once it has
 * loaded, so a slow or missing photo never shows the browser's broken-image icon.
 */
export function ProductThumb({ product, size = 40, className }: { product: Pick<Product, 'name' | 'images' | 'codes'>; size?: number | 'fill'; className?: string }) {
  const src = product.images?.[0]
  const [state, setState] = useState<{ src: string | undefined; status: 'loading' | 'loaded' | 'failed' }>({ src, status: 'loading' })
  // a different product (or photo) in the same slot starts over
  const status = state.src === src ? state.status : 'loading'
  if (state.src !== src) setState({ src, status: 'loading' })
  const fill = size === 'fill'
  const box = fill ? undefined : { width: size, height: size }
  const small = !fill && size < 48
  return (
    <div
      aria-hidden="true"
      style={box}
      className={cn(
        'relative flex shrink-0 select-none items-center justify-center overflow-hidden rounded-md border border-line bg-surface-2',
        fill && 'aspect-[4/5] w-full',
        className,
      )}
    >
      {status !== 'loaded' ? <span className={cn('font-display font-medium text-fg-faint', small ? 'text-xs' : 'text-3xl')}>{monogram(product.name)}</span> : null}
      {src && status !== 'failed' ? (
        <img
          src={src}
          alt=""
          loading="lazy"
          onLoad={() => setState({ src, status: 'loaded' })}
          onError={() => setState({ src, status: 'failed' })}
          className={cn('absolute inset-0 size-full object-cover transition-opacity duration-200', status === 'loaded' ? 'opacity-100' : 'opacity-0')}
        />
      ) : null}
    </div>
  )
}

/** Live/chat codes as compact mono chips. */
export function CodeChips({ codes, max = 3, className }: { codes: string[] | null | undefined; max?: number; className?: string }) {
  if (!codes || codes.length === 0) return <span className="text-fg-faint">—</span>
  const shown = codes.slice(0, max)
  return (
    <span className={cn('inline-flex flex-wrap items-center gap-1', className)}>
      {shown.map((c) => (
        <code key={c} className="rounded-xs border border-line bg-surface-2 px-1 py-px font-mono text-2xs text-fg">
          {c}
        </code>
      ))}
      {codes.length > max ? <span className="text-2xs text-fg-subtle">+{codes.length - max}</span> : null}
    </span>
  )
}

/** A labelled section inside a card or form. */
export function Section({ title, description, aside, children, className }: { title: ReactNode; description?: ReactNode; aside?: ReactNode; children: ReactNode; className?: string }) {
  return (
    <section className={cn('flex flex-col gap-4', className)}>
      <div className="flex flex-wrap items-end justify-between gap-2">
        <div className="min-w-0">
          <h2 className="font-display text-md font-medium text-fg">{title}</h2>
          {description ? <p className="mt-0.5 text-sm text-fg-muted">{description}</p> : null}
        </div>
        {aside}
      </div>
      {children}
    </section>
  )
}

/** Small segmented control (filters): buttons with aria-pressed. */
export function Segmented<T extends string>({
  value,
  onChange,
  options,
  label,
  className,
}: {
  value: T
  onChange: (v: T) => void
  options: Array<{ value: T; label: ReactNode; count?: number }>
  label: string
  className?: string
}) {
  return (
    <div role="group" aria-label={label} className={cn('inline-flex max-w-full shrink-0 flex-wrap rounded-md border border-line bg-surface-2/60 p-0.5', className)}>
      {options.map((o) => {
        const on = o.value === value
        return (
          <button
            key={o.value}
            type="button"
            aria-pressed={on}
            onClick={() => onChange(o.value)}
            className={cn(
              'inline-flex h-7 items-center gap-1.5 rounded-[5px] px-2.5 text-xs font-medium outline-none transition-colors',
              'focus-visible:ring-2 focus-visible:ring-[var(--stock-ink)]',
              on ? 'bg-surface text-fg shadow-xs' : 'text-fg-subtle hover:text-fg',
            )}
          >
            {o.label}
            {o.count !== undefined ? <span className="tabular-nums text-fg-subtle">{o.count}</span> : null}
          </button>
        )
      })}
    </div>
  )
}
