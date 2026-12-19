import { describe, expect, it } from 'vitest'
import { cleanup, screen } from '@testing-library/react'
import type { AdvancePayment, Assessment, OrderView, Verification } from '@owletly/sdk/modules/shield'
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

const verification = (over: Partial<Verification> = {}): Verification => ({
  id: 'v1',
  order_id: 'o1',
  contact_id: null,
  assessment_id: 'a1',
  decision: 'advance_fee',
  state: 'advance_pending',
  voice_attempts: 0,
  voice_attempt_base: 0,
  next_attempt_at: null,
  review_reason: null,
  advance_due_at: null,
  advance_paid_at: null,
  outcome_reason: null,
  last_voice_outcome: null,
  version: 1,
  created_at: '2026-10-18T08:10:00Z',
  updated_at: '2026-10-18T08:10:00Z',
  ...over,
})

const advance = (over: Partial<AdvancePayment> = {}): AdvancePayment =>
  ({
    id: 'adv1',
    verification_id: 'v1',
    order_id: 'o1',
    attempt: 1,
    rail: 'payments',
    provider: 'bkash',
    payment_attempt_id: null,
    refund_due_at: null,
    refund_due_reason: null,
    amount_minor: 8800,
    currency: 'BDT',
    mode: 'delivery_charge',
    provider_payment_id: null,
    payment_url: null,
    link_url: null,
    link_jti: null,
    status: 'initiated',
    trx_id: null,
    failure_code: null,
    paid_amount_minor: null,
    unallocated: false,
    expires_at: '2099-10-19T08:10:00Z',
    paid_at: null,
    refunded_at: null,
    refund_ref: null,
    notified_at: null,
    reminded_at: null,
    created_at: '2026-10-18T08:10:00Z',
    updated_at: '2026-10-18T08:10:00Z',
    ...over,
  }) as AdvancePayment

/** The order view `v`, on the page of its assessment `id`. */
function renderWith(v: OrderView, id = 'a1') {
  const { client } = fakeApi([
    ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...OWNER, pack: 'BD' }) } : undefined),
    ({ path }) => (path === `/v1/shield/assessments/${id}` ? { body: v.assessments.find((a) => a.id === id) ?? assessment } : undefined),
    ({ path }) => (path === '/v1/shield/orders/o1' ? { body: v } : undefined),
  ])
  renderAt(<AssessmentDetail />, { path: `/shield/assessments/${id}`, route: '/shield/assessments/:assessmentId', client, roles: OWNER.roles })
}

/** A later assessment of the order (a re-score after the order changed), with its own policy fee. */
const rescore = (id: string, fee: number, at: string, over: Partial<Assessment> = {}): Assessment => ({
  ...assessment,
  id,
  trigger: 'amended',
  advance_fee_minor: fee,
  created_at: at,
  ...over,
})

