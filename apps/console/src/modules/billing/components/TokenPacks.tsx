import { useState } from 'react'
import { CircleCheck, Hourglass, PauseCircle, RotateCcw, Undo2 } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { packRefundable, type BillingProvider, type Catalog, type Subscription, type TokenBucket, type TokenPack, type TokensView } from '@owletly/sdk/modules/billing'
import { Badge, Button, Card, CardBody, CardHeader, ConfirmDialog, Field, Money, Textarea, cn, formatMoney, useToast } from '@owletly/ui'
import { OwnerGate } from './PayButton'
import { billedBy } from '../lib/labels'
import { payChoice } from '../lib/pay'
import { goTo, useBuyPack, useRequestPackRefund } from '../lib/queries'
import {
  aiChatsText,
  bestValuePack,
  biggerPacksCheaper,
  bucketTitle,
  formatTokens,
  lastDayText,
  packRefundText,
  packRefundWindowPassedText,
  publicText,
  spendingOrderText,
  toReader,
  tokenLifetimes,
  tokenRefundRule,
  tokensText,
  zeroBalanceRows,
} from '../lib/tokens'
import { useWorkspace } from '../../payments/lib/access'
import { problemMessage } from '../../payments/lib/problem'
import { When } from '../../payments/lib/time'

export function PacksSection({ view, catalog, sub, owner, perChat }: { view: TokensView; catalog?: Catalog; sub?: Subscription; owner: boolean; perChat: number }) {
  const ws = useWorkspace()
  const { buy, pending } = useBuyPack(goTo)
  const refundDays = view.pack_refund_business_days ?? 0
  const best = bestValuePack(view.packs)
  const choice = sub ? payChoice({ rail: sub.rail, pay_url: undefined, pay_urls: undefined }, sub) : null
  const options = choice?.options ?? []
  const card = sub ? sub.rail !== 'bkash' : false
  const tax = catalog?.tax_label ? `Prices ${catalog.tax_label.replace(/^includes/i, 'include')}.` : 'Prices include tax.'
  return (
    <section id="packs" aria-labelledby="packs-title" className="flex scroll-mt-6 flex-col gap-3">
      <div className="flex flex-wrap items-end justify-between gap-2">
        <div>
          <h2 id="packs-title" className="font-display text-lg font-semibold text-fg">
            Token packs
          </h2>
          <p className="text-sm text-fg-muted">
            Pay once, use any time within {view.pack_expiry_days} days.{biggerPacksCheaper(view.packs) ? ' Bigger packs cost less per token.' : ''} {tax}
          </p>
        </div>
        {view.catalog_status === 'proposal' ? <Badge tone="degraded">Prices under review</Badge> : null}
      </div>
      {refundDays > 0 ? (
        <p className="flex items-start gap-2 rounded-lg border border-line bg-surface px-4 py-3 text-sm text-fg">
          <RotateCcw className="mt-0.5 size-4 shrink-0 text-fg-subtle" aria-hidden="true" />
          <span>
            <span className="font-medium">Changed your mind?</span> {packRefundText(refundDays, ws.pack?.code)} Ask from the pack under “Where your tokens come from”.
          </span>
        </p>
      ) : null}
      {view.packs.length ? (
        <ul className="grid gap-3 sm:grid-cols-2 xl:grid-cols-3" aria-label="Token packs">
          {view.packs.map((p) => (
            <PackCard
              key={p.code}
              pack={p}
              currency={view.currency}
              best={best?.code === p.code}
              perChat={perChat}
              owner={owner}
              options={card ? [{ provider: undefined, label: 'Pay by card', primary: true }] : options.map((o) => ({ provider: o.provider, label: o.name || o.label, primary: o.primary }))}
              pending={pending}
              onBuy={(provider) => buy(p.code, provider)}
            />
          ))}
        </ul>
      ) : (
        <p className="rounded-md border border-dashed border-line px-4 py-6 text-sm text-fg-muted">No packs are on sale in your currency yet.</p>
      )}
      {choice?.unavailable.length ? <p className="text-xs text-fg-subtle">{choice.unavailable.map((u) => `${u.name} is ${u.reason}.`).join(' ')}</p> : null}
      {sub && sub.provider_mode !== 'live' && view.packs.length ? (
        <p className="text-xs text-fg-subtle">Test mode: the payment page is a simulation and no real money moves.</p>
      ) : null}
      <p className="text-xs text-fg-subtle">
        Action tokens pay only for Owletly's own services. They are not money: not transferable between workspaces and not redeemable for cash.{' '}
        {tokenRefundRule(refundDays)}{' '}
        {billedBy(sub?.issuer?.name || sub?.legal_issuer)}
      </p>
    </section>
  )
}

