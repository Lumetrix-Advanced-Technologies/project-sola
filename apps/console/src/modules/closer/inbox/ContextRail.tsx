import type { ReactNode } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { Bot, ChevronDown, CircleCheck, ExternalLink, Link2, MapPin, Phone, ShoppingBag, UserRound, UserRoundCheck } from 'lucide-react'
import { checkout, checkoutKeys } from '@owletly/sdk/modules/checkout'
import { closer, type Conversation, type ConversationOutcome } from '@owletly/sdk/modules/closer'
import { crm, crmKeys } from '@owletly/sdk/modules/crm'
import { sales, salesKeys } from '@owletly/sdk/modules/sales'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import {
  Badge,
  Button,
  CopyButton,
  DateTime,
  Menu,
  Money,
  OrderStatusPill,
  Skeleton,
  Switch,
  Tooltip,
  cn,
  useToast,
} from '@owletly/ui'
import { ProblemNotice } from '../components/ProblemNotice'
import { HANDOFF_LABEL, OUTCOME_LABEL, languageLabel, priceRuleLabel } from '../lib/labels'
import { PERM, type Permissions, type TeamMember } from '../lib/permissions'
import { formatBdPhone, langOf } from '../lib/text'
import { useConversationAction } from './hooks'

function Section({ title, children, aside, className }: { title: string; children: ReactNode; aside?: ReactNode; className?: string }) {
  const id = `rail-${title.toLowerCase().replace(/\W+/g, '-')}`
  return (
    <section aria-labelledby={id} className={cn('border-b border-line px-4 py-4 last:border-0', className)}>
      <div className="mb-2.5 flex items-center justify-between gap-2">
        <h3 id={id} className="font-display text-[13px] font-medium text-fg">
          {title}
        </h3>
        {aside}
      </div>
      {children}
    </section>
  )
}

function Fact({ icon, label, children, highlight }: { icon: ReactNode; label: string; children: ReactNode; highlight?: boolean }) {
  return (
    <div className={cn('flex gap-2.5 rounded-md py-1 text-sm', highlight && '-mx-2 bg-accent-soft px-2')}>
      <span className="mt-0.5 text-fg-subtle [&_svg]:size-3.5" aria-hidden="true">
        {icon}
      </span>
      <div className="min-w-0 flex-1">
        <p className="text-2xs text-fg-subtle">{label}</p>
        <div className="min-w-0 break-words text-fg">{children}</div>
      </div>
    </div>
  )
}

const AWAITING_LABEL: Record<string, string> = {
  size: 'size',
  color: 'colour',
  quantity: 'quantity',
  name: 'name',
  phone: 'mobile number',
  address: 'address',
  confirmation: 'order confirmation',
  cancel_confirmation: 'cancel confirmation',
}

