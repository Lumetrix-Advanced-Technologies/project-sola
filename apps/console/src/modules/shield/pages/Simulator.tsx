import { useEffect, useMemo, useState, type ReactNode } from 'react'
import { keepPreviousData } from '@tanstack/react-query'
import { ChevronDown, RotateCcw, Sparkles } from 'lucide-react'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { shield, type Evidence, type SimulateInput, type Simulation } from '@owletly/sdk/modules/shield'
import {
  Button,
  Card,
  CardBody,
  CardHeader,
  Field,
  Input,
  Money,
  Select,
  Skeleton,
  Spinner,
  Switch,
  cn,
  formatMoney,
  parseMoneyInput,
  toBengaliDigits,
} from '@owletly/ui'
import { ShieldPage } from '../components/ShieldPage'
import { EvidenceTable, ScoreLedger, ScoreRuler } from '../components/ScoreExplain'
import { ProblemNotice, fieldError } from '../lib/problem'
import { BASIS_LONG, DECISION, REASON, WALLET, channelLabel } from '../lib/labels'
import { DISTRICTS } from '../lib/districts'
import { pct, signedPoints } from '../lib/format'
import { confidenceWord } from '../lib/score'
import { useShieldSettings, useThresholds } from '../lib/queries'

interface Form {
  phone: string
  amount: string
  delivery: string
  district: string
  line1: string
  prepaid: boolean
  channel: string
  ev: Record<keyof Evidence, string>
  low: string
  high: string
  policy: '' | 'auto' | 'voice' | 'advance'
}

const NO_EVIDENCE: Form['ev'] = { dnet_w: '', rnet_w: '', dc: '', rc: '', dl: '', rl: '', b: '', v: '', q: '', device_phones: '' }

const START: Form = {
  phone: '01711000004',
  amount: '1450',
  delivery: '70',
  district: 'Dhaka',
  line1: 'House 12, Road 5, Dhanmondi',
  prepaid: false,
  channel: 'messenger',
  ev: NO_EVIDENCE,
  low: '',
  high: '',
  policy: '',
}

/**
 * Demo customers. The sandbox couriers answer by the phone's last digit (0–1 no history, 2–6 good, 9 mostly
 * refused); the others set the evidence directly so they behave the same in any workspace.
 */
const PRESETS: { id: string; label: string; note: string; form: Partial<Form> }[] = [
  {
    id: 'regular',
    label: 'Regular customer',
    note: 'Good courier history, full address',
    form: { phone: '01711000004', amount: '1450', delivery: '70', district: 'Dhaka', line1: 'House 12, Road 5, Dhanmondi' },
  },
  {
    id: 'new-big',
    label: 'New customer, big order',
    note: 'No history anywhere, ৳9,500',
    form: { phone: '01811000000', amount: '9500', delivery: '130', district: 'Chattogram', line1: '' },
  },
  {
    id: 'refused',
    label: 'Refused elsewhere',
    note: 'Couriers saw 8 of 10 come back',
    form: { phone: '01911000009', amount: '2200', delivery: '130', district: 'Khulna', line1: 'Sonadanga' },
  },
  {
    id: 'reported',
    label: 'Reported by two shops',
    note: 'Two verified network reports',
    form: { phone: '01711000003', amount: '1800', delivery: '70', district: 'Dhaka', line1: 'Mirpur 10', ev: { ...NO_EVIDENCE, b: '2' } },
  },
  {
    id: 'burst',
    label: 'Many orders today',
    note: '6 orders at other shops in 24 h',
    form: { phone: '01711000005', amount: '1200', delivery: '70', district: 'Gazipur', line1: 'Tongi', ev: { ...NO_EVIDENCE, v: '6' } },
  },
  {
    id: 'prepaid',
    label: 'Prepaid',
    note: 'Paid in full by bKash',
    form: { phone: '01811000000', amount: '3200', delivery: '70', district: 'Sylhet', line1: '', prepaid: true },
  },
]

const CHANNELS = ['messenger', 'whatsapp', 'instagram', 'web', 'live_stream', 'phone', 'pos']

