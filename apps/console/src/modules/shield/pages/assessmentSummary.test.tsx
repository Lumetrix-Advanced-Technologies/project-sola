import { describe, expect, it } from 'vitest'
import { screen } from '@testing-library/react'
import type { Assessment, OrderView } from '@owletly/sdk/modules/shield'
import { fakeApi, me, renderAt } from '../../connect/test/harness'
import { Component as AssessmentDetail } from './AssessmentDetail'

const OWNER = { roles: ['owner'], permissions: ['*'] }

const SUMMARY = 'Delivery history: about 12 refused or returned out of 16 parcels with an outcome; estimated refusal risk 60%.'

const assessment = {
  id: 'a1',
  order_id: 'o1',
  contact_id: null,
  trigger: 'order',
  model_version: 'srs-2',
  score: 60,
  decision: 'advance_fee',
  decision_basis: 'score',
  probability: 0.6,
  confidence: 0.7,
  reasons: [],
  summary: SUMMARY,
  advance_fee_minor: 13000,
  amount_minor: 918000,
  currency: 'BDT',
  inputs: {
    as_of: '2026-10-18T08:08:26Z',
    phone_hmac: 'h',
    local: { dl: 0, rl: 0 },
    order: { channel: 'web', prepaid: false, currency: 'BDT', first_order: true, total_minor: 918000, amount_minor: 918000, address_quality: 1, delivery_charge_minor: 13000 },
    courier: { dc: 3, rc: 9, providers: { steadfast: { cached: true, returned: 9, delivered: 3 } } },
    derived: { D: 3.69, R: 11.94, raw: 60.19, base: 60.19, beta: 4.92, alpha: 1.08, new_customer: false },
    network: { dnet_w: 0.69, rnet_w: 2.94, suppressed: false, participation: true, k_other_merchants: 3 },
    velocity_24h: 0,
    blacklist_reports: 0,
  },
  settings_hash: 'h',
  overridden_by: null,
  override_decision: null,
  override_reason: null,
  overridden_at: null,
  created_at: '2026-10-18T08:10:00Z',
} as unknown as Assessment

const view: OrderView = { order_id: 'o1', assessment, assessments: [assessment], verification: null, voice_calls: [], advance_payments: [], shipments: [] }

// BUG-0299: reasons list only the adjustments, so the decision header says what drove a history-driven score.
describe('Assessment detail: summary', () => {
  it('shows the summary in the decision header', async () => {
    const { client } = fakeApi([
      ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...OWNER, pack: 'BD' }) } : undefined),
      ({ path }) => (path === '/v1/shield/assessments/a1' ? { body: assessment } : undefined),
      ({ path }) => (path === '/v1/shield/orders/o1' ? { body: view } : undefined),
    ])
    renderAt(<AssessmentDetail />, { path: '/shield/assessments/a1', route: '/shield/assessments/:assessmentId', client, roles: OWNER.roles })
    expect(await screen.findByText(SUMMARY)).toBeInTheDocument()
  })
})
