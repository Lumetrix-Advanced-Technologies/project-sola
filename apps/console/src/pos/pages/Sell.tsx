import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Camera, Minus, Plus, ScanBarcode, Trash2 } from 'lucide-react'
import { ProblemError, newIdempotencyKey } from '@owletly/sdk'
import { useOwletlyClient, useOwletlyQuery } from '@owletly/sdk/react'
import { pos, posKeys, type CatalogueItem, type SaleInput, type TenderInput } from '@owletly/sdk/modules/pos'
import { Badge, Button, Checkbox, ConfirmDialog, Dialog, EmptyState, Field, IconButton, Input, Kbd, cn, formatMoney, useToast } from '@owletly/ui'
import { MoneyInput } from '../../lib/MoneyInput'
import { amountText, parseAmount } from '../../lib/money'
import { CameraScanner } from '../components/CameraScanner'
import { PayDialog, type CustomerInfo } from '../components/PayDialog'
import { ReceiptView, kickAfterCashSale, printSale } from '../components/ReceiptView'
import { cameraAvailable, useBarcodeWedge } from '../lib/barcode'
import { findByCode, searchCatalogue } from '../lib/catalogue'
import { usePosCopy } from '../lib/i18n'
import { shortfalls } from '../lib/oversell'
import { PricingError, formatQty, parseQty, priceCart, rateLabel, type Pricing } from '../lib/pricing'
import { enqueue, provisionalNumber } from '../lib/queue'
import { printedSeller, receiptFromCart, receiptFromServer, type LocalReceipt } from '../lib/receipt'
import { settle } from '../lib/tender'
import { useTill } from '../till'

/** The till: open a session first, then sell. */
export function Component() {
  const t = useTill()
  const c = usePosCopy().open
  if (!t.register) {
    return <EmptyState title={c.unknownRegister} description={t.online ? c.loadingRegister : c.connectOnce} />
  }
  return t.session ? <SaleScreen /> : <OpenSession />
}

function OpenSession() {
  const t = useTill()
  const c = usePosCopy().open
  const client = useOwletlyClient()
  const currency = t.meta?.currency ?? 'BDT'
  const [float, setFloat] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  if (!t.can('pos.session.manage')) {
    return <EmptyState title={c.noSession} description={c.askManager} />
  }
  const open = async () => {
    setBusy(true)
    setError('')
    try {
      const s = await pos.openSession(client, t.registerId, { opening_float_minor: parseAmount(float, currency) ?? 0 })
      await t.setSession(s)
      void t.refresh()
    } catch (err) {
      setError(ProblemError.is(err) && err.isNetwork ? c.needsServer : ProblemError.is(err) ? err.message : c.failed)
    } finally {
      setBusy(false)
    }
  }
  return (
    <form
      className="mx-auto mt-10 w-full max-w-md space-y-4 rounded-xl border border-line bg-surface p-6"
      onSubmit={(e) => {
        e.preventDefault()
        void open()
      }}
    >
      <h1 className="font-display text-xl font-semibold">{c.title}</h1>
      <p className="text-sm text-fg-muted">{c.help}</p>
      <Field label={c.float} error={error || undefined}>
        <MoneyInput currency={currency} value={float} onChange={(e) => setFloat(e.target.value)} autoFocus placeholder="0" />
      </Field>
      <Button type="submit" variant="accent" size="lg" fullWidth loading={busy} disabled={!t.online}>
        {c.submit}
      </Button>
      {!t.online && <p className="text-sm text-fg-subtle">{c.offline}</p>}
    </form>
  )
}

interface CartLine {
  productId: string
  qty: string
  discountMinor: number
}

/** "3*" before a code multiplies what it adds (type 3, *, then scan). */
function splitMultiplier(q: string): { qty: string; rest: string } {
  const m = /^\s*(\d+(?:\.\d{1,4})?)\s*\*\s*(.*)$/.exec(q)
  return m ? { qty: m[1]!, rest: m[2]! } : { qty: '1', rest: q }
}

