import { useEffect, useState, type FormEvent } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { CircleCheck, ExternalLink, Minus, Plus, Search, Trash2 } from 'lucide-react'
import { checkout, checkoutKeys, type CheckoutMeta, type CreateLinkInput, type CreatedLink, type LinkChannel } from '@owletly/sdk/modules/checkout'
import { sales, salesKeys } from '@owletly/sdk/modules/sales'
import { stock, stockKeys } from '@owletly/sdk/modules/stock'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { Button, CopyButton, Dialog, Field, IconButton, Input, Money, OrderStatusPill, Select, Skeleton, buttonClass, cn, useToast } from '@owletly/ui'
import { ContactPicker } from '../../closer/components/ContactPicker'
import { ProblemNotice, fieldError } from '../../closer/components/ProblemNotice'
import { priceRuleLabel } from '../../closer/lib/labels'
import { langOf } from '../../closer/lib/text'

interface Line {
  productId: string
  name: string
  code?: string
  priceMinor: number
  currency: string
  rule?: string
  qty: number
  variant: string
  hasVariants: boolean
}

function useDebounced<T>(value: T, ms = 250): T {
  const [v, setV] = useState(value)
  useEffect(() => {
    const t = setTimeout(() => setV(value), ms)
    return () => clearTimeout(t)
  }, [value, ms])
  return v
}

function ProductSearch({ onAdd, disabled }: { onAdd: (l: Line) => void; disabled?: boolean }) {
  const [q, setQ] = useState('')
  const dq = useDebounced(q.trim())
  const res = useOwletlyQuery(stockKeys.search(dq), (c, { signal }) => stock.search(c, dq, { limit: 6 }, { signal }), { enabled: dq.length >= 1, staleTime: 30_000 })
  const hits = res.data?.data ?? []
  return (
    <div className="flex flex-col gap-2">
      <Input aria-label="Find a product" placeholder="Product name or code, e.g. A2" leading={<Search />} value={q} onChange={(e) => setQ(e.target.value)} disabled={disabled} />
      {dq ? (
        <div className="overflow-hidden rounded-md border border-line">
          {res.isPending ? (
            <div className="flex flex-col gap-2 p-3">
              <Skeleton className="h-3.5 w-2/3" />
              <Skeleton className="h-3.5 w-1/2" />
            </div>
          ) : res.isError ? (
            <ProblemNotice error={res.error} compact className="m-2" />
          ) : hits.length === 0 ? (
            <p className="px-3 py-2.5 text-sm text-fg-muted">No product matches “{dq}”.</p>
          ) : (
            <ul>
              {hits.map((p) => {
                const rule = priceRuleLabel(p.quote?.rule)
                const sellable = p.quote ? p.quote.available || p.quote.pre_order : true
                return (
                  <li key={p.id}>
                    <button
                      type="button"
                      disabled={!sellable}
                      onClick={() => {
                        onAdd({
                          productId: p.id,
                          name: p.name,
                          code: p.codes[0],
                          priceMinor: p.quote?.price.minor ?? p.list_price_minor,
                          currency: p.quote?.price.currency ?? p.currency,
                          rule: p.quote?.rule,
                          qty: 1,
                          variant: '',
                          hasVariants: p.variant_count > 0,
                        })
                        setQ('')
                      }}
                      className="flex w-full items-center gap-3 border-b border-line px-3 py-2 text-left text-sm focus-visible:-outline-offset-2 last:border-0 hover:bg-surface-2 focus-visible:bg-surface-2 disabled:opacity-50"
                    >
                      <span className="min-w-0 flex-1">
                        <span className="block truncate text-fg">
                          {p.name}
                          {p.codes[0] ? <span className="ml-1.5 font-mono text-2xs text-fg-subtle">{p.codes[0]}</span> : null}
                        </span>
                        <span className="block text-xs text-fg-subtle">
                          {!sellable ? 'Not sold right now' : rule?.seasonal ? rule.label : p.variant_count ? `${p.variant_count} sizes or colours` : 'In catalog'}
                        </span>
                      </span>
                      <Money fraction="auto" minor={p.quote?.price.minor ?? p.list_price_minor} currency={p.quote?.price.currency ?? p.currency} className="text-fg" />
                      <Plus className="size-4 text-fg-subtle" aria-hidden="true" />
                    </button>
                  </li>
                )
              })}
            </ul>
          )}
        </div>
      ) : null}
    </div>
  )
}