// BUG-1013: the assessment stores the policy's fee before shield caps it for the order; "Advance asked" showed that fee
// (৳130) while the customer was asked ৳88, or nothing at all when the order went to review
describe('Assessment detail: the advance asked', () => {
  it('shows the amount actually asked, with the policy’s fee it was capped from', async () => {
    renderWith({ ...view, verification: verification(), advance_payments: [advance({ attempt: 1, status: 'cancelled', amount_minor: 13000 }), advance({ id: 'adv2', attempt: 2 })] })
    const line = await screen.findByText(/^Advance asked:/)
    expect(line).toHaveTextContent('Advance asked: ৳88 (the policy’s ৳130, capped for this order), deducted from what the customer pays at the door.')
  })

  it('says nothing was asked when the order went to review, and shows the policy’s fee as such', async () => {
    renderWith({ ...view, verification: verification({ state: 'manual_review', review_reason: 'goods not ready to ship, so at most 0% may be taken in advance' }), advance_payments: [] })
    const line = await screen.findByText(/^Advance by policy:/)
    expect(line).toHaveTextContent('Advance by policy: ৳130. Nothing is asked now: see “Review because”.')
    expect(screen.queryByText(/^Advance asked:/)).toBeNull()
  })

  it('names a teammate’s amount and a prepayment for what they are', async () => {
    renderWith({ ...view, verification: verification(), advance_payments: [advance({ amount_minor: 20000, mode: 'manual' })] })
    expect(await screen.findByText(/^Advance asked:/)).toHaveTextContent('Advance asked: ৳200 (set by a teammate; the policy’s ৳130), deducted')
    cleanup()
    renderWith({ ...view, verification: verification(), advance_payments: [advance({ amount_minor: 918000, mode: 'prepayment' })] })
    expect(await screen.findByText(/^Payment asked before delivery:/)).toHaveTextContent(
      'Payment asked before delivery: ৳9,180, the whole amount due (the customer chose to pay first; the policy’s advance is ৳130).',
    )
  })

  it('an asked amount equal to the policy’s fee needs no note', async () => {
    renderWith({ ...view, verification: verification(), advance_payments: [advance({ amount_minor: 13000 })] })
    expect(await screen.findByText(/^Advance asked:/)).toHaveTextContent(/^Advance asked: ৳130, deducted from what the customer pays at the door\.$/)
  })

  // BUG-1013 (review): an advance that expired or was refunded is not taken off the cash at the door
  it('never says an expired or refunded advance is deducted at the door', async () => {
    renderWith({ ...view, verification: verification(), advance_payments: [advance({ status: 'expired' })] })
    expect(await screen.findByText(/^Advance asked:/)).toHaveTextContent('Advance asked: ৳88 (the policy’s ৳130, capped for this order). Expired: nothing is deducted at the door.')
    cleanup()
    renderWith({ ...view, verification: verification(), advance_payments: [advance({ status: 'refunded', paid_amount_minor: 8800, refunded_amount_minor: 8800 })] })
    const line = await screen.findByText(/^Advance asked:/)
    expect(line).toHaveTextContent(/Refunded since: see the advance below\.$/)
    expect(line).not.toHaveTextContent(/deducted from/)
  })

  // BUG-1013 (review): a re-score stores a new assessment and leaves the open advance alone (shield only ever lowers it,
  // from the amount it asked), so the advance belongs to the assessment the verification rests on. The re-score's page
  // said "৳130 (the policy’s ৳180, capped for this order)" and the assessment it was asked from "Advance by policy"
  it('ties the advance to the assessment it was asked from, not to a later re-score', async () => {
    const a2 = rescore('a2', 18000, '2026-10-18T09:30:00Z')
    const a3 = rescore('a3', 15000, '2026-10-18T11:00:00Z')
    const rescored: OrderView = {
      ...view,
      assessment: a3,
      assessments: [a3, a2, assessment],
      verification: verification({ assessment_id: 'a1' }),
      advance_payments: [advance({ amount_minor: 13000 })],
    }
    renderWith(rescored, 'a3')
    const latest = await screen.findByText(/^Advance asked:/)
    expect(latest).toHaveTextContent(
      'Advance asked: ৳130 (set under an earlier assessment; this assessment’s policy fee is ৳150), deducted from what the customer pays at the door.',
    )
    expect(latest).not.toHaveTextContent(/capped/)
    cleanup()
    renderWith(rescored, 'a1')
    expect(await screen.findByText(/^Advance asked:/)).toHaveTextContent(/^Advance asked: ৳130, deducted from what the customer pays at the door\.$/)
    expect(screen.getByText(/You are looking at an earlier assessment/)).toBeInTheDocument()
    cleanup()
    // a re-score in between neither asked the advance nor is the current one: only its policy fee
    renderWith(rescored, 'a2')
    expect(await screen.findByText(/^Advance by policy:/)).toHaveTextContent(/^Advance by policy: ৳180\.$/)
    expect(screen.queryByText(/^Advance asked:/)).toBeNull()
  })

  it('an advance lowered after a re-score is still the capped fee of the assessment it was asked from', async () => {
    const a2 = rescore('a2', 18000, '2026-10-18T09:30:00Z')
    // the amendment added a pre-order line: shield superseded the ৳130 with ৳88 (the not-ready cap) after the re-score
    const recapped: OrderView = {
      ...view,
      assessment: a2,
      assessments: [a2, assessment],
      verification: verification({ assessment_id: 'a1' }),
      advance_payments: [
        advance({ attempt: 1, status: 'cancelled', amount_minor: 13000 }),
        advance({ id: 'adv2', attempt: 2, amount_minor: 8800, created_at: '2026-10-18T09:30:05Z' }),
      ],
    }
    renderWith(recapped, 'a1')
    expect(await screen.findByText(/^Advance asked:/)).toHaveTextContent('Advance asked: ৳88 (the policy’s ৳130, capped for this order), deducted')
    cleanup()
    renderWith(recapped, 'a2')
    expect(await screen.findByText(/^Advance asked:/)).toHaveTextContent('Advance asked: ৳88 (set under an earlier assessment; this assessment’s policy fee is ৳180), deducted')
  })

  it('an override to an advance asks the fee of the assessment it overrode', async () => {
    const overridden = { override_decision: 'advance_fee', overridden_by: 'user:u1', override_reason: 'collect first', overridden_at: '2026-10-18T10:00:00Z' } as const
    const a2 = rescore('a2', 18000, '2026-10-18T09:30:00Z', overridden)
    const v: OrderView = {
      ...view,
      assessment: a2,
      assessments: [a2, assessment],
      // shield's override leaves the verification on the assessment it started from
      verification: verification({ assessment_id: 'a1' }),
      advance_payments: [
        advance({ attempt: 1, status: 'expired', amount_minor: 13000 }),
        advance({ id: 'adv2', attempt: 2, amount_minor: 18000, created_at: '2026-10-18T10:00:00Z' }),
      ],
    }
    renderWith(v, 'a2')
    expect(await screen.findByText(/^Advance asked:/)).toHaveTextContent(/^Advance asked: ৳180, deducted from what the customer pays at the door\.$/)
    cleanup()
    renderWith(v, 'a1')
    expect(await screen.findByText(/^Advance by policy:/)).toHaveTextContent(/^Advance by policy: ৳130\.$/)
    cleanup()
    // the override asked nothing (the order went to review): the older advance is still the first assessment's
    renderWith({ ...v, verification: verification({ assessment_id: 'a1', state: 'manual_review' }), advance_payments: [v.advance_payments[0]!] }, 'a2')
    expect(await screen.findByText(/^Advance asked:/)).toHaveTextContent(
      'Advance asked: ৳130 (set under an earlier assessment; this assessment’s policy fee is ৳180). Expired: nothing is deducted at the door.',
    )
  })

  // BUG-1013 (review): a payment made late, twice or short (unallocated), or for an order since cancelled, is owed back
  // to the customer unless the order is reinstated: it is not taken off the cash at the door
  it('never says money owed back to the customer is deducted at the door', async () => {
    const owed = 'Advance asked: ৳88 (the policy’s ৳130, capped for this order). Paid, but owed back to the customer, so nothing is deducted at the door: see the advance below.'
    renderWith({ ...view, verification: verification(), advance_payments: [advance({ status: 'paid', paid_amount_minor: 8800, unallocated: true })] })
    expect(await screen.findByText(/^Advance asked:/)).toHaveTextContent(owed)
    cleanup()
    renderWith({
      ...view,
      verification: verification({ state: 'rejected' }),
      advance_payments: [advance({ status: 'paid', paid_amount_minor: 8800, refund_due_reason: 'order cancelled: out of stock', refund_due_at: '2026-10-21T08:10:00Z' })],
    })
    expect(await screen.findByText(/^Advance asked:/)).toHaveTextContent(owed)
    cleanup()
    // paid to the order: it comes off the cash at the door
    renderWith({ ...view, verification: verification({ state: 'approved' }), advance_payments: [advance({ status: 'paid', paid_amount_minor: 8800 })] })
    expect(await screen.findByText(/^Advance asked:/)).toHaveTextContent('Advance asked: ৳88 (the policy’s ৳130, capped for this order), deducted from what the customer pays at the door.')
    cleanup()
    renderWith({ ...view, verification: verification(), advance_payments: [advance({ status: 'refunded', paid_amount_minor: 8800, refunded_amount_minor: 3200 })] })
    expect(await screen.findByText(/^Advance asked:/)).toHaveTextContent(/\. Partly refunded since: see the advance below\.$/)
  })
})
