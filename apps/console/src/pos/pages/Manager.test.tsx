import { describe, expect, it } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router'
import { OwletlyProvider, createOwletlyQueryClient } from '@owletly/sdk/react'
import type { SaleInput } from '@owletly/sdk/modules/pos'
import { ToastProvider } from '@owletly/ui'
import { fakeApi, fakeAuth, me, type Handler } from '../../modules/connect/test/harness'
import { memoryStore, type PosStore } from '../lib/db'
import { enqueue, queued, type QueuedSale } from '../lib/queue'
import type { LocalReceipt } from '../lib/receipt'
import { ME, REG, REGISTER, SESSION, BRANCH, seedTill } from '../test/fixtures'
import { ME_KEY, TillProvider } from '../till'
import { Component as Manager } from './Manager'

// Sold offline yesterday and refused when it was sent: the manager rings it up again in today's session.
const SOLD = '2026-12-24T04:00:00Z'
const CASHIER = ['pos.session.manage', 'pos.sale.create', 'stock.read']
const MANAGER = ['pos.register.manage', 'pos.session.manage', 'pos.sale.create', 'stock.read']

async function heldSale(store: PosStore, code: string): Promise<QueuedSale> {
  const input: SaleInput = {
    client_id: 'held-1',
    session_id: 's0',
    sold_at: SOLD,
    lines: [{ product_id: 'pnj', qty: '1', unit_price_minor: 245_000 }],
    payments: [{ method: 'cash', amount_minor: 245_000 }],
  }
  const q = await enqueue(store, REG, input, () => ({ number: 'MIR-1-PGGGG-00001', soldAt: SOLD, totalMinor: 245_000, currency: 'BDT' }) as unknown as LocalReceipt, [])
  return store.update<QueuedSale>('queue', q.key, (cur) => ({ ...cur!, status: 'held', attempts: 1, error: { status: 422, code, detail: code } }))
}

// Rung up offline as a cash memo, synced after the branch's BIN was added: the server keeps the printed seller and flags it.
const PRINTED_BEFORE_BIN = { id: 'sale-memo', number: 'MIR-1-000005', sold_at: SOLD, total_minor: 120_000, currency: 'BDT', seller_differs: true }

function renderManager(store: PosStore, permissions: string[]) {
  const posted: SaleInput[] = []
  const handlers: Handler[] = [
    ({ path }) => (path === '/v1/identity/me' ? { body: me({ roles: ['branch_manager'], permissions, pack: 'BD', branch_ids: ['b-main'] }) } : undefined),
    ({ path }) => (path === `/v1/pos/registers/${REG}` ? { body: REGISTER } : undefined),
    ({ path }) => (path === '/v1/pos/sessions/s1' ? { body: SESSION } : undefined),
    ({ path }) => (path === '/v1/stock/branches/b-main' ? { body: BRANCH } : undefined),
    ({ path, method, url }) =>
      method === 'GET' && path === '/v1/pos/sales'
        ? { body: { data: url.searchParams.get('seller_differs') === 'true' ? [PRINTED_BEFORE_BIN] : [], next_cursor: null } }
        : undefined,
    ({ method, path, body }) => {
      if (method !== 'POST' || path !== `/v1/pos/registers/${REG}/sales`) return undefined
      posted.push(body as SaleInput)
      return { status: 201, body: { id: 'sale-held-1', number: 'MIR-1-000007', late: false, oversold: false, total_minor: 245_000 } }
    },
  ]
  const api = fakeApi(handlers)
  render(
    <MemoryRouter initialEntries={['/pos/r/r1/manager']}>
      <OwletlyProvider client={api.client} auth={fakeAuth(['branch_manager'])} queryClient={createOwletlyQueryClient()}>
        <ToastProvider>
          <TillProvider registerId={REG} store={store} refreshEveryMs={0}>
            <Manager />
          </TillProvider>
        </ToastProvider>
      </OwletlyProvider>
    </MemoryRouter>,
  )
  return posted
}

async function setup(permissions: string[], code: string) {
  const store = memoryStore()
  await seedTill(store)
  await store.put('kv', ME_KEY, { ...ME, permissions })
  await heldSale(store, code)
  return { store, posted: renderManager(store, permissions) }
}