function PackCard({
  pack,
  currency,
  best,
  perChat,
  owner,
  options,
  pending,
  onBuy,
}: {
  pack: TokenPack
  currency: string
  best: boolean
  perChat: number
  owner: boolean
  options: { provider?: BillingProvider; label: string; primary: boolean }[]
  pending: { code: string; provider: string } | null
  onBuy: (provider?: BillingProvider) => void
}) {
  const title = `${formatTokens(pack.tokens)} tokens`
  return (
    <li className={cn('flex flex-col gap-3 rounded-xl border bg-surface p-4', best ? 'border-accent/50' : 'border-line')}>
      <div className="flex items-start justify-between gap-2">
        <div>
          <p className="font-display text-xl font-semibold tabular-nums text-fg">{title}</p>
          <p className="text-sm text-fg-muted">{aiChatsText(pack.tokens, perChat)}</p>
        </div>
        {best ? <Badge tone="accent">Best value</Badge> : null}
      </div>
      <p className="flex flex-wrap items-baseline gap-x-2">
        <Money minor={pack.price_minor} currency={currency} fraction="auto" tabular={false} className="font-display text-2xl font-semibold text-fg" />
        <span className="text-xs text-fg-subtle">
          <Money minor={pack.per_1000_minor} currency={currency} fraction="auto" /> per 1,000
        </span>
      </p>
      <div role="group" aria-label={`Buy ${title}`} className="mt-auto flex flex-wrap gap-2">
        {options.length === 0 ? (
          <Button size="sm" variant="accent" disabled>
            Payments unavailable
          </Button>
        ) : (
          options.map((o) => (
            <OwnerGate key={o.label} owner={owner}>
              <Button
                size="sm"
                variant={o.primary ? 'accent' : 'primary'}
                aria-label={`Buy ${title} with ${o.label}`}
                loading={pending !== null && pending.code === pack.code && pending.provider === (o.provider ?? '')}
                disabled={!owner || pending !== null}
                onClick={() => onBuy(o.provider)}
              >
                {o.label}
              </Button>
            </OwnerGate>
          ))
        )}
      </div>
    </li>
  )
}

