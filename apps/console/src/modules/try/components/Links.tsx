import { useState, type FormEvent } from 'react'
import { Link } from 'react-router'
import { Ban, Check, Link2, UserRound, X } from 'lucide-react'
import { useOwletlyMutation } from '@owletly/sdk/react'
import type { Contact } from '@owletly/sdk/modules/crm'
import type { Product } from '@owletly/sdk/modules/stock'
import { tryOn, type CreateShareLinkInput, type LinkChannel, type ShareLink, type TryMeta } from '@owletly/sdk/modules/try'
import { Badge, Button, ConfirmDialog, CopyButton, DateTime, Dialog, Field, Input, Select, Skeleton, Textarea, cn, formatDateTime, useToast } from '@owletly/ui'
import { ProblemNotice, fieldError } from '../../pulse/lib/problem'
import { LINK_CHANNELS, LINK_STATE, hoursLabel, linkChannelLabel } from '../lib/labels'
import { useContactName, useContactSearch, useInvalidateTry } from '../lib/queries'
import { Gate, ProductPicker, ProductThumb } from './bits'

/** Link lifetimes offered, capped by the workspace maximum. */
function ttlOptions(meta: TryMeta | undefined): { value: string; label: string }[] {
  const def = meta?.settings.share_link_ttl_hours ?? 168
  const max = meta?.settings.max_share_link_ttl_hours ?? 720
  const set = new Set([24, 72, def, 336, max].filter((h) => h > 0 && h <= max))
  return [...set].sort((a, b) => a - b).map((h) => ({ value: String(h), label: `${hoursLabel(h)}${h === def ? ' (default)' : ''}` }))
}

/**
 * Issue a try-on link to send in a chat. With a customer chosen, pressing it twice returns the same link while that
 * link still has half its life left (the server answers 200 instead of 201).
 */