/** Conversation controls: AI switch, assignee, status, close. */
function Controls({ c, perms, team }: { c: Conversation; perms: Permissions; team: TeamMember[] }) {
  const { toast } = useToast()
  const can = perms.can(PERM.conversationManage)
  const autopilot = useConversationAction((cl, on: boolean) => closer.setAutopilot(cl, c.id, on), {
    onSuccess: (x) => toast({ tone: 'ok', title: x.autopilot ? 'The AI agent is replying again' : 'AI replies are off for this chat' }),
  })
  const assign = useConversationAction((cl, input: { user_id?: string | null; me?: boolean }) => closer.assign(cl, c.id, input))
  const status = useConversationAction((cl, s: 'open' | 'pending') => closer.setStatus(cl, c.id, s))
  const close = useConversationAction((cl, o: ConversationOutcome | undefined) => closer.close(cl, c.id, o), {
    onSuccess: () => toast({ tone: 'ok', title: 'Conversation closed' }),
  })
  const reopen = useConversationAction((cl) => closer.reopen(cl, c.id))
  const err = autopilot.error ?? assign.error ?? status.error ?? close.error ?? reopen.error
  const assignee = team.find((u) => u.id === c.assignee_user_id)
  const assigneeLabel = !c.assignee_user_id ? 'Unassigned' : c.assignee_user_id === perms.userId ? 'You' : (assignee?.name ?? 'A teammate')
  const disabledHint = can ? undefined : 'Your role can read conversations but not change them.'
  const closed = c.status === 'closed'

  return (
    <Section title="Conversation">
      <div className="flex flex-col gap-3">
        <div className="flex items-start justify-between gap-3">
          <div className="min-w-0">
            <p id="rail-ai-label" className="flex items-center gap-1.5 text-sm font-medium text-fg">
              <Bot className="size-4 text-fg-muted" aria-hidden="true" />
              AI replies
            </p>
            <p className="mt-0.5 text-xs text-fg-subtle">
              {c.autopilot ? 'The agent answers new messages.' : c.stage === 'handoff' ? 'Waiting for a teammate.' : 'A teammate is answering.'}
            </p>
          </div>
          <Tooltip content={disabledHint}>
            <span>
              <Switch
                aria-describedby="rail-ai-label"
                aria-label="AI replies"
                checked={c.autopilot}
                disabled={!can || closed || autopilot.isPending}
                onCheckedChange={(on) => autopilot.mutate(on)}
              />
            </span>
          </Tooltip>
        </div>
        {c.stage === 'handoff' || (!c.autopilot && !closed) ? (
          <div className="rounded-md border border-line bg-surface-2/60 px-3 py-2.5">
            {c.handoff_reason ? (
              <p className="text-xs text-fg-muted">
                Handed over: <span className="font-medium text-fg">{HANDOFF_LABEL[c.handoff_reason] ?? c.handoff_reason}</span>
                {c.handed_off_at ? (
                  <>
                    , <DateTime value={c.handed_off_at} format="relative" />
                  </>
                ) : null}
              </p>
            ) : null}
            <Button
              size="sm"
              variant="secondary"
              className="mt-2"
              icon={<Bot />}
              disabled={!can || closed}
              loading={autopilot.isPending}
              onClick={() => autopilot.mutate(true)}
              fullWidth
            >
              Hand back to the AI
            </Button>
          </div>
        ) : null}

        <div className="grid grid-cols-[88px_1fr] items-center gap-x-3 gap-y-2 text-sm">
          <span className="text-fg-subtle">Assignee</span>
          <Menu
            align="end"
            width={240}
            items={[
              { id: 'me', label: 'Assign to me', icon: <UserRoundCheck />, checked: c.assignee_user_id === perms.userId, onSelect: () => assign.mutate({ me: true }) },
              { id: 'none', label: 'Unassign', icon: <UserRound />, checked: !c.assignee_user_id, onSelect: () => assign.mutate({ user_id: null }) },
              ...(team.filter((u) => u.id !== perms.userId).length ? [{ type: 'separator' as const, id: 's' }] : []),
              ...team
                .filter((u) => u.id !== perms.userId)
                .map((u) => ({ id: u.id, label: u.name, description: u.roles.join(', '), checked: u.id === c.assignee_user_id, onSelect: () => assign.mutate({ user_id: u.id }) })),
            ]}
            trigger={(p) => (
              <button
                type="button"
                {...p}
                disabled={!can || assign.isPending}
                className="flex h-8 min-w-0 items-center justify-between gap-2 rounded-md border border-line-strong bg-surface px-2.5 text-left text-sm text-fg shadow-xs hover:bg-surface-2 disabled:opacity-60"
              >
                <span className="truncate">{assigneeLabel}</span>
                <ChevronDown className="size-3.5 shrink-0 text-fg-subtle" aria-hidden="true" />
              </button>
            )}
          />
          <span className="text-fg-subtle">Status</span>
          {closed ? (
            <div className="flex items-center justify-between gap-2">
              <Badge icon={<CircleCheck />}>{c.outcome ? `Closed, ${OUTCOME_LABEL[c.outcome].toLowerCase()}` : 'Closed'}</Badge>
              <Button size="sm" variant="ghost" disabled={!can} loading={reopen.isPending} onClick={() => reopen.mutate(undefined)}>
                Reopen
              </Button>
            </div>
          ) : (
            <div role="group" aria-label="Status" className="flex rounded-md border border-line-strong p-0.5">
              {(['open', 'pending'] as const).map((s) => (
                <button
                  key={s}
                  type="button"
                  aria-pressed={c.status === s}
                  disabled={!can || status.isPending}
                  onClick={() => c.status !== s && status.mutate(s)}
                  className={cn(
                    'h-6.5 flex-1 rounded-[5px] text-xs disabled:opacity-60',
                    c.status === s ? 'bg-inverse font-medium text-on-inverse' : 'text-fg-muted hover:text-fg',
                  )}
                >
                  {s === 'open' ? 'Open' : 'Pending'}
                </button>
              ))}
            </div>
          )}
        </div>
        {!closed ? (
          <Menu
            align="start"
            width={260}
            items={[
              { type: 'label', id: 'l', label: 'Close as' },
              { id: 'default', label: 'Close (outcome from the stage)', onSelect: () => close.mutate(undefined) },
              { id: 'ordered', label: 'Ordered', onSelect: () => close.mutate('ordered') },
              { id: 'resolved', label: 'Resolved', onSelect: () => close.mutate('resolved') },
              { id: 'abandoned', label: 'Abandoned', onSelect: () => close.mutate('abandoned') },
            ]}
            trigger={(p) => (
              <Button {...p} size="sm" variant="secondary" disabled={!can} loading={close.isPending} iconEnd={<ChevronDown />} fullWidth>
                Close conversation
              </Button>
            )}
          />
        ) : null}
        {err ? <ProblemNotice error={err} compact /> : null}
      </div>
    </Section>
  )
}