function useDebounced<T>(value: T, ms: number): T {
  const [v, setV] = useState(value)
  useEffect(() => {
    const t = setTimeout(() => setV(value), ms)
    return () => clearTimeout(t)
  }, [value, ms])
  return v
}

function toInput(f: Form): { input: SimulateInput | null; local: Record<string, string> } {
  const local: Record<string, string> = {}
  const amount = parseMoneyInput(f.amount || '0')
  if (amount === null || amount < 0n) local.amount = 'Enter the order amount in taka, like 1450.'
  const delivery = f.delivery.trim() ? parseMoneyInput(f.delivery) : 0n
  if (delivery === null || delivery < 0n) local.delivery = 'Enter the delivery charge in taka, like 70.'
  const evidence: Evidence = {}
  for (const [k, raw] of Object.entries(f.ev) as [keyof Evidence, string][]) {
    if (!raw.trim()) continue
    const n = Number(raw)
    if (!Number.isFinite(n) || n < 0 || (k === 'q' && n > 1)) local[`evidence.${k}`] = k === 'q' ? 'Between 0 and 1.' : 'A number of 0 or more.'
    else evidence[k] = n
  }
  const settings: SimulateInput['settings'] = {}
  const threshold = (raw: string, field: string) => {
    const n = Number(raw)
    if (!Number.isInteger(n) || n < 0 || n > 100) local[`settings.${field}`] = 'A whole number from 0 to 100.'
    return n
  }
  if (f.low.trim()) settings.low_threshold = threshold(f.low, 'low_threshold')
  if (f.high.trim()) settings.high_threshold = threshold(f.high, 'high_threshold')
  if (f.policy) settings.new_customer_policy = f.policy
  if (Object.keys(local).length || amount === null || delivery === null) return { input: null, local }
  const goods = amount
  const input: SimulateInput = {
    amount_minor: Number(goods + (delivery ?? 0n)),
    total_minor: Number(goods + (delivery ?? 0n)),
    delivery_charge_minor: Number(delivery ?? 0n),
    currency: 'BDT',
    prepaid: f.prepaid,
    channel: f.channel,
    ...(f.phone.trim() ? { phone: f.phone.trim() } : {}),
    ...(f.line1.trim() ? { address: { line1: f.line1.trim(), district: f.district || undefined, country: 'BD' } } : f.district ? { district: f.district } : {}),
    ...(Object.keys(evidence).length ? { evidence } : {}),
    ...(Object.keys(settings).length ? { settings } : {}),
  }
  return { input, local }
}

