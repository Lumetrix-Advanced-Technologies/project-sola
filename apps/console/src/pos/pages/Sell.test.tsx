import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter, Route, Routes } from 'react-router'
import { OwletlyProvider, createOwletlyQueryClient } from '@owletly/sdk/react'
import type { SaleInput } from '@owletly/sdk/modules/pos'
import { ToastProvider } from '@owletly/ui'
import { fakeApi, fakeAuth, me, type Handler } from '../../modules/connect/test/harness'
import { memoryStore, type PosStore } from '../lib/db'
import { setPosLang } from '../lib/i18n'
import { connectPrinter, resetPrinterForTests, savePrinterSettings, type UsbDevice } from '../lib/printer'
import { queued, type QueuedSale } from '../lib/queue'
import { TillProvider } from '../till'
import { BRANCH, PANJABI, PRICING, REG, REGISTER, SESSION, seedTill } from '../test/fixtures'
import { TillFrame, staleHours } from './TillLayout'
import { SaleScreen } from './Sell'

/** The fake core of a till: the register, its session and branch, an unchanged catalogue, and sales by `sell`. */
function core(sell: Handler, register = REGISTER): Handler[] {
  return [
    ({ path }) => (path === '/v1/identity/me' ? { body: me({ roles: ['cashier'], permissions: ['pos.*', 'stock.read'], pack: 'BD' }) } : undefined),
    ({ path }) => (path === `/v1/pos/registers/${REG}` ? { body: register } : undefined),
    ({ path }) => (path === '/v1/pos/sessions/s1' ? { body: SESSION } : undefined),
    ({ path }) => (path === '/v1/stock/branches/b-main' ? { body: BRANCH } : undefined),
    ({ path }) =>
      path === `/v1/pos/registers/${REG}/catalogue`
        ? { body: { register_id: REG, branch_id: 'b-main', warehouse_id: 'w-main', currency: 'BDT', as_of: '2026-12-25T05:00:00Z', full: false, pricing: PRICING, data: [], stock: [], next_cursor: null } }
        : undefined,
    ({ path, method, ...rest }) => (method === 'POST' && path === `/v1/pos/registers/${REG}/sales` ? sell({ path, method, ...rest }) : undefined),
  ]
}

const recorded: Handler = ({ body }) => {
  const b = body as SaleInput
  return { status: 201, body: { id: `sale-${b.client_id}`, number: 'MIR-1-000001', late: false, oversold: false, total_minor: 0 } }
}
const offline: Handler = () => {
  throw new TypeError('Failed to fetch')
}

function renderSale(store: PosStore, handlers: Handler[]) {
  const api = fakeApi(handlers)
  render(
    <MemoryRouter initialEntries={['/pos/r/r1']}>
      <OwletlyProvider client={api.client} auth={fakeAuth(['cashier'])} queryClient={createOwletlyQueryClient()}>
        <ToastProvider>
          <TillProvider registerId={REG} store={store} refreshEveryMs={0}>
            <SaleScreen />
          </TillProvider>
        </ToastProvider>
      </OwletlyProvider>
    </MemoryRouter>,
  )
  return api
}

const sales = (calls: ReturnType<typeof fakeApi>['calls']) => calls.filter((c) => c.method === 'POST' && c.path === `/v1/pos/registers/${REG}/sales`)

/** A keyboard-wedge scanner types the code and Enter outside any field (a few ms apart). */
function scan(code: string) {
  for (const key of [...code, 'Enter']) fireEvent.keyDown(document.body, { key })
}

afterEach(() => {
  vi.restoreAllMocks()
  resetPrinterForTests()
  act(() => setPosLang('en'))
  window.localStorage.clear()
})