export function SaleScreen() {
  const t = useTill()
  const copy = usePosCopy()
  const c = copy.sell
  const { toast } = useToast()
  const register = t.register!
  const session = t.session!
  const currency = t.meta?.currency ?? 'BDT'
  const terms = t.meta?.pricing ?? { vat_inclusive: true, rounding: 'half_up', default_tax_bps: 0, tax_forbidden: false }
  const search = useRef<HTMLInputElement>(null)
  const discountRef = useRef<HTMLInputElement>(null)
  const [query, setQuery] = useState('')
  const [hl, setHl] = useState(0)
  const [cart, setCart] = useState<CartLine[]>([])
  const [discount, setDiscount] = useState('')
  const [paying, setPaying] = useState(false)
  const [camera, setCamera] = useState(false)
  const [ack, setAck] = useState(false)
  const [clearing, setClearing] = useState(false)
  const [receiptOf, setReceiptOf] = useState<string | null>(null)
  const m = (minor: number) => formatMoney(minor, { currency })

  const { qty: mult, rest } = splitMultiplier(query)
  const results = useMemo(() => (rest.trim() ? searchCatalogue(t.items, rest, 30) : t.items.slice(0, 24)), [t.items, rest])

  const add = useCallback(
    (item: CatalogueItem, qty = '1') => {
      if (!item.sellable) return
      setCart((c) => {
        const i = c.findIndex((l) => l.productId === item.product_id)
        if (i < 0) return [...c, { productId: item.product_id, qty, discountMinor: 0 }]
        const next = [...c]
        next[i] = { ...next[i]!, qty: formatQty((parseQty(next[i]!.qty) ?? 0n) + (parseQty(qty) ?? 0n)) }
        return next
      })
      setQuery('')
      setHl(0)
      setAck(false)
    },
    [setCart],
  )

  const scan = useCallback(
    (code: string) => {
      const item = findByCode(t.items, code)
      if (item) add(item)
      else toast({ tone: 'down', title: c.noCode(code), description: c.noCodeHelp })
    },
    [t.items, add, toast, c],
  )
  useBarcodeWedge(scan, !paying && !receiptOf && !camera)

  const orderDiscount = parseAmount(discount, currency) ?? 0
  const lines = cart.map((l) => ({ line: l, item: t.itemMap.get(l.productId) }))
  let pricing: Pricing | null = null
  let priceError = ''
  try {
    pricing = priceCart(
      lines.map(({ line, item }) => ({ productId: line.productId, qty: line.qty, unitPriceMinor: item?.price_minor ?? 0, discountMinor: line.discountMinor,
        taxRateBp: item?.tax_rate_bp ?? 0 })),
      orderDiscount,
      terms,
    )
  } catch (err) {
    priceError = err instanceof PricingError ? err.message : c.cannotPrice
  }
  const short = shortfalls(cart.map((l) => ({ productId: l.productId, qty: l.qty })), t.itemMap, t.queue)
  const blocked = short.length > 0 && !register.allow_negative
  const canPay = cart.length > 0 && pricing !== null && !blocked && (short.length === 0 || ack)
  const mushak = Boolean(t.branch?.bin)

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (paying || receiptOf || camera) return
      const inField = ['INPUT', 'TEXTAREA', 'SELECT'].includes((e.target as HTMLElement | null)?.tagName ?? '')
      if (e.key === 'F2' || (e.key === '/' && !inField)) {
        e.preventDefault()
        search.current?.focus()
      } else if (e.key === 'F4') {
        e.preventDefault()
        discountRef.current?.focus()
      } else if (e.key === 'F9' || (e.key === 'Enter' && e.ctrlKey)) {
        e.preventDefault()
        if (canPay) setPaying(true)
      } else if (e.key === 'F8' && cart.length > 0) {
        e.preventDefault()
        setClearing(true)
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [paying, receiptOf, camera, canPay, cart.length])

  const setLine = (productId: string, patch: Partial<CartLine>) => setCart((c) => c.map((l) => (l.productId === productId ? { ...l, ...patch } : l)))
  const step = (l: CartLine, d: number) => {
    const next = (parseQty(l.qty) ?? 0n) + BigInt(d) * 10_000n
    if (next <= 0n) setCart((c) => c.filter((x) => x.productId !== l.productId))
    else setLine(l.productId, { qty: formatQty(next) })
  }

  const complete = async (payments: TenderInput[], customer: CustomerInfo) => {
    if (!pricing) return
    const st = settle(pricing.totalMinor, payments)
    const soldAt = new Date().toISOString()
    const input: SaleInput = {
      client_id: newIdempotencyKey(),
      session_id: session.id,
      sold_at: soldAt,
      lines: lines.map(({ line, item }) => ({ product_id: line.productId, qty: line.qty, unit_price_minor: item?.price_minor ?? 0, discount_minor: line.discountMinor })),
      discount_minor: orderDiscount,
      payments,
    }
    // the seller block this till prints (its copy of the branch): the sale keeps it, so a reprint is the customer's receipt
    input.seller = printedSeller(t.branch ?? undefined, t.me?.tenantName ?? '')
    if (customer.contactId) input.contact_id = customer.contactId
    if (customer.phone || customer.name) input.customer = { phone: customer.phone, name: customer.name }
    const p = pricing
    const q = await enqueue(
      t.store,
      t.registerId,
      input,
      (seq, device) =>
        receiptFromCart({
          number: provisionalNumber(register.code, device, seq),
          soldAt,
          register,
          branch: t.branch ?? undefined,
          sellerName: t.me?.tenantName ?? '',
          cashier: t.me?.userName ?? '',
          customer: customer.name ?? '',
          currency,
          vatInclusive: terms.vat_inclusive,
          pricing: p,
          info: lines.map(({ item }) => ({ productId: item?.product_id ?? '', name: item?.name ?? '', sku: item?.sku ?? '' })),
          payments,
          applied: st.applied,
          tenderedMinor: st.tendered,
          changeMinor: st.change,
        }),
      register.allow_negative ? short.map((s) => s.productId) : [],
    )
    setPaying(false)
    setCart([])
    setDiscount('')
    setAck(false)
    setReceiptOf(q.input.client_id)
    if (payments.some((x) => x.method === 'cash')) void kickAfterCashSale() // the drawer, through the printer (when set up)
    await t.reload()
    if (t.online) void t.flush()
  }

  return (
    <div className="grid min-h-0 flex-1 content-start gap-4 p-4 lg:grid-cols-[minmax(0,1fr)_420px] lg:content-stretch">
      <section aria-label={c.products} className="flex min-h-0 flex-col gap-3">
        <div className="flex gap-2">
          <Input
            ref={search}
            size="lg"
            className="flex-1"
            aria-label={c.search}
            placeholder={c.searchPlaceholder}
            leading={<ScanBarcode />}
            value={query}
            autoFocus
            autoComplete="off"
            onChange={(e) => {
              setQuery(e.target.value)
              setHl(0)
            }}
            onKeyDown={(e) => {
              if (e.key === 'ArrowDown') {
                e.preventDefault()
                setHl((h) => Math.min(h + 1, results.length - 1))
              } else if (e.key === 'ArrowUp') {
                e.preventDefault()
                setHl((h) => Math.max(h - 1, 0))
              } else if (e.key === 'Escape') {
                setQuery('')
              } else if (e.key === 'Enter' && !e.ctrlKey) {
                e.preventDefault()
                const exact = rest.trim() ? findByCode(t.items, rest) : undefined
                const pick = exact ?? (rest.trim() ? results[hl] : undefined)
                if (pick) add(pick, mult)
                else if (rest.trim()) toast({ tone: 'down', title: c.nothing(rest.trim()) })
              }
            }}
          />
          {cameraAvailable() && (
            <IconButton size="lg" aria-label={c.camera} onClick={() => setCamera(true)}>
              <Camera />
            </IconButton>
          )}
        </div>
        {t.items.length === 0 ? (
          <EmptyState title={c.noCatalogue} description={t.online ? c.syncing : c.connectCatalogue} />
        ) : (
          // on a phone the catalogue shows only for a search, so the cart and Pay stay near the top
          <ul
            role="listbox"
            aria-label={c.results}
            className={cn('min-h-0 flex-1 auto-rows-min gap-2 overflow-y-auto sm:grid-cols-2 xl:grid-cols-3', rest.trim() ? 'grid' : 'hidden lg:grid')}
          >
            {results.map((it, i) => (
              <li key={it.product_id} role="option" aria-selected={i === hl}>
                <button
                  type="button"
                  disabled={!it.sellable}
                  onClick={() => add(it, mult)}
                  className={cn(
                    'flex w-full flex-col items-start gap-1 rounded-lg border bg-surface p-3 text-left text-sm transition-colors hover:border-line-strong disabled:opacity-50',
                    i === hl && rest.trim() ? 'border-accent' : 'border-line',
                  )}
                >
                  <span className="font-medium">{it.name}</span>
                  {it.name_bn && <span className="font-bengali text-xs text-fg-subtle">{it.name_bn}</span>}
                  <span className="flex w-full items-center justify-between gap-2 text-xs text-fg-subtle">
                    <span>{it.sku}</span>
                    <span className="font-semibold text-fg tabular-nums">{m(it.price_minor)}</span>
                  </span>
                  {it.event_name && <Badge tone="accent">{it.event_name}</Badge>}
                </button>
              </li>
            ))}
          </ul>
        )}
        <p className="hidden flex-wrap gap-3 text-xs text-fg-subtle md:flex">
          <span>
            <Kbd>F2</Kbd> {c.keys.search}
          </span>
          <span>
            <Kbd>↑</Kbd>
            <Kbd>↓</Kbd> {c.keys.pick} <Kbd>Enter</Kbd> {c.keys.add}
          </span>
          <span>
            <Kbd>F4</Kbd> {c.keys.discount}
          </span>
          <span>
            <Kbd>F8</Kbd> {c.keys.clear}
          </span>
          <span>
            <Kbd>F9</Kbd> {c.keys.pay}
          </span>
        </p>
      </section>

      <aside aria-label={c.sale} className="flex min-h-0 flex-col rounded-xl border border-line bg-surface">
        <ol aria-label={c.cart} className="min-h-24 flex-1 divide-y divide-line overflow-y-auto">
          {cart.length === 0 && <li className="p-6 text-center text-sm text-fg-subtle">{c.empty}</li>}
          {lines.map(({ line, item }, i) => {
            const priced = pricing?.lines[i]
            const s = short.find((x) => x.productId === line.productId)
            return (
              <li key={line.productId} className="space-y-2 p-3" aria-label={item?.name ?? line.productId}>
                <div className="flex items-start justify-between gap-2">
                  <div className="min-w-0">
                    <p className="truncate font-medium">{item?.name ?? c.unknown}</p>
                    <p className="text-xs text-fg-subtle">
                      {item?.sku} · {m(item?.price_minor ?? 0)}
                    </p>
                  </div>
                  <span className="font-semibold tabular-nums">{m(priced?.amountMinor ?? 0)}</span>
                </div>
                <div className="flex flex-wrap items-center gap-2">
                  <IconButton size="sm" aria-label={c.less(item?.name ?? '')} onClick={() => step(line, -1)}>
                    <Minus />
                  </IconButton>
                  <span className="w-16">
                    <Input
                      size="sm"
                      className="text-center"
                      aria-label={c.qty(item?.name ?? '')}
                      inputMode="decimal"
                      value={line.qty}
                      onChange={(e) => setLine(line.productId, { qty: e.target.value })}
                    />
                  </span>
                  <IconButton size="sm" aria-label={c.more(item?.name ?? '')} onClick={() => step(line, 1)}>
                    <Plus />
                  </IconButton>
                  <MoneyInput
                    size="sm"
                    currency={currency}
                    className="w-28"
                    aria-label={c.lineDiscount(item?.name ?? '')}
                    placeholder={c.discountPlaceholder}
                    value={line.discountMinor ? amountText(line.discountMinor, currency) : ''}
                    onChange={(e) => setLine(line.productId, { discountMinor: parseAmount(e.target.value, currency) ?? 0 })}
                  />
                  <IconButton size="sm" variant="ghost" className="ml-auto" aria-label={c.remove(item?.name ?? '')} onClick={() => setCart((c) => c.filter((x) => x.productId !== line.productId))}>
                    <Trash2 />
                  </IconButton>
                </div>
                {s && (
                  <p className={cn('text-xs', register.allow_negative ? 'text-degraded' : 'text-down')}>
                    {c.onlyLeft(s.available, register.allow_negative)}
                  </p>
                )}
              </li>
            )
          })}
        </ol>
        <div className="space-y-3 border-t border-line p-4">
          <Field label={c.saleDiscount}>
            <MoneyInput ref={discountRef} size="sm" currency={currency} value={discount} onChange={(e) => setDiscount(e.target.value)} placeholder="0" />
          </Field>
          {pricing && (
            <dl className="space-y-1 text-sm" aria-label={c.totals}>
              <div className="flex justify-between">
                <dt className="text-fg-subtle">{c.items}</dt>
                <dd className="tabular-nums">{m(pricing.itemsTotalMinor)}</dd>
              </div>
              {pricing.discountMinor > 0 && (
                <div className="flex justify-between">
                  <dt className="text-fg-subtle">{c.discount}</dt>
                  <dd className="tabular-nums">−{m(pricing.discountMinor)}</dd>
                </div>
              )}
              <div className="flex justify-between">
                <dt className="text-fg-subtle">{terms.vat_inclusive ? c.vatIncluded : c.vat}</dt>
                <dd className="tabular-nums">{m(pricing.taxMinor)}</dd>
              </div>
              {mushak &&
                pricing.taxes
                  .filter((x) => x.taxMinor > 0)
                  .map((x) => (
                    <div key={x.rateBp} className="flex justify-between pl-3 text-xs text-fg-subtle">
                      <dt>{c.vatOn(rateLabel(x.rateBp), m(x.baseMinor))}</dt>
                      <dd className="tabular-nums">{m(x.taxMinor)}</dd>
                    </div>
                  ))}
              <div className="flex items-baseline justify-between pt-1">
                <dt className="font-medium">{c.total}</dt>
                <dd className="font-display text-2xl font-semibold tabular-nums" data-testid="total">
                  {m(pricing.totalMinor)}
                </dd>
              </div>
            </dl>
          )}
          {priceError && (
            <p role="alert" className="text-sm text-down">
              {priceError}
            </p>
          )}
          {blocked && (
            <p role="alert" className="text-sm text-down">
              {c.blocked}
            </p>
          )}
          {short.length > 0 && register.allow_negative && (
            <Checkbox checked={ack} onChange={(e) => setAck(e.target.checked)} label={c.ack} />
          )}
          <Button variant="accent" size="xl" fullWidth disabled={!canPay} onClick={() => setPaying(true)}>
            {c.pay(pricing ? m(pricing.totalMinor) : '')} <Kbd className="ml-1">F9</Kbd>
          </Button>
        </div>
      </aside>

      {paying && pricing && (
        <PayDialog open onClose={() => setPaying(false)} totalMinor={pricing.totalMinor} currency={currency} register={register} online={t.online} onComplete={(p, c) => void complete(p, c)} />
      )}
      {receiptOf && <ReceiptDialog clientId={receiptOf} onClose={() => {
        setReceiptOf(null)
        search.current?.focus()
      }} />}
      <CameraScanner
        open={camera}
        onClose={() => setCamera(false)}
        onScan={(code) => {
          setCamera(false)
          scan(code)
        }}
      />
      <ConfirmDialog
        open={clearing}
        onClose={() => setClearing(false)}
        title={c.clearTitle}
        description={c.clearHelp}
        confirmLabel={c.clearConfirm}
        tone="danger"
        onConfirm={() => {
          setCart([])
          setDiscount('')
          setClearing(false)
        }}
      />
    </div>
  )
}

