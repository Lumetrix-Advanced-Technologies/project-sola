import { useEffect, useMemo, useState, type FormEvent } from 'react'
import { Link, useNavigate, useParams } from 'react-router'
import { ArrowDown, ArrowUp, FlaskConical, Lock, MonitorPlay, Trash2 } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { ProblemError } from '@owletly/sdk'
import { live, liveKeys, type LiveFeaturedInput, type LiveParsed, type LivePlatform, type LiveSession, type LiveSessionPatch } from '@owletly/sdk/modules/live'
import type { Product } from '@owletly/sdk/modules/stock'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import {
  Button,
  Card,
  CardBody,
  CardHeader,
  EmptyState,
  Field,
  IconButton,
  Input,
  Select,
  Skeleton,
  Textarea,
  buttonClass,
  cn,
  formatMoney,
  parseMoneyInput,
  useToast,
} from '@owletly/ui'
import { LivePage, SessionsCrumb } from '../components/LivePage'
import { ProductSearch } from '../components/ProductSearch'
import { ReplyTemplates } from '../components/ReplyTemplates'
import { ParsedChips, CommentText } from '../components/CommentText'
import { Code, SessionStatusBadge } from '../components/bits'
import { fromDhakaLocalInput, toDhakaLocalInput } from '../lib/format'
import { NO_PERMISSION, PERM, usePermissions } from '../lib/permissions'
import { ProblemNotice, fieldError } from '../lib/problem'
import { useFeaturedStock, useInvalidateLive, useSession } from '../lib/queries'

interface FeaturedDraft {
  key: string
  product_id: string
  name: string
  sku: string
  currency: string
  code: string
  /** Major units as typed ("1450"); "" = no overlay price. */
  livePrice: string
  maxPerCustomer: string
}

interface Draft {
  title: string
  platform: LivePlatform
  account_id: string
  external_video_id: string
  scheduledAt: string
  lockTtl: string
  codePattern: string
  notes: string
  currentCode: string
  featured: FeaturedDraft[]
}

const EMPTY: Draft = {
  title: '',
  platform: 'facebook',
  account_id: '',
  external_video_id: '',
  scheduledAt: '',
  lockTtl: '',
  codePattern: '',
  notes: '',
  currentCode: '',
  featured: [],
}

function draftFrom(s: LiveSession): Draft {
  return {
    title: s.title,
    platform: s.platform,
    account_id: s.account_id,
    external_video_id: s.external_video_id,
    scheduledAt: toDhakaLocalInput(s.scheduled_at),
    lockTtl: s.lock_ttl_minutes ? String(s.lock_ttl_minutes) : '',
    codePattern: s.code_pattern,
    notes: s.notes,
    currentCode: s.current_code,
    featured: [...s.featured]
      .sort((a, b) => a.position - b.position)
      .map((f) => ({
        key: f.product_id,
        product_id: f.product_id,
        name: f.name,
        sku: f.sku,
        currency: f.currency,
        code: f.code,
        livePrice: f.live_price_minor !== null ? formatMoney(f.live_price_minor, { currency: f.currency, symbol: false, fraction: 'auto', grouping: 'international' }).replace(/,/g, '') : '',
        maxPerCustomer: f.max_per_customer !== null ? String(f.max_per_customer) : '',
      })),
  }
}

function featuredInput(d: FeaturedDraft): LiveFeaturedInput {
  const price = d.livePrice.trim() ? parseMoneyInput(d.livePrice, d.currency) : null
  const max = d.maxPerCustomer.trim() ? Number(d.maxPerCustomer) : null
  return {
    product_id: d.product_id,
    code: d.code.trim().toUpperCase() || undefined,
    live_price_minor: price === null ? null : Number(price),
    max_per_customer: max,
  }
}

