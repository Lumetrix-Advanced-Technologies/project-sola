import { useOwletlyQuery } from '@owletly/sdk/react'
import { payments, paymentsKeys, type PaymentProvider } from '@owletly/sdk/modules/payments'

/** Providers with pack availability, enablement, readiness and mode. */
export function useProviders() {
  return useOwletlyQuery(paymentsKeys.providers(), (c, { signal }) => payments.listProviders(c, { signal }), { staleTime: 60_000 })
}

/** Only what the workspace's country pack offers (the pack default first, as the server orders them). */
export function availableProviders(list: readonly PaymentProvider[] | undefined): PaymentProvider[] {
  return (list ?? []).filter((p) => p.available)
}

/** Providers the country pack offers that Owletly's operations team has paused for this shop (an operator override, BUG-0481). */
export function withheldProviders(list: readonly PaymentProvider[] | undefined): PaymentProvider[] {
  return (list ?? []).filter((p) => !p.available && (p.reason as string | undefined) === 'operator_override')
}

export function usePaymentSettings(enabled = true) {
  return useOwletlyQuery(paymentsKeys.settings(), (c, { signal }) => payments.getSettings(c, { signal }), { staleTime: 60_000, enabled })
}