function OrderPicker({ value, onChange }: { value: string; onChange: (id: string) => void }) {
  const [q, setQ] = useState('')
  const dq = useDebounced(q.trim())
  const params = { q: dq || undefined, limit: 6 }
  const res = useOwletlyQuery(salesKeys.orders(params), (c, { signal }) => sales.listOrders(c, params, { signal }), { staleTime: 30_000 })
  return (
    <div className="flex flex-col gap-2">
      <Input aria-label="Find an order" placeholder="Order number, name or phone" leading={<Search />} value={q} onChange={(e) => setQ(e.target.value)} />
      <div className="overflow-hidden rounded-md border border-line">
        {res.isPending ? (
          <div className="flex flex-col gap-2 p-3">
            <Skeleton className="h-3.5 w-2/3" />
          </div>
        ) : res.isError ? (
          <ProblemNotice error={res.error} compact className="m-2" />
        ) : (res.data?.data ?? []).length === 0 ? (
          <p className="px-3 py-2.5 text-sm text-fg-muted">No order matches.</p>
        ) : (
          <ul aria-label="Orders">
            {(res.data?.data ?? []).map((o) => (
              <li key={o.id}>
                <button
                  type="button"
                  aria-pressed={value === o.id}
                  onClick={() => onChange(o.id)}
                  className={cn('flex w-full items-center gap-3 border-b border-line px-3 py-2 text-left text-sm focus-visible:-outline-offset-2 last:border-0 hover:bg-surface-2 focus-visible:bg-surface-2', value === o.id && 'bg-accent-soft/60')}
                >
                  <span className="min-w-0 flex-1">
                    <span className="block font-mono text-xs text-fg">{o.number}</span>
                    <span lang={langOf(o.customer.name)} className="block truncate text-xs text-fg-subtle">
                      {o.customer.name || 'No name'}
                    </span>
                  </span>
                  <OrderStatusPill status={o.status} />
                  <Money fraction="auto" minor={o.total_minor} currency={o.currency} className="w-20 text-right" />
                  {value === o.id ? <CircleCheck className="size-4 text-fg" aria-hidden="true" /> : null}
                </button>
              </li>
            ))}
          </ul>
        )}
      </div>
    </div>
  )
}

const CHANNELS: { value: LinkChannel; label: string }[] = [
  { value: 'messenger', label: 'Messenger' },
  { value: 'instagram', label: 'Instagram' },
  { value: 'whatsapp', label: 'WhatsApp' },
  { value: 'web', label: 'Web' },
  { value: 'manual', label: 'Sent by hand (SMS, call)' },
]