function CustomerCard({ c }: { c: Conversation }) {
  const contact = useOwletlyQuery(crmKeys.contact(c.contact_id ?? ''), (cl, { signal }) => crm.getContact(cl, c.contact_id!, { signal }), {
    enabled: Boolean(c.contact_id),
    staleTime: 60_000,
  })
  const k = contact.data
  const ctx = c.context ?? { ai_turns: 0 }
  const name = c.customer_name || ctx.name || 'Unknown customer'
  const rate = k?.stats.delivery_rate_bp
  return (
    <Section title="Customer">
      <p lang={langOf(name)} className="text-md font-medium text-fg">
        {name}
      </p>
      <p className="mt-0.5 text-xs text-fg-subtle">
        {c.language ? `Writes in ${languageLabel(c.language)}` : 'Language not detected yet'}
        {k?.lifecycle ? `, ${k.lifecycle}` : ''}
      </p>
      {contact.isPending && c.contact_id ? (
        <div className="mt-3 grid grid-cols-3 gap-2">
          <Skeleton className="h-10" />
          <Skeleton className="h-10" />
          <Skeleton className="h-10" />
        </div>
      ) : k ? (
        <dl className="mt-3 grid grid-cols-3 gap-px overflow-hidden rounded-md border border-line bg-line text-center">
          <div className="bg-surface px-1.5 py-2">
            <dt className="text-2xs text-fg-subtle">Orders</dt>
            <dd className="text-sm font-semibold tabular-nums text-fg">{k.stats.orders_count}</dd>
          </div>
          <div className="bg-surface px-1.5 py-2">
            <dt className="text-2xs text-fg-subtle">Delivered</dt>
            <dd className="text-sm font-semibold tabular-nums text-fg">{rate === null || rate === undefined ? '—' : `${Math.round(rate / 100)}%`}</dd>
          </div>
          <div className="bg-surface px-1.5 py-2">
            <dt className="text-2xs text-fg-subtle">Spent</dt>
            <dd className="text-sm font-semibold text-fg">
              <Money fraction="auto" minor={k.stats.ltv_minor} currency={k.stats.currency} compact />
            </dd>
          </div>
        </dl>
      ) : contact.isError ? (
        <p className="mt-2 text-xs text-fg-subtle">Contact details are unavailable right now.</p>
      ) : null}
      {k?.tags?.length ? (
        <div className="mt-2.5 flex flex-wrap gap-1">
          {k.tags.slice(0, 6).map((t) => (
            <Badge key={t} tone={t.startsWith('risk:') ? 'degraded' : 'neutral'}>
              {t}
            </Badge>
          ))}
        </div>
      ) : null}
    </Section>
  )
}