export function BucketsSection({ view, catalog, owner }: { view: TokensView; catalog?: Catalog; owner: boolean }) {
  const ws = useWorkspace()
  const [refunding, setRefunding] = useState<TokenBucket | null>(null)
  const open = view.buckets.filter((b) => b.state === 'open' && b.tokens_left > 0)
  const product = (code: string) => catalog?.products?.find((p) => p.code === code)?.name
  const tier = (code: string) => catalog?.products?.flatMap((p) => p.tiers).find((t) => t.code === code)?.name
  const pack = (b: TokenBucket) => view.packs.find((p) => p.code === b.pack)
  return (
    <Card>
      <CardHeader title="Where your tokens come from" description={spendingOrderText(view.consumption_order)} />
      <CardBody className="flex flex-col gap-5">
        {open.length ? (
          <ul className="flex flex-col divide-y divide-line" aria-label="Token sources">
            {open.map((b) => (
              <BucketRow key={b.id} b={b} title={bucketTitle(b, { product, tier })} timeZone={ws.timeZone} owner={owner} onRefund={() => setRefunding(b)} />
            ))}
          </ul>
        ) : (
          <p className="text-sm text-fg-muted">No tokens yet. A product's Free start, a plan or a pack adds them.</p>
        )}
        <div className="rounded-lg bg-surface-2 px-4 py-3">
          <p className="flex items-center gap-2 text-sm font-medium text-fg">
            <Hourglass className="size-4 text-fg-subtle" aria-hidden="true" />
            How long tokens last
          </p>
          <dl className="mt-2 flex flex-col gap-2 text-sm" aria-label="How long tokens last">
            {tokenLifetimes(view, ws.pack?.code).map((r) => (
              <div key={r.key}>
                <dt className="font-medium text-fg">{r.title}</dt>
                <dd className="text-fg-muted">{r.text}</dd>
              </div>
            ))}
          </dl>
        </div>
      </CardBody>
      {refunding ? (
        <RefundPackDialog
          bucket={refunding}
          price={pack(refunding)}
          currency={view.currency}
          timeZone={ws.timeZone}
          refundDays={view.pack_refund_business_days}
          onClose={() => setRefunding(null)}
        />
      ) : null}
    </Card>
  )
}

function BucketRow({ b, title, timeZone, owner, onRefund }: { b: TokenBucket; title: string; timeZone: string; owner: boolean; onRefund: () => void }) {
  const used = b.tokens_granted > 0 ? 1 - b.tokens_left / b.tokens_granted : 0
  const refundable = packRefundable(b)
  return (
    <li className="flex flex-col gap-1.5 py-3">
      <div className="flex flex-wrap items-baseline justify-between gap-2 text-sm">
        <span className="flex flex-wrap items-center gap-2 font-medium text-fg">
          {title}
          {b.rollover ? <Badge tone="info">Spent first</Badge> : null}
        </span>
        <span className="tabular-nums text-fg">
          {formatTokens(b.tokens_left)} <span className="text-fg-muted">of {formatTokens(b.tokens_granted)} left</span>
        </span>
      </div>
      <div className="h-1.5 overflow-hidden rounded-full bg-surface-2" aria-hidden="true">
        <div className="h-full rounded-full bg-fg-subtle/50" style={{ width: `${Math.max(0, Math.min(1, 1 - used)) * 100}%` }} />
      </div>
      <p className="text-xs text-fg-subtle">
        {b.rollover ? 'Unused last month, carried over once: ends ' : b.source === 'pack' ? 'Valid until ' : 'Expires '}
        <When value={b.expires_at} timeZone={timeZone} format="date" />
        {b.reason && b.source === 'grant' ? ` · ${publicText(b.reason)}` : ''}
      </p>
      {refundable ? (
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-md bg-surface-2 px-3 py-2 text-xs text-fg-muted">
          <span>
            Untouched: you can ask for a full refund until the end of {lastDayText(b.refundable_until!, timeZone)}.
          </span>
          <OwnerGate owner={owner}>
            <Button size="sm" variant="secondary" icon={<Undo2 />} disabled={!owner} onClick={onRefund} aria-label={`Ask for a refund of the ${title}`}>
              Ask for a refund
            </Button>
          </OwnerGate>
        </div>
      ) : null}
    </li>
  )
}

