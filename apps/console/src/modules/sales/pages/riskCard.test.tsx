import { describe, expect, it } from 'vitest'
import { screen } from '@testing-library/react'
import type { Order } from '@owletly/sdk/modules/sales'
import type { Assessment } from '@owletly/sdk/modules/shield'
import { fakeApi, me, renderAt } from '../../connect/test/harness'
import { Component as OrderDetail } from './OrderDetail'

const OWNER = { roles: ['owner'], permissions: ['*'] }

const order = {
  id: 'o1',
  number: 'SO-2026-000152',
  status: 'advance_required',
  status_reason: 'shield: advance fee required, risk 70',
  channel: 'messenger',
  contact_id: null,
  customer: { name: 'Rafiq Islam', phone: '' },
  shipping_address: { line1: 'House 2', district: 'Dhaka' },
  delivery_zone: 'inside_dhaka',
  payment_method: 'cod',
  payment_provider: '',
  currency: 'BDT',
  vat_inclusive: true,
  items_total_minor: 198000,
  subtotal_minor: 198000,
  discount_minor: 0,
  manual_discount_minor: 0,
  voucher_discount_minor: 0,
  delivery_charge_minor: 13000,
  delivery_charge_override_minor: null,
  tax_minor: 0,
  total_minor: 211000,
  advance_paid_minor: 0,
  paid_minor: 0,
  due_minor: 211000,
  channel_due_minor: 0,
  refund_due_minor: 0,
  cod_collected_minor: 0,
  taxes: [],
  risk_score: 70,
  risk_decision: 'advance_fee',
  risk_assessment_id: 'a1',
  courier: '',
  tracking_id: '',
  reservation_ref: '',
  reservation_status: 'active',
  source: {},
  voucher_applied: false,
  voucher_redeemed: false,
  gift_product_id: null,
  invoice_id: null,
  invoice_number: '',
  notes: '',
  has_pre_order: false,
  cancel_reason: '',
  seeded: false,
  pii_erased_at: null,
  confirmed_at: '2026-12-04T12:48:00Z',
  ready_at: null,
  dispatched_at: null,
  delivered_at: null,
  refused_at: null,
  returned_at: null,
  cancelled_at: null,
  created_at: '2026-12-04T12:48:00Z',
  updated_at: '2026-12-04T12:48:00Z',
  version: 3,
  allowed_transitions: ['cancelled'],
  lines: [],
  history: [],
} as unknown as Order

const SUMMARY = 'Delivery history: 24 refused or returned out of 30 parcels with an outcome; estimated refusal risk 70%.'

function assessment(over: Partial<Assessment>): Assessment {
  return {
    id: 'a1',
    order_id: 'o1',
    contact_id: null,
    trigger: 'order',
    model_version: 'srs-2',
    score: 70,
    decision: 'advance_fee',
    decision_basis: 'score',
    probability: 0.7,
    confidence: 0.8,
    reasons: [],
    advance_fee_minor: 13000,
    amount_minor: 211000,
    currency: 'BDT',
    settings_hash: 'h',
    overridden_by: null,
    override_decision: null,
    override_reason: null,
    overridden_at: null,
    created_at: '2026-12-04T12:48:00Z',
    ...over,
  } as Assessment
}

function render(a: Assessment) {
  const { client } = fakeApi([
    ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...OWNER, pack: 'BD' }) } : undefined),
    ({ path }) => (path === '/v1/sales/orders/o1' ? { body: order } : undefined),
    ({ path }) => (path === '/v1/shield/assessments/a1' ? { body: a } : undefined),
  ])
  renderAt(<OrderDetail />, { path: '/sales/orders/o1', route: '/sales/orders/:orderId', client, roles: OWNER.roles })
}

// BUG-0299: a history-driven score has no reasons (they list only adjustments); the risk card explains it with the
// assessment's summary instead of "No individual reasons were recorded".
describe('Order detail: risk check', () => {
  it('explains a score without reasons with the summary', async () => {
    render(assessment({ summary: SUMMARY }))
    expect(await screen.findByText(SUMMARY)).toBeInTheDocument()
    expect(screen.queryByText(/No individual reasons were recorded/)).toBeNull()
  })

  it('shows the summary above the adjustments when there are some', async () => {
    render(
      assessment({
        summary: `${SUMMARY} Adjusted for poor address (+5).`,
        reasons: [{ code: 'POOR_ADDRESS', points: 5, detail: 'Address is incomplete' }],
      }),
    )
    const summary = await screen.findByText(/estimated refusal risk 70%\. Adjusted for poor address/)
    const reason = screen.getByText('Address is incomplete')
    expect(summary.compareDocumentPosition(reason) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('keeps the old sentence for a server that sends no summary', async () => {
    render(assessment({}))
    expect(await screen.findByText('No individual reasons were recorded for this score.')).toBeInTheDocument()
  })
})