describe('the manager re-rings a held sale (B4, D-1680)', () => {
  it('a branch manager rings it up again in the open session at the price the customer paid', async () => {
    const user = userEvent.setup()
    const { store, posted } = await setup(MANAGER, 'sold_outside_session')
    const held = await screen.findByRole('listitem', { name: 'Held sale MIR-1-PGGGG-00001' })
    await user.click(within(held).getByRole('button', { name: 'Ring up again at the price paid' }))
    await waitFor(() => expect(posted).toHaveLength(1))
    expect(posted[0]).toMatchObject({ client_id: 'held-1', session_id: 's1', priced_at: SOLD, provisional_number: 'MIR-1-PGGGG-00001' })
    expect(Date.parse(posted[0]!.sold_at!)).toBeGreaterThan(Date.parse(SOLD))
    expect(posted[0]!.notes).toBe(`Offline sale of ${SOLD}, recorded again by the manager`)
    await waitFor(async () => expect(await queued(store, REG)).toEqual([]))
  })

  it('a cashier re-rings it priced now (an earlier price is the branch manager’s)', async () => {
    const user = userEvent.setup()
    const { posted } = await setup(CASHIER, 'sold_outside_session')
    const held = await screen.findByRole('listitem', { name: 'Held sale MIR-1-PGGGG-00001' })
    expect(within(held).queryByRole('button', { name: 'Ring up again at the price paid' })).toBeNull()
    await user.click(within(held).getByRole('button', { name: 'Ring up again in the open session' }))
    await waitFor(() => expect(posted).toHaveLength(1))
    expect(posted[0]).toMatchObject({ client_id: 'held-1', session_id: 's1' })
    expect(posted[0]!.priced_at).toBeUndefined()
  })

  it('a sale held as sold too long ago is re-rung priced now, even by the manager (the server would refuse the old price)', async () => {
    const user = userEvent.setup()
    const { posted } = await setup(MANAGER, 'sold_too_long_ago')
    const held = await screen.findByRole('listitem', { name: 'Held sale MIR-1-PGGGG-00001' })
    expect(within(held).queryByRole('button', { name: 'Ring up again at the price paid' })).toBeNull()
    await user.click(within(held).getByRole('button', { name: 'Ring up again in the open session' }))
    await waitFor(() => expect(posted).toHaveLength(1))
    expect(posted[0]!.priced_at).toBeUndefined()
  })

  it('a sale held for a TrxID already recorded can only be given up (B5: a resend would send the same TrxID)', async () => {
    const user = userEvent.setup()
    const { store, posted } = await setup(MANAGER, 'reference_taken')
    const held = await screen.findByRole('listitem', { name: 'Held sale MIR-1-PGGGG-00001' })
    expect(within(held).getByText(/TrxID is already recorded for another sale/)).toBeInTheDocument()
    expect(within(held).getByText(/give this one up and sell it again with the right TrxID/)).toBeInTheDocument()
    expect(within(held).queryByRole('button', { name: 'Send again' })).toBeNull()
    expect(within(held).queryByRole('button', { name: /Ring up again/ })).toBeNull()
    await user.click(within(held).getByRole('button', { name: 'Give up' }))
    await user.click(await screen.findByRole('button', { name: 'Give it up' }))
    await waitFor(async () => expect(await queued(store, REG)).toEqual([]))
    expect(posted).toEqual([])
  })

  it('a sale held for another reason can still be sent again as it was', async () => {
    const user = userEvent.setup()
    const { posted } = await setup(MANAGER, 'insufficient_stock')
    const held = await screen.findByRole('listitem', { name: 'Held sale MIR-1-PGGGG-00001' })
    await user.click(within(held).getByRole('button', { name: 'Send again' }))
    await waitFor(() => expect(posted).toHaveLength(1))
    expect(posted[0]).toMatchObject({ client_id: 'held-1', session_id: 's0', sold_at: SOLD })
  })

  it('a late sale held while the till account is not books’ cash account says what to set, and is sent again as it was (BUG-1320)', async () => {
    const user = userEvent.setup()
    const { posted } = await setup(MANAGER, 'till_account_mismatch')
    const held = await screen.findByRole('listitem', { name: 'Held sale MIR-1-PGGGG-00001' })
    expect(within(held).getByText(/is not books’ account of cash payments/)).toBeInTheDocument()
    await user.click(within(held).getByRole('button', { name: 'Send again' }))
    await waitFor(() => expect(posted).toHaveLength(1))
    expect(posted[0]).toMatchObject({ client_id: 'held-1', session_id: 's0', sold_at: SOLD })
  })
})

describe('the manager sees what the server flagged (D-1680, B9)', () => {
  it('lists the sales whose receipt shows the branch as it was when the till printed it', async () => {
    await setup(MANAGER, 'insufficient_stock')
    const list = (await screen.findByRole('heading', { name: 'Receipt shows the branch as it was (server)' })).closest('section')!
    await waitFor(() => expect(within(list as HTMLElement).getByText(/MIR-1-000005/)).toBeInTheDocument())
    expect(screen.queryAllByText(/MIR-1-000005/)).toHaveLength(1) // in that list only
  })
})
