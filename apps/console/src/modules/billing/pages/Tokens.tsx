import { useMemo, useState } from 'react'
import { Link } from 'react-router'
import { ArrowLeft, ArrowRight, Bot, Coins, Download, Lock, MessageSquareReply, Sparkles } from 'lucide-react'
import { type Catalog, type Subscription, type TokenLedgerRow, type TokensView } from '@owletly/sdk/modules/billing'
import { Badge, Button, Card, CardBody, CardHeader, EmptyState, Select, Skeleton, TabList, TabPanel, Tabs, buttonClass, cn } from '@owletly/ui'
import { BillingPage } from '../components/bits'
import { TokenUsageChart } from '../components/TokenUsageChart'
import { useModuleCatalog, useSubscription, useTokenStatement, useTokenUsage, useTokens } from '../lib/queries'
import {
  BALANCE_LOOK,
  CONVERSATION_BILLED_HINT,
  CONVERSATION_UNIT,
  MODE_TEXT,
  actionName,
  allowanceLeft,
  autoReplyTokens,
  balanceState,
  billedLabel,
  chatTokens,
  conversationsText,
  formatTokens,
  isConversationAction,
  isUpgrade,
  lastDays,
  ledgerReason,
  ledgerText,
  perConversationText,
  planTokensText,
  rolloverText,
  statementRows,
  tokensText,
  usageByDay,
} from '../lib/tokens'
import { csvFilename, downloadCsv } from '../../books/lib/csv'
import { canManageBilling, canReadBilling, useWorkspace } from '../../payments/lib/access'
import { ProblemNotice } from '../../payments/lib/problem'
import { When } from '../../payments/lib/time'
import { BucketsSection, PacksSection, ZeroSection } from './../components/TokenPacks'

const PERIODS = [
  { value: '7', label: 'Last 7 days' },
  { value: '30', label: 'Last 30 days' },
  { value: '90', label: 'Last 90 days' },
]

/**
 * Action tokens (ADR-0027, founders D-1124): the workspace's one prepaid balance for Owletly's metered actions. The
 * balance and where it comes from, what was used (by day and by action), the packs on sale with their payment, the
 * statement (downloadable), and in plain words what happens at zero and what never uses tokens. Read roles see it all;
 * only the owner buys.
 */
export function Component() {
  const ws = useWorkspace()
  const allowed = canReadBilling(ws.roles, ws.me?.permissions)
  const tokens = useTokens(allowed)
  const catalog = useModuleCatalog(allowed)
  const sub = useSubscription(allowed)
  const mode = tokens.data?.mode

  return (
    <BillingPage
      crumbs={
        <Link to="/billing" className="inline-flex items-center gap-1 rounded-sm outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-focus">
          <ArrowLeft className="size-3.5" aria-hidden="true" />
          Plan &amp; billing
        </Link>
      }
      title="Action tokens"
      description="One prepaid balance pays for the customer conversations, calls and messages Owletly runs for your shop. Taking orders never uses tokens."
      meta={
        mode ? (
          <span className="flex flex-wrap gap-2">
            <Badge tone={MODE_TEXT[mode].tone}>{MODE_TEXT[mode].label}</Badge>
            {tokens.data?.catalog_status === 'proposal' ? <Badge tone="degraded">Prices under review</Badge> : null}
          </span>
        ) : null
      }
    >
      {!ws.loading && !allowed ? (
        <EmptyState
          icon={<Lock />}
          title="Billing is for the owner, admins and accountants"
          description="Your role does not include the workspace's tokens and invoices. Ask the workspace owner if you need them."
        />
      ) : tokens.error ? (
        <ProblemNotice error={tokens.error} onRetry={() => void tokens.refetch()} />
      ) : tokens.isPending || ws.loading ? (
        <>
          <Skeleton className="h-52 w-full rounded-xl" />
          <Skeleton className="h-64 w-full" />
        </>
      ) : tokens.data ? (
        <Loaded view={tokens.data} catalog={catalog.data} sub={sub.data} />
      ) : null}
    </BillingPage>
  )
}