/** Client checks that save a round trip; the server validates everything again. */
function validate(d: Draft): Record<string, string> {
  const e: Record<string, string> = {}
  if (!d.title.trim()) e.title = 'Give the session a title your team will recognise.'
  const ttl = d.lockTtl.trim()
  if (ttl && (!/^\d+$/.test(ttl) || Number(ttl) < 1 || Number(ttl) > 1440)) e.lock_ttl_minutes = 'Use whole minutes from 1 to 1440, or leave it empty.'
  const seen = new Map<string, number>()
  d.featured.forEach((f, i) => {
    const code = f.code.trim().toUpperCase()
    if (code) {
      if (!/^[A-Z0-9#-]{1,16}$/.test(code)) e[`featured[${i}].code`] = 'Letters and digits only, like A12.'
      else if (seen.has(code)) e[`featured[${i}].code`] = `${code} is used twice.`
      seen.set(code, i)
    }
    if (f.livePrice.trim() && parseMoneyInput(f.livePrice, f.currency) === null) e[`featured[${i}].live_price_minor`] = 'Type an amount like 1450.'
    if (f.maxPerCustomer.trim() && (!/^\d+$/.test(f.maxPerCustomer.trim()) || Number(f.maxPerCustomer) < 1)) e[`featured[${i}].max_per_customer`] = 'A whole number, 1 or more.'
  })
  return e
}

/** "Test a comment": the server parser against this session's code pattern. */
function PatternTester({ pattern, sessionId }: { pattern: string; sessionId?: string }) {
  const [text, setText] = useState('A12 M 2ta')
  const [debounced, setDebounced] = useState({ text, pattern })
  useEffect(() => {
    const t = setTimeout(() => setDebounced({ text, pattern }), 350)
    return () => clearTimeout(t)
  }, [text, pattern])
  const res = useOwletlyQuery(
    ['live', 'parse', debounced.text, debounced.pattern, sessionId ?? ''],
    (c, { signal }) => live.parse(c, { text: debounced.text, code_pattern: debounced.pattern || undefined, session_id: sessionId }, { signal }),
    { enabled: Boolean(debounced.text.trim()), staleTime: Infinity },
  )
  const parsed: LiveParsed | undefined = res.data?.parsed
  return (
    <div className="flex flex-col gap-2 rounded-md border border-line bg-surface-2/50 p-3">
      <Field label="Test a comment" help="Type what a viewer might write. Bangla digits and Banglish work.">
        <Input value={text} onChange={(e) => setText(e.target.value)} lang="bn" className="text-[14px]" />
      </Field>
      <div aria-live="polite" className="min-h-11 text-sm">
        {res.isError ? (
          <ProblemNotice error={res.error} compact />
        ) : res.data?.pattern_error ? (
          <p className="text-down">The pattern does not compile: {res.data.pattern_error}. The workspace default is used instead.</p>
        ) : parsed ? (
          <div className="flex flex-col gap-1.5">
            <CommentText text={debounced.text} parsed={parsed} />
            <div className="flex flex-wrap items-center gap-2 text-xs text-fg-muted">
              <span className="font-medium text-fg">
                {parsed.intent === 'claim' ? (parsed.negated ? 'Not a claim (said no)' : 'Claim') : parsed.intent === 'price' ? 'Price question' : 'Not a claim'}
              </span>
              <ParsedChips parsed={parsed} />
            </div>
          </div>
        ) : res.isFetching ? (
          <Skeleton className="h-5 w-48" />
        ) : null}
      </div>
    </div>
  )
}

function FeaturedRow({
  f,
  index,
  count,
  onScreen,
  disabled,
  errors,
  stockLeft,
  onChange,
  onRemove,
  onMove,
  onScreenChange,
}: {
  f: FeaturedDraft
  index: number
  count: number
  onScreen: boolean
  disabled: boolean
  errors: Record<string, string>
  stockLeft: { available: number } | null | 'forbidden' | 'loading'
  onChange: (patch: Partial<FeaturedDraft>) => void
  onRemove: () => void
  onMove: (dir: -1 | 1) => void
  onScreenChange: () => void
}) {
  const codeErr = errors[`featured[${index}].code`]
  const priceErr = errors[`featured[${index}].live_price_minor`]
  const maxErr = errors[`featured[${index}].max_per_customer`]
  return (
    <li className={cn('grid grid-cols-2 gap-x-3 gap-y-2 px-4 py-3 md:grid-cols-[88px_minmax(0,1fr)_120px_96px_auto] md:items-start', onScreen && 'bg-product-soft/60')}>
      <div className="col-span-2 flex items-center gap-2 md:col-span-1 md:block">
        <label className="sr-only" htmlFor={`code-${f.key}`}>
          Code for {f.name}
        </label>
        <Input
          id={`code-${f.key}`}
          value={f.code}
          onChange={(e) => onChange({ code: e.target.value.toUpperCase() })}
          placeholder="A1"
          disabled={disabled}
          aria-invalid={codeErr ? true : undefined}
          className="w-24 font-mono font-semibold uppercase md:w-full"
          autoComplete="off"
          spellCheck={false}
        />
        <span className="min-w-0 md:hidden">
          <span className="block truncate text-sm font-medium text-fg">{f.name}</span>
        </span>
        {codeErr ? <p className="text-xs text-down md:mt-1">{codeErr}</p> : null}
      </div>
      <div className="col-span-2 hidden min-w-0 md:col-span-1 md:block">
        <p className="truncate text-sm font-medium text-fg">{f.name}</p>
        <p className="flex flex-wrap items-center gap-x-2 text-xs text-fg-subtle">
          <Code className="text-2xs text-fg-subtle">{f.sku}</Code>
          {stockLeft === 'loading' ? (
            <span>checking stock…</span>
          ) : stockLeft === 'forbidden' ? null : stockLeft ? (
            <span className={cn(stockLeft.available <= 0 && 'font-medium text-down')}>{stockLeft.available <= 0 ? 'Out of stock' : `${stockLeft.available} in stock`}</span>
          ) : null}
        </p>
        <label className="mt-1.5 inline-flex cursor-pointer items-center gap-1.5 text-xs text-fg-muted">
          <input type="radio" name="on-screen" checked={onScreen} onChange={onScreenChange} disabled={disabled} aria-label={`Show ${f.name} on screen first`} className="accent-[var(--live-mark)]" />
          On screen first
        </label>
      </div>
      <Field error={priceErr} className="min-w-0">
        <Input
          aria-label={`Live price for ${f.name}`}
          value={f.livePrice}
          onChange={(e) => onChange({ livePrice: e.target.value })}
          placeholder="Catalog"
          leading="৳"
          inputMode="decimal"
          disabled={disabled}
          className="tabular-nums"
        />
      </Field>
      <Field error={maxErr} className="min-w-0">
        <Input
          aria-label={`Most per viewer for ${f.name}`}
          value={f.maxPerCustomer}
          onChange={(e) => onChange({ maxPerCustomer: e.target.value })}
          placeholder="No limit"
          inputMode="numeric"
          disabled={disabled}
          className="tabular-nums"
        />
      </Field>
      <div className="col-span-2 flex items-center justify-end gap-0.5 md:col-span-1">
        <label className="mr-auto inline-flex cursor-pointer items-center gap-1.5 text-xs text-fg-muted md:hidden">
          <input type="radio" name="on-screen-m" checked={onScreen} onChange={onScreenChange} disabled={disabled} aria-label={`Show ${f.name} on screen first`} className="accent-[var(--live-mark)]" />
          On screen first
        </label>
        <IconButton aria-label={`Move ${f.name} up`} size="sm" disabled={disabled || index === 0} onClick={() => onMove(-1)}>
          <ArrowUp />
        </IconButton>
        <IconButton aria-label={`Move ${f.name} down`} size="sm" disabled={disabled || index === count - 1} onClick={() => onMove(1)}>
          <ArrowDown />
        </IconButton>
        <IconButton aria-label={`Remove ${f.name}`} size="sm" disabled={disabled} onClick={onRemove}>
          <Trash2 />
        </IconButton>
      </div>
    </li>
  )
}

function SetupForm({ session }: { session: LiveSession | null }) {
  const navigate = useNavigate()
  const qc = useQueryClient()
  const { toast } = useToast()
  const invalidate = useInvalidateLive()
  const perms = usePermissions()
  const canManage = perms.can(PERM.manage)
  const canStock = perms.can(PERM.stockRead)
  const ended = session?.status === 'ended'
  const locked = !canManage || ended
  const initial = useMemo(() => (session ? draftFrom(session) : EMPTY), [session])
  const [d, setD] = useState<Draft>(initial)
  const [clientErrors, setClientErrors] = useState<Record<string, string>>({})
  const set = (patch: Partial<Draft>) => setD((x) => ({ ...x, ...patch }))
  const setFeatured = (fn: (list: FeaturedDraft[]) => FeaturedDraft[]) => setD((x) => ({ ...x, featured: fn(x.featured) }))

  const stockQueries = useFeaturedStock(d.featured, canStock, false)

  const save = useOwletlyMutation(async (c, draft: Draft) => {
    const featured = draft.featured.map(featuredInput)
    const ttl = draft.lockTtl.trim() ? Number(draft.lockTtl) : null
    const scheduled = fromDhakaLocalInput(draft.scheduledAt)
    const current = draft.currentCode.trim().toUpperCase() || featured[0]?.code || ''
    if (!session) {
      return live.createSession(c, {
        title: draft.title.trim(),
        platform: draft.platform,
        account_id: draft.account_id.trim() || undefined,
        external_video_id: draft.external_video_id.trim() || undefined,
        scheduled_at: scheduled,
        lock_ttl_minutes: ttl,
        code_pattern: draft.codePattern.trim() || undefined,
        current_code: current || undefined,
        notes: draft.notes.trim() || undefined,
        featured,
      })
    }
    const patch: LiveSessionPatch = { version: session.version }
    if (draft.title.trim() !== session.title) patch.title = draft.title.trim()
    if (draft.account_id.trim() !== session.account_id) patch.account_id = draft.account_id.trim()
    if (draft.external_video_id.trim() !== session.external_video_id) patch.external_video_id = draft.external_video_id.trim()
    if (scheduled && scheduled !== (session.scheduled_at ? new Date(session.scheduled_at).toISOString() : null)) patch.scheduled_at = scheduled
    if ((ttl ?? 0) !== (session.lock_ttl_minutes ?? 0)) patch.lock_ttl_minutes = ttl ?? 0
    if (draft.codePattern.trim() !== session.code_pattern) patch.code_pattern = draft.codePattern.trim()
    if (draft.notes.trim() !== session.notes) patch.notes = draft.notes.trim()
    const before = JSON.stringify(initial.featured.map(featuredInput))
    const featuredChanged = JSON.stringify(featured) !== before
    // featured first, so a current code that only exists in the new list is accepted
    let out = session
    if (featuredChanged) out = await live.setFeatured(c, session.id, featured)
    if (current !== session.current_code) patch.current_code = current
    if (Object.keys(patch).length > 1) out = await live.updateSession(c, session.id, featuredChanged ? { ...patch, version: out.version } : patch)
    return out
  }, {
    onSuccess: (s) => {
      qc.setQueryData(liveKeys.session(s.id), s)
      invalidate(s.id)
      toast({ title: session ? 'Session saved' : 'Session created', tone: 'ok' })
      navigate(`/live/sessions/${s.id}`)
    },
  })

  const serverErrors = save.error instanceof ProblemError ? save.error.fieldErrors() : {}
  const errors = { ...serverErrors, ...clientErrors }
  const err = (...f: string[]) => clientErrors[f[0]!] ?? fieldError(save.error, ...f)

  function onSubmit(e: FormEvent) {
    e.preventDefault()
    const v = validate(d)
    setClientErrors(v)
    if (Object.keys(v).length) return
    save.mutate(d)
  }

  function addProduct(p: Product) {
    const code = (p.codes[0] ?? '').toUpperCase()
    setFeatured((list) => [
      ...list,
      { key: `${p.id}-${Date.now()}`, product_id: p.id, name: p.name, sku: p.sku, currency: p.currency, code, livePrice: '', maxPerCustomer: '' },
    ])
    if (!d.currentCode && code) set({ currentCode: code })
  }

  const exclude = useMemo(() => new Set(d.featured.map((f) => f.product_id)), [d.featured])
  const ttlPreview = Number(d.lockTtl) || session?.effective_lock_ttl_minutes || 15
  const handled = ['title', 'lock_ttl_minutes', 'code_pattern', 'external_video_id', 'account_id', 'scheduled_at', 'featured']

  return (
    <form onSubmit={onSubmit} noValidate className="grid gap-6 xl:grid-cols-[minmax(0,1fr)_minmax(300px,380px)] xl:items-start">
      <div className="flex min-w-0 flex-col gap-6">
        {!canManage && !perms.loading ? (
          <p className="rounded-md border border-line bg-surface-2 px-4 py-3 text-sm text-fg-muted">{NO_PERMISSION} You can look, not change.</p>
        ) : null}
        {ended ? (
          <p className="rounded-md border border-line bg-surface-2 px-4 py-3 text-sm text-fg-muted">This session has ended. Its setup is kept as a record and can no longer change.</p>
        ) : null}

        <Card>
          <CardHeader title="Session" description="What your team sees in the console, and which live video it listens to." />
          <CardBody className="grid gap-4 sm:grid-cols-2">
            <Field label="Title" required error={err('title')} className="sm:col-span-2">
              <Input value={d.title} onChange={(e) => set({ title: e.target.value })} placeholder="Winter collection live, Friday 9 pm" disabled={locked} maxLength={200} />
            </Field>
            <Field label="Platform">
              <Select
                value={d.platform}
                onChange={(e) => set({ platform: e.target.value as LivePlatform })}
                disabled={locked || Boolean(session)}
                options={[
                  { value: 'facebook', label: 'Facebook live' },
                  { value: 'instagram', label: 'Instagram live' },
                ]}
              />
            </Field>
            <Field label="Starts" help="Dhaka time. For your team; going live is a button." error={err('scheduled_at')}>
              <Input type="datetime-local" value={d.scheduledAt} onChange={(e) => set({ scheduledAt: e.target.value })} disabled={locked} />
            </Field>
            <Field label="Page or account id" error={err('account_id')}>
              <Input value={d.account_id} onChange={(e) => set({ account_id: e.target.value })} placeholder="102938475610" disabled={locked} className="font-mono" inputMode="numeric" />
            </Field>
            <Field label="Live video id" help="Comments on this video come here. Leave it empty to rehearse with simulated comments." error={err('external_video_id')}>
              <Input
                value={d.external_video_id}
                onChange={(e) => set({ external_video_id: e.target.value })}
                placeholder="102938475610_969532549"
                disabled={locked}
                className="font-mono"
              />
            </Field>
            <Field label="Notes for the team" className="sm:col-span-2">
              <Textarea value={d.notes} onChange={(e) => set({ notes: e.target.value })} rows={2} disabled={locked} placeholder="Who presents, what goes on screen first." />
            </Field>
          </CardBody>
        </Card>

        <Card>
          <CardHeader
            title="Featured products"
            description="Viewers comment the code to claim. Sizes and colours come from the comment, like “A2 M kalo”. Live price is the stream overlay only: orders are always priced from Stock."
          />
          {d.featured.length ? (
            <div className="hidden grid-cols-[88px_minmax(0,1fr)_120px_96px_auto] gap-x-3 border-y border-line bg-surface-2/60 px-4 py-2 text-xs font-medium text-fg-subtle md:grid">
              <span>Code</span>
              <span>Product</span>
              <span>Live price</span>
              <span>Most per viewer</span>
              <span className="sr-only">Actions</span>
            </div>
          ) : null}
          {d.featured.length ? (
            <ul className="divide-y divide-line">
              {d.featured.map((f, i) => {
                const q = stockQueries[i]
                const stockLeft = !canStock ? 'forbidden' : q?.isPending ? 'loading' : q?.data ? { available: q.data.available } : null
                return (
                  <FeaturedRow
                    key={f.key}
                    f={f}
                    index={i}
                    count={d.featured.length}
                    onScreen={Boolean(f.code) && f.code === d.currentCode}
                    disabled={locked}
                    errors={errors}
                    stockLeft={stockLeft}
                    onChange={(patch) => {
                      setFeatured((list) => list.map((x) => (x.key === f.key ? { ...x, ...patch } : x)))
                      if (patch.code !== undefined && d.currentCode === f.code) set({ currentCode: patch.code })
                    }}
                    onRemove={() => setFeatured((list) => list.filter((x) => x.key !== f.key))}
                    onMove={(dir) =>
                      setFeatured((list) => {
                        const next = [...list]
                        const j = i + dir
                        if (j < 0 || j >= next.length) return list
                        ;[next[i], next[j]] = [next[j]!, next[i]!]
                        return next
                      })
                    }
                    onScreenChange={() => set({ currentCode: f.code })}
                  />
                )
              })}
            </ul>
          ) : (
            <EmptyState size="sm" title="No products yet" description="Search the catalog below and add what you will show on the live." />
          )}
          <CardBody className="border-t border-line pt-4">
            <Field label="Add a product" help="Templates with sizes or colours are added once; viewers pick the size in the comment.">
              <ProductSearch onPick={addProduct} exclude={exclude} disabled={locked} />
            </Field>
            {fieldError(save.error, 'featured') && !Object.keys(clientErrors).length ? <p className="mt-2 text-xs text-down">{fieldError(save.error, 'featured')}</p> : null}
          </CardBody>
        </Card>

        <Card>
          <CardHeader title="Holds and codes" description="How long a claim keeps the stock, and how codes are read from comments." />
          <CardBody className="grid gap-4 sm:grid-cols-2">
            <Field
              label="Hold stock for"
              help={session && !session.lock_ttl_minutes ? `Empty uses the workspace setting (${session.effective_lock_ttl_minutes} minutes).` : 'Empty uses the workspace setting (15 minutes unless changed).'}
              error={err('lock_ttl_minutes')}
            >
              <Input
                value={d.lockTtl}
                onChange={(e) => set({ lockTtl: e.target.value })}
                placeholder={String(session?.effective_lock_ttl_minutes ?? 15)}
                inputMode="numeric"
                trailing="minutes"
                disabled={locked}
                className="tabular-nums"
              />
            </Field>
            <Field
              label="Code pattern"
              help="Optional RE2 regex. Empty reads codes like A12, #a12, A-12."
              error={err('code_pattern')}
            >
              <Input value={d.codePattern} onChange={(e) => set({ codePattern: e.target.value })} placeholder="Workspace default" disabled={locked} className="font-mono" spellCheck={false} />
            </Field>
            <div className="sm:col-span-2">
              <PatternTester pattern={d.codePattern.trim()} sessionId={session?.id} />
            </div>
          </CardBody>
        </Card>

        {save.isError ? <ProblemNotice error={save.error} handledFields={handled} /> : null}
        {Object.keys(clientErrors).length ? (
          <p role="alert" className="text-sm text-down">
            Fix the highlighted fields, then save again.
          </p>
        ) : null}

        <div className="flex flex-wrap items-center justify-end gap-2 border-t border-line pt-4">
          <Link to={session ? `/live/sessions/${session.id}` : '/live'} className={buttonClass({ variant: 'ghost' })}>
            Cancel
          </Link>
          <Button type="submit" variant="primary" loading={save.isPending} disabled={locked}>
            {session ? 'Save changes' : 'Create session'}
          </Button>
        </div>
      </div>

      <aside className="flex min-w-0 flex-col gap-6 xl:sticky xl:top-[calc(var(--topbar-h)+16px)]">
        <Card className="p-4">
          <p className="flex items-center gap-2 text-sm font-medium text-fg">
            <Lock className="size-4 text-[var(--live-ink)]" aria-hidden="true" />
            How a claim works
          </p>
          <ol className="mt-2 list-decimal space-y-1 pl-5 text-sm text-fg-muted">
            <li>A viewer comments a code: “{d.featured[0]?.code || 'A1'} M 2ta”.</li>
            <li>owletly holds the stock for {ttlPreview} minutes and sends a private checkout link.</li>
            <li>The order keeps the stock. No order in time: the stock goes back on sale.</li>
          </ol>
          {session ? (
            <Link to={`/live/sessions/${session.id}`} className={buttonClass({ variant: 'secondary', size: 'sm', className: 'mt-3' })}>
              <MonitorPlay aria-hidden="true" />
              Open control room
            </Link>
          ) : (
            <p className="mt-3 flex items-center gap-1.5 text-xs text-fg-subtle">
              <FlaskConical className="size-3.5" aria-hidden="true" />
              After creating it you can rehearse with simulated comments.
            </p>
          )}
        </Card>
        <ReplyTemplates
          featured={d.featured.map((f) => {
            const price = f.livePrice.trim() ? parseMoneyInput(f.livePrice, f.currency) : null
            return { code: f.code || 'A1', name: f.name, live_price_minor: price === null ? null : Number(price), currency: f.currency }
          })}
          ttlMinutes={ttlPreview}
        />
      </aside>
    </form>
  )
}

export function Component() {
  const { sessionId } = useParams()
  const session = useSession(sessionId)
  const creating = !sessionId

  if (creating) {
    return (
      <LivePage title="New live session" crumbs={<SessionsCrumb>New session</SessionsCrumb>} nav={false}>
        <SetupForm session={null} />
      </LivePage>
    )
  }
  return (
    <LivePage
      title={session.data ? `Set up: ${session.data.title}` : 'Set up session'}
      crumbs={
        <SessionsCrumb>
          {session.data ? <Link to={`/live/sessions/${session.data.id}`} className="hover:text-fg">{session.data.title}</Link> : 'Session'}
        </SessionsCrumb>
      }
      meta={session.data ? <SessionStatusBadge status={session.data.status} /> : null}
      nav={false}
    >
      {session.isPending ? (
        <div className="flex flex-col gap-4">
          <Skeleton className="h-48 w-full" />
          <Skeleton className="h-72 w-full" />
        </div>
      ) : session.isError ? (
        <ProblemNotice error={session.error} onRetry={() => void session.refetch()} />
      ) : (
        <SetupForm key={`${session.data.id}:${session.data.version}`} session={session.data} />
      )}
    </LivePage>
  )
}