function Collected({ c }: { c: Conversation }) {
  const ctx = c.context ?? { ai_turns: 0 }
  const awaiting = ctx.awaiting
  const addr = ctx.address
  const addrText = addr ? [addr.line1, addr.area, addr.upazila, addr.district].filter(Boolean).join(', ') : ''
  const has = ctx.name || ctx.phone || addrText
  return (
    <Section title="Collected by the agent" aside={awaiting ? <Badge tone="accent">Asking for {AWAITING_LABEL[awaiting] ?? awaiting}</Badge> : null}>
      {has ? (
        <div className="flex flex-col">
          <Fact icon={<UserRound />} label="Name" highlight={awaiting === 'name'}>
            {ctx.name ? <span lang={langOf(ctx.name)}>{ctx.name}</span> : <span className="text-fg-faint">Not yet</span>}
          </Fact>
          <Fact icon={<Phone />} label="Mobile" highlight={awaiting === 'phone'}>
            {ctx.phone ? (
              <span className="inline-flex items-center gap-1 tabular-nums">
                {formatBdPhone(ctx.phone)}
                <CopyButton text={ctx.phone} size="xs" label="Copy number" />
              </span>
            ) : (
              <span className="text-fg-faint">Not yet</span>
            )}
          </Fact>
          <Fact icon={<MapPin />} label="Address" highlight={awaiting === 'address'}>
            {addrText ? <span lang={langOf(addrText)}>{addrText}</span> : <span className="text-fg-faint">Not yet</span>}
          </Fact>
        </div>
      ) : (
        <p className="text-sm text-fg-subtle">Nothing yet. The agent asks for name, mobile and address once the customer wants to order.</p>
      )}
    </Section>
  )
}

