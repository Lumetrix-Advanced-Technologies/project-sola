import type { ReactNode } from 'react'
import { Badge, PRODUCTS, PageContainer, PageHeader, isProductId, productOf, Wordmark, type ProductId, PRODUCT_ORDER } from '@owletly/ui'
import { INVOICE_STATUS, SUBSCRIPTION_STATUS, lookOf, type Look } from '../lib/labels'
import { PAYMENTS_STYLE } from '../../payments/components/PaymentsPage'

function Pill({ look }: { look: Look }) {
  const Icon = look.icon
  return (
    <Badge tone={look.tone} icon={<Icon aria-hidden="true" />}>
      {look.label}
    </Badge>
  )
}

export function SubscriptionStatusPill({ status }: { status: string }) {
  return <Pill look={lookOf(SUBSCRIPTION_STATUS, status)} />
}

export function InvoiceStatusPill({ status }: { status: string }) {
  return <Pill look={lookOf(INVOICE_STATUS, status)} />
}

/** Page frame for billing screens (a platform screen: parent orange through the accent tokens). */
export function BillingPage({
  title,
  description,
  actions,
  crumbs,
  meta,
  width = 'default',
  children,
}: {
  title: ReactNode
  description?: ReactNode
  actions?: ReactNode
  crumbs?: ReactNode
  meta?: ReactNode
  width?: 'default' | 'wide' | 'narrow'
  children: ReactNode
}) {
  return (
    <div style={PAYMENTS_STYLE} className="min-h-full [&_.owletly-scroll]:relative">
      <PageContainer width={width}>
        <PageHeader title={title} description={description} actions={actions} crumbs={crumbs} meta={meta} />
        <div className="flex flex-col gap-6">{children}</div>
      </PageContainer>
    </div>
  )
}

/** A plan name with its Bengali name underneath (Hind Siliguri, ≥ 14 px, line height ≥ 1.6, no tracking). */
export function PlanName({ name, nameBn, className, bnClassName }: { name: string; nameBn?: string; className?: string; bnClassName?: string }) {
  return (
    <span className="block min-w-0">
      <span className={className}>{name}</span>
      {nameBn ? (
        <span lang="bn" className={bnClassName ?? 'mt-0.5 block font-bengali text-[15px] leading-[1.6] tracking-normal text-fg-muted'}>
          {nameBn}
        </span>
      ) : null}
    </span>
  )
}

/** Product families a plan includes, as their wordmarks (the dot is the icon system, brand §9). */
export function IncludedProducts({ modules, className }: { modules: readonly string[]; className?: string }) {
  const products: ProductId[] = []
  let payments = false
  for (const m of modules) {
    const p = productOf(m).id
    if (p === 'platform') {
      if (m === 'payments') payments = true
      continue
    }
    if (!products.includes(p)) products.push(p)
  }
  // owletly family order (owlERP, owlKEEPER, owlLIVE, owlEDU, owlXR)
  products.sort((a, b) => PRODUCT_ORDER.indexOf(a) - PRODUCT_ORDER.indexOf(b))
  return (
    <ul className={className ?? 'flex flex-wrap items-center gap-x-4 gap-y-2'} aria-label="Included products">
      {products.map((p) => (
        // not focusable: a tab stop per product would bury the plan buttons; the tagline is a hover hint only
        <li key={p} className="flex items-center text-fg" title={isProductId(p) ? PRODUCTS[p].tagline : undefined}>
          {isProductId(p) ? <Wordmark product={p} size="xs" /> : null}
        </li>
      ))}
      {payments ? <li className="text-sm text-fg-muted">Online payments</li> : null}
    </ul>
  )
}
