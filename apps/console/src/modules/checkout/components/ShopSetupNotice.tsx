import { Link } from 'react-router'
import { ChevronRight, FileText } from 'lucide-react'
import { checkout, checkoutKeys } from '@owletly/sdk/modules/checkout'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { cn } from '@owletly/ui'
import { checklistSummary } from '../lib/shop'

/**
 * The way to the shop's details and policies from the Checkout links page (BUG-0600): how much of the setup checklist is
 * done, and in Bangladesh that card payments through SSLCommerz wait for all of it. Also on Payments → Providers under
 * the merchant's SSLCommerz store, where the card is switched on. Nothing while it loads or when the role cannot read it.
 */
export function ShopSetupNotice({ className }: { className?: string } = {}) {
  const q = useOwletlyQuery(checkoutKeys.shop(), (c, { signal }) => checkout.shop(c, { signal }), { staleTime: 60_000 })
  if (!q.data) return null
  const { done, total } = checklistSummary(q.data)
  const complete = q.data.complete
  // the pages show a registration number only when one is given: always in Bangladesh, where the list asks for it;
  // elsewhere none is asked for, so the done line claims none (BUG-0600 review)
  const shown = ['legal name', 'contacts', ...(q.data.identity?.number ? ['registration number'] : [])]
  return (
    <Link
      to="/checkout/shop"
      className={cn('flex items-center gap-3 rounded-lg border bg-surface p-3 hover:bg-surface-2', complete ? 'border-line' : 'border-degraded/40', className)}
    >
      <FileText className="size-4 shrink-0 text-fg-subtle" aria-hidden="true" />
      <span className="min-w-0 flex-1">
        <span className="block text-sm font-medium text-fg">Shop details and policies</span>
        <span className="block text-xs text-fg-subtle">
          {complete
            ? `Your ${shown.join(', ')} and policies are on your checkout pages.`
            : `${done} of ${total} done: add what is missing so shoppers know who they buy from${q.data.card_needs_complete ? ' (card payments through SSLCommerz need all of it)' : ''}.`}
        </span>
      </span>
      <ChevronRight className="size-4 shrink-0 text-fg-subtle" aria-hidden="true" />
    </Link>
  )
}
