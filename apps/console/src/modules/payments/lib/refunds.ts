import type { PaymentRefund } from '@owletly/sdk/modules/payments'

/**
 * The provider's reference of a confirmed manual refund (Nagad): `external_ref` per the SDK, sent since 2026-12-12;
 * servers before that sent it only as `provider_refund_id`.
 */
export function manualRef(r: Pick<PaymentRefund, 'origin' | 'external_ref' | 'provider_refund_id'>): string | undefined {
  return r.external_ref || (r.origin === 'manual' ? r.provider_refund_id : undefined) || undefined
}
