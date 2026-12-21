import { useMemo, useState } from 'react'
import { Link, useSearchParams } from 'react-router'
import { ArrowLeft, Crown, GitMerge, Plus, X } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { crm, crmKeys, type Contact, type MergeResult } from '@owletly/sdk/modules/crm'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { Avatar, Button, Card, CardBody, CardHeader, ConfirmDialog, EmptyState, IconButton, Money, PageContainer, PageHeader, Skeleton, buttonClass, cn, useToast } from '@owletly/ui'
import { productStyle } from '../../../shell/productStyle'
import { CrmNav } from '../components/CrmNav'
import { ContactPicker } from '../shared/ContactPicker'
import { bpPercent, formatPhone } from '../shared/format'
import { NO_PERMISSION, PERM, usePermissions } from '../shared/permissions'
import { ProblemNotice, problemMessage } from '../shared/problem'
import { likelyDuplicates } from '../shared/duplicates'
import { Bn, LifecycleBadge, RiskBadge } from '../shared/ui'

const MAX = 20

const REPOINT_LABEL: Record<string, string> = {
  channel_identities: 'channel links',
  identities: 'channel links',
  deals: 'deals',
  activities: 'activities',
  timeline_events: 'timeline entries',
  timeline: 'timeline entries',
  order_facts: 'orders',
}

