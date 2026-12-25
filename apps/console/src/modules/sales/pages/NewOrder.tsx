import { useMemo, useState, type ReactNode } from 'react'
import { Link, useNavigate, useSearchParams } from 'react-router'
import { ArrowLeft, Minus, Plus, Ticket, Trash2 } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { newIdempotencyKey, ProblemError } from '@owletly/sdk'
import { crm, crmKeys, type Contact } from '@owletly/sdk/modules/crm'
import { sales, salesKeys, type CreateOrderInput, type Order, type OrderDeliveryMethod, type SalesChannel } from '@owletly/sdk/modules/sales'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import {
  Badge,
  Button,
  Card,
  CardBody,
  CardHeader,
  EmptyState,
  Field,
  IconButton,
  Input,
  Money,
  PageContainer,
  PageHeader,
  Select,
  Skeleton,
  Spinner,
  Textarea,
  buttonClass,
  cn,
  formatMoney,
  useToast,
} from '@owletly/ui'
import { productStyle } from '../../../shell/productStyle'
import { AddressFields, EMPTY_ADDRESS, addressLine, cleanAddress, type AddressValue } from '../../crm/shared/AddressFields'
import { ContactPicker } from '../../crm/shared/ContactPicker'
import { formatPhone, isInsideDhaka } from '../../crm/shared/format'
import { useDebounced } from '../../crm/shared/hooks'
import { CHANNELS, channelLabel } from '../../crm/shared/labels'
import { branchLabel } from '../../stock/components/BranchSelect'
import { useBranches } from '../../stock/lib/queries'
import { NO_PERMISSION, PERM, usePermissions } from '../../crm/shared/permissions'
import { ProblemNotice, fieldError, problemMessage } from '../../crm/shared/problem'
import { Bn } from '../../crm/shared/ui'
import { IntlAddressFields, isInternational, looksLikeIntlPhone } from '../components/IntlAddressFields'
import { ProductPicker, type PickedProduct } from '../components/ProductPicker'
import { VOUCHER_CODES, priceRuleLabel, zoneLabel } from '../lib/labels'
import { useOrderWritten, useSalesMeta } from '../lib/queries'
import { amountExample, amountText, currencyMark, parseAmount } from '../../../lib/money'
import { useMoneyCurrency } from '../../../lib/useCurrency'

interface DraftLine extends PickedProduct {
  key: string
  qty: number
  /** Major units typed by the person, in the order's currency; '' = none. */
  discount: string
}

type PayMode = 'cod' | 'full' | 'advance'
const PROVIDERS = [
  { value: 'bkash', label: 'bKash' },
  { value: 'nagad', label: 'Nagad' },
  { value: 'card', label: 'Card' },
  { value: 'bank', label: 'Bank transfer' },
  { value: 'cash', label: 'Cash' },
]

/** BD mobile in any common format (the server normalises it; the quote rejects anything else). */
function looksLikePhone(p: string): boolean {
  return /^(\+?880|0)?1[3-9]\d{8}$/.test(p.replace(/[\s-]/g, ''))
}

function defaultAddress(c: Contact): AddressValue | null {
  const a = c.addresses.find((x) => x.is_default) ?? c.addresses[0]
  return a ? { line1: a.line1, area: a.area ?? '', upazila: a.upazila ?? '', district: a.district ?? '', division: a.division ?? '', post_code: a.post_code ?? '' } : null
}

/** Line problems from the quote/create (`line` index in the problem extras). */
function lineProblem(error: unknown): { line: number; message: string } | null {
  if (!(error instanceof ProblemError)) return null
  const line = error.problem.line
  if (typeof line !== 'number') return null
  return { line, message: problemMessage(error) }
}

