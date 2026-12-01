import { useQueryClient } from '@tanstack/react-query'
import { useSolaQuery } from '@sola/sdk/react'
import { billing, billingKeys } from '@sola/sdk/modules/billing'

/** The subscription with banner, open invoice, entitlements and notices (starts the trial on first read). */
export function useSubscription(enabled = true) {
  return useSolaQuery(billingKeys.subscription(), (c, { signal }) => billing.getSubscription(c, { signal }), { enabled, staleTime: 60_000 })
}

export function usePlans(enabled = true) {
  return useSolaQuery(billingKeys.plans(), (c, { signal }) => billing.listPlans(c, { signal }), { enabled, staleTime: 5 * 60_000 })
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