function Cart({ c, perms, onInsert }: { c: Conversation; perms: Permissions; onInsert?: (text: string) => void }) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const ctx = c.context ?? { ai_turns: 0 }
  const cart = ctx.cart ?? []
  const total = cart.reduce((n, l) => n + (l.unit_price_minor ?? 0) * l.qty, 0)
  const currency = cart[0]?.currency ?? 'BDT'
  const canLink = perms.can(PERM.linkManage)
  const create = useOwletlyMutation(
    (cl) =>
      checkout.createLink(cl, {
        purpose: 'checkout',
        cart: cart.map((l) => ({ product_id: l.variant_id ?? l.product_id, qty: l.qty, variant: [l.size, l.color].filter(Boolean).join(' / ') || undefined })),
        contact_id: c.contact_id ?? undefined,
        conversation_id: c.id,
        channel: c.channel,
      }),
    {
      onSuccess: (res) => {
        void qc.invalidateQueries({ queryKey: checkoutKeys.all })
        if (onInsert) {
          onInsert(res.url)
          toast({ tone: 'ok', title: 'Checkout link added to your reply', description: 'Check the message, then send it.' })
        } else {
          toast({ tone: 'ok', title: 'Checkout link created' })
        }
      },
    },
  )
  return (
    <Section title="Cart" aside={cart.length ? <span className="text-xs tabular-nums text-fg-subtle">{cart.length} item{cart.length === 1 ? '' : 's'}</span> : null}>
      {cart.length === 0 ? (
        <p className="text-sm text-fg-subtle">{ctx.candidates?.length ? 'Quoted, not in the cart yet:' : 'Empty. Products land here when the customer says what they want.'}</p>
      ) : (
        <ul className="flex flex-col gap-2">
          {cart.map((l, i) => {
            const rule = priceRuleLabel(l.rule)
            return (
              <li key={`${l.product_id}-${l.variant_id ?? ''}-${i}`} className="flex gap-2.5 text-sm">
                <span className="mt-0.5 flex size-6 shrink-0 items-center justify-center rounded-sm bg-fg/6 text-2xs font-semibold tabular-nums text-fg-muted">{l.qty}×</span>
                <div className="min-w-0 flex-1">
                  <p className="truncate font-medium text-fg">
                    {l.name}
                    {l.code ? <span className="ml-1.5 font-mono text-2xs font-normal text-fg-subtle">{l.code}</span> : null}
                  </p>
                  <p className="text-xs text-fg-subtle">
                    {[l.size, l.color].filter(Boolean).join(', ') ||
                      (l.sizes?.length ? `Size not chosen (${l.sizes.join(', ')})` : l.colors?.length ? `Colour not chosen (${l.colors.join(', ')})` : 'One size')}
                  </p>
                  {rule?.seasonal ? <Badge className="mt-1">{rule.label}</Badge> : null}
                </div>
                {l.unit_price_minor !== undefined ? <Money fraction="auto" minor={l.unit_price_minor * l.qty} currency={l.currency ?? currency} className="text-sm font-medium" /> : null}
              </li>
            )
          })}
          <li className="flex items-center justify-between border-t border-line pt-2 text-sm">
            <span className="text-fg-muted">Items total</span>
            <Money fraction="auto" minor={total} currency={currency} className="font-semibold" />
          </li>
        </ul>
      )}
      {cart.length === 0 && ctx.candidates?.length ? (
        <ul className="mt-1.5 flex flex-col gap-1">
          {ctx.candidates.map((p) => (
            <li key={p.product_id} className="flex justify-between gap-2 text-sm">
              <span className="truncate text-fg">
                {p.name}
                {p.code ? <span className="ml-1.5 font-mono text-2xs text-fg-subtle">{p.code}</span> : null}
              </span>
              <Money fraction="auto" minor={p.price_minor} currency={p.currency} className="text-fg-muted" />
            </li>
          ))}
        </ul>
      ) : null}

      {ctx.checkout_url ? (
        <div className="mt-3 rounded-md border border-line bg-surface-2/60 px-3 py-2.5">
          <p className="flex items-center gap-1.5 text-xs font-medium text-fg">
            <Link2 className="size-3.5" aria-hidden="true" />
            Checkout link sent
            {ctx.checkout_sent_at ? (
              <span className="font-normal text-fg-subtle">
                , <DateTime value={ctx.checkout_sent_at} format="relative" />
              </span>
            ) : null}
          </p>
          <div className="mt-1.5 flex items-center gap-1">
            <a href={ctx.checkout_url} target="_blank" rel="noreferrer noopener" className="min-w-0 flex-1 truncate font-mono text-2xs text-fg-muted underline decoration-line-strong underline-offset-2 hover:text-fg">
              {ctx.checkout_url.replace(/^https?:\/\//, '')}
            </a>
            <CopyButton text={ctx.checkout_url} size="xs" label="Copy link" />
          </div>
        </div>
      ) : null}
      {cart.length && !ctx.order_id && canLink && c.status !== 'closed' ? (
        <>
          <Button size="sm" variant="secondary" icon={<Link2 />} className="mt-3" fullWidth loading={create.isPending} onClick={() => create.mutate(undefined)}>
            {ctx.checkout_url ? 'Create a fresh checkout link' : 'Create checkout link'}
          </Button>
          {create.error ? <ProblemNotice error={create.error} compact className="mt-2" /> : null}
        </>
      ) : null}
    </Section>
  )
}

function Orders({ c }: { c: Conversation }) {
  const ctx = c.context ?? { ai_turns: 0 }
  const params = { contact_id: c.contact_id ?? undefined, limit: 5 }
  const orders = useOwletlyQuery(salesKeys.orders(params), (cl, { signal }) => sales.listOrders(cl, params, { signal }), {
    enabled: Boolean(c.contact_id),
    staleTime: 30_000,
  })
  const rows = orders.data?.data ?? []
  return (
    <Section title="Orders">
      {ctx.order_number ? (
        <p className="mb-2 flex items-center gap-1.5 text-xs text-fg-muted">
          <ShoppingBag className="size-3.5" aria-hidden="true" />
          This chat produced <span className="font-mono font-medium text-fg">{ctx.order_number}</span>
        </p>
      ) : null}
      {!c.contact_id ? (
        <p className="text-sm text-fg-subtle">No contact linked yet, so no order history.</p>
      ) : orders.isPending ? (
        <div className="flex flex-col gap-2">
          <Skeleton className="h-9" />
          <Skeleton className="h-9" />
        </div>
      ) : orders.isError ? (
        <ProblemNotice error={orders.error} compact onRetry={() => void orders.refetch()} />
      ) : rows.length === 0 ? (
        <p className="text-sm text-fg-subtle">No orders from this customer yet.</p>
      ) : (
        <ul className="-mx-1 flex flex-col">
          {rows.map((o) => (
            <li key={o.id} className={cn('flex items-center gap-2 rounded-md px-1 py-1.5', o.id === c.order_id && 'bg-accent-soft/60')}>
              <div className="min-w-0 flex-1">
                <p className="flex items-center gap-1.5 text-sm">
                  <span className="font-mono text-xs text-fg">{o.number}</span>
                  {o.id === c.order_id ? <span className="text-2xs text-fg-subtle">this chat</span> : null}
                </p>
                <p className="text-2xs text-fg-subtle">
                  <DateTime value={o.created_at} format="date" />
                </p>
              </div>
              <OrderStatusPill status={o.status} />
              <Money fraction="auto" minor={o.total_minor} currency={o.currency} className="w-20 text-right text-sm" />
            </li>
          ))}
        </ul>
      )}
    </Section>
  )
}

function Source({ c }: { c: Conversation }) {
  const ad = c.ad_referral
  if (!ad && c.source === 'organic') return null
  return (
    <Section title="Where they came from">
      {ad ? (
        <div className="flex flex-col gap-1 text-sm">
          {ad.headline ? (
            <p lang={langOf(ad.headline)} className="font-medium text-fg">
              {ad.headline}
            </p>
          ) : null}
          <p className="text-xs text-fg-muted">
            {c.channel === 'whatsapp' ? 'Click-to-WhatsApp ad' : 'Ad referral'}
            {ad.ad_id ? <span className="font-mono"> {ad.ad_id}</span> : null}
            {ad.campaign_id ? (
              <>
                , campaign <span className="font-mono">{ad.campaign_id}</span>
              </>
            ) : null}
          </p>
          {ad.source_url ? (
            <a href={ad.source_url} target="_blank" rel="noreferrer noopener" className="inline-flex items-center gap-1 text-xs text-fg-muted underline underline-offset-2">
              Open the ad <ExternalLink className="size-3" aria-hidden="true" />
            </a>
          ) : null}
        </div>
      ) : (
        <p className="text-sm text-fg-muted">{c.source === 'live_reply' ? 'Replied to a live stream' : c.source === 'comment' ? 'Commented on a post' : c.source === 'broadcast' ? 'Answered a broadcast' : c.source}</p>
      )}
    </Section>
  )
}

export interface ContextRailProps {
  conversation: Conversation
  perms: Permissions
  team: TeamMember[]
  onInsert?: (text: string) => void
  className?: string
}

/** Right rail: controls first (operators act), then who the customer is and what the agent has gathered. */
export function ContextRail({ conversation: c, perms, team, onInsert, className }: ContextRailProps) {
  return (
    <div className={cn('flex flex-col', className)}>
      <Controls c={c} perms={perms} team={team} />
      <CustomerCard c={c} />
      <Collected c={c} />
      <Cart c={c} perms={perms} onInsert={onInsert} />
      <Orders c={c} />
      <Source c={c} />
    </div>
  )
}
