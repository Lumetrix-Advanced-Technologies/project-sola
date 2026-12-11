import { useQueryClient } from '@tanstack/react-query'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { billing, billingKeys, type BillingProvider, type Invoice, type Subscription } from '@owletly/sdk/modules/billing'
import { useToast } from '@owletly/ui'
import { problemMessage } from '../../payments/lib/problem'
import { payChoice, providerProblemText } from './pay'

/** The subscription with banner, open invoice, entitlements and notices (starts the trial on first read). */
export function useSubscription(enabled = true) {
  return useOwletlyQuery(billingKeys.subscription(), (c, { signal }) => billing.getSubscription(c, { signal }), { enabled, staleTime: 60_000 })
}

export function usePlans(enabled = true) {
  return useOwletlyQuery(billingKeys.plans(), (c, { signal }) => billing.listPlans(c, { signal }), { enabled, staleTime: 5 * 60_000 })
}

/** The module catalogue in the workspace's currency, with its current modules (per-module billing, P2a). */
export function useModuleCatalog(enabled = true) {
  return useOwletlyQuery(billingKeys.catalog(), (c, { signal }) => billing.getCatalog(c, { signal }), { enabled, staleTime: 5 * 60_000, retry: false })
}

/** Refunds Owletly owes or made to this workspace (duplicate payments, P2-09). */
export function useBillingRefunds(enabled = true) {
  return useOwletlyQuery(billingKeys.refunds(), (c, { signal }) => billing.listRefunds(c, { signal }), { enabled, staleTime: 60_000 })
}

/** Refetch everything billing shows (after a plan change, payment return or dismissal). */
export function useRefreshBilling() {
  const qc = useQueryClient()
  return () => qc.invalidateQueries({ queryKey: billingKeys.all })
}

/** Send the browser to a provider page (bKash, Stripe Checkout, the Stripe portal or the simulator's TEST page). */
export function goTo(url: string) {
  window.location.assign(url)
}

/**
 * Open (or resume) the payment of an open invoice with the payer's choice of wallet (Bangladesh: bKash or Nagad)
 * and leave for its page. `pending` is the provider being opened ('' on the card rail) so only that button spins.
 */
export function usePayInvoice(sub?: Pick<Subscription, 'pay_providers'> | null) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const m = useOwletlyMutation((c, v: { invoice: Invoice; provider?: BillingProvider }) => billing.payInvoice(c, v.invoice.id, { provider: v.provider }), {
    onSuccess: (r) => {
      if (r.next_action.type === 'redirect' && r.next_action.url) goTo(r.next_action.url)
      else {
        void qc.invalidateQueries({ queryKey: billingKeys.all })
        toast({ tone: 'ok', title: 'Nothing to pay', description: 'This invoice is already settled.' })
      }
    },
    onError: (e, v) =>
      toast({
        tone: 'down',
        title: 'Could not open the payment page',
        description: providerProblemText(e.code, v.provider, payChoice(v.invoice, sub)) ?? problemMessage(e),
      }),
  })
  const pending: BillingProvider | '' | null = m.isPending ? (m.variables?.provider ?? '') : null
  return { pay: (invoice: Invoice, provider?: BillingProvider) => m.mutate({ invoice, provider }), pending, error: m.error }
}