describe('the sale screen (owlERP POS app, B4)', () => {
  it('rings a sale up by search, scan and quantity, totals it with the VAT split, takes cash with change and prints the receipt', async () => {
    const user = userEvent.setup()
    const store = memoryStore()
    await seedTill(store)
    const { calls } = renderSale(store, core(recorded))
    const search = await screen.findByRole('textbox', { name: 'Search by name, SKU or barcode' })
    await user.type(search, 'panj')
    await user.keyboard('{Enter}')
    const cart = screen.getByRole('list', { name: 'Cart' })
    expect(within(cart).getByText('Eid Panjabi')).toBeInTheDocument()

    // the scanner: the same panjabi again, from outside the search box
    search.blur()
    scan('8941000000017')
    await waitFor(() => expect(screen.getByRole('textbox', { name: 'Quantity of Eid Panjabi' })).toHaveValue('2'))
    // "2*" then a code adds two
    await user.type(search, '2*cap-1{Enter}')
    expect(screen.getByRole('textbox', { name: 'Quantity of Tupi cap' })).toHaveValue('2')

    // 2 × 2,450 (15 % VAT inclusive) + 2 × 150 (0 %): the Mushak-6.3 split for a branch with a BIN
    expect(screen.getByTestId('total')).toHaveTextContent('৳5,200.00')
    const totals = screen.getByLabelText('Totals')
    expect(within(totals).getByText('VAT 15% on ৳4,260.87')).toBeInTheDocument()

    await user.keyboard('{F9}')
    const pay = await screen.findByRole('dialog', { name: 'Pay ৳5,200.00' })
    const cash = within(pay).getByRole('textbox', { name: 'Cash handed over' })
    await user.clear(cash)
    await user.type(cash, '6000')
    expect(within(pay).getByTestId('change')).toHaveTextContent('৳800.00')
    // the bKash option shows the register's own number: the customer pays the merchant, never Owletly (D-1679)
    await user.click(within(pay).getByRole('radio', { name: 'bKash (your QR)' }))
    expect(within(pay).getByText('01712345678')).toBeInTheDocument()
    expect(within(pay).getByRole('img', { name: 'Your bKash merchant QR' })).toBeInTheDocument()
    expect(within(pay).getByRole('button', { name: 'Complete sale' })).toBeDisabled() // over the total and no TrxID
    await user.click(within(pay).getByRole('radio', { name: 'Cash' }))
    await user.click(within(pay).getByRole('button', { name: 'Complete sale' }))

    const receipt = await screen.findByRole('dialog', { name: /Sale MIR-1-000001 recorded|Sale saved on the till/ })
    await waitFor(() => expect(sales(calls)).toHaveLength(1))
    const body = sales(calls)[0]!.body as SaleInput
    expect(body).toMatchObject({
      session_id: 's1',
      discount_minor: 0,
      lines: [
        { product_id: 'pnj', qty: '2', unit_price_minor: 245_000, discount_minor: 0 },
        { product_id: 'cap', qty: '2', unit_price_minor: 15_000, discount_minor: 0 },
      ],
      payments: [{ method: 'cash', amount_minor: 600_000 }],
    })
    expect(body.client_id).toMatch(/^[0-9a-f-]{36}$/)
    expect(Date.parse(body.sold_at!)).not.toBeNaN()
    // the seller block the till printed from its copy of the branch goes with the sale (B9)
    expect(body.seller).toMatchObject({ branch: 'Dhaka Mirpur', address: BRANCH.address, bin: '004512789-0101', trade_licence: 'TRAD/DNCC/045812/2026' })
    expect(within(receipt).getByText('VAT invoice (Mushak-6.3)')).toBeInTheDocument()
    expect(within(receipt).getAllByText('৳800.00').length).toBeGreaterThan(0) // the change
    const print = vi.spyOn(window, 'print').mockImplementation(() => {})
    await user.click(within(receipt).getByRole('button', { name: 'Print receipt' }))
    expect(print).toHaveBeenCalledOnce()
    await waitFor(() => expect(screen.getByRole('dialog', { name: 'Sale MIR-1-000001 recorded' })).toBeInTheDocument())
    expect(await queued(store, REG)).toEqual([])
  })

  it('refuses to sell past the last synced stock on a register that does not sell past its stock', async () => {
    const user = userEvent.setup()
    const store = memoryStore()
    await seedTill(store)
    const { calls } = renderSale(store, core(recorded))
    const search = await screen.findByRole('textbox', { name: 'Search by name, SKU or barcode' })
    await user.type(search, '4*PNJ-40{Enter}') // 4, and the till last saw 3
    expect(screen.getByText('Only 3 left at the last sync.')).toBeInTheDocument()
    expect(screen.getByRole('alert')).toHaveTextContent('This register does not sell past its stock')
    expect(screen.getByRole('button', { name: /^Pay/ })).toBeDisabled()
    await user.keyboard('{F9}')
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(sales(calls)).toHaveLength(0)
  })

  it('on a register that sells past its stock, the cashier confirms and the queued sale is flagged to the manager (offline too)', async () => {
    const user = userEvent.setup()
    const store = memoryStore()
    const allow = { ...REGISTER, allow_negative: true }
    await seedTill(store, { register: allow })
    renderSale(store, core(offline, allow))
    const search = await screen.findByRole('textbox', { name: 'Search by name, SKU or barcode' })
    await user.type(search, '4*PNJ-40{Enter}')
    expect(screen.getByText('Only 3 left at the last sync: selling more is flagged to the manager.')).toBeInTheDocument()
    const pay = screen.getByRole('button', { name: /^Pay/ })
    expect(pay).toBeDisabled()
    await user.click(screen.getByRole('checkbox', { name: 'Sell past the last synced stock: the manager will see this sale' }))
    expect(pay).toBeEnabled()
    await user.click(pay)
    await user.click(within(await screen.findByRole('dialog', { name: /^Pay/ })).getByRole('button', { name: 'Complete sale' }))
    // the server cannot be reached: the sale waits on the till, with its provisional receipt and the flag
    const receipt = await screen.findByRole('dialog', { name: 'Sale saved on the till' })
    expect(within(receipt).getByText('Offline receipt: the sale is recorded when the till syncs, and keeps this provisional number.')).toBeInTheDocument()
    // <code>-P<this device>-<sequence>: two devices of one register never print the same number
    expect(within(receipt).getByText(/^MIR-1-P[0-9A-Z]{4}-00001$/)).toBeInTheDocument()
    await waitFor(async () => expect((await queued(store, REG)).map((q) => [q.status, q.oversold, q.attempts])).toEqual([['pending', ['pnj'], 1]]))
    const [q] = await queued(store, REG)
    expect(q!.input.provisional_number).toBe(q!.receipt.number) // the server keeps it with the sale
    // and the seller block it printed: the sale keeps it, so a reprint after the branch changed is this receipt (B9)
    expect(q!.input.seller).toEqual({ name: q!.receipt.seller.name, branch: 'Dhaka Mirpur', address: BRANCH.address, bin: '004512789-0101',
      trade_licence: 'TRAD/DNCC/045812/2026', phone: '+8801711000001' })
    expect(q!.receipt.seller.bin).toBe(q!.input.seller!.bin)
  })

  it('a sale the server refuses is held: no receipt can be printed for it (it is not in the books)', async () => {
    const user = userEvent.setup()
    const store = memoryStore()
    await seedTill(store)
    const refused: Handler = () => ({
      status: 422,
      body: { type: 'urn:owletly:problem:insufficient_stock', title: 'Unprocessable', status: 422, code: 'insufficient_stock', detail: 'not enough stock' },
    })
    renderSale(store, core(refused))
    const search = await screen.findByRole('textbox', { name: 'Search by name, SKU or barcode' })
    await user.type(search, 'PNJ-40{Enter}')
    await user.keyboard('{F9}')
    await user.click(within(await screen.findByRole('dialog', { name: /^Pay/ })).getByRole('button', { name: 'Complete sale' }))
    const dialog = await screen.findByRole('dialog', { name: 'Sale held for the manager' })
    expect(within(dialog).getByRole('button', { name: 'Print receipt' })).toBeDisabled()
    expect(within(dialog).queryByRole('document')).toBeNull()
    expect(within(dialog).getByRole('alert')).toHaveTextContent('Not enough stock, and this register does not sell past its stock')
  })

  it('names the customer a lookup found only while the phone is the number looked up', async () => {
    const user = userEvent.setup()
    const store = memoryStore()
    await seedTill(store)
    const lookup: Handler = ({ method, path, body }) =>
      method === 'POST' && path === '/v1/pos/customers/lookup' && (body as { phone: string }).phone === '01711111111'
        ? { body: { contact_id: 'c-karim', name: 'Karim Uddin', phone: '+8801711111111' } }
        : undefined
    const { calls } = renderSale(store, [lookup, ...core(recorded)])
    const sell = async (steps: (pay: HTMLElement) => Promise<void>) => {
      await user.type(await screen.findByRole('textbox', { name: 'Search by name, SKU or barcode' }), 'PNJ-40{Enter}')
      await user.keyboard('{F9}')
      const pay = await screen.findByRole('dialog', { name: /^Pay/ })
      await steps(pay)
      await user.click(within(pay).getByRole('button', { name: 'Complete sale' }))
      const receipt = await screen.findByRole('dialog', { name: /Sale MIR-1-000001 recorded|Sale saved on the till/ })
      return receipt
    }

    // looked up one number, then typed another without pressing Find: the sale names nobody but that phone
    let receipt = await sell(async (pay) => {
      const phone = within(pay).getByRole('textbox', { name: 'Customer phone (optional)' })
      await user.type(phone, '01711111111')
      await user.click(within(pay).getByRole('button', { name: 'Find' }))
      expect(await within(pay).findByText('Karim Uddin (a known customer)')).toBeInTheDocument()
      await user.clear(phone)
      await user.type(phone, '01822222222')
      expect(within(pay).queryByText('Karim Uddin (a known customer)')).toBeNull()
    })
    await waitFor(() => expect(sales(calls)).toHaveLength(1))
    let body = sales(calls)[0]!.body as SaleInput
    expect(body.contact_id).toBeUndefined()
    expect(body.customer).toEqual({ phone: '01822222222' })
    expect(within(receipt).queryByText('Karim Uddin')).toBeNull()
    await user.click(within(receipt).getByRole('button', { name: 'New sale' }))

    // the number looked up is still the one in the field: the sale is the known customer's
    receipt = await sell(async (pay) => {
      await user.type(within(pay).getByRole('textbox', { name: 'Customer phone (optional)' }), '01711111111')
      await user.click(within(pay).getByRole('button', { name: 'Find' }))
      await within(pay).findByText('Karim Uddin (a known customer)')
    })
    await waitFor(() => expect(sales(calls)).toHaveLength(2))
    body = sales(calls)[1]!.body as SaleInput
    expect(body.contact_id).toBe('c-karim')
    expect(body.customer).toEqual({ phone: '01711111111', name: 'Karim Uddin' })
    expect(within(receipt).getByText('Karim Uddin')).toBeInTheDocument()
    await user.click(within(receipt).getByRole('button', { name: 'New sale' }))

    // a number nobody is a customer under: the answer shows under that number only, not under the next one typed
    // (BUG-1344), and the field's own help comes back
    await sell(async (pay) => {
      const phone = within(pay).getByRole('textbox', { name: 'Customer phone (optional)' })
      await user.type(phone, '01933333333')
      await user.click(within(pay).getByRole('button', { name: 'Find' }))
      expect(await within(pay).findByText(/No customer with this number yet/)).toBeInTheDocument()
      await user.type(phone, '4')
      expect(within(pay).queryByText(/No customer with this number yet/)).toBeNull()
      expect(within(pay).getByText('For the receipt and the customer’s history.')).toBeInTheDocument()
    })
  })
})