/** The receipt of the sale just rung up: the server's once synced, the till's provisional one until then. */
export function ReceiptDialog({ clientId, onClose }: { clientId: string; onClose: () => void }) {
  const t = useTill()
  const copy = usePosCopy()
  const c = copy.receiptDialog
  const { toast } = useToast()
  const [printing, setPrinting] = useState(false)
  const synced = t.recent.find((r) => r.clientId === clientId && r.status === 'synced')
  const waiting = t.queue.find((q) => q.input.client_id === clientId)
  const server = useOwletlyQuery(posKeys.receipt(synced?.saleId ?? ''), (c, { signal }) => pos.receipt(c, synced!.saleId!, { signal }), {
    enabled: Boolean(synced?.saleId) && t.online,
    retry: false,
  })
  let receipt: LocalReceipt | undefined = waiting?.receipt ?? synced?.receipt
  if (server.data && t.register) receipt = receiptFromServer(server.data, t.register, t.meta?.pricing.vat_inclusive ?? true)
  // a sale the server refused is not recorded: no receipt (a Mushak-6.3 invoice for a sale that is not in the books)
  const held = waiting?.status === 'held'
  const print = async () => {
    if (!receipt || held) return
    setPrinting(true)
    try {
      if ((await printSale(receipt, copy)) === 'fallback') toast({ tone: 'degraded', title: c.printFailed })
    } finally {
      setPrinting(false)
    }
  }
  return (
    <Dialog
      open
      onClose={onClose}
      title={held ? c.held : synced ? c.recorded(synced.number ?? '') : c.saved}
      description={held ? c.heldHelp : synced ? (synced.oversold ? c.oversold : undefined) : c.savedHelp}
      footer={
        <>
          <Button onClick={onClose}>{c.newSale}</Button>
          <Button variant="accent" autoFocus={!held} disabled={!receipt || held} loading={printing} onClick={() => void print()}>
            {printing ? c.printing : c.print}
          </Button>
        </>
      }
    >
      {held ? (
        <p role="alert" className="text-sm text-down">
          {copy.manager.why[waiting.error?.code ?? ''] ?? waiting.error?.detail}
        </p>
      ) : (
        <div className="max-h-[60vh] overflow-y-auto rounded-md bg-sunken p-3">{receipt && <ReceiptView r={receipt} />}</div>
      )}
    </Dialog>
  )
}
