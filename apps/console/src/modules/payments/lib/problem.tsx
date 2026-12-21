import type { ReactNode } from 'react'
import { CircleX, RotateCw, WifiOff } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { Button, cn } from '@owletly/ui'

/** Problem codes of the payments and billing APIs, in words the merchant can act on. */
export const PROBLEM_TEXT: Record<string, string> = {
  // payments
  provider_unavailable: 'This payment provider is not offered in your country.',
  provider_disabled: 'This payment provider is switched off right now. Payments already started still finish.',
  provider_not_ready: 'This payment provider is not set up yet.',
  refund_exceeds_captured: 'That is more than is left to refund on this payment.',
  payment_not_refundable: 'This payment cannot be refunded (nothing was paid, or it is already refunded).',
  refund_in_progress: 'A refund for this payment is still being processed. Wait for it to finish, then try again.',
  refunds_disabled: 'Refunds are paused by the Owletly operations team. Try again later.',
  amount_mismatch: 'The amount does not match the order. Reload the order and try again.',
  nothing_due: 'Nothing is left to pay on this order.',
  idempotency_key_reused: 'This request was already sent with different details. Close the dialog and start again.',
  card_data_rejected: 'Card numbers cannot be typed into Owletly. Remove the number and try again.',
  setting_operator_only: 'Only the Owletly operations team can change this setting.',
  setting_global_only: 'Only the Owletly operations team can change this setting.',
  refund_not_manual_pending: 'This refund is not waiting for a manual confirmation any more. Reload the payment.',
  refund_outside_owletly: 'Nagad has no refund API: refund it in the Nagad merchant panel, then confirm it here with its reference.',
  refund_window_closed: 'bKash refunds only within 60 days of the payment. Refund this one outside Owletly.',
  refund_failed: 'The provider refused the refund. Check the payment in the provider’s merchant panel, then try again later.',
  insufficient_provider_balance: 'Your bKash merchant account’s collection balance is too low for this refund (bKash pays refunds from it). Add funds to it, then refund again.',
  // billing
  subscription_unpaid: 'Pay the open invoice first, then change the plan.',
  nothing_to_cancel: 'There is no paid plan to cancel.',
  subscription_ended: 'This subscription has ended. Choose a plan to start again.',
  invoice_not_open: 'This invoice is no longer open.',
  plan_not_available: 'This plan is not sold in your billing currency.',
  portal_not_available: 'The card portal is not available for this workspace yet.',
  recurring_not_supported: 'Automatic renewal is not available on this payment method.',
  invoice_collected_by_provider: 'Stripe collects this invoice automatically. Update your card in the Stripe portal.',
  billing_settings_invalid: 'Billing is being reconfigured by the Owletly team. Nothing was charged. Try again later.',
  // BUG-0438: this session cannot reach billing any more; a new sign-in gives the owner the pay link
  tenant_suspended: 'This workspace is suspended for non-payment. Its owner can sign in again to get the link to pay the open invoice, which reactivates it at once.',
  tax_profile_required: 'Your tax invoice needs your business details first. Add them under Plan & billing, then try again.',
  tax_review_required: 'Owletly support reviews your tax declarations before this purchase. You will get an email when it is done.',
  billing_country_locked: 'Your workspace’s country cannot be billed this way. Contact Owletly support.',
  payment_amount_over_limit: 'This invoice is above the wallet’s payment limit. Try the other wallet, or contact Owletly support.',
  payment_provider_unavailable: 'No payment method can collect right now. Try again in a little while.',
  vds_not_applicable: 'This invoice was not issued with VAT deducted at source.',
  tax_unavailable: 'Tax could not be calculated right now, so no invoice was issued. Try again in a little while.',
  // per-module billing (2026-12-07)
  plan_managed_by_owletly: 'Your workspace is on a plan Owletly’s team manages (the alpha), so nothing is charged. Ask them to change your plans or modules.',
  interval_change_at_renewal: 'Monthly or yearly can change only when your current period renews. Keep the same billing period for now.',
  module_not_available: 'That module is not sold yet.',
  module_not_optional: 'Only free modules can be switched off.',
  currency_not_offered: 'Modules are not priced in your billing currency yet. Contact Owletly support.',
  catalog_not_configured: 'The module prices are being set up by Owletly’s team. Nothing was charged. Try again later.',
  choose_modules: 'Pick your modules instead: Owletly now bills each module separately.',
  plan_not_offered: 'This plan is no longer sold. Pick your modules instead.',
  modules_not_on_card_contingency: 'Modules cannot be bought by card from Bangladesh. Pay with bKash or Nagad.',
  payment_declined: 'Your card was declined, so nothing changed. Update the card in the Stripe portal and try again.',
  stripe_link_disabled: 'Linking an existing Stripe account is switched off for now. Create a new Stripe account instead, or try later.',
  // product plans and action tokens (2026-12-11: the founders approved the prices, D-1130)
  tiers_not_on_sale: 'Owletly is revising its prices, so plans cannot be bought right now. Nothing was charged; a token pack still works.',
  tiers_by_card_not_offered: 'Plans are paid with bKash or Nagad in Bangladesh. Pick one of them.',
  tiers_and_modules: 'Pick product plans or modules, not both.',
  tokens_not_metered: 'Action tokens are not in use for your workspace yet, so packs are not on sale. Nothing was charged.',
  pricing_not_approved: 'Owletly is revising its prices, so token packs cannot be bought right now. Nothing was charged.',
  pack_used: 'Some of this pack’s tokens were already used, so it can no longer be refunded on request.',
  // no number here: the window is the catalogue's, and the Tokens page says it (packRefundWindowPassedText, BUG-1055)
  refund_window_passed: 'The time to ask for a refund of this pack has passed.',
  pack_refund_not_offered: 'Refunds of unused packs on request are not offered right now. Contact Owletly support.',
  not_a_pack: 'Only a token pack you bought can be refunded this way.',
  vds_refund_manual: 'This pack was paid with VAT deducted at source, so Owletly support refunds it by hand. Contact them.',
  pack_refund_requested: 'A refund of this pack is already on its way.',
  invoice_not_paid: 'This pack’s invoice is not paid yet, so there is nothing to refund.',
}

