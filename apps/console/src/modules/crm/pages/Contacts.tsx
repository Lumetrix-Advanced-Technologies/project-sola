import { useEffect, useState } from 'react'
import { Link, useNavigate } from 'react-router'
import { GitMerge, Search, UserPlus, X } from 'lucide-react'
import { crm, crmKeys, type Channel, type Contact, type ContactListParams, type Lifecycle } from '@owletly/sdk/modules/crm'
import { useOwletlyQuery } from '@owletly/sdk/react'
import {
  Avatar,
  Button,
  Checkbox,
  DataTable,
  DateTime,
  EmptyState,
  Input,
  Money,
  PageContainer,
  PageHeader,
  Select,
  StatTile,
  buttonClass,
  formatMoneyCompact,
  type Column,
} from '@owletly/ui'
import { productStyle } from '../../../shell/productStyle'
import { ContactFormDialog } from '../components/ContactForm'
import { CrmNav } from '../components/CrmNav'
import { bpPercent, formatPhone } from '../shared/format'
import { useDebounced, useParamState } from '../shared/hooks'
import { CHANNELS, LIFECYCLE, channelLabel } from '../shared/labels'
import { useCursorList } from '../shared/paging'
import { NO_PERMISSION, PERM, usePermissions } from '../shared/permissions'
import { ProblemNotice } from '../shared/problem'
import { Bn, ChannelName, LifecycleBadge, RiskBadge, TagChip } from '../shared/ui'

const COLUMNS: Column<Contact>[] = [
  {
    id: 'name',
    header: 'Contact',
    cell: (c) => (
      <div className="flex min-w-0 items-center gap-2.5">
        <Avatar name={c.name || c.phone || '?'} size={28} />
        <div className="min-w-0">
          <Link to={`/crm/contacts/${c.id}`} onClick={(e) => e.stopPropagation()} className="block max-w-[220px] truncate font-medium text-fg underline-offset-4 outline-none hover:underline focus-visible:underline">
            <Bn>{c.name || 'Unnamed contact'}</Bn>
          </Link>
          <span className="block whitespace-nowrap text-xs tabular-nums text-fg-subtle">{formatPhone(c.phone) || c.email || 'Chat only'}</span>
        </div>
      </div>
    ),
  },
  {
    id: 'tags',
    header: 'Tags',
    hideOnMobile: true,
    cell: (c) =>
      c.tags.length ? (
        <div className="flex max-w-[220px] flex-wrap gap-1">
          {c.tags.slice(0, 3).map((t) => (
            <TagChip key={t} tag={t} />
          ))}
          {c.tags.length > 3 ? <span className="text-xs text-fg-subtle">+{c.tags.length - 3}</span> : null}
        </div>
      ) : (
        <span className="text-fg-faint">—</span>
      ),
  },
  { id: 'district', header: 'District', hideOnMobile: true, cell: (c) => <Bn className="text-fg-muted">{c.district || '—'}</Bn> },
  { id: 'lifecycle', header: 'Lifecycle', cell: (c) => <LifecycleBadge lifecycle={c.lifecycle} /> },
  { id: 'source', header: 'From', hideOnMobile: true, cell: (c) => <ChannelName channel={c.source_channel || null} compact /> },
  { id: 'orders', header: 'Orders', align: 'right', hideOnMobile: true, cell: (c) => <span className="tabular-nums text-fg">{c.stats.orders_count}</span> },
  {
    id: 'rate',
    header: 'Delivered',
    align: 'right',
    hideOnMobile: true,
    cell: (c) => <span className="tabular-nums text-fg-muted" title={`${c.stats.delivered_count} delivered, ${c.stats.refused_count} refused, ${c.stats.returned_count} returned`}>{bpPercent(c.stats.delivery_rate_bp)}</span>,
  },
  { id: 'ltv', header: 'Lifetime value', align: 'right', cell: (c) => <Money fraction="auto" minor={c.stats.ltv_minor} currency={c.stats.currency} className="text-fg" /> },
  { id: 'risk', header: 'Risk', hideOnMobile: true, cell: (c) => (c.risk ? <RiskBadge score={c.risk.score} decision={c.risk.decision} className="whitespace-nowrap" /> : <span className="text-xs text-fg-faint">—</span>) },
  {
    id: 'last',
    header: 'Last order',
    align: 'right',
    hideOnMobile: true,
    cell: (c) => (c.stats.last_order_at ? <DateTime value={c.stats.last_order_at} format="relative" className="whitespace-nowrap text-fg-muted" /> : <span className="text-fg-faint">Never</span>),
  },
]

