import type { ComponentProps, CSSProperties, HTMLAttributes, ReactNode } from 'react'
import { Link, useLocation } from 'react-router'
import {
  BookOpen,
  CalendarCheck,
  ChartColumn,
  CircleCheck,
  CircleX,
  FileText,
  Landmark,
  LayoutDashboard,
  Percent,
  ScrollText,
  Wallet,
  type LucideIcon,
} from 'lucide-react'
import type { EntryState, InvoiceKind, InvoiceState, StatementLineState } from '@owletly/sdk/modules/books'
import { Badge, Button, Money, PageContainer, PageHeader, Tooltip, cn, type PageHeaderProps } from '@owletly/ui'
import { productStyle } from '../../../shell/productStyle'
import { ENTRY_STATE, INVOICE_STATE, LINE_STATE } from '../lib/labels'
import { NO_PERMISSION } from '../lib/permissions'

// ── page frame ───────────────────────────────────────────────────────────────────────────────

interface NavItem {
  to: string
  label: string
  icon: LucideIcon
  match?: (pathname: string) => boolean
}

const NAV: NavItem[] = [
  {
    to: '/books',
    label: 'Overview',
    icon: LayoutDashboard,
    match: (p) => p === '/books' || p === '/books/',
  },
  { to: '/books/accounts', label: 'Accounts', icon: BookOpen },
  { to: '/books/entries', label: 'Journal', icon: ScrollText },
  { to: '/books/invoices', label: 'Invoices', icon: FileText },
  { to: '/books/payments', label: 'Payments', icon: Wallet },
  { to: '/books/bank', label: 'Bank', icon: Landmark },
  { to: '/books/reports', label: 'Reports', icon: ChartColumn },
  { to: '/books/taxes', label: 'Taxes', icon: Percent },
  { to: '/books/periods', label: 'Periods', icon: CalendarCheck },
]

/** The books area's own tabs (the sidebar lists one "Accounts" entry). Underline in the books colour. */
export function BooksNav({ aside }: { aside?: ReactNode }) {
  const { pathname } = useLocation()
  return (
    <div className="mb-6 flex min-w-0 items-center justify-between gap-3 border-b border-line">
      <nav aria-label="Books" className="owletly-scroll -mb-px flex min-w-0 gap-5 overflow-x-auto">
        {NAV.map((it) => {
          const Icon = it.icon
          const active = it.match ? it.match(pathname) : pathname === it.to || pathname.startsWith(`${it.to}/`)
          return (
            <Link
              key={it.to}
              to={it.to}
              aria-current={active ? 'page' : undefined}
              className={cn(
                'flex h-11 shrink-0 items-center gap-1.5 border-b-2 text-sm outline-none transition-colors duration-150 focus-visible:text-fg focus-visible:underline',
                active ? 'border-product font-medium text-fg' : 'border-transparent text-fg-subtle hover:text-fg',
              )}
            >
              <Icon className="size-4" aria-hidden="true" />
              {it.label}
            </Link>
          )
        })}
      </nav>
      {aside ? <div className="flex shrink-0 items-center gap-2 pb-1">{aside}</div> : null}
    </div>
  )
}

/**
 * Product colour for every books screen. `--color-product` is re-declared as well as `--product`: the theme
 * variable is resolved where it is defined (:root), so setting `--product` alone leaves the accent orange.
 * The master teal is used for non-text marks only (3.91:1 on cream, 3.67:1 on the darkest dark surface).
 */
export const BOOKS_STYLE = {
  // theme-aware owletly product accent (owl / mark colour, text-safe ink), shell/productStyle.ts
  ...productStyle('erp'),
} as CSSProperties

/** Every books screen: product colour, page gutter, header and the area tabs. */
export function BooksPage({
  width = 'wide',
  nav = true,
  children,
  ...header
}: Omit<PageHeaderProps, 'children'> & {
  width?: 'default' | 'wide' | 'narrow'
  nav?: boolean
  children: ReactNode
}) {
  return (
    <div style={BOOKS_STYLE}>
      <PageContainer width={width}>
        <PageHeader {...header} actions={header.actions ? <HeaderActions>{header.actions}</HeaderActions> : undefined} />
        {nav ? <BooksNav /> : null}
        {children}
      </PageContainer>
    </div>
  )
}