function Loaded({ view, catalog, sub }: { view: TokensView; catalog?: Catalog; sub?: Subscription }) {
  const ws = useWorkspace()
  const owner = canManageBilling(ws.roles, ws.me?.permissions)
  const perChat = chatTokens(catalog?.actions)
  const [period, setPeriod] = useState('30')
  const span = useMemo(() => lastDays(Number(period), ws.timeZone), [period, ws.timeZone])
  const nameOf = (code: string) => actionName(code, catalog?.actions)

  return (
    <>
      <BalanceSection view={view} catalog={catalog} perChat={perChat} />
      <ConversationPrices catalog={catalog} currency={view.currency} />
      <UsageSection view={view} span={span} period={period} onPeriod={setPeriod} catalog={catalog} nameOf={nameOf} />
      <PacksSection view={view} catalog={catalog} sub={sub} owner={owner} perChat={perChat} />
      <div className="grid gap-6 lg:grid-cols-2">
        <BucketsSection view={view} catalog={catalog} owner={owner} />
        <ZeroSection view={view} catalog={catalog} />
      </div>
      <StatementSection span={span} periodLabel={PERIODS.find((p) => p.value === period)?.label ?? ''} catalog={catalog} />
    </>
  )
}

function BalanceSection({ view, catalog, perChat }: { view: TokensView; catalog?: Catalog; perChat: number }) {
  const b = view.balance
  const state = balanceState(b)
  const look = BALANCE_LOOK[state]
  const share = allowanceLeft(b)
  const lowShare = b.allowance > 0 ? Math.min(1, b.low_at / b.allowance) : null
  const mode = MODE_TEXT[view.mode]
  const plans = view.tiers.filter((t) => t.tokens_per_period > 0)
  // the plans' prices and the packs compared in one currency: the catalogue's own packs, else the workspace's if they match
  const packs = catalog?.packs?.length ? catalog.packs : catalog?.currency === view.currency ? view.packs : []
  return (
    <section aria-labelledby="balance-title" className="overflow-hidden rounded-xl border border-line bg-surface">
      <div className="grid lg:grid-cols-[minmax(0,1fr)_320px]">
        <div className="flex min-w-0 flex-col gap-5 px-5 py-5 sm:px-6">
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div className="min-w-0">
              <p id="balance-title" className="text-sm text-fg-muted">
                Available now
              </p>
              <p className="mt-1 flex flex-wrap items-baseline gap-x-2">
                <span className="font-display text-4xl font-semibold tabular-nums text-fg">{formatTokens(b.available)}</span>
                <span className="text-fg-muted">{b.available === 1 ? 'token' : 'tokens'}</span>
              </p>
              <p className="mt-1 text-sm text-fg-muted">Enough for {conversationsText(b.available, perChat, autoReplyTokens(catalog?.actions))}.</p>
            </div>
            <Badge tone={look.tone}>{look.label}</Badge>
          </div>

          {share !== null ? (
            <div className="flex flex-col gap-1.5">
              <div
                role="meter"
                aria-label="Tokens left of this period's allowance and packs"
                aria-valuemin={0}
                aria-valuemax={b.allowance}
                aria-valuenow={Math.min(b.available, b.allowance)}
                aria-valuetext={`${tokensText(b.available)} of ${formatTokens(b.allowance)}`}
                className="relative h-2.5 overflow-hidden rounded-full bg-surface-2"
              >
                <div
                  className={cn('h-full rounded-full', state === 'ok' ? 'bg-accent' : state === 'low' ? 'bg-degraded' : 'bg-down')}
                  style={{ width: `${share * 100}%` }}
                />
                {lowShare !== null && lowShare > 0 && lowShare < 1 ? (
                  <span className="absolute inset-y-0 w-0.5 bg-fg-subtle/60" style={{ left: `${lowShare * 100}%` }} aria-hidden="true" />
                ) : null}
              </div>
              <p className="text-xs text-fg-subtle">
                This period's allowance: {tokensText(b.allowance)} from your plans and packs{b.available > b.allowance ? ', plus welcome tokens and tokens from Owletly' : ''}. We tell you below{' '}
                {formatTokens(b.low_at)}.
              </p>
            </div>
          ) : (
            <p className="text-xs text-fg-subtle">We tell you when fewer than {tokensText(b.low_at)} are left.</p>
          )}

          {b.held > 0 || b.debt > 0 ? (
            <dl className="grid gap-3 sm:grid-cols-2">
              {b.held > 0 ? (
                <div className="rounded-md bg-surface-2 px-3 py-2">
                  <dt className="text-xs text-fg-subtle">Held for actions in progress</dt>
                  <dd className="font-display text-md font-semibold tabular-nums text-fg">{tokensText(b.held)}</dd>
                </div>
              ) : null}
              {b.debt > 0 ? (
                <div className="rounded-md bg-surface-2 px-3 py-2">
                  <dt className="text-xs text-fg-subtle">Owed by an action that ran past zero</dt>
                  <dd className="font-display text-md font-semibold tabular-nums text-fg">{tokensText(b.debt)}</dd>
                </div>
              ) : null}
            </dl>
          ) : null}

          <p className="flex items-start gap-2 text-sm text-fg">
            <Sparkles className="mt-0.5 size-4 shrink-0 text-fg-subtle" aria-hidden="true" />
            <span>{mode.text}</span>
          </p>
        </div>

        <aside aria-label="Adding tokens" className="flex flex-col gap-3 border-t border-line bg-surface-2/60 px-5 py-5 sm:px-6 lg:border-l lg:border-t-0">
          <p className="text-sm text-fg-muted">Need more?</p>
          <a href="#packs" className={buttonClass({ variant: 'primary', size: 'md' })}>
            <Coins aria-hidden="true" />
            Buy a token pack
          </a>
          <p className="text-sm text-fg-muted">
            Packs need no plan and last {view.pack_expiry_days} days. {planTokensText(catalog?.products, packs)}
            {view.plan_rollover?.enabled ? ` ${rolloverText(view.plan_rollover)}` : ''}
          </p>
          <Link to="/billing/products" className={cn(buttonClass({ variant: 'ghost', size: 'sm' }), 'self-start')}>
            Compare plans <ArrowRight aria-hidden="true" />
          </Link>
          {plans.length ? (
            <ul className="mt-auto flex flex-col gap-1 border-t border-line pt-3 text-sm" aria-label="Monthly tokens from your plans">
              {plans.map((t) => (
                <li key={t.tier} className="flex justify-between gap-2">
                  <span className="text-fg">
                    {t.product_name} · {t.tier_name}
                  </span>
                  <span className="tabular-nums text-fg-muted">{formatTokens(t.tokens_per_period)} a month</span>
                </li>
              ))}
            </ul>
          ) : null}
        </aside>
      </div>
    </section>
  )
}

