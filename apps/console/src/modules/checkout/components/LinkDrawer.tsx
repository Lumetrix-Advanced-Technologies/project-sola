import { useState } from 'react'
import { Link } from 'react-router'
import { useQueries, useQueryClient } from '@tanstack/react-query'
import { Ban, CircleCheck, CircleX, ExternalLink, MessagesSquare } from 'lucide-react'
import { checkout, checkoutKeys, type CheckoutLink, type CheckoutLinkDetail } from '@owletly/sdk/modules/checkout'
import { stock, stockKeys } from '@owletly/sdk/modules/stock'
import { useOwletlyClient, useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { Badge, Button, ConfirmDialog, CopyButton, DateTime, Drawer, EmptyState, Field, Input, KeyValue, Money, Skeleton, Tooltip, useToast } from '@owletly/ui'
import { ContactName } from '../../closer/components/ContactName'
import { ProblemNotice } from '../../closer/components/ProblemNotice'
import { PERM, usePermissions } from '../../closer/lib/permissions'
import { STATE, channelLabel, creatorLabel, paymentLabel, purposeLabel, rejectLabel } from '../lib/labels'
import { POLICY_LABEL } from '../lib/shop'

function CartLines({ link }: { link: CheckoutLink }) {
  const client = useOwletlyClient()
  const products = useQueries({
    queries: link.cart.map((l) => ({
      queryKey: stockKeys.product(l.product_id),
      queryFn: ({ signal }: { signal: AbortSignal }) => stock.getProduct(client, l.product_id, { signal }),
      staleTime: 5 * 60_000,
    })),
  })
  if (link.cart.length === 0) return null
  return (
    <ul className="flex flex-col divide-y divide-line rounded-md border border-line">
      {link.cart.map((l, i) => {
        const p = products[i]?.data
        return (
          <li key={`${l.product_id}-${i}`} className="flex items-center gap-3 px-3 py-2 text-sm">
            <span className="flex size-6 shrink-0 items-center justify-center rounded-sm bg-fg/6 text-2xs font-semibold tabular-nums text-fg-muted">{String(l.qty)}×</span>
            <div className="min-w-0 flex-1">
              {products[i]?.isPending ? (
                <Skeleton className="h-3.5 w-32" />
              ) : (
                <p className="truncate text-fg">
                  {p?.name ?? 'Product no longer in the catalog'}
                  {p?.codes?.[0] ? <span className="ml-1.5 font-mono text-2xs text-fg-subtle">{p.codes[0]}</span> : null}
                </p>
              )}
              {l.variant ? <p className="text-xs text-fg-subtle">{l.variant}</p> : null}
            </div>
            {p?.quote ? <Money fraction="auto" minor={p.quote.price.minor * Number(l.qty)} currency={p.quote.price.currency} className="text-fg-muted" /> : null}
          </li>
        )
      })}
    </ul>
  )
}

function Timeline({ link }: { link: CheckoutLinkDetail }) {
  const events: { at: string; label: string }[] = [{ at: link.created_at, label: `Created by ${creatorLabel(link.created_by)}` }]
  if (link.opened_at) events.push({ at: link.opened_at, label: 'First opened' })
  if (link.last_opened_at && link.last_opened_at !== link.opened_at) events.push({ at: link.last_opened_at, label: `Last opened (${link.open_count} opens)` })
  if (link.submitted_at) events.push({ at: link.submitted_at, label: link.purpose === 'advance_fee' ? 'Fee paid' : 'Order placed' })
  if (link.revoked_at) events.push({ at: link.revoked_at, label: `Revoked${link.revoke_reason ? `: ${link.revoke_reason.replace(/_/g, ' ')}` : ''}` })
  if (!link.submitted_at && !link.revoked_at) events.push({ at: link.expires_at, label: link.state === 'expired' ? 'Expired' : 'Expires' })
  events.sort((a, b) => new Date(a.at).getTime() - new Date(b.at).getTime())
  return (
    <ol className="relative flex flex-col gap-3 border-l border-line pl-4">
      {events.map((e, i) => (
        <li key={i} className="relative text-sm">
          <span aria-hidden="true" className="absolute -left-[21px] top-1.5 size-2.5 rounded-full border-2 border-surface bg-fg-faint" />
          <p className="text-fg">{e.label}</p>
          <p className="text-xs text-fg-subtle">
            <DateTime value={e.at} />
          </p>
        </li>
      ))}
    </ol>
  )
}

export function LinkDrawer({ id, onClose }: { id: string | null; onClose: () => void }) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const perms = usePermissions()
  const [confirm, setConfirm] = useState(false)
  const [reason, setReason] = useState('')
  const q = useOwletlyQuery(checkoutKeys.link(id ?? ''), (c, { signal }) => checkout.getLinkDetail(c, id!, { signal }), { enabled: Boolean(id) })
  const revoke = useOwletlyMutation((c, r: string) => checkout.revokeLink(c, id!, r || undefined), {
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: checkoutKeys.all })
      toast({ tone: 'ok', title: 'Link revoked', description: 'Anyone opening it now sees “ask the seller for a new link”.' })
    },
  })
  const link = q.data
  const st = link ? STATE[link.state] : null
  const canManage = perms.can(PERM.linkManage)
  return (
    <Drawer
      open={Boolean(id)}
      onClose={onClose}
      title={link ? purposeLabel(link.purpose) : 'Checkout link'}
      description={link ? `${channelLabel(link.channel)}, created ${new Date(link.created_at).toLocaleDateString('en-GB', { day: 'numeric', month: 'short', timeZone: 'Asia/Dhaka' })}` : undefined}
      width={520}
      footer={
        link && link.state === 'open' && canManage ? (
          <Button variant="danger" icon={<Ban />} onClick={() => setConfirm(true)}>
            Revoke link
          </Button>
        ) : undefined
      }
    >
      {q.isPending ? (
        <div className="flex flex-col gap-3 p-5" aria-busy="true">
          <Skeleton className="h-6 w-32" />
          <Skeleton className="h-16" />
          <Skeleton className="h-32" />
        </div>
      ) : q.isError ? (
        <div className="p-5">
          {q.error.status === 404 ? (
            <EmptyState
              size="sm"
              title="This link is not here"
              description="Unused links are deleted some time after they expire, and links of other workspaces are not visible. Check the list for a newer one."
            />
          ) : (
            <ProblemNotice error={q.error} title="The link did not load" onRetry={() => void q.refetch()} />
          )}
        </div>
      ) : link && st ? (
        <div className="flex flex-col gap-6 p-5">
          <div className="flex flex-wrap items-center gap-2">
            <Badge tone={st.tone}>{st.label}</Badge>
            <span className="text-sm text-fg-muted">{st.help}</span>
          </div>

          {link.url ? (
            <div className="flex items-center gap-1 rounded-md border border-line bg-surface-2/60 px-3 py-2">
              <span className="min-w-0 flex-1 truncate font-mono text-xs text-fg-muted">{link.url.replace(/^https?:\/\//, '')}</span>
              <CopyButton text={link.url} size="xs" label="Copy link" />
              <Tooltip content="Open the customer's page">
                <a href={link.url} target="_blank" rel="noreferrer noopener" aria-label="Open the customer's page" className="flex size-7 items-center justify-center rounded-md text-fg-muted hover:bg-surface-2 hover:text-fg">
                  <ExternalLink className="size-3.5" />
                </a>
              </Tooltip>
            </div>
          ) : link.state === 'open' || link.state === 'submitted' ? (
            <p className="text-xs text-fg-subtle">The shareable address is only shown to roles that can manage links.</p>
          ) : null}

          {link.cart.length ? (
            <section aria-label="Cart" className="flex flex-col gap-2">
              <h3 className="text-sm font-medium text-fg">Cart</h3>
              <CartLines link={link} />
              <p className="text-xs text-fg-subtle">
                {link.state === 'open'
                  ? 'Today’s catalog prices. The page re-quotes them when the customer opens it.'
                  : link.state === 'submitted'
                    ? 'Today’s catalog prices. The order kept the prices the customer confirmed; see the attempt below.'
                    : 'Today’s catalog prices, for reference. Nobody can order from this link any more.'}
              </p>
            </section>
          ) : null}
          {link.amount_minor ? (
            <p className="text-sm text-fg">
              Advance delivery charge <Money fraction="auto" minor={link.amount_minor} currency={link.currency ?? 'BDT'} className="font-semibold" />
            </p>
          ) : null}

          <KeyValue
            items={[
              { label: 'Customer', value: link.contact_id ? <ContactName id={link.contact_id} withPhone /> : 'Not linked to a contact' },
              {
                label: 'Conversation',
                value: link.source.conversation_id ? (
                  <Link to={`/closer/c/${link.source.conversation_id}`} className="inline-flex items-center gap-1 underline decoration-line-strong underline-offset-4 hover:decoration-fg">
                    <MessagesSquare className="size-3.5" aria-hidden="true" />
                    Open the chat
                  </Link>
                ) : null,
              },
              { label: 'Campaign', value: link.source.campaign_id ?? null, mono: true },
              { label: 'Ad', value: link.source.ad_id ?? null, mono: true },
              { label: 'Note', value: link.source.note ?? null },
              { label: 'Uses', value: `${link.uses} of ${link.max_uses}` },
            ].filter((x) => x.value !== null && x.value !== undefined)}
          />

          <section aria-label="History" className="flex flex-col gap-2">
            <h3 className="text-sm font-medium text-fg">History</h3>
            <Timeline link={link} />
          </section>

          <section aria-label="Submissions" className="flex flex-col gap-2">
            <h3 className="text-sm font-medium text-fg">Attempts to order</h3>
            {link.submissions.length === 0 ? (
              <p className="text-sm text-fg-subtle">The customer has not submitted the page.</p>
            ) : (
              <ul className="flex flex-col divide-y divide-line rounded-md border border-line">
                {link.submissions.map((s) => (
                  <li key={s.id} className="flex items-start gap-3 px-3 py-2.5 text-sm">
                    {s.outcome === 'rejected' ? <CircleX className="mt-0.5 size-4 shrink-0 text-down" aria-hidden="true" /> : <CircleCheck className="mt-0.5 size-4 shrink-0 text-ok" aria-hidden="true" />}
                    <div className="min-w-0 flex-1">
                      <p className="text-fg">
                        {s.outcome === 'rejected' ? `Refused: ${rejectLabel(s.reject_code)}` : s.outcome === 'order_updated' ? 'Draft order confirmed' : 'Order created'}
                        {s.order_number ? <span className="ml-1.5 font-mono text-xs text-fg-muted">{s.order_number}</span> : null}
                      </p>
                      <p className="text-xs text-fg-subtle">
                        <DateTime value={s.submitted_at} />
                        {s.payment_method ? `, ${paymentLabel(s.payment_method)}` : ''}
                      </p>
                    </div>
                  </li>
                ))}
              </ul>
            )}
          </section>
          {link.consents?.length ? (
            // the shopper's agreement to the shop's policies before paying online (BUG-0600) and the fraud-check notice the
            // page showed (D-1686): the dispute record
            <section aria-label="Consent record" className="flex flex-col gap-2">
              <h3 className="text-sm font-medium text-fg">Consent record</h3>
              <ul className="flex flex-col divide-y divide-line rounded-md border border-line">
                {link.consents.map((c) => (
                  <li key={c.id} className="px-3 py-2.5 text-sm">
                    {c.policies.length ? (
                      <p className="text-fg">Agreed to {c.policies.map((p) => `${POLICY_LABEL[p.kind] ?? p.kind} (version ${p.version})`).join(', ')}</p>
                    ) : null}
                    {c.network_notice_version ? (
                      <p className="text-fg-muted">Shown the fraud-check notice (version {c.network_notice_version})</p>
                    ) : null}
                    <p className="text-xs text-fg-subtle">
                      <DateTime value={c.created_at} />
                      {c.context === 'advance_pay' ? ', before paying the advance' : c.payment_method ? `, ${paymentLabel(c.payment_method)}` : ''}
                    </p>
                  </li>
                ))}
              </ul>
            </section>
          ) : null}
          {revoke.error ? <ProblemNotice error={revoke.error} /> : null}
        </div>
      ) : null}
      <ConfirmDialog
        open={confirm}
        onClose={() => {
          setConfirm(false)
          setReason('')
        }}
        tone="danger"
        title="Revoke this link?"
        description="The customer can no longer open or use it. A link that already produced an order cannot be revoked."
        confirmLabel="Revoke link"
        cancelLabel="Keep it"
        onConfirm={() => revoke.mutateAsync(reason.trim()).then(() => setReason(''))}
      >
        <Field label="Reason" help="Optional. Shown in the link history.">
          <Input value={reason} onChange={(e) => setReason(e.target.value)} placeholder="Posted in a public comment by mistake" maxLength={200} />
        </Field>
      </ConfirmDialog>
    </Drawer>
  )
}