/**
 * PageHeader's action box is max-content wide; on a phone four buttons would overflow sideways. Capping
 * the wrapper to the viewport lets them wrap instead.
 */
export function HeaderActions({ children }: { children: ReactNode }) {
  return <div className="flex max-w-[calc(100vw-2.5rem)] flex-wrap items-center gap-2 md:max-w-none">{children}</div>
}

export function BackLink({ to, children }: { to: string; children: ReactNode }) {
  return (
    <Link to={to} className="rounded-sm text-fg-subtle outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-focus">
      {children}
    </Link>
  )
}

/** Section heading inside a card or column: sentence case, no eyebrow. */
export function SectionTitle({ children, aside, className, id }: { children: ReactNode; aside?: ReactNode; className?: string; id?: string }) {
  return (
    <div className={cn('flex flex-wrap items-center justify-between gap-x-3 gap-y-1', className)}>
      <h2 id={id} className="font-display text-md font-medium text-fg">
        {children}
      </h2>
      {aside}
    </div>
  )
}

export function Panel({ children, className, ...rest }: { children: ReactNode; className?: string } & HTMLAttributes<HTMLElement>) {
  return (
    <section className={cn('rounded-lg border border-line bg-surface', className)} {...rest}>
      {children}
    </section>
  )
}

/**
 * Body of a free-text table column (descriptions, memos). Contributes no intrinsic width, so long
 * system memos (order UUIDs) never push the money columns out of view; it fills whatever the fixed
 * columns leave, with a floor so it stays readable on narrow screens (the table then scrolls).
 */
export function FillCell({ children, className }: { children: ReactNode; className?: string }) {
  return <span className={cn('block w-0 min-w-[max(100%,14rem)]', className)}>{children}</span>
}

// ── text bits ────────────────────────────────────────────────────────────────────────────────

/** Bengali text: Hind Siliguri at ≥ 14 px, line height 1.6, no tracking (brand §5). */
export function Bn({ children, className }: { children: ReactNode; className?: string }) {
  if (!children) return null
  return (
    <span lang="bn" className={cn('text-[14px] leading-[1.6] tracking-normal', className)}>
      {children}
    </span>
  )
}

/** A document or entry number (copied into chats and spreadsheets, so mono and Latin digits). */
export function DocNumber({ value, to, className }: { value: string | null | undefined; to?: string; className?: string }) {
  if (!value) return <span className="text-fg-faint">Draft</span>
  const cls = cn('whitespace-nowrap font-mono text-xs', className)
  return to ? (
    <Link
      to={to}
      className={cn(
        cls,
        'rounded-sm text-fg underline decoration-line-strong underline-offset-4 outline-none hover:decoration-fg focus-visible:ring-2 focus-visible:ring-focus',
      )}
    >
      {value}
    </Link>
  ) : (
    <span className={cls}>{value}</span>
  )
}

/** "1110 Bank — current account" with the Bengali name under it when asked. */
export function AccountName({
  code,
  name,
  nameBn,
  to,
  className,
  showBn = false,
}: {
  code: string
  name: string
  nameBn?: string
  to?: string
  className?: string
  showBn?: boolean
}) {
  const label = (
    <>
      <span className="mr-2 font-mono text-xs text-fg-subtle">{code}</span>
      <span className="text-fg">{name}</span>
    </>
  )
  return (
    <span className={cn('min-w-0', className)}>
      {to ? (
        <Link to={to} className="rounded-sm outline-none hover:underline focus-visible:ring-2 focus-visible:ring-focus">
          {label}
        </Link>
      ) : (
        label
      )}
      {showBn && nameBn ? (
        <span className="block">
          <Bn className="text-fg-muted">{nameBn}</Bn>
        </span>
      ) : null}
    </span>
  )
}