export function CreateLinkDialog({ open, onClose, meta }: { open: boolean; onClose: () => void; meta: CheckoutMeta | undefined }) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const [purpose, setPurpose] = useState<'checkout' | 'order_status'>('checkout')
  const [contact, setContact] = useState<string[]>([])
  const [lines, setLines] = useState<Line[]>([])
  const [orderId, setOrderId] = useState('')
  const [channel, setChannel] = useState<LinkChannel>('messenger')
  const [ttl, setTtl] = useState('')
  const [note, setNote] = useState('')
  const [created, setCreated] = useState<CreatedLink | null>(null)
  const settings = meta?.settings
  const maxQty = settings?.max_qty_per_line ?? 10
  const maxLines = settings?.max_cart_lines ?? 30

  // Every opening starts a fresh form (state adjusted while rendering, not in an effect).
  const [wasOpen, setWasOpen] = useState(open)
  if (open !== wasOpen) {
    setWasOpen(open)
    if (open) {
      setPurpose('checkout')
      setContact([])
      setLines([])
      setOrderId('')
      setChannel('messenger')
      setTtl('')
      setNote('')
      setCreated(null)
    }
  }

  const create = useOwletlyMutation((c, input: CreateLinkInput) => checkout.createLink(c, input), {
    onSuccess: (res) => {
      setCreated(res)
      void qc.invalidateQueries({ queryKey: checkoutKeys.all })
      toast({ tone: 'ok', title: 'Link created' })
    },
  })

  function submit(e: FormEvent) {
    e.preventDefault()
    const input: CreateLinkInput = {
      purpose,
      channel,
      contact_id: contact[0],
      ttl_minutes: ttl ? Number(ttl) * 60 : undefined,
      note: note.trim() || undefined,
    }
    if (purpose === 'checkout') input.cart = lines.map((l) => ({ product_id: l.productId, qty: l.qty, variant: l.variant.trim() || undefined }))
    else input.order_id = orderId
    create.mutate(input)
  }

  const total = lines.reduce((n, l) => n + l.priceMinor * l.qty, 0)
  const err = create.error
  const canSubmit = purpose === 'checkout' ? lines.length > 0 : Boolean(orderId)
  const ttlDefault = purpose === 'checkout' ? settings?.link_ttl_hours : settings?.order_status_ttl_hours
  const ttlMax = settings?.max_link_ttl_hours ?? 2160
  const ttlOptions = [24, 72, 168, 720].filter((h) => h <= ttlMax)

  return (
    <Dialog
      open={open}
      onClose={() => !create.isPending && onClose()}
      size="lg"
      title={created ? 'Link ready to send' : 'New checkout link'}
      description={created ? undefined : 'A one-tap page the customer opens in chat. Prices come from your catalog when they open it.'}
      footer={
        created ? (
          <>
            <Button variant="ghost" onClick={() => setCreated(null)}>
              Create another
            </Button>
            <Button variant="primary" onClick={onClose}>
              Done
            </Button>
          </>
        ) : (
          <>
            <Button variant="ghost" onClick={onClose} disabled={create.isPending}>
              Cancel
            </Button>
            <Button variant="primary" type="submit" form="create-link-form" loading={create.isPending} disabled={!canSubmit}>
              Create link
            </Button>
          </>
        )
      }
    >
      {created ? (
        <div className="flex flex-col gap-4 pb-3">
          <p className="text-sm text-fg-muted">Paste it into the chat. It works until {new Date(created.link.expires_at).toLocaleString('en-GB', { day: 'numeric', month: 'short', hour: 'numeric', minute: '2-digit', hour12: true, timeZone: 'Asia/Dhaka' })} (Dhaka) and can be used once.</p>
          <div className="flex items-center gap-1 rounded-lg border border-line bg-surface-2/60 px-3 py-2.5">
            <span className="min-w-0 flex-1 break-all font-mono text-xs text-fg">{created.url}</span>
            <CopyButton text={created.url} label="Copy link" />
          </div>
          <a href={created.url} target="_blank" rel="noreferrer noopener" className={cn(buttonClass({ variant: 'secondary' }), 'self-start')}>
            Preview the customer's page
            <ExternalLink />
          </a>
        </div>
      ) : (
        <form id="create-link-form" onSubmit={submit} className="flex flex-col gap-5 pb-3" noValidate>
          <div role="radiogroup" aria-label="Link type" className="grid gap-2 sm:grid-cols-2">
            {(
              [
                ['checkout', 'Order link', 'A prefilled cart the customer confirms.'],
                ['order_status', 'Tracking link', 'Lets a customer follow an existing order.'],
              ] as const
            ).map(([v, t, d]) => (
              <label
                key={v}
                className={cn(
                  'flex cursor-pointer flex-col gap-0.5 rounded-lg border px-3 py-2.5 has-[:focus-visible]:outline-2 has-[:focus-visible]:outline-offset-2 has-[:focus-visible]:outline-focus',
                  purpose === v ? 'border-inverse shadow-xs' : 'border-line hover:border-line-strong',
                  meta && !meta.creatable_purposes.includes(v) && 'pointer-events-none opacity-50',
                )}
              >
                <input type="radio" name="purpose" className="sr-only" checked={purpose === v} onChange={() => setPurpose(v)} />
                <span className="text-sm font-medium text-fg">{t}</span>
                <span className="text-xs text-fg-subtle">{d}</span>
              </label>
            ))}
          </div>

          {purpose === 'checkout' ? (
            <Field label="Cart" error={fieldError(err, 'cart', 'cart.0.qty', 'cart.0.product_id')} labelAside={lines.length ? `${lines.length} of ${maxLines} lines` : undefined}>
              <div className="flex flex-col gap-2">
                {lines.length ? (
                  <ul className="flex flex-col divide-y divide-line rounded-md border border-line">
                    {lines.map((l, i) => {
                      const rule = priceRuleLabel(l.rule)
                      return (
                        <li key={l.productId} className="flex flex-wrap items-center gap-x-3 gap-y-2 px-3 py-2.5">
                          <div className="min-w-0 flex-1 basis-48">
                            <p className="truncate text-sm text-fg">
                              {l.name}
                              {l.code ? <span className="ml-1.5 font-mono text-2xs text-fg-subtle">{l.code}</span> : null}
                            </p>
                            <p className="text-xs text-fg-subtle">
                              <Money fraction="auto" minor={l.priceMinor} currency={l.currency} /> each{rule?.seasonal ? `, ${rule.label.toLowerCase()}` : ''}
                            </p>
                            {l.hasVariants ? (
                              <Input
                                size="sm"
                                className="mt-1.5 max-w-56"
                                aria-label={`Size or colour note for ${l.name}`}
                                placeholder="Size / colour, optional"
                                title="Leave empty and the customer picks a size and colour on the page"
                                value={l.variant}
                                onChange={(e) => setLines((xs) => xs.map((x, j) => (j === i ? { ...x, variant: e.target.value } : x)))}
                              />
                            ) : null}
                          </div>
                          <div className="flex items-center gap-1" role="group" aria-label={`Quantity of ${l.name}`}>
                            <IconButton size="sm" variant="secondary" aria-label="One less" disabled={l.qty <= 1} onClick={() => setLines((xs) => xs.map((x, j) => (j === i ? { ...x, qty: x.qty - 1 } : x)))}>
                              <Minus />
                            </IconButton>
                            <span className="w-7 text-center text-sm tabular-nums" aria-live="polite">
                              {l.qty}
                            </span>
                            <IconButton size="sm" variant="secondary" aria-label="One more" disabled={l.qty >= maxQty} onClick={() => setLines((xs) => xs.map((x, j) => (j === i ? { ...x, qty: x.qty + 1 } : x)))}>
                              <Plus />
                            </IconButton>
                          </div>
                          <Money fraction="auto" minor={l.priceMinor * l.qty} currency={l.currency} className="w-20 text-right text-sm font-medium" />
                          <IconButton size="sm" aria-label={`Remove ${l.name}`} onClick={() => setLines((xs) => xs.filter((_, j) => j !== i))}>
                            <Trash2 />
                          </IconButton>
                        </li>
                      )
                    })}
                    <li className="flex items-center justify-between px-3 py-2 text-sm">
                      <span className="text-fg-muted">Items, before delivery</span>
                      <Money fraction="auto" minor={total} currency={lines[0]?.currency ?? 'BDT'} className="font-semibold" />
                    </li>
                  </ul>
                ) : null}
                {lines.length < maxLines ? (
                  <ProductSearch
                    onAdd={(l) =>
                      setLines((xs) => (xs.some((x) => x.productId === l.productId) ? xs.map((x) => (x.productId === l.productId ? { ...x, qty: Math.min(maxQty, x.qty + 1) } : x)) : [...xs, l]))
                    }
                  />
                ) : null}
              </div>
            </Field>
          ) : (
            <Field label="Order" error={fieldError(err, 'order_id')} required>
              <OrderPicker value={orderId} onChange={setOrderId} />
            </Field>
          )}

          <Field label="Customer" help={purpose === 'checkout' ? 'Optional. Their saved name, phone and address prefill the page (masked).' : 'Optional.'} error={fieldError(err, 'contact_id')}>
            <ContactPicker value={contact} onChange={setContact} label="Find the customer" />
          </Field>

          <div className="grid gap-4 sm:grid-cols-2">
            <Field label="Sent through" error={fieldError(err, 'channel')}>
              <Select value={channel} onChange={(e) => setChannel(e.target.value as LinkChannel)} options={CHANNELS} />
            </Field>
            <Field label="Works for" error={fieldError(err, 'ttl_minutes')}>
              <Select
                value={ttl}
                onChange={(e) => setTtl(e.target.value)}
                options={[
                  { value: '', label: ttlDefault ? `Store default (${ttlDefault >= 48 ? `${Math.round(ttlDefault / 24)} days` : `${ttlDefault} hours`})` : 'Store default' },
                  ...ttlOptions.map((h) => ({ value: String(h), label: h >= 48 ? `${h / 24} days` : `${h} hours` })),
                ]}
              />
            </Field>
          </div>
          <Field label="Note for your team" error={fieldError(err, 'note')}>
            <Input value={note} onChange={(e) => setNote(e.target.value)} placeholder="Called about the blue kurti" maxLength={300} />
          </Field>
          {err ? <ProblemNotice error={err} title="The link was not created" /> : null}
        </form>
      )}
    </Dialog>
  )
}