export function Component() {
  const [form, setForm] = useState<Form>(START)
  const [preset, setPreset] = useState('regular')
  const [advanced, setAdvanced] = useState(false)
  const [bn, setBn] = useState(false)
  const settings = useShieldSettings()
  const tenant = useThresholds(settings.data)
  const { input, local } = useMemo(() => toInput(form), [form])
  const debounced = useDebounced(input, 350)
  const sim = useOwletlyQuery(['shield', 'simulate', debounced] as const, (c, { signal }) => shield.simulate(c, debounced!, { signal }), {
    enabled: Boolean(debounced),
    placeholderData: keepPreviousData,
    staleTime: 60_000,
    retry: false,
  })
  const low = form.low.trim() ? Number(form.low) : tenant.low
  const high = form.high.trim() ? Number(form.high) : tenant.high
  const set = <K extends keyof Form>(k: K, v: Form[K]) => {
    setPreset('')
    setForm((f) => ({ ...f, [k]: v }))
  }
  const setEv = (k: keyof Evidence, v: string) => {
    setPreset('')
    setForm((f) => ({ ...f, ev: { ...f.ev, [k]: v } }))
  }
  const err = (field: string, ...more: string[]) => local[field] ?? fieldError(sim.error, field, ...more)
  const usingOverrides = Object.values(form.ev).some((v) => v.trim()) || Boolean(form.low || form.high || form.policy)

  return (
    <ShieldPage
      title="What-if score"
      description="Try an order and see the decision shield would make, with every reason. Nothing is saved and no customer is contacted."
    >
      <div className="flex flex-col gap-2">
        <p className="text-sm font-medium text-fg" id="presets-label">
          Demo customers
        </p>
        <div
          role="group"
          aria-labelledby="presets-label"
          className="owletly-scroll -mx-4 flex gap-2 overflow-x-auto px-4 pb-1 sm:mx-0 sm:grid sm:grid-cols-2 sm:overflow-visible sm:px-0 lg:grid-cols-3"
        >
          {PRESETS.map((p) => (
            <button
              key={p.id}
              type="button"
              aria-pressed={preset === p.id}
              onClick={() => {
                setPreset(p.id)
                setForm({ ...START, ev: NO_EVIDENCE, ...p.form })
              }}
              className={cn(
                'flex shrink-0 flex-col items-start rounded-lg border px-3 py-2 text-left outline-none transition-colors focus-visible:ring-2 focus-visible:ring-[var(--shield-ink)]',
                preset === p.id ? 'border-fg bg-surface' : 'border-line bg-surface hover:border-line-strong',
              )}
            >
              <span className="text-sm font-medium text-fg">{p.label}</span>
              <span className="text-xs text-fg-subtle">{p.note}</span>
            </button>
          ))}
        </div>
      </div>

      <div className="grid grid-cols-1 gap-6 lg:grid-cols-[380px_minmax(0,1fr)]">
        <Card className="h-fit">
          <CardHeader title="The order" description="Changes update the score as you type." />
          <CardBody>
            <form className="flex flex-col gap-4" onSubmit={(e) => e.preventDefault()} aria-label="What-if order">
              <Field label="Customer phone" help="Bangladesh mobile. Leave empty for a customer with no number." error={err('phone')}>
                <Input
                  type="tel"
                  inputMode="tel"
                  autoComplete="off"
                  value={form.phone}
                  onChange={(e) => set('phone', e.target.value)}
                  placeholder="01712345678"
                />
              </Field>
              <div className="grid grid-cols-2 gap-3">
                <Field label="Goods" required error={err('amount', 'amount_minor')}>
                  <Input
                    inputMode="decimal"
                    value={form.amount}
                    onChange={(e) => set('amount', e.target.value)}
                    leading={<span className="text-fg-subtle">৳</span>}
                  />
                </Field>
                <Field label="Delivery charge" error={err('delivery', 'delivery_charge_minor')}>
                  <Input
                    inputMode="decimal"
                    value={form.delivery}
                    onChange={(e) => set('delivery', e.target.value)}
                    leading={<span className="text-fg-subtle">৳</span>}
                  />
                </Field>
              </div>
              <Field label="District" error={err('district', 'address.district')}>
                <Select value={form.district} onChange={(e) => set('district', e.target.value)} placeholder="No district">
                  {DISTRICTS.map((g) => (
                    <optgroup key={g.division} label={`${g.division} division`}>
                      {g.districts.map((d) => (
                        <option key={d} value={d}>
                          {d}
                        </option>
                      ))}
                    </optgroup>
                  ))}
                </Select>
              </Field>
              <Field label="Street address" help="House, road and area raise the address quality." error={err('address', 'address.line1')}>
                <Input value={form.line1} onChange={(e) => set('line1', e.target.value)} placeholder="House 12, Road 5, Dhanmondi" />
              </Field>
              <div className="grid grid-cols-2 items-end gap-3">
                <Field label="Channel">
                  <Select
                    value={form.channel}
                    onChange={(e) => set('channel', e.target.value)}
                    options={CHANNELS.map((c) => ({ value: c, label: channelLabel(c) }))}
                  />
                </Field>
                <label className="flex h-8.5 items-center justify-between gap-2 rounded-md border border-line px-3 text-sm text-fg">
                  Prepaid in full
                  <Switch checked={form.prepaid} onCheckedChange={(v) => set('prepaid', v)} tone="product" aria-label="Prepaid in full" />
                </label>
              </div>

              <div className="rounded-md border border-line">
                <button
                  type="button"
                  aria-expanded={advanced}
                  onClick={() => setAdvanced((a) => !a)}
                  className="flex w-full items-center justify-between gap-2 rounded-md px-3 py-2.5 text-left text-sm font-medium text-fg outline-none focus-visible:ring-2 focus-visible:ring-[var(--shield-ink)]"
                >
                  <span>
                    Override the history
                    {usingOverrides ? <span className="ml-2 text-xs font-normal text-fg-subtle">in use</span> : null}
                  </span>
                  <ChevronDown className={cn('size-4 text-fg-subtle transition-transform', advanced && 'rotate-180')} aria-hidden="true" />
                </button>
                {advanced ? (
                  <div className="flex flex-col gap-4 border-t border-line px-3 pb-3 pt-3">
                    <p className="text-xs text-fg-muted">Empty fields use the real lookup for this phone. Filled ones replace it.</p>
                    <EvidencePair label="Owletly network" a={['dnet_w', 'Delivered']} b={['rnet_w', 'Came back']} form={form} setEv={setEv} err={err} />
                    <EvidencePair label="Couriers" a={['dc', 'Delivered']} b={['rc', 'Came back']} form={form} setEv={setEv} err={err} />
                    <EvidencePair label="Your shop" a={['dl', 'Delivered']} b={['rl', 'Came back']} form={form} setEv={setEv} err={err} />
                    <div className="grid grid-cols-3 gap-2">
                      <Field label="Reports" error={err('evidence.b')}>
                        <Input size="sm" inputMode="numeric" value={form.ev.b} onChange={(e) => setEv('b', e.target.value)} placeholder="auto" />
                      </Field>
                      <Field label="Orders 24 h" error={err('evidence.v')}>
                        <Input size="sm" inputMode="numeric" value={form.ev.v} onChange={(e) => setEv('v', e.target.value)} placeholder="auto" />
                      </Field>
                      <Field label="Address 0–1" error={err('evidence.q')}>
                        <Input size="sm" inputMode="decimal" value={form.ev.q} onChange={(e) => setEv('q', e.target.value)} placeholder="auto" />
                      </Field>
                      <Field
                        label="Device's other numbers"
                        help="Other phone numbers this customer's device ordered with (DEVICE_REUSE, srs-2.1)."
                        error={err('evidence.device_phones')}
                      >
                        <Input size="sm" inputMode="numeric" value={form.ev.device_phones} onChange={(e) => setEv('device_phones', e.target.value)} placeholder="auto" />
                      </Field>
                    </div>
                    <p className="pt-1 text-xs font-medium text-fg">Try other settings</p>
                    <div className="grid grid-cols-3 gap-2">
                      <Field label="Call from" error={err('settings.low_threshold', 'low_threshold')}>
                        <Input size="sm" inputMode="numeric" value={form.low} onChange={(e) => set('low', e.target.value)} placeholder={String(tenant.low)} />
                      </Field>
                      <Field label="Advance from" error={err('settings.high_threshold', 'high_threshold')}>
                        <Input
                          size="sm"
                          inputMode="numeric"
                          value={form.high}
                          onChange={(e) => set('high', e.target.value)}
                          placeholder={String(tenant.high)}
                        />
                      </Field>
                      <Field label="New customers" error={err('settings.new_customer_policy', 'new_customer_policy')}>
                        <Select
                          size="sm"
                          value={form.policy}
                          onChange={(e) => set('policy', e.target.value as Form['policy'])}
                          options={[
                            { value: '', label: 'Yours' },
                            { value: 'auto', label: 'By score' },
                            { value: 'voice', label: 'Call' },
                            { value: 'advance', label: 'Advance' },
                          ]}
                        />
                      </Field>
                    </div>
                  </div>
                ) : null}
              </div>
              <Button
                variant="ghost"
                size="sm"
                icon={<RotateCcw />}
                className="self-start"
                onClick={() => {
                  setPreset('regular')
                  setForm(START)
                }}
              >
                Start over
              </Button>
            </form>
          </CardBody>
        </Card>

        <div className="flex min-w-0 flex-col gap-6 lg:sticky lg:top-4 lg:self-start">
          {sim.error ? (
            <ProblemNotice
              error={sim.error}
              title="Shield could not score this order"
              handledFields={['phone', 'amount_minor', 'delivery_charge_minor', 'district', 'address', 'evidence', 'settings', 'low_threshold', 'high_threshold', 'new_customer_policy']}
            />
          ) : null}
          <div
            className={cn('flex flex-col gap-6 transition-opacity', (sim.error || !input) && sim.data && 'pointer-events-none opacity-45')}
            aria-hidden={(sim.error || !input) && sim.data ? true : undefined}
          >
            <Result
              sim={sim.data}
              loading={sim.isPending && Boolean(debounced)}
              refreshing={sim.isFetching && !sim.isPending}
              low={low}
              high={high}
              bn={bn}
              setBn={setBn}
              invalid={!input}
            />
          </div>
        </div>
      </div>
    </ShieldPage>
  )
}