export function Component() {
  const perms = usePermissions()
  const navigate = useNavigate()
  const [search] = useSearchParams()
  const { toast } = useToast()
  const written = useOrderWritten()
  const qc = useQueryClient()
  const meta = useSalesMeta()
  const s = meta.data?.settings
  // outside Bangladesh: an international address, an optional phone and the shop's own shipping or pickup (BUG-0490)
  const intl = isInternational(s)

  const [contact, setContact] = useState<Contact | null>(null)
  const [name, setName] = useState('')
  const [phone, setPhone] = useState('')
  const [address, setAddress] = useState<AddressValue>(EMPTY_ADDRESS)
  const [channel, setChannel] = useState<SalesChannel>('manual')
  // the branch the order is taken for (public beta, track B1): the picker shows once the workspace has a second
  // outlet; '' = the default branch, so single-shop orders are unchanged
  const branches = useBranches()
  const [branchId, setBranchId] = useState('')
  const [lines, setLines] = useState<DraftLine[]>([])
  const [voucherText, setVoucherText] = useState('')
  const [voucher, setVoucher] = useState('')
  const [voucherError, setVoucherError] = useState<string | null>(null)
  const [discount, setDiscount] = useState('')
  const [overrideCharge, setOverrideCharge] = useState('')
  const [pay, setPay] = useState<PayMode>('cod')
  const [provider, setProvider] = useState('bkash')
  const [advance, setAdvance] = useState('')
  const [notes, setNotes] = useState('')
  const [delivery, setDelivery] = useState<OrderDeliveryMethod>('ship')
  const [idem, setIdem] = useState(() => newIdempotencyKey())
  const pickup = intl && delivery === 'pickup'
  const phoneOk = (p: string) => (intl ? looksLikeIntlPhone(p) : looksLikePhone(p))

  // ?contact=<id> (from the contact page) preloads the customer.
  const preId = search.get('contact')
  const pre = useOwletlyQuery(crmKeys.contact(preId ?? ''), (c, { signal }) => crm.getContact(c, preId!, { signal }), { enabled: Boolean(preId) })
  const [preApplied, setPreApplied] = useState(false)
  if (pre.data && !preApplied) {
    setPreApplied(true)
    applyContact(pre.data)
  }

  function applyContact(c: Contact | null) {
    setContact(c)
    if (!c) return
    setName(c.name)
    setPhone(c.phone)
    const a = defaultAddress(c)
    if (a) setAddress(a)
    if (c.source_channel && (CHANNELS as string[]).includes(c.source_channel)) setChannel(c.source_channel as SalesChannel)
  }

  // amounts are typed in the order's currency: its products' (the catalog's), else the workspace's; never a fixed taka
  // (BUG-1024: an AU workspace's order said "(৳)" and "Enter an amount in taka")
  const currency = useMoneyCurrency(lines[0]?.currency)
  const mark = currencyMark(currency)
  const discountMinor = parseAmount(discount, currency)
  const overrideMinor = parseAmount(overrideCharge, currency)
  const advanceMinor = parseAmount(advance, currency)

  const input = useMemo<CreateOrderInput>(() => {
    const phoneValid = intl ? looksLikeIntlPhone(phone) : looksLikePhone(phone)
    const cust = { ...(name.trim() ? { name: name.trim() } : {}), ...(phoneValid ? { phone: phone.trim() } : {}) }
    const addr = cleanAddress(address)
    return {
      channel,
      ...(contact ? { contact_id: contact.id } : {}),
      ...(Object.keys(cust).length ? { customer: cust } : {}),
      ...(!pickup && (addr.line1 || addr.district || addr.city) ? { shipping_address: addr } : {}),
      ...(intl ? { delivery_method: delivery } : {}),
      ...(branchId ? { branch_id: branchId } : {}),
      lines: lines.map((l) => {
        const d = parseAmount(l.discount, currency)
        return { product_id: l.product_id, qty: String(l.qty), ...(d ? { discount_minor: d } : {}) }
      }),
      ...(discountMinor ? { discount_minor: discountMinor } : {}),
      ...(overrideMinor !== null && overrideCharge.trim() ? { delivery_charge_override_minor: overrideMinor } : {}),
      ...(voucher ? { voucher_code: voucher } : {}),
      payment_method: pay === 'cod' ? 'cod' : provider,
      ...(pay === 'advance' && advanceMinor ? { prepaid_minor: advanceMinor } : {}),
      ...(notes.trim() ? { notes: notes.trim() } : {}),
    }
  }, [channel, branchId, contact, name, phone, address, lines, currency, discountMinor, overrideMinor, overrideCharge, voucher, pay, provider, advanceMinor, notes, intl, delivery, pickup])

  // Live quote: the same pricing as create, nothing saved. Debounced so typing does not flood it.
  const quoteInput = useDebounced(input, 350)
  const quoteKey = JSON.stringify(quoteInput)
  const quote = useOwletlyQuery(['sales', 'quote', quoteKey], (c, { signal }) => sales.quote(c, quoteInput, { signal }), {
    enabled: quoteInput.lines.length > 0 && perms.can(PERM.orderManage),
    staleTime: 20_000,
    retry: false,
    placeholderData: (prev) => prev,
  })
  const q = quote.data && quoteInput.lines.length ? quote.data : null

  // A voucher the quote rejects is shown under the voucher box and dropped from the quote (adjusted
  // during render, not in an effect, so the next quote runs without it straight away).
  if (voucher && quote.error && VOUCHER_CODES.has(quote.error.code) && quoteInput.voucher_code === voucher) {
    setVoucherError(problemMessage(quote.error))
    setVoucher('')
  }

  // In full payment, the prepaid amount is the quote's total.
  const fullTotal = q?.total_minor
  const create = useOwletlyMutation(
    (c, submit: boolean) => {
      const quoted = q?.lines.filter((l) => l.price_rule !== 'voucher_gift') ?? []
      const body: CreateOrderInput = {
        ...input,
        lines: input.lines.map((l, i) => ({ ...l, ...(quoted[i] ? { expected_unit_price_minor: quoted[i]!.unit_price_minor } : {}) })),
        ...(pay === 'full' && fullTotal ? { prepaid_minor: fullTotal } : {}),
        idempotency_key: `${idem}:${submit ? 'confirm' : 'draft'}`,
        submit,
      }
      return sales.createOrder(c, body, { idempotencyKey: `${idem}:${submit ? 'confirm' : 'draft'}` })
    },
    {
      onSuccess: (o: Order, submit) => {
        // Not cached as-is: shield and the courier booking may move a confirmed order on within
        // milliseconds, so the detail page reads it fresh.
        written(o)
        void qc.invalidateQueries({ queryKey: salesKeys.order(o.id) })
        toast({ title: submit ? `${o.number} confirmed` : `${o.number} saved as draft`, description: submit ? 'Stock is reserved; Order risk is checking the order.' : undefined, tone: 'ok' })
        navigate(`/sales/orders/${o.id}`)
      },
      onError: (e) => {
        if (e.code === 'price_changed') void quote.refetch()
        if (e.status >= 400 && e.status < 500) setIdem(newIdempotencyKey())
      },
    },
  )

  const addLine = (p: PickedProduct) =>
    setLines((ls) => {
      const existing = ls.find((l) => l.product_id === p.product_id)
      if (existing) return ls.map((l) => (l === existing ? { ...l, qty: l.qty + 1 } : l))
      return [...ls, { ...p, key: `${p.product_id}:${Date.now()}`, qty: 1, discount: '' }]
    })
  const setLine = (key: string, patch: Partial<DraftLine>) => setLines((ls) => ls.map((l) => (l.key === key ? { ...l, ...patch } : l)))
  const removeLine = (key: string) => setLines((ls) => ls.filter((l) => l.key !== key))

  const err = create.error ?? (quote.error && !VOUCHER_CODES.has(quote.error.code) ? quote.error : null)
  const badLine = lineProblem(err)
  const insideDhaka = s ? isInsideDhaka(address.district, s.inside_dhaka_districts) : false
  // the charge an order usually carries: the shop's flat rate outside Bangladesh, else the district's zone
  const usualDelivery = s ? (intl ? (pickup ? 0 : (s.shipping_flat_rate_minor ?? 0)) : insideDhaka ? s.delivery_charge_inside_dhaka_minor : s.delivery_charge_outside_dhaka_minor) : 0
  const quotedLines = q?.lines.filter((l) => l.price_rule !== 'voucher_gift') ?? []
  const gift = q?.lines.find((l) => l.price_rule === 'voucher_gift')
  const canSave = lines.length > 0 && perms.can(PERM.orderManage)
  const missing: string[] = []
  if (!intl && !looksLikePhone(phone)) missing.push('a mobile number')
  if (!pickup && !address.line1.trim()) missing.push('a street address')
  if (!intl && !address.district) missing.push('a district')
  if (intl && !pickup && !address.city?.trim()) missing.push('a city')
  const style = productStyle('keeper')

  if (!perms.loading && !perms.can(PERM.orderManage)) {
    return (
      <div style={style}>
        <PageContainer>
          <EmptyState title="You cannot create orders" description={NO_PERMISSION} action={<Link to="/sales/orders" className={buttonClass({ variant: 'secondary' })}>Back to orders</Link>} />
        </PageContainer>
      </div>
    )
  }

  return (
    <div style={style}>
      <PageContainer width="wide">
        <PageHeader
          crumbs={
            <Link to="/sales/orders" className="inline-flex items-center gap-1.5 rounded-sm text-fg-subtle outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-focus">
              <ArrowLeft className="size-4" aria-hidden="true" />
              Orders
            </Link>
          }
          title="New order"
          description="Prices come from the catalog and update as you type. Confirm it now, or save a draft and confirm after the customer agrees."
        />
        <form
          className="grid grid-cols-1 items-start gap-6 xl:grid-cols-[minmax(0,1fr)_360px]"
          onSubmit={(e) => {
            e.preventDefault()
            if (canSave) create.mutate(true)
          }}
        >
          <div className="flex min-w-0 flex-col gap-5">
            <Card>
              <CardHeader title="Customer" description="Search CRM by phone or name. A new phone number creates the contact when you save." />
              <CardBody className="flex flex-col gap-4 pt-0">
                {preId && pre.isPending ? (
                  <Skeleton className="h-12" />
                ) : (
                  <ContactPicker
                    value={contact}
                    onChange={(c) => applyContact(c)}
                    onCreate={(text) => {
                      const digits = text.replace(/[\s-]/g, '')
                      if (/^\+?\d+$/.test(digits)) setPhone(text)
                      else setName(text)
                    }}
                    placeholder="Find a customer by phone or name"
                  />
                )}
                {contact?.lifecycle === 'blocked' ? (
                  <p className="rounded-md border border-down/25 bg-down/6 px-3 py-2 text-sm text-fg">This contact is blocked in CRM. Check with the team before shipping to them.</p>
                ) : null}
                <div className="grid gap-4 sm:grid-cols-2">
                  <Field label="Name on the parcel" error={fieldError(err, 'customer.name')}>
                    <Input value={name} onChange={(e) => setName(e.target.value)} autoComplete="name" lang="bn" placeholder="Farhana Akter" />
                  </Field>
                  <Field
                    label={intl ? 'Phone (optional)' : 'Mobile number'}
                    required={!intl}
                    error={
                      fieldError(err, 'customer.phone') ??
                      (phone && !phoneOk(phone) ? (intl ? 'Enter a phone number, like +61 412 345 678' : 'Enter a Bangladesh mobile number like 01712345678') : undefined)
                    }
                  >
                    <Input value={phone} onChange={(e) => setPhone(e.target.value)} inputMode="tel" autoComplete="tel" className="tabular-nums" placeholder={intl ? '+61 412 345 678' : '01712-345678'} />
                  </Field>
                </div>
              </CardBody>
            </Card>

            <Card>
              <CardHeader
                title={intl ? 'Delivery' : 'Delivery address'}
                description={
                  s && intl ? (
                    s.shipping_flat_rate_minor ? (
                      <span>
                        Your shipping: <Money fraction="auto" minor={s.shipping_flat_rate_minor} currency={currency} /> per order
                        {s.free_delivery_over_minor ? (
                          <>
                            , free over <Money fraction="auto" minor={s.free_delivery_over_minor} currency={currency} />
                          </>
                        ) : null}
                        . Set it under Checkout links.
                      </span>
                    ) : (
                      'Shipping is free. Set a rate under Checkout links.'
                    )
                  ) : s ? (
                    <span>
                      The district sets the charge: <Money fraction="auto" minor={s.delivery_charge_inside_dhaka_minor} currency={currency} /> inside Dhaka,{' '}
                      <Money fraction="auto" minor={s.delivery_charge_outside_dhaka_minor} currency={currency} /> outside.
                    </span>
                  ) : undefined
                }
              />
              <CardBody className="flex flex-col gap-4 pt-0">
                {intl && (s?.pickup_enabled || delivery === 'pickup') ? (
                  <Field label="How it reaches the customer" error={fieldError(err, 'delivery_method')} className="max-w-sm">
                    <Select
                      value={delivery}
                      onChange={(e) => setDelivery(e.target.value as OrderDeliveryMethod)}
                      options={[
                        { value: 'ship', label: 'Ship to the address' },
                        { value: 'pickup', label: 'Customer picks it up (free)' },
                      ]}
                    />
                  </Field>
                ) : null}
                {contact && contact.addresses.length > 1 ? (
                  <div className="flex flex-wrap gap-2" role="group" aria-label="Saved addresses">
                    {contact.addresses.map((a, i) => (
                      <button
                        key={i}
                        type="button"
                        onClick={() => setAddress({ line1: a.line1, area: a.area ?? '', upazila: a.upazila ?? '', district: a.district ?? '', division: a.division ?? '', post_code: a.post_code ?? '' })}
                        className="max-w-full rounded-md border border-line bg-surface px-2.5 py-1.5 text-left text-xs text-fg-muted outline-none hover:border-line-strong hover:text-fg focus-visible:ring-2 focus-visible:ring-focus"
                      >
                        <span className="font-medium text-fg">{a.label || (a.is_default ? 'Default' : `Address ${i + 1}`)}</span>
                        <Bn className="block truncate">{addressLine(a)}</Bn>
                      </button>
                    ))}
                  </div>
                ) : null}
                {pickup ? null : intl ? (
                  <IntlAddressFields value={address} onChange={setAddress} settings={s} error={err} errorPrefix="shipping_address" required />
                ) : (
                  <AddressFields
                    value={address}
                    onChange={setAddress}
                    error={err}
                    errorPrefix="shipping_address"
                    required
                    rates={s ? { insideDistricts: s.inside_dhaka_districts, insideMinor: s.delivery_charge_inside_dhaka_minor, outsideMinor: s.delivery_charge_outside_dhaka_minor, currency } : undefined}
                  />
                )}
              </CardBody>
            </Card>

            <Card>
              <CardHeader title="Items" description="Search the catalog. Sizes and colours are picked per variant." />
              <CardBody className="flex flex-col gap-3 pt-0">
                <ProductPicker onPick={addLine} />
                {lines.length === 0 ? (
                  <p className="rounded-md border border-dashed border-line-strong px-4 py-6 text-center text-sm text-fg-subtle">No items yet. Search above to add the first one.</p>
                ) : (
                  <ul className="flex flex-col divide-y divide-line rounded-md border border-line" aria-label="Order lines">
                    {lines.map((l, i) => {
                      const ql = quotedLines[i]
                      const problem = badLine && badLine.line === i ? badLine.message : null
                      const rule = ql ? priceRuleLabel(ql.price_rule) : null
                      return (
                        <li key={l.key} className={cn('flex flex-col gap-2 px-3 py-2.5', problem && 'bg-down/5')}>
                          <div className="flex items-start gap-3">
                            <div className="min-w-0 flex-1">
                              <Bn className="block text-sm font-medium text-fg">{l.name}</Bn>
                              <span className="flex flex-wrap items-center gap-2 text-xs text-fg-subtle">
                                <span className="font-mono">{l.sku}</span>
                                {rule ? <Badge tone={ql!.price_rule.startsWith('event:') ? 'accent' : 'neutral'}>{rule}</Badge> : null}
                                {ql?.pre_order ? <Badge tone="info">Pre-order, not reserved</Badge> : null}
                              </span>
                            </div>
                            <div className="flex items-center gap-1" role="group" aria-label={`Quantity of ${l.name}`}>
                              <IconButton size="sm" variant="secondary" aria-label="One fewer" disabled={l.qty <= 1} onClick={() => setLine(l.key, { qty: l.qty - 1 })}>
                                <Minus />
                              </IconButton>
                              <input
                                aria-label="Quantity"
                                inputMode="numeric"
                                value={l.qty}
                                onChange={(e) => {
                                  const n = Math.floor(Number(e.target.value.replace(/\D/g, '')))
                                  setLine(l.key, { qty: Math.max(1, Math.min(1000, n || 1)) })
                                }}
                                className="h-7 w-10 rounded-md border border-line-strong bg-surface text-center text-sm tabular-nums text-fg outline-none focus-visible:border-focus focus-visible:ring-2 focus-visible:ring-focus/20"
                              />
                              <IconButton size="sm" variant="secondary" aria-label="One more" onClick={() => setLine(l.key, { qty: l.qty + 1 })}>
                                <Plus />
                              </IconButton>
                            </div>
                            <div className="w-24 shrink-0 text-right">
                              {ql ? <Money fraction="auto" minor={ql.amount_minor} currency={ql.currency} className="text-sm font-medium text-fg" /> : quote.isFetching ? <Skeleton className="ml-auto h-4 w-16" /> : <Money fraction="auto" minor={l.price_minor * l.qty} currency={l.currency} className="text-sm text-fg-muted" />}
                              <span className="block text-xs tabular-nums text-fg-subtle">
                                {l.qty} × <Money fraction="auto" minor={ql?.unit_price_minor ?? l.price_minor} currency={l.currency} />
                              </span>
                            </div>
                            <IconButton size="sm" aria-label={`Remove ${l.name}`} onClick={() => removeLine(l.key)}>
                              <Trash2 />
                            </IconButton>
                          </div>
                          {s?.allow_manual_discounts ? (
                            <div className="flex items-center gap-2 pl-0 text-xs text-fg-subtle">
                              <label htmlFor={`disc-${l.key}`}>Line discount ({mark})</label>
                              <input
                                id={`disc-${l.key}`}
                                inputMode="decimal"
                                value={l.discount}
                                onChange={(e) => setLine(l.key, { discount: e.target.value })}
                                placeholder="0"
                                aria-invalid={l.discount !== '' && parseAmount(l.discount, currency) === null ? true : undefined}
                                className="h-7 w-20 rounded-md border border-line bg-surface px-2 text-right text-sm tabular-nums text-fg outline-none focus-visible:border-focus focus-visible:ring-3 focus-visible:ring-focus/20 aria-invalid:border-down aria-invalid:focus-visible:ring-2 aria-invalid:focus-visible:ring-down"
                              />
                            </div>
                          ) : null}
                          {problem ? (
                            <p className="text-xs font-medium text-down" role="alert">
                              {problem}
                            </p>
                          ) : null}
                        </li>
                      )
                    })}
                    {gift ? (
                      <li className="flex items-center justify-between gap-3 px-3 py-2.5 text-sm">
                        <span className="flex items-center gap-2 text-fg">
                          <Ticket className="size-4 text-fg-subtle" aria-hidden="true" />
                          <Bn>{gift.name}</Bn>
                          <Badge tone="accent">Voucher gift</Badge>
                        </span>
                        <span className="text-fg-muted">Free</span>
                      </li>
                    ) : null}
                  </ul>
                )}
              </CardBody>
            </Card>

            <Card>
              <CardHeader title="Payment, voucher and notes" />
              <CardBody className="flex flex-col gap-5 pt-0">
                <div className="grid gap-4 sm:grid-cols-2">
                  <Field label="Where the order came from">
                    <Select value={channel} onChange={(e) => setChannel(e.target.value as SalesChannel)} options={CHANNELS.map((c) => ({ value: c, label: channelLabel(c) }))} />
                  </Field>
                  {branches.multi ? (
                    <Field label="Branch" help="Its stock ships the order." error={fieldError(err, 'branch_id')}>
                      <Select
                        value={branchId}
                        onChange={(e) => setBranchId(e.target.value)}
                        options={branches.live.map((b) => ({ value: b.is_default ? '' : b.id, label: branchLabel(b) + (b.is_default ? ' (default)' : '') }))}
                      />
                    </Field>
                  ) : null}
                  <Field label="Payment">
                    <Select
                      value={pay}
                      onChange={(e) => setPay(e.target.value as PayMode)}
                      options={[
                        { value: 'cod', label: 'Cash on delivery' },
                        { value: 'advance', label: 'Advance paid, rest on delivery' },
                        { value: 'full', label: 'Paid in full' },
                      ]}
                    />
                  </Field>
                  {pay !== 'cod' ? (
                    <Field label="Paid with">
                      <Select value={provider} onChange={(e) => setProvider(e.target.value)} options={PROVIDERS} />
                    </Field>
                  ) : null}
                  {pay === 'advance' ? (
                    <Field
                      label={`Advance received (${mark})`}
                      error={fieldError(err, 'prepaid_minor') ?? (advance && advanceMinor === null ? `Enter an amount, ${amountExample(currency, 130)}` : undefined)}
                      help={s ? `Usually the delivery charge: ${formatMoney(usualDelivery, { currency, fraction: 'auto' })}.` : undefined}
                    >
                      <Input value={advance} onChange={(e) => setAdvance(e.target.value)} inputMode="decimal" className="tabular-nums" placeholder="130" />
                    </Field>
                  ) : null}
                </div>

                {meta.data?.features.vouchers !== false ? (
                  <Field label="Voucher code" error={voucherError ?? undefined} help={voucher && !voucherError ? `Applied: ${voucher}` : 'Codes from Games prize draws and campaigns.'}>
                    <div className="flex gap-2">
                      <Input
                        value={voucherText}
                        onChange={(e) => {
                          setVoucherText(e.target.value.toUpperCase())
                          setVoucherError(null)
                        }}
                        onKeyDown={(e) => {
                          if (e.key === 'Enter') {
                            e.preventDefault()
                            setVoucher(voucherText.replace(/[\s-]/g, ''))
                          }
                        }}
                        className="font-mono uppercase"
                        placeholder="ABCD-1234"
                        autoComplete="off"
                        spellCheck={false}
                      />
                      {voucher ? (
                        <Button
                          variant="secondary"
                          onClick={() => {
                            setVoucher('')
                            setVoucherText('')
                          }}
                        >
                          Remove
                        </Button>
                      ) : (
                        <Button variant="secondary" disabled={!voucherText.trim()} onClick={() => setVoucher(voucherText.replace(/[\s-]/g, ''))}>
                          Apply
                        </Button>
                      )}
                    </div>
                  </Field>
                ) : null}

                <div className="grid gap-4 sm:grid-cols-2">
                  {s?.allow_manual_discounts ? (
                    <Field label={`Order discount (${mark})`} error={fieldError(err, 'discount_minor') ?? (discount && discountMinor === null ? `Enter an amount, ${amountExample(currency, 100)}` : undefined)}>
                      <Input value={discount} onChange={(e) => setDiscount(e.target.value)} inputMode="decimal" className="tabular-nums" placeholder="0" />
                    </Field>
                  ) : null}
                  <Field
                    label={`Delivery charge by hand (${mark})`}
                    help={intl ? 'Leave empty for your shipping rate.' : 'Leave empty for the zone charge.'}
                    error={fieldError(err, 'delivery_charge_override_minor') ?? (overrideCharge && overrideMinor === null ? `Enter an amount, ${amountExample(currency, 70)}` : undefined)}
                  >
                    <Input value={overrideCharge} onChange={(e) => setOverrideCharge(e.target.value)} inputMode="decimal" className="tabular-nums" placeholder={s ? amountText(usualDelivery, currency) : ''} />
                  </Field>
                </div>
                <Field label="Order note" help="For your team and the packing slip." error={fieldError(err, 'notes')}>
                  <Textarea rows={2} value={notes} onChange={(e) => setNotes(e.target.value)} lang="bn" placeholder="Gift wrap, call before delivery" />
                </Field>
              </CardBody>
            </Card>
          </div>

          <aside className="flex flex-col gap-4 xl:sticky xl:top-20" aria-label="Order summary">
            <Card>
              <CardHeader
                title="Summary"
                actions={quote.isFetching ? <Spinner className="size-4 text-fg-subtle" label="Updating prices" /> : null}
              />
              <CardBody className="flex flex-col gap-1 pt-0 text-sm" aria-live="polite">
                {!lines.length ? (
                  <p className="text-fg-subtle">Add an item to see the total.</p>
                ) : !q ? (
                  quote.isError ? null : (
                    <div className="flex flex-col gap-2">
                      <Skeleton className="h-4" />
                      <Skeleton className="h-4 w-3/4" />
                      <Skeleton className="h-6" />
                    </div>
                  )
                ) : (
                  <div className={cn('flex flex-col gap-1 transition-opacity', quote.isFetching && 'opacity-70')}>
                    <SumRow label="Items">
                      <Money fraction="auto" minor={q.items_total_minor} currency={q.currency} />
                    </SumRow>
                    {q.manual_discount_minor > 0 ? (
                      <SumRow label="Discount">
                        −<Money fraction="auto" minor={q.manual_discount_minor} currency={q.currency} />
                      </SumRow>
                    ) : null}
                    {q.voucher_applied ? (
                      <SumRow label={<span>Voucher <span className="font-mono text-xs">{voucher}</span></span>}>
                        −<Money fraction="auto" minor={q.voucher_discount_minor} currency={q.currency} />
                      </SumRow>
                    ) : null}
                    <SumRow label={<span>Delivery <span className="text-xs text-fg-subtle">{q.delivery_charge_override_minor !== null ? 'by hand' : zoneLabel(q.delivery_zone).toLowerCase()}</span></span>}>
                      {q.delivery_charge_minor === 0 ? 'Free' : <Money fraction="auto" minor={q.delivery_charge_minor} currency={q.currency} />}
                    </SumRow>
                    {q.tax_minor > 0 ? (
                      <SumRow label={q.vat_inclusive ? 'VAT (included)' : 'VAT'}>
                        <Money fraction="auto" minor={q.tax_minor} currency={q.currency} />
                      </SumRow>
                    ) : null}
                    <div className="my-1.5 border-t border-line" />
                    <SumRow label="Total" strong>
                      <Money fraction="auto" minor={q.total_minor} currency={q.currency} className="font-display text-xl font-semibold" />
                    </SumRow>
                    {pay !== 'cod' ? (
                      <SumRow label="Paid now">
                        −<Money fraction="auto" minor={pay === 'full' ? q.total_minor : q.paid_minor} currency={q.currency} />
                      </SumRow>
                    ) : null}
                    <SumRow label="To collect on delivery" strong>
                      <Money fraction="auto" minor={pay === 'full' ? 0 : q.due_minor} currency={q.currency} />
                    </SumRow>
                    {!intl && !address.district ? <p className="mt-1 text-xs text-fg-subtle">Delivery is priced outside Dhaka until you pick a district.</p> : null}
                  </div>
                )}
                {err ? <ProblemNotice error={err} compact className="mt-3" /> : null}
              </CardBody>
            </Card>
            <div className="flex flex-col gap-2">
              <Button type="submit" variant="primary" size="lg" fullWidth loading={create.isPending && create.variables === true} disabled={!canSave || create.isPending || missing.length > 0}>
                Confirm order
              </Button>
              <Button variant="secondary" fullWidth loading={create.isPending && create.variables === false} disabled={!canSave || create.isPending} onClick={() => create.mutate(false)}>
                Save as draft
              </Button>
              <p className="text-xs text-fg-subtle">
                {missing.length && lines.length
                  ? `To confirm, add ${missing.join(', ').replace(/, ([^,]*)$/, ' and $1')}. A draft can be saved without them.`
                  : 'Confirming reserves the stock and sends the order to Order risk for its risk check.'}
              </p>
              {contact ? (
                <p className="text-xs text-fg-subtle">
                  Customer: <Bn>{contact.name || formatPhone(contact.phone)}</Bn>, {contact.stats.orders_count} earlier {contact.stats.orders_count === 1 ? 'order' : 'orders'}
                  {contact.stats.refused_count ? `, ${contact.stats.refused_count} refused` : ''}.
                </p>
              ) : null}
            </div>
          </aside>
        </form>
      </PageContainer>
    </div>
  )
}

function SumRow({ label, children, strong }: { label: ReactNode; children: ReactNode; strong?: boolean }) {
  return (
    <div className={cn('flex items-baseline justify-between gap-3', strong ? 'font-medium text-fg' : 'text-fg-muted')}>
      <span>{label}</span>
      <span className="tabular-nums">{children}</span>
    </div>
  )
}