export function Component() {
  const navigate = useNavigate()
  const perms = usePermissions()
  const [qParam, setQParam] = useParamState('q')
  const [lifecycle, setLifecycle] = useParamState('lifecycle')
  const [channel, setChannel] = useParamState('channel')
  const [tag, setTag] = useParamState('tag')
  const [archived, setArchived] = useParamState('archived')
  const [q, setQ] = useState(qParam)
  const [creating, setCreating] = useState(false)
  const dq = useDebounced(q.trim(), 300)
  useEffect(() => {
    if (dq !== qParam) setQParam(dq)
    // eslint-disable-next-line react-hooks/exhaustive-deps -- sync the debounced box into the URL only
  }, [dq])

  const summary = useOwletlyQuery(crmKeys.summary(), (c, { signal }) => crm.summary(c, { signal }), { staleTime: 60_000 })
  const tags = useOwletlyQuery(crmKeys.tags(), (c, { signal }) => crm.tags(c, { limit: 100 }, { signal }), { staleTime: 5 * 60_000 })

  const params: ContactListParams = {
    limit: 50,
    ...(qParam ? { q: qParam } : {}),
    ...(lifecycle ? { lifecycle: lifecycle as Lifecycle } : {}),
    ...(channel ? { channel: channel as Channel } : {}),
    ...(tag ? { tags: tag } : {}),
    ...(archived ? { include_archived: true } : {}),
  }
  const list = useCursorList(crmKeys.contacts(params), (c, cursor, signal) => crm.listContacts(c, { ...params, cursor }, { signal }), { staleTime: 15_000 })
  const filtered = Boolean(qParam || lifecycle || channel || tag || archived)
  const s = summary.data
  const canCreate = perms.can(PERM.contactManage)

  const clear = () => {
    setQ('')
    navigate('/crm', { replace: true })
  }

  return (
    <div style={productStyle('keeper')}>
      <PageContainer width="wide">
        <PageHeader
          title="Contacts"
          description="One record per customer, however they reached you: Messenger, Instagram, WhatsApp, checkout or the shop."
          actions={
            <>
              {canCreate ? (
                <Link to="/crm/merge" className={buttonClass({ variant: 'secondary' })}>
                  <GitMerge aria-hidden="true" />
                  Merge duplicates
                </Link>
              ) : null}
              <Button variant="primary" icon={<UserPlus />} onClick={() => setCreating(true)} disabled={!canCreate} title={canCreate ? undefined : NO_PERMISSION}>
                New contact
              </Button>
            </>
          }
        />
        <CrmNav />

        <section aria-label="CRM at a glance" className="mb-6 grid grid-cols-2 gap-3 lg:grid-cols-4">
          <StatTile label="Contacts" loading={summary.isPending} value={s ? s.contacts.toLocaleString('en-IN') : '—'} />
          <StatTile label="Open deals" loading={summary.isPending} value={s ? s.open_deals.toLocaleString('en-IN') : '—'} hint={<Link to="/crm/pipeline" className="underline underline-offset-4">Pipeline</Link>} />
          <StatTile label="Pipeline value" hint={s ? `${formatMoneyCompact(s.weighted_value_minor, { currency: s.currency })} weighted by stage` : undefined} loading={summary.isPending} value={s ? formatMoneyCompact(s.pipeline_value_minor, { currency: s.currency }) : '—'} />
          <StatTile label="Open tasks" loading={summary.isPending} value={s ? s.open_tasks.toLocaleString('en-IN') : '—'} hint={<Link to="/crm/tasks" className="underline underline-offset-4">My tasks</Link>} />
        </section>
        {summary.isError ? <ProblemNotice error={summary.error} title="The CRM summary could not be loaded" onRetry={() => void summary.refetch()} className="-mt-3 mb-6" compact /> : null}

        <div className="flex flex-wrap items-center gap-2">
          <div className="min-w-0 flex-1 basis-64">
            <label htmlFor="contacts-q" className="sr-only">
              Search contacts
            </label>
            <Input
              id="contacts-q"
              type="search"
              value={q}
              onChange={(e) => setQ(e.target.value)}
              placeholder="Phone (even the last 4 digits), name, email or tag"
              leading={<Search className="size-4" aria-hidden="true" />}
              autoComplete="off"
              spellCheck={false}
            />
          </div>
          <Select aria-label="Lifecycle" value={lifecycle} onChange={(e) => setLifecycle(e.target.value)} className="w-36" options={[{ value: '', label: 'Any lifecycle' }, ...Object.entries(LIFECYCLE).map(([v, l]) => ({ value: v, label: l.label }))]} />
          <Select aria-label="Channel" value={channel} onChange={(e) => setChannel(e.target.value)} className="w-40" options={[{ value: '', label: 'Any channel' }, ...CHANNELS.map((c) => ({ value: c, label: channelLabel(c) }))]} />
          <Select
            aria-label="Tag"
            value={tag}
            onChange={(e) => setTag(e.target.value)}
            className="w-40"
            options={[{ value: '', label: 'Any tag' }, ...(tags.data?.data ?? []).map((t) => ({ value: t.tag, label: `${t.tag} (${t.count})` })), ...(tag && !tags.data?.data.some((t) => t.tag === tag) ? [{ value: tag, label: tag }] : [])]}
          />
          <Checkbox checked={Boolean(archived)} onChange={(e) => setArchived(e.target.checked ? '1' : '')} label="Show archived" />
          {filtered ? (
            <Button variant="ghost" icon={<X />} onClick={clear}>
              Clear
            </Button>
          ) : null}
        </div>

        <p className="mb-2 mt-4 text-sm text-fg-muted" aria-live="polite">
          {list.rows ? `${list.rows.length.toLocaleString('en-IN')}${list.hasMore ? '+' : ''} ${list.rows.length === 1 ? 'contact' : 'contacts'}${qParam ? ` matching “${qParam}”` : ''}` : list.isPending ? 'Loading contacts…' : ''}
        </p>
        {list.isError ? (
          <ProblemNotice error={list.error} title="Contacts could not be loaded" onRetry={list.refetch} />
        ) : (
          <DataTable
            columns={COLUMNS}
            rows={list.rows}
            loading={list.isPending}
            getRowId={(c) => c.id}
            onRowClick={(c) => navigate(`/crm/contacts/${c.id}`)}
            hasMore={list.hasMore}
            onLoadMore={list.loadMore}
            loadingMore={list.loadingMore}
            density="compact"
            caption="Contacts"
            empty={
              filtered ? (
                <EmptyState size="sm" title="No contact matches" description="Phones match on any 4 or more digits; names and emails on any part." action={<Button variant="secondary" onClick={clear}>Clear filters</Button>} />
              ) : (
                <EmptyState
                  title="No contacts yet"
                  description="Contacts appear when customers message your page, order through a checkout link, or you add them."
                  action={canCreate ? <Button variant="primary" onClick={() => setCreating(true)}>New contact</Button> : null}
                />
              )
            }
          />
        )}
      </PageContainer>
      <ContactFormDialog open={creating} onClose={() => setCreating(false)} onSaved={(c) => navigate(`/crm/contacts/${c.id}`)} />
    </div>
  )
}