function EvidencePair({
  label,
  a,
  b,
  form,
  setEv,
  err,
}: {
  label: string
  a: [keyof Evidence, string]
  b: [keyof Evidence, string]
  form: Form
  setEv: (k: keyof Evidence, v: string) => void
  err: (f: string) => string | undefined
}) {
  return (
    <fieldset className="grid grid-cols-[88px_1fr_1fr] items-end gap-2">
      <legend className="sr-only">{label}</legend>
      <span aria-hidden="true" className="pb-1.5 text-xs text-fg-muted">
        {label}
      </span>
      {[a, b].map(([k, l]) => (
        <Field key={k} label={<span className="text-xs font-normal text-fg-subtle">{l}</span>} error={err(`evidence.${k}`)}>
          <Input size="sm" inputMode="decimal" value={form.ev[k]} onChange={(e) => setEv(k, e.target.value)} placeholder="auto" aria-label={`${label}: ${l}`} />
        </Field>
      ))}
    </fieldset>
  )
}

const NEXT: Record<string, string> = {
  auto_approve: 'Ships without a call. The courier collects the full amount at the door.',
  voice_confirm: 'The customer gets an automated call in Bengali and confirms by pressing 1. No answer: shield calls again, then follows your setting.',
  advance_fee: 'The customer gets a bKash or Nagad link for the delivery charge. It is taken off what they pay at the door.',
}