/**
 * How a customer conversation is charged (founders, 2026-12-12): one customer, up to 24 hours or 20 replies; an auto-reply
 * when only rules and templates answered it, an AI chat as soon as the AI wrote a reply; the highest type, never both.
 * Prices per customer conversation, never per reply. Shown when the catalogue sells AI chats.
 */
function ConversationPrices({ catalog, currency }: { catalog?: Catalog; currency: string }) {
  const actions = catalog?.actions ?? []
  const ai = actions.find((a) => a.code === 'ai_chat')
  if (!ai) return null
  const auto = actions.find((a) => a.code === 'auto_reply')
  // the catalogue's own currency when it has one (the workspace's view otherwise)
  const cur = catalog?.currency ?? currency
  const per1000 = catalog?.token?.list_price_per_1000_minor
  const kinds = [
    auto ? { code: 'auto_reply' as const, icon: <MessageSquareReply aria-hidden="true" />, tokens: auto.tokens, price: perConversationText(auto, cur, per1000) } : null,
    { code: 'ai_chat' as const, icon: <Bot aria-hidden="true" />, tokens: ai.tokens, price: perConversationText(ai, cur, per1000) },
  ].filter((k) => k !== null)
  return (
    <section aria-labelledby="conversations-title" className="rounded-xl border border-line bg-surface px-5 py-4 sm:px-6">
      <div className="flex flex-col gap-1">
        <h2 id="conversations-title" className="font-display text-md font-semibold text-fg">
          How customer conversations are charged
        </h2>
        <p className="text-sm text-fg-muted">
          A customer conversation is {CONVERSATION_UNIT}. It is charged once, at the highest type used in it, never both
          {auto ? ': if the AI replies in a conversation that began as an auto-reply, only the difference is charged.' : '.'}
        </p>
      </div>
      <ul className="mt-3 grid gap-3 sm:grid-cols-2" aria-label="Customer conversation prices">
        {kinds.map((k) => (
          <li key={k.code} className="flex items-start gap-3 rounded-lg bg-surface-2 px-3.5 py-3">
            <span className="mt-0.5 grid size-8 shrink-0 place-items-center rounded-md bg-surface text-fg-muted [&>svg]:size-4">{k.icon}</span>
            <span className="min-w-0">
              <span className="flex flex-wrap items-baseline gap-x-2">
                <span className="font-medium text-fg">{actionName(k.code, actions)}</span>
                <span className="text-sm tabular-nums text-fg-muted">
                  {tokensText(k.tokens)} · {k.price}
                </span>
              </span>
              <span className="block text-sm text-fg-muted">{CONVERSATION_BILLED_HINT[k.code]}</span>
            </span>
          </li>
        ))}
      </ul>
      <p className="mt-3 text-xs text-fg-subtle">Your inbox and the statement below label each conversation “Auto-reply” or “AI chat”, so you see what you paid for.</p>
    </section>
  )
}