/** Plain sentence for a problem+json error. */
export function problemMessage(error: unknown): string {
  if (error instanceof ProblemError) {
    if (error.isNetwork) return 'Could not reach Owletly. Check the connection, then try again.'
    if (PROBLEM_TEXT[error.code]) return PROBLEM_TEXT[error.code]!
    if (error.status === 503 && error.code === 'module_killed') return 'This area is paused by the Owletly operations team. Nothing is lost; try again later.'
    if (error.status === 403) return 'Your role cannot do this. Ask the workspace owner for access.'
    if (error.status === 404) return 'This record does not exist in this workspace.'
    if (error.status >= 500) return 'Owletly is not answering right now. Try again in a minute.'
    return error.detail || error.title
  }
  return error instanceof Error ? error.message : String(error)
}

/** Field-error lookup for forms: exact dotted path first, then by prefix. */
export function fieldError(error: unknown, ...fields: string[]): string | undefined {
  if (!(error instanceof ProblemError)) return undefined
  const map = error.fieldErrors()
  for (const f of fields) if (map[f]) return sentence(map[f])
  for (const f of fields) {
    const k = Object.keys(map).find((key) => key.startsWith(`${f}.`) || key.startsWith(`${f}[`))
    if (k) return sentence(map[k])
  }
  return undefined
}

function sentence(s: string | undefined): string | undefined {
  return s ? s.charAt(0).toUpperCase() + s.slice(1) : s
}

/** Inline error block: the plain sentence, the HTTP status and code (quoted to support) and a retry. */
export function ProblemNotice({
  error,
  title,
  onRetry,
  className,
  compact,
}: {
  error: unknown
  title?: ReactNode
  onRetry?: () => void
  className?: string
  compact?: boolean
}) {
  const p = error instanceof ProblemError ? error : null
  const Icon = p?.isNetwork ? WifiOff : CircleX
  const message = problemMessage(error)
  const fields = p?.errors.filter((e) => e.field && e.field !== '$') ?? []
  return (
    <div role="alert" className={cn('flex gap-3 rounded-lg border border-down/25 bg-down/6 text-sm', compact ? 'px-3 py-2' : 'px-4 py-3', className)}>
      <Icon className="mt-0.5 size-4 shrink-0 text-down" aria-hidden="true" />
      <div className="min-w-0 flex-1">
        <p className="font-medium text-fg">{title ?? message}</p>
        {title ? <p className="mt-0.5 text-fg-muted">{message}</p> : null}
        {fields.length ? (
          <ul className="mt-1.5 list-disc space-y-0.5 pl-4 text-fg-muted">
            {fields.map((f) => (
              <li key={f.field + f.code}>{f.message}</li>
            ))}
          </ul>
        ) : null}
        {p && !compact ? (
          <p className="mt-1 text-xs text-fg-subtle">
            {p.status ? `HTTP ${p.status}` : 'No response'}
            {p.code ? `, ${p.code}` : ''}
          </p>
        ) : null}
      </div>
      {onRetry ? (
        <Button size="sm" variant="ghost" icon={<RotateCw />} onClick={onRetry} className="-my-0.5 shrink-0">
          Retry
        </Button>
      ) : null}
    </div>
  )
}