/** Debit / credit cell: the amount, or a faint dash for the empty side. */
export function SideAmount({ minor, currency }: { minor: number; currency?: string }) {
  return minor ? <Money minor={minor} currency={currency} /> : <span className="text-fg-faint">—</span>
}

// ── states ───────────────────────────────────────────────────────────────────────────────────

/** Credit notes and bill refunds are settled, not paid: same states, their own words. */
const REFUND_STATE_LABEL: Partial<Record<InvoiceState, string>> = { partial: 'Partly settled', paid: 'Settled' }

export function InvoiceStateBadge({ state, kind }: { state: InvoiceState; kind?: InvoiceKind }) {
  const s = INVOICE_STATE[state] ?? {
    label: state,
    tone: 'neutral' as const,
    icon: CircleX,
  }
  const Icon = s.icon
  const label = (kind === 'out_refund' || kind === 'in_refund') && REFUND_STATE_LABEL[state] ? REFUND_STATE_LABEL[state] : s.label
  return (
    <Badge tone={s.tone} icon={<Icon />}>
      {label}
    </Badge>
  )
}

export function EntryStateBadge({ state }: { state: EntryState }) {
  const s = ENTRY_STATE[state] ?? {
    label: state,
    tone: 'neutral' as const,
    icon: CircleX,
  }
  const Icon = s.icon
  return (
    <Badge tone={s.tone} icon={<Icon />}>
      {s.label}
    </Badge>
  )
}

export function LineStateBadge({ state }: { state: StatementLineState }) {
  const s = LINE_STATE[state] ?? {
    label: state,
    tone: 'neutral' as const,
    icon: CircleX,
  }
  const Icon = s.icon
  return (
    <Badge tone={s.tone} icon={<Icon />}>
      {s.label}
    </Badge>
  )
}

/** The "it adds up" check every books total carries: an icon, a word and, when off, by how much. */
export function CheckMark({
  ok,
  okLabel = 'Balanced',
  offBy,
  currency,
  className,
}: {
  ok: boolean
  okLabel?: string
  offBy?: number
  currency?: string
  className?: string
}) {
  return ok ? (
    <span className={cn('inline-flex items-center gap-1.5 text-sm font-medium text-ok', className)}>
      <CircleCheck className="size-4" aria-hidden="true" />
      {okLabel}
    </span>
  ) : (
    <span className={cn('inline-flex items-center gap-1.5 text-sm font-medium text-down', className)}>
      <CircleX className="size-4" aria-hidden="true" />
      {offBy !== undefined ? (
        <>
          Off by <Money minor={Math.abs(offBy)} currency={currency} />
        </>
      ) : (
        'Does not balance'
      )}
    </span>
  )
}

/**
 * A grand-total row in the accounting convention: a rule above, a double rule below. Used under trial
 * balances, statements and entry lines so totals read as totals at a glance.
 */
export const TOTAL_ROW = 'border-t border-fg/70 font-semibold [&>*]:border-b-[3px] [&>*]:border-double [&>*]:border-b-fg/70'

// ── permission-aware actions ─────────────────────────────────────────────────────────────────

/**
 * A button the role may not be allowed to press: disabled, with the reason on hover/focus (a disabled
 * <button> gets no pointer events, so the tooltip sits on a focusable wrapper).
 */
export function GatedButton({ allowed, reason = NO_PERMISSION, ...props }: ComponentProps<typeof Button> & { allowed: boolean; reason?: string }) {
  if (allowed) return <Button {...props} />
  return (
    <Tooltip content={reason}>
      <span tabIndex={0} className="inline-flex rounded-md outline-none focus-visible:ring-2 focus-visible:ring-focus">
        <Button {...props} disabled aria-disabled="true" onClick={undefined} />
      </span>
    </Tooltip>
  )
}

/** Small muted note under a section ("Only accountants can …"). */
export function Note({ children, className }: { children: ReactNode; className?: string }) {
  return <p className={cn('text-xs text-fg-subtle', className)}>{children}</p>
}