function UsageSection({
  view,
  span,
  period,
  onPeriod,
  catalog,
  nameOf,
}: {
  view: TokensView
  span: { from: string; to: string }
  period: string
  onPeriod: (p: string) => void
  catalog?: Catalog
  nameOf: (code: string) => string
}) {
  const usage = useTokenUsage(span)
  const [tab, setTab] = useState('day')
  const days = useMemo(() => (usage.data ? usageByDay(usage.data) : []), [usage.data])
  const order = useMemo(() => (catalog?.actions ?? []).map((a) => a.code), [catalog])
  const totals = usage.data?.totals ?? []
  const all = totals.reduce((n, t) => n + t.tokens, 0)
  const refused = totals.some((t) => t.would_refuse > 0)
  return (
    <Card>
      <CardHeader
        title="What used tokens"
        description={view.mode === 'off' ? 'Nothing is counted yet: actions appear here once Owletly counts tokens for your workspace.' : `${tokensText(all)} in the period.`}
        actions={<Select size="sm" aria-label="Period" value={period} onChange={(e) => onPeriod(e.target.value)} options={PERIODS} />}
      />
      <CardBody className="flex flex-col gap-4">
        {usage.error ? (
          <ProblemNotice error={usage.error} compact onRetry={() => void usage.refetch()} />
        ) : usage.isPending ? (
          <Skeleton className="h-48 w-full" />
        ) : (
          <Tabs value={tab} onValueChange={setTab}>
            <TabList
              aria-label="Usage view"
              items={[
                { value: 'day', label: 'By day' },
                { value: 'action', label: 'By action', count: totals.length },
              ]}
            />
            <TabPanel value="day" className="pt-4">
              <TokenUsageChart days={days} order={order} nameOf={nameOf} />
            </TabPanel>
            <TabPanel value="action" className="pt-4">
              {totals.length ? (
                <div className="overflow-x-auto rounded-md border border-line">
                  <table className="w-full min-w-[28rem] text-sm">
                    <caption className="sr-only">Tokens used per action</caption>
                    <thead className="bg-surface-2 text-xs text-fg-subtle">
                      <tr>
                        <th scope="col" className="px-3 py-2 text-left font-medium">
                          Action
                        </th>
                        <th scope="col" className="px-3 py-2 text-right font-medium">
                          Times
                        </th>
                        <th scope="col" className="px-3 py-2 text-right font-medium">
                          Tokens
                        </th>
                        <th scope="col" className="px-3 py-2 text-right font-medium">
                          Share
                        </th>
                        {refused ? (
                          <th scope="col" className="px-3 py-2 text-right font-medium">
                            Would have paused
                          </th>
                        ) : null}
                      </tr>
                    </thead>
                    <tbody>
                      {[...totals]
                        .sort((a, b) => b.tokens - a.tokens)
                        .map((t) => (
                          <tr key={t.action} className="border-t border-line">
                            <th scope="row" className="px-3 py-2 text-left font-normal text-fg">
                              {t.name || nameOf(t.action)}
                            </th>
                            <td className="px-3 py-2 text-right tabular-nums text-fg-muted">{formatTokens(t.count)}</td>
                            <td className="px-3 py-2 text-right font-medium tabular-nums text-fg">{formatTokens(t.tokens)}</td>
                            <td className="px-3 py-2 text-right tabular-nums text-fg-muted">{all ? `${Math.round((t.tokens / all) * 100)} %` : '—'}</td>
                            {refused ? <td className="px-3 py-2 text-right tabular-nums text-fg-muted">{formatTokens(t.would_refuse)}</td> : null}
                          </tr>
                        ))}
                    </tbody>
                  </table>
                </div>
              ) : (
                <p className="rounded-md border border-dashed border-line px-4 py-8 text-center text-sm text-fg-muted">No tokens used in this period.</p>
              )}
              {totals.some((t) => isConversationAction(t.action)) ? (
                <p className="mt-2 text-xs text-fg-subtle">
                  A customer conversation counts once, under what it was charged as: an auto-reply conversation the AI later replied in is one AI chat, all its tokens included.
                </p>
              ) : null}
              {refused ? (
                <p className="mt-2 text-xs text-fg-subtle">
                  “Would have paused”: actions that ran while your balance was at zero. Nothing paused, because Owletly only counts for now.
                </p>
              ) : null}
            </TabPanel>
          </Tabs>
        )}
      </CardBody>
    </Card>
  )
}