/** The owner asks for the refund of an untouched pack (D-1133): its tokens leave the balance now, the money goes back. */
function RefundPackDialog({
  bucket,
  price,
  currency,
  timeZone,
  refundDays,
  onClose,
}: {
  bucket: TokenBucket
  price?: TokenPack
  currency: string
  timeZone: string
  /** The catalogue's refund window, for the refusal after it (BUG-1055). */
  refundDays: number | undefined
  onClose: () => void
}) {
  const { toast } = useToast()
  const refund = useRequestPackRefund()
  const [reason, setReason] = useState('')
  const amount = price ? formatMoney(price.price_minor, { currency, fraction: 'auto' }) : null
  return (
    <ConfirmDialog
      open
      onClose={onClose}
      title={`Refund the ${formatTokens(bucket.tokens_granted)}-token pack?`}
      description={`Its ${tokensText(bucket.tokens_left)} leave your balance now, and ${amount ? `the ${amount} you paid goes` : 'what you paid goes'} back to the bKash, Nagad or card account that paid. This cannot be undone.`}
      confirmLabel="Refund the pack"
      onConfirm={async () => {
        try {
          const r = await refund.mutateAsync({ bucketId: bucket.id, reason: reason.trim() || undefined })
          toast({
            tone: 'ok',
            title: 'Refund on its way',
            description: `${formatMoney(r.refund.amount_minor, { currency: r.refund.currency, fraction: 'auto' })} goes back to the account that paid. You see it under Refunds on Plan & billing.`,
          })
        } catch (e) {
          // the window is the catalogue's, never a number written into the code (BUG-1055): the refusal's own
          // business_days (since 2026-12-19), else the view's
          const late = e instanceof ProblemError && e.code === 'refund_window_passed'
          const days = late && typeof e.problem.business_days === 'number' ? e.problem.business_days : refundDays
          const why = late ? packRefundWindowPassedText(days) : problemMessage(e)
          throw new Error(why, { cause: e })
        }
      }}
    >
      <p className="text-sm text-fg-muted">
        {bucket.refundable_until ? `You can ask until the end of ${lastDayText(bucket.refundable_until, timeZone)}, as long as none of its tokens is used.` : null}
      </p>
      <Field label="Why (optional)" help="Helps Owletly improve; it does not change the refund.">
        <Textarea rows={2} maxLength={500} value={reason} onChange={(e) => setReason(e.target.value)} />
      </Field>
    </ConfirmDialog>
  )
}

export function ZeroSection({ view, catalog }: { view: TokensView; catalog?: Catalog }) {
  const rows = zeroBalanceRows(catalog?.actions ?? [])
  const never = catalog?.never_metered ?? []
  const lead =
    view.mode === 'enforce'
      ? 'When your balance reaches zero, these paid extras pause until tokens are added. An action already under way always finishes.'
      : view.mode === 'shadow'
        ? 'Right now nothing pauses: Owletly only counts. Once metering is live, at zero these paid extras pause until tokens are added.'
        : 'Once Owletly counts tokens for your workspace, at zero these paid extras pause until tokens are added.'
  return (
    <Card>
      <CardHeader title="When tokens run out" description={lead} />
      <CardBody className="flex flex-col gap-5">
        {rows.length ? (
          <ul className="flex flex-col gap-2.5" aria-label="What pauses at zero">
            {rows.map((r) => (
              <li key={r.code} className="flex items-start gap-2.5 text-sm">
                <PauseCircle className="mt-0.5 size-4 shrink-0 text-degraded" aria-hidden="true" />
                <span className="min-w-0">
                  <span className="font-medium text-fg">{r.name}</span>
                  {r.soon ? <span className="text-fg-subtle"> (coming soon)</span> : null}
                  <span className="block text-fg-muted">{r.atZero}</span>
                </span>
              </li>
            ))}
          </ul>
        ) : null}
        <div className="rounded-lg bg-ok/8 px-4 py-3">
          <p className="text-sm font-medium text-fg">Never uses tokens, never stops</p>
          <ul className="mt-2 flex flex-col gap-1.5" aria-label="Never uses tokens">
            {(never.length ? never : view.notes.slice(1)).map((n) => (
              <li key={n} className="flex items-start gap-2 text-sm text-fg-muted">
                <CircleCheck className="mt-0.5 size-4 shrink-0 text-ok" aria-hidden="true" />
                <span>{n.charAt(0).toUpperCase() + toReader(n.slice(1))}</span>
              </li>
            ))}
          </ul>
        </div>
      </CardBody>
    </Card>
  )
}