function Result({
  sim,
  loading,
  refreshing,
  low,
  high,
  bn,
  setBn,
  invalid,
}: {
  sim: Simulation | undefined
  loading: boolean
  refreshing: boolean
  low: number
  high: number
  bn: boolean
  setBn: (v: boolean) => void
  invalid: boolean
}) {
  if (!sim) {
    return (
      <Card>
        <CardBody className="flex flex-col gap-4 pt-5">
          {loading ? (
            <>
              <Skeleton className="h-12 w-56" />
              <Skeleton className="h-20 w-full" />
              <Skeleton className="h-40 w-full" />
            </>
          ) : (
            <p className="py-10 text-center text-sm text-fg-subtle">
              {invalid ? 'Fix the highlighted fields to see the score.' : 'Enter an amount to see the score.'}
            </p>
          )}
        </CardBody>
      </Card>
    )
  }
  const a = sim.assessment
  const d = DECISION[a.decision]
  const Icon = d.icon
  const fee = sim.advance_fee ?? a.advance_fee
  const scored = a.reasons.filter((r) => r.points !== 0)
  const line = bn
    ? [
        d.bn,
        `স্কোর ${toBengaliDigits(String(a.score))}`,
        ...scored.map((r) => `${REASON[r.code]?.bn ?? r.code} (${toBengaliDigits(signedPoints(r.points))})`),
      ].join(' · ')
    : [d.label, `score ${a.score}`, ...scored.map((r) => `${REASON[r.code]?.label ?? r.code} (${signedPoints(r.points)})`)].join(' · ')
  return (
    <>
      <Card aria-live="polite" aria-busy={refreshing}>
        <CardBody className="flex flex-col gap-6 pt-5">
          <div className="flex flex-wrap items-start justify-between gap-4">
            <div className="flex items-end gap-6">
              <div>
                <p className="text-xs text-fg-subtle">Score</p>
                <p className="font-display text-5xl font-semibold leading-none tracking-[-0.02em] text-fg tabular-nums">{a.score}</p>
              </div>
              <div className="min-w-0">
                <p className="text-xs text-fg-subtle">Shield would</p>
                <p className="flex items-center gap-2 text-xl font-medium text-fg">
                  <Icon className="size-5 text-[var(--shield-ink)]" aria-hidden="true" strokeWidth={1.75} />
                  {d.label}
                </p>
                {a.decision_basis !== 'score' ? <p className="max-w-sm text-sm text-fg-muted">{BASIS_LONG[a.decision_basis]}</p> : null}
              </div>
            </div>
            <div className="flex items-center gap-3">
              {refreshing ? (
                <span className="inline-flex items-center gap-1.5 text-xs text-fg-subtle">
                  <Spinner /> Updating
                </span>
              ) : null}
              <div role="group" aria-label="Summary language" className="inline-flex rounded-md border border-line-strong p-0.5">
                {[
                  [false, 'EN'],
                  [true, 'বাংলা'],
                ].map(([v, l]) => (
                  <button
                    key={String(v)}
                    type="button"
                    aria-pressed={bn === v}
                    lang={v ? 'bn' : undefined}
                    onClick={() => setBn(v as boolean)}
                    className={cn(
                      'h-6 rounded-[5px] px-2 text-xs outline-none focus-visible:ring-2 focus-visible:ring-[var(--shield-ink)]',
                      bn === v ? 'bg-inverse text-on-inverse' : 'text-fg-muted',
                    )}
                  >
                    {l as string}
                  </button>
                ))}
              </div>
            </div>
          </div>
          <p
            lang={bn ? 'bn' : undefined}
            className={cn('rounded-md bg-surface-2/60 px-3 py-2 text-fg', bn ? 'font-bengali text-[15px] leading-[1.6]' : 'text-sm')}
          >
            {line}
          </p>
          <p className="max-w-prose text-sm text-fg-muted">
            {NEXT[a.decision]}
            {fee ? (
              <>
                {' '}
                Advance asked: <Money minor={fee.amount_minor} currency={fee.currency} fraction="auto" className="font-medium text-fg" /> by {WALLET.bkash} or{' '}
                {WALLET.nagad}.
              </>
            ) : null}
          </p>
          <ScoreRuler probability={a.probability} reasons={a.reasons} score={a.score} decision={a.decision} low={low} high={high} />
          <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
            <Mini label="Refusal probability" value={pct(a.probability)} />
            <Mini label="Confidence" value={`${pct(a.confidence, 0)}`} sub={confidenceWord(a.confidence)} />
            <Mini label="Amount scored" value={<Money minor={a.inputs?.order.amount_minor ?? 0} fraction="auto" />} />
            <Mini
              label="Address quality"
              value={a.inputs ? a.inputs.order.address_quality.toFixed(2) : '—'}
              sub={a.inputs?.order.address?.district ?? undefined}
            />
          </div>
        </CardBody>
      </Card>
      <Card>
        <CardHeader title="How the score was built" />
        <CardBody>
          <ScoreLedger probability={a.probability} reasons={a.reasons} score={a.score} decision={a.decision} basis={a.decision_basis} low={low} high={high} />
        </CardBody>
      </Card>
      <Card>
        <CardHeader title="History behind it" description="What the network, couriers and your shop know about this number." />
        <CardBody>
          <EvidenceTable inputs={a.inputs} probability={a.probability} />
          <p className="mt-3 flex items-center gap-1.5 text-xs text-fg-subtle">
            <Sparkles className="size-3.5" aria-hidden="true" />
            Model <span className="font-mono">{a.model_version}</span>, not saved
            {sim.settings_overrides && Object.keys(sim.settings_overrides).length ? ', with your trial settings' : ''}. Amounts include the delivery charge (
            {formatMoney(a.inputs?.order.delivery_charge_minor ?? 0, { fraction: 'auto' })}).
          </p>
        </CardBody>
      </Card>
    </>
  )
}

function Mini({ label, value, sub }: { label: string; value: ReactNode; sub?: string }) {
  return (
    <div className="rounded-md bg-surface-2/60 px-3 py-2">
      <p className="text-xs text-fg-subtle">{label}</p>
      <p className="text-md font-medium tabular-nums text-fg">{value}</p>
      {sub ? <p className="text-2xs text-fg-subtle">{sub}</p> : null}
    </div>
  )
}
