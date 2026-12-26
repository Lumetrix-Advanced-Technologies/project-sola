import { describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { Order } from '@owletly/sdk/modules/sales'
import type { CallScript, VerificationWithCall } from '@owletly/sdk/modules/shield'
import { fakeApi, me, renderAt } from '../../payments/test/harness'
import { Component as VerificationPage } from '../pages/Verification'
import { awaitsCall } from './ManualCall'

// D-1683 (beta plan D2): with automated voice off, staff call the customer from the review tab and mark the call.

const verification: VerificationWithCall = {
  id: 'v1',
  order_id: 'o1',
  contact_id: null,
  assessment_id: 'a1',
  decision: 'voice_confirm',
  state: 'manual_review',
  voice_attempts: 1,
  voice_attempt_base: 0,
  next_attempt_at: null,
  review_reason: 'no answer when the shop called (attempt 1 of 3): call the customer again, or approve or cancel',
  advance_due_at: null,
  advance_paid_at: null,
  outcome_reason: null,
  last_voice_outcome: 'no_answer',
  version: 3,
  created_at: '2026-12-25T06:00:00Z',
  updated_at: '2026-12-25T06:30:00Z',
  // normalised by shield (include=call), whatever form the order stores
  call: { phone: '+8801711000001', phone_local: '01711000001', tel_url: 'tel:+8801711000001' },
}

const order = {
  id: 'o1',
  number: 'SO-2026-000123',
  status: 'voice_confirming',
  customer: { name: 'Nusrat Jahan', phone: '০১৭১১-০০০০০১' },
  total_minor: 150000,
  due_minor: 150000,
  currency: 'BDT',
} as unknown as Order

const script: CallScript = {
  order_id: 'o1',
  phone: '+8801711000001',
  phone_local: '01711000001',
  tel_url: 'tel:+8801711000001',
  language: 'bn',
  turns: [
    { id: 'greeting', text: 'আসসালামু আলাইকুম। Dhaka Threads থেকে বলছি।' },
    { id: 'confirm_order', text: 'আপনি কি অর্ডারটি নিশ্চিত করছেন?' },
  ],
}

const second: VerificationWithCall = {
  ...verification,
  id: 'v2',
  order_id: 'o2',
  voice_attempts: 0,
  review_reason: 'voice calls are off: call the customer',
  call: { phone: '+8801811000002', phone_local: '01811000002', tel_url: 'tel:+8801811000002' },
}

function page(over: { order?: Partial<Order>; rows?: VerificationWithCall[] } = {}) {
  const o = { ...order, ...over.order }
  const o2 = { ...order, id: 'o2', number: 'SO-2026-000124', customer: { name: 'Rafiq Islam', phone: '01811000002' } }
  return fakeApi([
    ({ path }) => (path === '/v1/identity/me' ? { body: me({ roles: ['owner'], permissions: ['*'], pack: 'BD' }) } : undefined),
    ({ path }) => (path === '/v1/shield/verifications' ? { body: { data: over.rows ?? [verification], next_cursor: null } } : undefined),
    ({ path }) => (path === '/v1/sales/orders' ? { body: { data: [o, o2], next_cursor: null } } : undefined),
    ({ path }) => (path === '/v1/shield/orders/o1/call-script' || path === '/v1/shield/orders/o2/call-script' ? { body: script } : undefined),
    ({ method, path }) => (method === 'POST' && path === '/v1/shield/orders/o1/manual-call' ? { body: { ...verification, state: 'approved' } } : undefined),
    ({ method, path }) => (method === 'POST' && path === '/v1/shield/orders/o2/manual-call' ? { body: { ...second, state: 'approved' } } : undefined),
  ])
}

describe('the manual call queue', () => {
  it('knows which orders wait for a call', () => {
    expect(awaitsCall(order)).toBe(true)
    expect(awaitsCall({ ...order, status: 'advance_required' } as Order)).toBe(false)
  })

  it('shows the customer’s number with a tel: link, the Bangla script, and records the result', async () => {
    const user = userEvent.setup()
    const { client, calls } = page()
    renderAt(<VerificationPage />, { path: '/shield/verification?tab=review', client, roles: ['owner'] })
    const row = (await screen.findByText(/no answer when the shop called/)).closest('li')!
    // the server's normalised number, not the Bangla-digit form the order stores
    expect(await within(row).findByRole('link', { name: /01711-000001/ })).toHaveAttribute('href', 'tel:+8801711000001')
    expect(calls.some((c) => c.path.startsWith('/v1/shield/verifications?') && c.path.includes('include=call'))).toBe(true)
    await user.click(await within(row).findByRole('button', { name: 'Call and mark' }))

    const drawer = await screen.findByRole('dialog')
    expect(await within(drawer).findByRole('link', { name: '01711000001' })).toHaveAttribute('href', 'tel:+8801711000001')
    const card = within(drawer).getByRole('region', { name: 'Call script (Bangla)' })
    expect(within(card).getAllByRole('listitem').map((li) => li.textContent)).toEqual(script.turns.map((t) => t.text))
    expect(within(card).getAllByRole('listitem')[0]).toHaveAttribute('lang', 'bn')

    await user.type(within(drawer).getByLabelText(/What the customer said/), 'wants it on Friday')
    const marks = within(drawer).getByRole('group', { name: 'Mark as called' })
    expect(within(marks).getAllByRole('button').map((b) => b.textContent)).toEqual(['Confirmed', 'Declined', 'No answer'])
    await user.click(within(marks).getByRole('button', { name: 'Confirmed' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path === '/v1/shield/orders/o1/manual-call')).toBe(true))
    const post = calls.find((c) => c.method === 'POST')!
    // the attempt being marked (voice_attempts + 1) and an Idempotency-Key: a repeat is never a second call
    expect(post.body).toEqual({ result: 'confirmed', attempt: 2, note: 'wants it on Friday' })
    expect(post.headers['idempotency-key']).toBeTruthy()
    expect(calls.some((c) => c.path === '/v1/shield/orders/o1/call-script?language=bn')).toBe(true)
  })

  it('never carries a note typed for one order over to another', async () => {
    const user = userEvent.setup()
    const { client, calls } = page({ rows: [verification, second] })
    renderAt(<VerificationPage />, { path: '/shield/verification?tab=review', client, roles: ['owner'] })
    const rowA = (await screen.findByText(/no answer when the shop called/)).closest('li')!
    await user.click(await within(rowA).findByRole('button', { name: 'Call and mark' }))
    let drawer = await screen.findByRole('dialog')
    await user.type(within(drawer).getByLabelText(/What the customer said/), 'Nusrat: deliver after 5 pm')
    await user.click(within(drawer).getByRole('button', { name: 'Close' })) // closed without marking
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())

    const rowB = screen.getByText(/voice calls are off/).closest('li')!
    await user.click(within(rowB).getByRole('button', { name: 'Call and mark' }))
    drawer = await screen.findByRole('dialog')
    expect(within(drawer).getByLabelText(/What the customer said/)).toHaveValue('')
    await user.click(within(within(drawer).getByRole('group', { name: 'Mark as called' })).getByRole('button', { name: 'No answer' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path === '/v1/shield/orders/o2/manual-call')).toBe(true))
    expect(calls.find((c) => c.method === 'POST')?.body).toEqual({ result: 'no_answer', attempt: 1 })
  })

  it('reloads the order after a refused mark, so the next mark names the attempt the server expects', async () => {
    const user = userEvent.setup()
    // a colleague marked attempt 2 while this row (voice_attempts 1) was on screen
    let colleagueMarked = false
    const o2 = { ...order }
    const { client, calls } = fakeApi([
      ({ path }) => (path === '/v1/identity/me' ? { body: me({ roles: ['owner'], permissions: ['*'], pack: 'BD' }) } : undefined),
      ({ path }) =>
        path === '/v1/shield/verifications' ? { body: { data: [{ ...verification, voice_attempts: colleagueMarked ? 2 : 1 }], next_cursor: null } } : undefined,
      ({ path }) => (path === '/v1/sales/orders' ? { body: { data: [o2], next_cursor: null } } : undefined),
      ({ path }) => (path === '/v1/shield/orders/o1/call-script' ? { body: script } : undefined),
      ({ method, path, body }) => {
        if (method !== 'POST' || path !== '/v1/shield/orders/o1/manual-call') return undefined
        if ((body as { attempt: number }).attempt === 2) {
          colleagueMarked = true
          return {
            status: 409,
            body: { type: 'about:blank', title: 'Conflict', status: 409, code: 'attempt_already_marked', detail: 'attempt 2 was already recorded', meta: { voice_attempts: 2 } },
          }
        }
        return { body: { ...verification, voice_attempts: 3, state: 'manual_review' } }
      },
    ])
    renderAt(<VerificationPage />, { path: '/shield/verification?tab=review', client, roles: ['owner'] })
    const row = (await screen.findByText(/no answer when the shop called/)).closest('li')!
    await user.click(await within(row).findByRole('button', { name: 'Call and mark' }))
    const drawer = await screen.findByRole('dialog')
    const noAnswer = () => within(within(drawer).getByRole('group', { name: 'Mark as called' })).getByRole('button', { name: 'No answer' })
    await user.click(noAnswer())
    expect(await within(drawer).findByText(/already recorded, by you or a colleague/)).toBeInTheDocument()
    // the refused mark reloads the queue; the open drawer follows the fresh row
    await waitFor(() => expect(calls.filter((c) => c.path.startsWith('/v1/shield/verifications?')).length).toBeGreaterThan(1))
    await waitFor(() => expect(noAnswer()).toBeEnabled())
    await user.click(noAnswer())
    await waitFor(() => expect(calls.filter((c) => c.method === 'POST').length).toBe(2))
    expect(calls.filter((c) => c.method === 'POST').map((c) => (c.body as { attempt: number }).attempt)).toEqual([2, 3])
  })

  it('shows no call link for a row without a callable number', async () => {
    const { client } = page({ rows: [{ ...verification, call: undefined }] })
    renderAt(<VerificationPage />, { path: '/shield/verification?tab=review', client, roles: ['owner'] })
    const row = (await screen.findByText(/no answer when the shop called/)).closest('li')!
    expect(await within(row).findByText('No number that can be called')).toBeInTheDocument()
    expect(within(row).queryByRole('link', { name: /0171/ })).toBeNull()
  })

  it('offers no call for an order that no longer waits for one', async () => {
    const { client } = page({ order: { status: 'advance_required' } })
    renderAt(<VerificationPage />, { path: '/shield/verification?tab=review', client, roles: ['owner'] })
    const row = (await screen.findByText(/no answer when the shop called/)).closest('li')!
    await within(row).findByRole('button', { name: 'Decide' })
    expect(within(row).queryByRole('button', { name: 'Call and mark' })).toBeNull()
  })
})