export function Component() {
  const perms = usePermissions()
  const qc = useQueryClient()
  const { toast } = useToast()
  const [search] = useSearchParams()
  const preId = search.get('primary')
  const pre = useOwletlyQuery(crmKeys.contact(preId ?? ''), (c, { signal }) => crm.getContact(c, preId!, { signal }), { enabled: Boolean(preId) })
  const [primaryPicked, setPrimary] = useState<Contact | null | undefined>(undefined)
  const primary = primaryPicked === undefined ? (pre.data ?? null) : primaryPicked
  const [dups, setDups] = useState<Contact[]>([])
  const [confirming, setConfirming] = useState(false)
  const [result, setResult] = useState<MergeResult | null>(null)
  const canMerge = perms.can(PERM.contactManage)

  // Likely duplicates: same name (chat-only contacts often share the name with the one who has the phone).
  const nameQ = primary?.name?.trim() ?? ''
  const sugParams = { q: nameQ, limit: 8 }
  const suggestions = useOwletlyQuery(crmKeys.contacts(sugParams), (c, { signal }) => crm.listContacts(c, sugParams, { signal }), { enabled: nameQ.length >= 3 && !result })
  const sug = (suggestions.data?.data ?? []).filter((c) => c.id !== primary?.id && !dups.some((d) => d.id === c.id) && !c.merged_into_id)

  // Before anything is picked: likely duplicate groups among the most recent contacts (no server-side
  // duplicate detection exists yet, so this reads the newest page of the contact list).
  const recentParams = { limit: 200 }
  const recent = useOwletlyQuery(crmKeys.contacts(recentParams), (c, { signal }) => crm.listContacts(c, recentParams, { signal }), {
    enabled: !primary && dups.length === 0 && !result,
    staleTime: 60_000,
  })
  const groups = useMemo(() => likelyDuplicates(recent.data?.data ?? []), [recent.data])

  const merge = useOwletlyMutation((c) => crm.mergeContacts(c, { primary_id: primary!.id, duplicate_ids: dups.map((d) => d.id) }))

  const all = primary ? [primary, ...dups] : dups
  const style = productStyle('keeper')

  if (!perms.loading && !canMerge) {
    return (
      <div style={style}>
        <PageContainer>
          <EmptyState title="You cannot merge contacts" description={NO_PERMISSION} action={<Link to="/crm" className={buttonClass({ variant: 'secondary' })}>Back to contacts</Link>} />
        </PageContainer>
      </div>
    )
  }

  if (result) {
    const moved = Object.entries(result.repointed).filter(([, n]) => n > 0)
    return (
      <div style={style}>
        <PageContainer>
          <PageHeader title="Contacts merged" />
          <CrmNav />
          <Card>
            <CardBody className="flex flex-col gap-4">
              <p className="text-fg">
                {result.merged_ids.length} {result.merged_ids.length === 1 ? 'duplicate was' : 'duplicates were'} folded into <Bn className="font-medium">{result.contact.name || formatPhone(result.contact.phone)}</Bn>.
              </p>
              {moved.length ? (
                <ul className="flex flex-wrap gap-x-6 gap-y-1 text-sm text-fg-muted">
                  {moved.map(([k, n]) => (
                    <li key={k}>
                      <span className="font-medium tabular-nums text-fg">{n}</span> {REPOINT_LABEL[k] ?? k.replace(/_/g, ' ')} moved
                    </li>
                  ))}
                </ul>
              ) : null}
              <div className="flex flex-wrap gap-2">
                <Link to={`/crm/contacts/${result.winner_id}`} className={buttonClass({ variant: 'primary' })}>
                  Open the contact
                </Link>
                <Button
                  variant="secondary"
                  onClick={() => {
                    setResult(null)
                    setDups([])
                    setPrimary(null)
                  }}
                >
                  Merge others
                </Button>
              </div>
            </CardBody>
          </Card>
        </PageContainer>
      </div>
    )
  }

  return (
    <div style={style}>
      <PageContainer width="wide">
        <PageHeader
          crumbs={
            <Link to="/crm" className="inline-flex items-center gap-1.5 rounded-sm text-fg-subtle outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-focus">
              <ArrowLeft className="size-4" aria-hidden="true" />
              Contacts
            </Link>
          }
          title="Merge duplicates"
          description="Fold duplicate contacts into the one you keep. Channel links, deals, activities, timeline and orders move to it; the duplicates become archived pointers. This cannot be undone."
        />
        <CrmNav />
        {!primary && dups.length === 0 ? (
          <Card className="mb-6">
            <CardHeader
              title="Likely duplicates"
              description={
                recent.data?.next_cursor
                  ? 'Same name, at most one phone number, among your 200 newest contacts. Review a group to compare and merge it.'
                  : 'Same name, at most one phone number. Review a group to compare and merge it.'
              }
            />
            <CardBody className="pt-0">
              {recent.isPending ? (
                <div className="flex flex-wrap gap-2">
                  {[1, 2, 3].map((i) => (
                    <Skeleton key={i} className="h-14 w-56" />
                  ))}
                </div>
              ) : recent.isError ? (
                <ProblemNotice error={recent.error} compact onRetry={() => void recent.refetch()} />
              ) : groups.length === 0 ? (
                <p className="text-sm text-fg-subtle">No obvious duplicates. You can still pick any two contacts below.</p>
              ) : (
                <ul className="grid gap-2 sm:grid-cols-2 xl:grid-cols-3">
                  {groups.slice(0, 9).map((g) => {
                    const [keep, ...rest] = g.contacts
                    const withPhone = g.contacts.filter((c) => c.phone).length
                    return (
                      <li key={g.key} className="flex items-center gap-3 rounded-md border border-line px-3 py-2">
                        <Avatar name={keep!.name || '?'} size={28} />
                        <div className="min-w-0 flex-1">
                          <Bn className="block truncate text-sm font-medium text-fg">{keep!.name}</Bn>
                          <span className="text-xs text-fg-subtle">
                            {g.contacts.length} records, {withPhone ? `${withPhone} with a phone` : 'chat only'}
                          </span>
                        </div>
                        <Button
                          size="sm"
                          variant="secondary"
                          onClick={() => {
                            setPrimary(keep!)
                            setDups(rest.slice(0, MAX))
                          }}
                          aria-label={`Review ${g.contacts.length} records named ${keep!.name}`}
                        >
                          Review
                        </Button>
                      </li>
                    )
                  })}
                </ul>
              )}
            </CardBody>
          </Card>
        ) : null}
        <div className="grid grid-cols-1 items-start gap-6 xl:grid-cols-[minmax(0,1fr)_minmax(0,1.3fr)]">
          <div className="flex min-w-0 flex-col gap-5">
            <Card>
              <CardHeader title="Contact to keep" description="Its name, phone and details win where both have one." />
              <CardBody className="pt-0">
                {preId && pre.isPending && primaryPicked === undefined ? (
                  <Skeleton className="h-12" />
                ) : (
                  <ContactPicker
                    value={primary}
                    onChange={(c) => {
                      setPrimary(c)
                      if (c) setDups((d) => d.filter((x) => x.id !== c.id))
                    }}
                    placeholder="Search the contact to keep"
                  />
                )}
              </CardBody>
            </Card>
            <Card>
              <CardHeader title="Duplicates to fold in" description={`Up to ${MAX} at a time.`} />
              <CardBody className="flex flex-col gap-3 pt-0">
                {dups.map((d) => (
                  <div key={d.id} className="flex items-center gap-3 rounded-md border border-line px-3 py-2">
                    <Avatar name={d.name || d.phone || '?'} size={28} />
                    <div className="min-w-0 flex-1">
                      <Bn className="block truncate text-sm font-medium text-fg">{d.name || 'Unnamed contact'}</Bn>
                      <span className="text-xs tabular-nums text-fg-subtle">{formatPhone(d.phone) || 'Chat only'}</span>
                    </div>
                    <IconButton size="sm" aria-label={`Remove ${d.name || d.phone}`} onClick={() => setDups(dups.filter((x) => x.id !== d.id))}>
                      <X />
                    </IconButton>
                  </div>
                ))}
                {dups.length < MAX ? (
                  <ContactPicker
                    value={null}
                    onChange={(c) => c && setDups([...dups, c])}
                    exclude={[...(primary ? [primary.id] : []), ...dups.map((d) => d.id)]}
                    placeholder={dups.length ? 'Add another duplicate' : 'Search a duplicate by phone or name'}
                    disabled={!primary}
                  />
                ) : null}
                {!primary ? <p className="text-xs text-fg-subtle">Pick the contact to keep first.</p> : null}
                {sug.length ? (
                  <div className="flex flex-col gap-1.5 border-t border-line pt-3">
                    <p className="text-xs text-fg-subtle">Same name, possibly the same person:</p>
                    <div className="flex flex-wrap gap-1.5">
                      {sug.map((c) => (
                        <button
                          key={c.id}
                          type="button"
                          onClick={() => setDups([...dups, c])}
                          className="inline-flex h-8 items-center gap-1.5 rounded-md border border-dashed border-line-strong px-2.5 text-xs text-fg-muted outline-none hover:border-solid hover:text-fg focus-visible:ring-2 focus-visible:ring-focus"
                        >
                          <Plus className="size-3" aria-hidden="true" />
                          <Bn>{c.name}</Bn>
                          <span className="tabular-nums text-fg-subtle">{formatPhone(c.phone) || 'chat only'}</span>
                        </button>
                      ))}
                    </div>
                  </div>
                ) : null}
              </CardBody>
            </Card>
          </div>

          <Card className="min-w-0">
            <CardHeader title="Side by side" description="What each record holds today. After the merge, the kept contact has everything." />
            <CardBody className="pt-0">
              {all.length === 0 ? (
                <p className="py-8 text-center text-sm text-fg-subtle">Pick contacts to compare them here.</p>
              ) : (
                <div className="owletly-scroll relative overflow-x-auto">
                  <table className="w-full min-w-[420px] text-sm">
                    <caption className="sr-only">Contacts to merge, compared</caption>
                    <thead>
                      <tr className="border-b border-line text-left text-xs text-fg-subtle">
                        <th scope="col" className="w-28 py-2 pr-3 font-medium">
                          <span className="sr-only">Field</span>
                        </th>
                        {all.map((c, i) => (
                          <th key={c.id} scope="col" className={cn('py-2 pr-3 align-bottom font-medium', i === 0 && 'text-fg')}>
                            <span className="flex items-center gap-1">
                              {i === 0 ? <Crown className="size-3.5" aria-hidden="true" /> : null}
                              {i === 0 ? 'Keep' : `Duplicate ${i}`}
                            </span>
                          </th>
                        ))}
                      </tr>
                    </thead>
                    <tbody className="divide-y divide-line">
                      {(
                        [
                          ['Name', (c: Contact) => <Bn>{c.name || '—'}</Bn>],
                          ['Phone', (c: Contact) => <span className="tabular-nums">{formatPhone(c.phone) || '—'}</span>],
                          ['Email', (c: Contact) => c.email || '—'],
                          ['District', (c: Contact) => <Bn>{c.district || '—'}</Bn>],
                          ['Lifecycle', (c: Contact) => <LifecycleBadge lifecycle={c.lifecycle} />],
                          ['Orders', (c: Contact) => <span className="tabular-nums">{c.stats.orders_count} ({bpPercent(c.stats.delivery_rate_bp)} delivered)</span>],
                          ['Value', (c: Contact) => <Money fraction="auto" minor={c.stats.ltv_minor} currency={c.stats.currency} />],
                          ['Risk', (c: Contact) => (c.risk ? <RiskBadge score={c.risk.score} decision={c.risk.decision} /> : '—')],
                          ['Tags', (c: Contact) => c.tags.join(', ') || '—'],
                          ['Offers', (c: Contact) => (c.marketing_opt_in ? 'Opted in' : 'No')],
                        ] as const
                      ).map(([label, render]) => (
                        <tr key={label}>
                          <th scope="row" className="py-2 pr-3 text-left text-xs font-normal text-fg-subtle">
                            {label}
                          </th>
                          {all.map((c, i) => (
                            <td key={c.id} className={cn('py-2 pr-3 align-top', i === 0 ? 'text-fg' : 'text-fg-muted')}>
                              {render(c)}
                            </td>
                          ))}
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
              {merge.error ? <ProblemNotice error={merge.error} compact className="mt-4" /> : null}
              <div className="mt-5 flex flex-wrap items-center justify-between gap-3 border-t border-line pt-4">
                <p className="text-xs text-fg-subtle">Merging is recorded in the audit log and announced to owlKEEPER, sales and shield so their records follow.</p>
                <Button variant="danger" icon={<GitMerge />} disabled={!primary || dups.length === 0} onClick={() => setConfirming(true)}>
                  Merge {dups.length ? `${dups.length} into 1` : ''}
                </Button>
              </div>
            </CardBody>
          </Card>
        </div>
      </PageContainer>
      <ConfirmDialog
        open={confirming}
        onClose={() => setConfirming(false)}
        title={`Merge ${dups.length} ${dups.length === 1 ? 'contact' : 'contacts'} into ${primary?.name || formatPhone(primary?.phone) || 'the kept contact'}?`}
        description="Everything moves to the kept contact and the duplicates are archived as pointers to it. This cannot be undone."
        confirmLabel="Merge contacts"
        tone="danger"
        requireText="merge"
        onConfirm={async () => {
          let r: MergeResult
          try {
            r = await merge.mutateAsync()
          } catch (e) {
            throw new Error(problemMessage(e), { cause: e })
          }
          qc.setQueryData(crmKeys.contact(r.winner_id), r.contact)
          for (const id of r.merged_ids) void qc.invalidateQueries({ queryKey: crmKeys.contact(id) })
          void qc.invalidateQueries({ queryKey: ['crm', 'contacts'] })
          void qc.invalidateQueries({ queryKey: crmKeys.summary() })
          toast({ title: 'Contacts merged', tone: 'ok' })
          setResult(r)
        }}
      />
    </div>
  )
}
