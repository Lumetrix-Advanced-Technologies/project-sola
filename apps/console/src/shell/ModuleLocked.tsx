import { Link } from 'react-router'
import { Check, Lock } from 'lucide-react'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { billing, billingKeys } from '@owletly/sdk/modules/billing'
import { Money, PageContainer, Wordmark, buttonClass, isProductId, productOf } from '@owletly/ui'
import { canManageBilling, canReadBilling, useWorkspace } from '../modules/payments/lib/access'
import { listNames, requiresClosure } from '../modules/billing/lib/modules'
import { productClass } from './productStyle'
import { unlocksOf } from './locked'

/**
 * A module the workspace does not have (P2b): what it unlocks, its price when the reader may see billing, and the way
 * to add it ("Add to my plan" opens the configurator with it picked). Shown in place of the module's pages.
 *
 * The price names what the configurator adds with it (its `requires`, transitively, unless the workspace already has
 * them) and their price together; when it starts and what is due depend on the plan (a prorated upgrade, a purchase
 * paid first, or a ladder plan's change at renewal), so the page promises no timing and points to the configurator's
 * "what changes when" (review 2).
 */
export function ModuleLocked({ moduleId }: { moduleId: string }) {
  const ws = useWorkspace()
  const reader = canReadBilling(ws.roles, ws.me?.permissions)
  const owner = canManageBilling(ws.roles, ws.me?.permissions)
  const u = unlocksOf(moduleId)
  const catalog = useOwletlyQuery(billingKeys.catalog(), (c, { signal }) => billing.getCatalog(c, { signal }), { enabled: reader, staleTime: 5 * 60_000, retry: false })
  const item = catalog.data?.modules.find((m) => m.code === u.code)
  const product = productOf(moduleId)
  const base = u.code === 'base'
  // the paid modules the configurator adds with it: what it requires that the workspace does not keep already
  const needs =
    item && catalog.data
      ? requiresClosure(item.code, catalog.data)
          .map((code) => catalog.data!.modules.find((m) => m.code === code))
          .filter((m): m is NonNullable<typeof m> => Boolean(m) && m!.kind === 'paid' && !(m!.current && m!.status !== 'removing'))
      : []
  const together = item ? needs.reduce((n, m) => n + m.monthly_minor, item.monthly_minor) : 0
  const inBundle = Boolean(item && catalog.data?.bundles.some((b) => b.modules.includes(item.code)))

  return (
    <PageContainer width="narrow">
      <section aria-labelledby="locked-title" className={`${productClass(product.id)} flex flex-col gap-5 rounded-2xl border border-line bg-surface px-6 py-8 sm:px-8`}>
        <div className="flex items-center gap-3">
          <span className="flex size-10 items-center justify-center rounded-full bg-product-soft text-product" aria-hidden="true">
            <Lock className="size-5" />
          </span>
          {isProductId(product.id) && product.id !== 'platform' ? <Wordmark product={product.id} size="sm" /> : null}
        </div>
        <div>
          <h1 id="locked-title" className="font-display text-2xl font-semibold text-fg">
            {item?.name ?? u.title} {base ? 'is switched off' : u.free ? 'is switched off' : 'is not in your plan'}
          </h1>
          <p className="mt-1 text-fg-muted">
            {base
              ? 'It is part of every plan; Owletly’s team switched it off for this workspace. Contact support to switch it back on.'
              : u.free
                ? 'It is free on every plan. The workspace owner switched it off; switching it on again costs nothing.'
                : (item?.description ?? `Add it to unlock ${u.title.toLowerCase()}.`)}
          </p>
        </div>
        <ul className="flex flex-col gap-2">
          {u.points.map((p) => (
            <li key={p} className="flex items-start gap-2 text-sm text-fg">
              <Check className="mt-0.5 size-4 shrink-0 text-ok" aria-hidden="true" />
              {p}
            </li>
          ))}
        </ul>
        {item && !u.free && item.kind === 'paid' ? (
          <p className="text-sm text-fg-muted">
            <Money minor={item.monthly_minor} currency={catalog.data!.currency} fraction="auto" className="font-medium text-fg" /> a month
            {catalog.data?.tax_label ? `, ${catalog.data.tax_label}` : ''}.{' '}
            {needs.length ? (
              <>
                It needs {listNames(needs.map((m) => m.name), (n) => n)}, which {needs.length === 1 ? 'is' : 'are'} added with it:{' '}
                <Money minor={together} currency={catalog.data!.currency} fraction="auto" className="font-medium text-fg" /> a month together
                {inBundle ? ', before any bundle saving' : ''}.{' '}
              </>
            ) : null}
            You see your total, and when it starts, before you pay.
          </p>
        ) : null}
        {base ? null : owner ? (
          <div className="flex flex-wrap gap-2">
            <Link to={`/billing/modules?add=${encodeURIComponent(u.code)}`} className={buttonClass({ variant: 'primary' })}>
              {u.free ? 'Switch it on' : 'Add to my plan'}
            </Link>
            <Link to="/billing/modules" className={buttonClass({ variant: 'ghost' })}>
              See every module
            </Link>
          </div>
        ) : reader ? (
          <p className="text-sm text-fg-muted">
            Only the workspace owner can add modules.{' '}
            <Link to="/billing/modules" className="text-fg underline underline-offset-4">
              See what each module costs
            </Link>
            .
          </p>
        ) : (
          <p className="text-sm text-fg-muted">Ask the workspace owner to add it.</p>
        )}
      </section>
    </PageContainer>
  )
}