describe('the offline queue on the till (B4)', () => {
  it('sales rung up offline wait in order and leave in that order when the till is back', async () => {
    const user = userEvent.setup()
    const store = memoryStore()
    await seedTill(store, { items: [PANJABI] })
    let down = true
    const order: string[] = []
    const api = fakeApi(
      core(({ body, ...rest }) => {
        if (down) return offline({ body, ...rest })
        order.push((body as SaleInput).lines.map((l) => l.qty).join())
        return recorded({ body, ...rest })
      }),
    )
    render(
      <MemoryRouter initialEntries={['/pos/r/r1']}>
        <OwletlyProvider client={api.client} auth={fakeAuth(['cashier'])} queryClient={createOwletlyQueryClient()}>
          <ToastProvider>
            <Routes>
              <Route path="/pos/r/:registerId" element={<TillWithStore store={store} />} />
            </Routes>
          </ToastProvider>
        </OwletlyProvider>
      </MemoryRouter>,
    )
    for (const n of ['1', '2']) {
      const search = await screen.findByRole('textbox', { name: 'Search by name, SKU or barcode' })
      await user.type(search, `${n}*PNJ-40{Enter}`)
      await user.keyboard('{F9}')
      await user.click(within(await screen.findByRole('dialog', { name: /^Pay/ })).getByRole('button', { name: 'Complete sale' }))
      await user.click(within(await screen.findByRole('dialog', { name: 'Sale saved on the till' })).getByRole('button', { name: 'New sale' }))
    }
    expect(await screen.findByText('2 to sync')).toBeInTheDocument()
    down = false
    await act(async () => {
      await user.click(screen.getByRole('button', { name: 'Sync now' }))
    })
    await waitFor(() => expect(screen.getByText('All synced')).toBeInTheDocument())
    expect(order).toEqual(['1', '2'])
  })
})

