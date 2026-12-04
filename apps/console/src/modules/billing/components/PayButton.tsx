import type { ReactElement } from 'react'
import { ExternalLink } from 'lucide-react'
import type { BillingProvider, Invoice, Subscription } from '@owletly/sdk/modules/billing'
import { Button, Tooltip, buttonClass, cn } from '@owletly/ui'
import { payChoice } from '../lib/pay'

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

/**
 * Pay an open invoice. Bangladeshi workspaces choose bKash or Nagad (one button each, the rail's default first —
 * both are first-class); other workspaces pay by card. The owner pays through the API; anyone else gets the public
 * pay link of that wallet.
 */
export function PayButton({
  invoice,
  owner,
  sub,
  pending,
  onPay,
  size = 'md',
  className,
}: {
  invoice: Invoice
  owner: boolean
  /** The subscription (its `pay_providers` say which wallets can collect now). */
  sub?: Pick<Subscription, 'pay_providers'> | null
  /** The provider whose payment page is being opened ('' for the card rail), or null. */
  pending: BillingProvider | '' | null
  onPay: (provider?: BillingProvider) => void
  size?: 'sm' | 'md'
  className?: string
}) {
  if (invoice.status !== 'open') return null
  const choice = payChoice(invoice, sub)
  if (choice.blocked) {
    const names = choice.unavailable.map((u) => `${u.name} is ${u.reason}`).join('; ')
    return (
      <Tooltip content={`${names}. Try again in a little while.`}>
        <span tabIndex={0} className="inline-flex rounded-md outline-none focus-visible:ring-2 focus-visible:ring-focus">
          <Button variant="accent" size={size} disabled>
            Pay
          </Button>
        </span>
      </Tooltip>
    )
  }
  const many = choice.options.length > 1
  return (
    <div className={cn('flex flex-col gap-1.5', className)}>
      <div role={many ? 'group' : undefined} aria-label={many ? 'Pay with' : undefined} className="flex flex-wrap gap-2">
        {choice.options.map((o) => {
          const variant = o.primary || !many ? 'accent' : 'primary'
          if (!owner) {
            return o.href ? (
              <a key={o.label} href={o.href} className={buttonClass({ variant, size })}>
                {o.label}
                <ExternalLink aria-hidden="true" />
              </a>
            ) : (
              <OwnerGate key={o.label} owner={false}>
                <Button variant={variant} size={size} disabled>
                  {o.label}
                </Button>
              </OwnerGate>
            )
          }
          return (
            <Button
              key={o.label}
              variant={variant}
              size={size}
              iconEnd={<ExternalLink />}
              loading={pending !== null && pending === (o.provider ?? '')}
              disabled={pending !== null && pending !== (o.provider ?? '')}
              onClick={() => onPay(o.provider)}
            >
              {o.label}
            </Button>
          )
        })}
      </div>
      {choice.unavailable.length ? (
        <p className="text-xs text-fg-subtle">{choice.unavailable.map((u) => `${u.name} is ${u.reason}.`).join(' ')}</p>
      ) : null}
    </div>
  )
}