const STATEMENT_PAGE = 25

/** What a customer conversation's row was charged as, the seller's label: "Auto-reply" or "AI chat" (2026-12-12). */
function BilledBadge({ r }: { r: Pick<TokenLedgerRow, 'billed'> }) {
  const label = billedLabel(r)
  if (!label || !r.billed) return null
  return (
    <Badge tone={r.billed === 'ai_chat' ? 'accent' : 'neutral'} title={`Customer conversation charged as ${label === 'AI chat' ? 'an AI chat' : 'an auto-reply'}. ${CONVERSATION_BILLED_HINT[r.billed]}`}>
      <span className="sr-only">Conversation charged as </span>
      {label}
    </Badge>
  )
}

function StatementSection({ span, periodLabel, catalog }: { span: { from: string; to: string }; periodLabel: string; catalog?: Catalog }) {
  const ws = useWorkspace()
  const q = useTokenStatement({ ...span, limit: 1000 })
  const [shown, setShown] = useState(STATEMENT_PAGE)
  const rows = q.data?.rows ?? []
  return (
    <Card>
      <CardHeader
        title="Statement"
        description={`Every token added, used, held or expired: ${periodLabel.toLowerCase()}.`}
        actions={
          <Button
            size="sm"
            variant="secondary"
            icon={<Download />}
            disabled={!rows.length}
            onClick={() => downloadCsv(csvFilename('owletly-tokens', span.from, span.to), statementRows(rows, ws.timeZone, catalog?.actions))}
          >
            Download CSV
          </Button>
        }
      />
      {q.error ? (
        <CardBody>
          <ProblemNotice error={q.error} compact onRetry={() => void q.refetch()} />
        </CardBody>
      ) : q.isPending ? (
        <CardBody>
          <Skeleton className="h-32 w-full" />
        </CardBody>
      ) : rows.length ? (
        <div className="overflow-x-auto border-t border-line">
          <table className="w-full min-w-[32rem] text-sm">
            <caption className="sr-only">Token statement</caption>
            <thead className="bg-surface-2 text-xs text-fg-subtle">
              <tr>
                <th scope="col" className="px-5 py-2 text-left font-medium">
                  When
                </th>
                <th scope="col" className="px-3 py-2 text-left font-medium">
                  Entry
                </th>
                <th scope="col" className="px-5 py-2 text-right font-medium">
                  Tokens
                </th>
              </tr>
            </thead>
            <tbody>
              {rows.slice(0, shown).map((r) => (
                <tr key={r.id} className="border-t border-line align-top">
                  <td className="whitespace-nowrap px-5 py-2 text-fg-muted">
                    <When value={r.at} timeZone={ws.timeZone} />
                  </td>
                  <td className="px-3 py-2 text-fg">
                    <span className="flex flex-wrap items-center gap-x-2 gap-y-1">
                      {ledgerText(r, catalog?.actions)}
                      <BilledBadge r={r} />
                    </span>
                    {r.reason || isUpgrade(r) ? <span className="block text-xs text-fg-subtle">{ledgerReason(r)}</span> : null}
                  </td>
                  <td className={cn('px-5 py-2 text-right font-medium tabular-nums', r.tokens > 0 ? 'text-ok' : 'text-fg')}>
                    {r.tokens > 0 ? '+' : r.tokens < 0 ? '−' : ''}
                    {formatTokens(Math.abs(r.tokens))}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
          {rows.length > shown ? (
            <div className="border-t border-line px-5 py-3">
              <Button size="sm" variant="ghost" onClick={() => setShown((n) => n + STATEMENT_PAGE * 4)}>
                Show more ({formatTokens(rows.length - shown)} left)
              </Button>
            </div>
          ) : null}
        </div>
      ) : (
        <CardBody>
          <p className="text-sm text-fg-muted">Nothing in this period.</p>
        </CardBody>
      )}
    </Card>
  )
}
