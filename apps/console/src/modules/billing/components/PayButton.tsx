import type { ReactElement } from 'react'
import { ExternalLink } from 'lucide-react'
import type { Invoice } from '@sola/sdk/modules/billing'
import { Button, Tooltip } from '@sola/ui'

export const OWNER_ONLY = 'Only the workspace owner can change the plan or pay. Ask them, or share the invoice pay link.'

/** Wraps an owner-only control: disabled controls get a focusable wrapper so the reason is reachable by keyboard. */
export function OwnerGate({ owner, reason, children }: { owner: boolean; reason?: string; children: ReactElement }) {
  const why = !owner ? OWNER_ONLY : reason
  if (!why) return children
  return (
    <Tooltip content={why}>
      <span tabIndex={0} className="inline-flex rounded-md outline-none focus-visible:ring-2 focus-visible:ring-focus">
        {children}
      </span>
    </Tooltip>
  )
}

/** Pay an open invoice: the owner through the API (bKash page / Stripe portal), others through the public pay link. */
export function PayButton({ invoice, owner, rail, loading, onPay, size = 'md' }: { invoice: Invoice; owner: boolean; rail: string; loading: boolean; onPay: () => void; size?: 'sm' | 'md' }) {
  if (invoice.status !== 'open') return null
  const label = rail === 'bkash' ? 'Pay with bKash' : 'Pay now'
  if (!owner && !invoice.pay_url) {
    return (
      <OwnerGate owner={false}>
        <Button variant="accent" size={size} disabled>
          {label}
        </Button>
      </OwnerGate>
    )
  }
  return (
    <Button variant="accent" size={size} iconEnd={<ExternalLink />} loading={loading} onClick={onPay}>
      {label}
    </Button>
  )
}