export function IssueLinkDialog({
  open,
  onClose,
  meta,
  product,
  products,
  productsLoading,
}: {
  open: boolean
  onClose: () => void
  meta: TryMeta | undefined
  /** Fixed product (product page); otherwise the dialog starts with a picker. */
  product?: Product | null
  products?: Product[]
  productsLoading?: boolean
}) {
  const [picked, setPicked] = useState<Product | null>(product ?? null)
  const [contact, setContact] = useState<Contact | null>(null)
  const [contactQ, setContactQ] = useState('')
  const [ttl, setTtl] = useState(String(meta?.settings.share_link_ttl_hours ?? 168))
  const [label, setLabel] = useState('')
  const [channel, setChannel] = useState<LinkChannel>('messenger')
  const [issued, setIssued] = useState<ShareLink | null>(null)
  /** The server answers 200 with the customer's existing link instead of 201; an old created_at is how it shows. */
  const [reused, setReused] = useState(false)
  const invalidate = useInvalidateTry()
  const contacts = useContactSearch(contact ? '' : contactQ)

  const create = useOwletlyMutation((c, input: CreateShareLinkInput) => tryOn.createShareLink(c, input), {
    onSuccess: (l) => {
      setIssued(l)
      setReused(Boolean(contact) && Date.now() - Date.parse(l.created_at) > 60_000)
      void invalidate()
    },
  })

  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (!picked) return
    create.mutate({
      product_id: picked.id,
      contact_id: contact?.id ?? undefined,
      ttl_hours: Number(ttl),
      label: label.trim() || undefined,
      channel,
    })
  }

  if (issued) {
    return (
      <Dialog
        open={open}
        onClose={onClose}
        title="Link ready to send"
        description={`${picked?.name ?? 'Product'}${contact ? ` for ${contact.name || contact.phone}` : ''}. It works until ${formatDateTime(issued.expires_at)} (Dhaka).`}
        footer={
          <Button onClick={onClose} icon={<Check />}>
            Done
          </Button>
        }
      >
        <div className="flex flex-col gap-3">
          {issued.url ? (
            <div className="flex items-center gap-2 rounded-md border border-line bg-surface-2 px-3 py-2">
              <Link2 className="size-4 shrink-0 text-[var(--area-ink)]" aria-hidden="true" />
              <code className="min-w-0 flex-1 truncate font-mono text-xs text-fg" title={issued.url}>
                {issued.url}
              </code>
              <CopyButton text={issued.url} label="Copy link" />
            </div>
          ) : (
            <p className="text-sm text-fg-muted">The link was created, but your role cannot see its address. Ask a marketer or the owner to send it.</p>
          )}
          <p className="text-sm text-fg-muted">
            Paste it in the {linkChannelLabel(issued.channel)} chat. The customer sees the product in 3D or AR with today’s price and an order button. Anyone with the
            link can open it until it expires, so send it only to {contact ? 'this customer' : 'the customer it is for'}.
          </p>
          {reused ? (
            <p className="text-xs text-fg-subtle">This customer already had a live link for this product, so the same link was returned.</p>
          ) : null}
        </div>
      </Dialog>
    )
  }

  return (
    <Dialog
      open={open}
      onClose={onClose}
      size="md"
      title="Issue a try-on link"
      description="A private link for one customer: the product in 3D or AR, its live price, and an order button."
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button type="submit" form="try-link-form" loading={create.isPending} disabled={!picked}>
            Issue link
          </Button>
        </>
      }
    >
      <form id="try-link-form" onSubmit={submit} className="flex flex-col gap-4" noValidate>
        {create.error ? <ProblemNotice error={create.error} compact /> : null}
        {picked ? (
          <div className="flex items-center gap-3 rounded-md border border-line px-3 py-2">
            <ProductThumb product={picked} size={36} />
            <span className="min-w-0 flex-1">
              <span className="block truncate text-sm font-medium text-fg">{picked.name}</span>
              <span className="block text-xs text-fg-subtle">{picked.sku}</span>
            </span>
            {!product ? (
              <Button size="sm" variant="ghost" onClick={() => setPicked(null)}>
                Change
              </Button>
            ) : null}
          </div>
        ) : (
          <Field label="Product" required error={fieldError(create.error, 'product_id')}>
            <ProductPicker products={products ?? []} loading={productsLoading} onPick={setPicked} />
          </Field>
        )}

        {picked ? (
          <>
            <Field label="Customer" help="Optional. Linking a customer lets their visits and orders show on their CRM record." error={fieldError(create.error, 'contact_id')}>
              {contact ? (
                <div className="flex items-center gap-2 rounded-md border border-line px-3 py-2 text-sm">
                  <UserRound className="size-4 text-fg-subtle" aria-hidden="true" />
                  <span className="min-w-0 flex-1 truncate">
                    <span className="font-medium text-fg">{contact.name || 'No name'}</span>
                    {contact.phone ? <span className="ml-2 text-fg-subtle">{contact.phone}</span> : null}
                  </span>
                  <button
                    type="button"
                    onClick={() => setContact(null)}
                    aria-label="Remove the customer"
                    className="inline-flex size-6 items-center justify-center rounded-sm text-fg-subtle outline-none hover:bg-surface-2 hover:text-fg focus-visible:ring-2 focus-visible:ring-[var(--area-ink)]"
                  >
                    <X className="size-3.5" aria-hidden="true" />
                  </button>
                </div>
              ) : (
                <div className="flex flex-col gap-1.5">
                  <Input value={contactQ} onChange={(e) => setContactQ(e.target.value)} placeholder="Phone digits or name" autoComplete="off" />
                  {contactQ.trim().length >= 2 ? (
                    contacts.isPending ? (
                      <Skeleton className="h-9" />
                    ) : contacts.isError ? (
                      <ProblemNotice error={contacts.error} compact />
                    ) : (contacts.data?.data.length ?? 0) === 0 ? (
                      <p className="px-1 text-xs text-fg-subtle">No customer matches. You can issue the link without one.</p>
                    ) : (
                      <ul className="overflow-hidden rounded-md border border-line" aria-label="Matching customers">
                        {contacts.data!.data.map((ct) => (
                          <li key={ct.id} className="border-b border-line last:border-0">
                            <button
                              type="button"
                              onClick={() => setContact(ct)}
                              className="flex w-full items-center justify-between gap-3 px-3 py-2 text-left text-sm outline-none hover:bg-surface-2 focus-visible:bg-surface-2"
                            >
                              <span className="truncate font-medium text-fg">{ct.name || 'No name'}</span>
                              <span className="shrink-0 text-xs text-fg-subtle">{ct.phone || ct.email || ct.district || 'no phone saved'}</span>
                            </button>
                          </li>
                        ))}
                      </ul>
                    )
                  ) : null}
                </div>
              )}
            </Field>
            <div className="grid gap-4 sm:grid-cols-2">
              <Field label="Sent on" error={fieldError(create.error, 'channel')}>
                <Select value={channel} onChange={(e) => setChannel(e.target.value as LinkChannel)} options={LINK_CHANNELS.map((c) => ({ value: c.value, label: c.label }))} />
              </Field>
              <Field label="Works for" error={fieldError(create.error, 'ttl_hours')}>
                <Select value={ttl} onChange={(e) => setTtl(e.target.value)} options={ttlOptions(meta)} />
              </Field>
            </div>
            <Field label="Label" help="Optional, for your team (e.g. the chat or the campaign)." error={fieldError(create.error, 'label')}>
              <Input value={label} onChange={(e) => setLabel(e.target.value)} maxLength={120} placeholder="Eid live follow-up" />
            </Field>
          </>
        ) : null}
      </form>
    </Dialog>
  )
}

