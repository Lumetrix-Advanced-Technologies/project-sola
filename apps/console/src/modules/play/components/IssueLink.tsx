import { useState } from 'react'
import { Link2, Search } from 'lucide-react'
import { keepPreviousData } from '@tanstack/react-query'
import { crm, type Contact } from '@owletly/sdk/modules/crm'
import { play, type Campaign, type IssuedLink } from '@owletly/sdk/modules/play'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { Button, CodeBlock, DateTime, Dialog, Field, Input, cn } from '@owletly/ui'
import { useDebounced } from '../../../lib/hooks'
import { runtime } from '../../../app/runtime'
import { gameLinkUrl } from '../lib/link'
import { ProblemNotice, fieldError } from '../lib/problem'
import { Bn } from './bits'

function ContactPicker({ value, onPick }: { value: Contact | null; onPick: (c: Contact | null) => void }) {
  const [q, setQ] = useState('')
  const term = useDebounced(q.trim(), 250)
  const res = useOwletlyQuery(['play', 'contact-search', term], (c, { signal }) => crm.listContacts(c, { q: term || undefined, limit: 8 }, { signal }), {
    staleTime: 30_000,
    placeholderData: keepPreviousData,
  })
  if (value) {
    return (
      <div className="flex items-center justify-between gap-3 rounded-md border border-line bg-surface-2/50 px-3 py-2">
        <span className="min-w-0">
          <Bn className="block truncate text-sm font-medium text-fg">{value.name || 'Unnamed customer'}</Bn>
          <span className="block truncate font-mono text-xs text-fg-subtle">{value.phone || value.email || value.id.slice(0, 8)}</span>
        </span>
        <Button size="sm" variant="ghost" onClick={() => onPick(null)}>
          Change
        </Button>
      </div>
    )
  }
  const list = res.data?.data ?? []
  return (
    <div className="flex flex-col gap-1.5">
      <Input value={q} onChange={(e) => setQ(e.target.value)} placeholder="Name or phone" leading={<Search />} aria-label="Search customers" autoComplete="off" />
      <ul className="max-h-56 overflow-y-auto rounded-md border border-line" aria-label="Customers">
        {res.error?.status === 403 ? (
          <li className="px-3 py-2 text-sm text-fg-subtle">Your role cannot look up customers.</li>
        ) : res.isError ? (
          <li className="px-3 py-2 text-sm text-down">Customer search failed. Type again to retry.</li>
        ) : list.length === 0 ? (
          <li className="px-3 py-2 text-sm text-fg-subtle">{res.isPending ? 'Searching…' : term ? `No customer matches “${term}”.` : 'No customers yet.'}</li>
        ) : (
          list.map((c) => (
            <li key={c.id}>
              <button
                type="button"
                onClick={() => onPick(c)}
                className="flex w-full items-center justify-between gap-3 px-3 py-2 text-left outline-none hover:bg-surface-2 focus-visible:bg-surface-2 focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-[var(--play-ink)]"
              >
                <Bn className="truncate text-sm text-fg">{c.name || 'Unnamed customer'}</Bn>
                <span className="shrink-0 font-mono text-xs text-fg-subtle">{c.phone || c.lifecycle}</span>
              </button>
            </li>
          ))
        )}
      </ul>
    </div>
  )
}

/**
 * Send a customer their personal game link. The link is the credential (a bearer secret): share it with that
 * customer only. Re-issuing for the same customer returns their live link instead of a new one.
 */
export function IssueLinkDialog({ campaign, open, onClose, defaultTtl }: { campaign: Campaign; open: boolean; onClose: () => void; defaultTtl: number }) {
  const [contact, setContact] = useState<Contact | null>(null)
  const [ttl, setTtl] = useState(String(defaultTtl))
  const [issued, setIssued] = useState<IssuedLink | null>(null)
  const link = issued ? gameLinkUrl(issued.url, runtime.checkoutUrl) : null
  const issue = useOwletlyMutation((c, v: { contact_id: string; ttl_hours?: number }) => play.issueLink(c, campaign.id, v), { onSuccess: setIssued })

  function close() {
    setContact(null)
    setIssued(null)
    setTtl(String(defaultTtl))
    issue.reset()
    onClose()
  }

  const ttlNum = Number(ttl)
  const ttlBad = !/^\d+$/.test(ttl.trim()) || ttlNum < 1 || ttlNum > 720
  return (
    <Dialog
      open={open}
      onClose={close}
      title="Send a game link"
      description="Each customer gets a personal link. Paste it into their chat; it is their ticket to play, so do not post it publicly."
      footer={
        issued ? (
          <Button variant="primary" onClick={close}>
            Done
          </Button>
        ) : (
          <>
            <Button variant="ghost" onClick={close}>
              Cancel
            </Button>
            <Button
              variant="primary"
              icon={<Link2 />}
              loading={issue.isPending}
              disabled={!contact || ttlBad}
              onClick={() => contact && issue.mutate({ contact_id: contact.id, ttl_hours: ttlNum })}
            >
              Create link
            </Button>
          </>
        )
      }
    >
      {issued ? (
        <div className="flex flex-col gap-3">
          <p className="text-sm text-fg">
            {issued.reused ? 'This customer already had a live link for this campaign. Here it is again.' : 'Link ready. Copy it into the customer’s chat.'}
          </p>
          {link ? (
            <CodeBlock language="Game link" code={link} />
          ) : (
            <p role="alert" className="text-sm text-down">
              The server sent this link without its web address (<code>{issued.url}</code>), so it cannot be shared yet. Ask support to set the shopper pages’ address
              (OWLETLY_PUBLIC_BASE_URL, or this console’s checkoutUrl).
            </p>
          )}
          <p className="text-xs text-fg-subtle">
            Works until <DateTime value={issued.expires_at} />. The customer game page is still being built, so the link shows a “not found” page until it ships; the
            link and its plays are already valid.
          </p>
        </div>
      ) : (
        <div className="flex flex-col gap-4">
          <Field label="Customer" required error={fieldError(issue.error, 'contact_id')}>
            <ContactPicker value={contact} onPick={setContact} />
          </Field>
          <Field label="Link works for" error={ttlBad ? 'Hours from 1 to 720.' : fieldError(issue.error, 'ttl_hours')}>
            <Input value={ttl} onChange={(e) => setTtl(e.target.value)} trailing="hours" inputMode="numeric" className={cn('tabular-nums')} />
          </Field>
          {issue.isError ? <ProblemNotice error={issue.error} handledFields={['contact_id', 'ttl_hours']} compact /> : null}
        </div>
      )}
    </Dialog>
  )
}