/** The till's frame with a given store (the app opens IndexedDB; the test hands it the memory store). */
function TillWithStore({ store }: { store: PosStore }) {
  return (
    <TillProvider registerId={REG} store={store} refreshEveryMs={0}>
      <TillFrame>
        <SaleScreen />
      </TillFrame>
    </TillProvider>
  )
}

function renderTill(store: PosStore, handlers: Handler[]) {
  const api = fakeApi(handlers)
  render(
    <MemoryRouter initialEntries={['/pos/r/r1']}>
      <OwletlyProvider client={api.client} auth={fakeAuth(['cashier'])} queryClient={createOwletlyQueryClient()}>
        <ToastProvider>
          <Routes>
            <Route path="/pos/r/:registerId" element={<TillWithStore store={store} />} />
          </Routes>
        </ToastProvider>
      </OwletlyProvider>
    </MemoryRouter>,
  )
  return api
}

describe('the till in Bangla, on its own receipt printer (B4)', () => {
  it('switches the whole till to Bangla and back', async () => {
    const user = userEvent.setup()
    const store = memoryStore()
    await seedTill(store)
    renderTill(store, core(recorded))
    await screen.findByRole('textbox', { name: 'Search by name, SKU or barcode' })
    await user.click(screen.getByRole('radio', { name: 'বাংলা' }))
    expect(await screen.findByRole('textbox', { name: 'নাম, SKU বা বারকোড দিয়ে খুঁজুন' })).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'বিক্রি' })).toBeInTheDocument()
    await user.type(screen.getByRole('textbox', { name: 'নাম, SKU বা বারকোড দিয়ে খুঁজুন' }), 'PNJ-40{Enter}')
    expect(screen.getByRole('button', { name: /৳2,450\.00 পেমেন্ট/ })).toBeInTheDocument()
    await user.keyboard('{F9}')
    expect(await screen.findByRole('button', { name: 'বিক্রি সম্পন্ন করুন' })).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'বিক্রিতে ফিরুন' }))
    await user.click(screen.getByRole('radio', { name: 'English' }))
    expect(await screen.findByRole('link', { name: 'Sell' })).toBeInTheDocument()
  })

  it('prints on the connected ESC/POS printer without the dialog and opens the drawer after a cash sale', async () => {
    const user = userEvent.setup()
    const sent: number[][] = []
    const device = {
      vendorId: 1,
      productId: 2,
      productName: 'XP-80',
      opened: true,
      configuration: { interfaces: [{ interfaceNumber: 0, alternate: { interfaceClass: 7, endpoints: [{ endpointNumber: 1, direction: 'out', type: 'bulk' }] } }] },
      open: async () => undefined,
      selectConfiguration: async () => undefined,
      claimInterface: async () => undefined,
      transferOut: async (_: number, b: BufferSource) => void sent.push([...new Uint8Array(b as ArrayBuffer)]),
    } as unknown as UsbDevice
    await connectPrinter('usb', { usb: { requestDevice: async () => device, getDevices: async () => [device] } })
    savePrinterSettings({ kick: true })
    const store = memoryStore()
    await seedTill(store)
    renderTill(store, core(recorded))
    await user.type(await screen.findByRole('textbox', { name: 'Search by name, SKU or barcode' }), 'PNJ-40{Enter}')
    await user.keyboard('{F9}')
    await user.click(within(await screen.findByRole('dialog', { name: /^Pay/ })).getByRole('button', { name: 'Complete sale' }))
    const receipt = await screen.findByRole('dialog', { name: /Sale MIR-1-000001 recorded|Sale saved on the till/ })
    await waitFor(() => expect(sent).toHaveLength(1))
    expect(sent[0]).toEqual([0x1b, 0x40, 0x1b, 0x74, 0, 0x1b, 0x70, 0, 25, 250]) // the drawer
    const print = vi.spyOn(window, 'print').mockImplementation(() => {})
    await user.click(within(receipt).getByRole('button', { name: 'Print receipt' }))
    await waitFor(() => expect(sent).toHaveLength(2))
    expect(print).not.toHaveBeenCalled()
    expect(new TextDecoder('latin1').decode(Uint8Array.from(sent[1]!))).toContain('VAT invoice (Mushak-6.3)')
  })

  it('warns before a waiting sale gets older than the server takes', () => {
    const q = (soldAt: string, status: QueuedSale['status'] = 'pending') => ({ status, createdAt: soldAt, input: { sold_at: soldAt }, receipt: { soldAt } }) as unknown as QueuedSale
    const now = Date.parse('2026-12-28T12:00:00Z')
    const meta = { maxOfflineHours: 72 } as never
    expect(staleHours({ queue: [q('2026-12-28T00:00:00Z')], meta }, now)).toBe(0) // 12 h of 72
    expect(staleHours({ queue: [q('2026-12-26T12:00:00Z'), q('2026-12-28T00:00:00Z')], meta }, now)).toBe(48)
    expect(staleHours({ queue: [q('2026-12-20T00:00:00Z', 'held')], meta }, now)).toBe(0) // the manager has it
  })
})