/** Stop a link now. The customer sees "ask the shop for a new link". */
export function RevokeLinkDialog({ link, onClose }: { link: ShareLink | null; onClose: () => void }) {
  const [reason, setReason] = useState('')
  const invalidate = useInvalidateTry()
  const { toast } = useToast()
  const revoke = useOwletlyMutation((c, id: string) => tryOn.revokeShareLink(c, id, reason.trim() || undefined), {
    onSuccess: () => {
      void invalidate()
      toast({ tone: 'ok', title: 'Link stopped', description: 'Anyone opening it now sees that it no longer works.' })
    },
  })
  return (
    <ConfirmDialog
      open={Boolean(link)}
      onClose={onClose}
      tone="danger"
      title="Stop this link?"
      description="The customer will no longer be able to open it. Visits so far stay in the analytics. You can issue a new link at any time."
      confirmLabel="Stop link"
      onConfirm={async () => {
        if (link) await revoke.mutateAsync(link.id)
      }}
    >
      <Field label="Reason" help="Optional, kept in the audit log.">
        <Textarea value={reason} onChange={(e) => setReason(e.target.value)} rows={2} maxLength={200} />
      </Field>
    </ConfirmDialog>
  )
}

/** Share links as rows: who it is for, the product, state, visits, and copy / stop actions. */
export function LinksTable({
  links,
  productName,
  canManage,
  permsLoading,
  showProduct = true,
  onRevoke,
}: {
  links: ShareLink[]
  productName: (id: string) => string
  canManage: boolean
  permsLoading?: boolean
  showProduct?: boolean
  onRevoke: (l: ShareLink) => void
}) {
  return (
    <div className="owletly-scroll relative overflow-x-auto">
      <table className="w-full min-w-[720px] border-collapse text-sm">
        <caption className="sr-only">Try-on share links</caption>
        <thead>
          <tr className="border-b border-line bg-surface-2/60 text-xs text-fg-subtle">
            <th scope="col" className="py-2 pl-4 pr-3 text-left font-medium">
              Link
            </th>
            {showProduct ? (
              <th scope="col" className="px-3 py-2 text-left font-medium">
                Product
              </th>
            ) : null}
            <th scope="col" className="px-3 py-2 text-left font-medium">
              State
            </th>
            <th scope="col" className="px-3 py-2 text-right font-medium">
              Visits
            </th>
            <th scope="col" className="px-3 py-2 text-left font-medium">
              Last opened
            </th>
            <th scope="col" className="px-3 py-2 text-left font-medium">
              Works until
            </th>
            <th scope="col" className="py-2 pl-3 pr-4 text-right font-medium">
              <span className="sr-only">Actions</span>
            </th>
          </tr>
        </thead>
        <tbody>
          {links.map((l) => (
            <LinkRow key={l.id} link={l} productName={productName} canManage={canManage} permsLoading={permsLoading} showProduct={showProduct} onRevoke={onRevoke} />
          ))}
        </tbody>
      </table>
    </div>
  )
}

function LinkRow({
  link: l,
  productName,
  canManage,
  permsLoading,
  showProduct,
  onRevoke,
}: {
  link: ShareLink
  productName: (id: string) => string
  canManage: boolean
  permsLoading?: boolean
  showProduct: boolean
  onRevoke: (l: ShareLink) => void
}) {
  const who = useContactName(l.contact_id)
  const st = LINK_STATE[l.state] ?? { label: l.state, tone: 'neutral' as const }
  return (
    <tr className="border-b border-line last:border-0">
      <td className="max-w-[260px] py-2.5 pl-4 pr-3">
        <span className="block truncate font-medium text-fg">{l.label || (l.contact_id ? (who ?? 'A customer') : 'Untitled link')}</span>
        <span className="block truncate text-xs text-fg-subtle">
          {linkChannelLabel(l.channel)}
          {l.label && l.contact_id && who ? `, for ${who}` : ''}
        </span>
      </td>
      {showProduct ? (
        <td className="max-w-[200px] px-3 py-2.5">
          <Link to={`/try/products/${encodeURIComponent(l.product_id)}`} className="block truncate text-fg underline-offset-4 hover:underline">
            {productName(l.product_id)}
          </Link>
        </td>
      ) : null}
      <td className="px-3 py-2.5">
        <Badge tone={st.tone}>{st.label}</Badge>
        {l.state === 'revoked' && l.revoked_reason ? <span className="mt-0.5 block max-w-[160px] truncate text-xs text-fg-subtle">{l.revoked_reason}</span> : null}
      </td>
      <td className="px-3 py-2.5 text-right tabular-nums">{l.views_count}</td>
      <td className="px-3 py-2.5 text-fg-muted">{l.last_viewed_at ? <DateTime value={l.last_viewed_at} format="relative" /> : <span className="text-fg-faint">not yet</span>}</td>
      <td className={cn('px-3 py-2.5', l.state === 'active' ? 'text-fg-muted' : 'text-fg-subtle')}>
        <DateTime value={l.expires_at} format="date" />
      </td>
      <td className="py-2.5 pl-3 pr-4">
        <span className="flex items-center justify-end gap-1">
          {l.url ? <CopyButton text={l.url} label={`Copy the link for ${l.label || productName(l.product_id)}`} /> : null}
          {l.state === 'active' ? (
            <Gate allowed={canManage} loading={permsLoading}>
              <Button size="sm" variant="ghost" icon={<Ban />} disabled={!canManage} onClick={() => onRevoke(l)} aria-label={`Stop the link ${l.label || productName(l.product_id)}`}>
                Stop
              </Button>
            </Gate>
          ) : null}
        </span>
      </td>
    </tr>
  )
}
