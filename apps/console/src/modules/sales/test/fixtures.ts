import type { SalesMeta } from '@owletly/sdk/modules/sales'

/** A workspace's sales meta: a Bangladesh shop's settings (VAT, Dhaka delivery charges), `settings` over them. */
export const salesMeta = (settings: Record<string, unknown> = {}): SalesMeta =>
  ({
    statuses: [],
    transitions: {},
    channels: ['manual'],
    payment_methods: [],
    return_states: {},
    settings: {
      order_prefix: 'SO',
      delivery_charge_inside_dhaka_minor: 1_000,
      delivery_charge_outside_dhaka_minor: 1_500,
      inside_dhaka_districts: ['Dhaka'],
      free_delivery_over_minor: 0,
      vat_inclusive: true,
      default_tax_bps: 0,
      verification_mode: 'auto_approve',
      allow_manual_discounts: true,
      max_lines_per_order: 50,
      tax_regime: 'BD_VAT',
      tax_name: 'VAT',
      tax_computed: true,
      tax_warnings: [],
      ...settings,
    },
    features: { returns: true, vouchers: false },
  }) as unknown as SalesMeta
