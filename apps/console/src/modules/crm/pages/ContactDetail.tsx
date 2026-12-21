import { useState } from 'react'
import { Link, useNavigate, useParams } from 'react-router'
import { Archive, ArchiveRestore, ArrowLeft, CalendarClock, ChevronDown, GitMerge, Mail, MapPin, MoreHorizontal, Pencil, Phone, Plus, ShoppingBag, Unlink } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { crm, crmKeys, type ChannelIdentity, type Contact, type ContactStats } from '@owletly/sdk/modules/crm'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import {
  Avatar,
  Badge,
  Button,
  Card,
  CardBody,
  ConfirmDialog,
  CopyButton,
  DataTable,
  DateTime,
  EmptyState,
  Menu,
  Money,
  OrderStatusPill,
  PageContainer,
  PageHeader,
  Skeleton,
  Switch,
  TabList,
  TabPanel,
  Tabs,
  buttonClass,
  cn,
  useToast,
  type Column,
  type MenuEntry,
} from '@owletly/ui'
import { productStyle } from '../../../shell/productStyle'
import type { ContactOrder } from '@owletly/sdk/modules/crm'
import { sales, salesKeys } from '@owletly/sdk/modules/sales'
import { ActivityDialog } from '../components/ActivityDialog'
import { ContactFormDialog } from '../components/ContactForm'
import { CrmNav } from '../components/CrmNav'
import { DealDialog, DealDrawer, DealStatusBadge } from '../components/DealParts'
import { ContactTimeline } from '../components/Timeline'
import { addressLine } from '../shared/AddressFields'
import { bpPercent, formatPhone, normTag, shortStamp } from '../shared/format'
import { channelLabel } from '../shared/labels'
import { NO_PERMISSION, PERM, usePermissions, useUserName } from '../shared/permissions'
import { ProblemNotice, problemMessage } from '../shared/problem'
import { Bn, ChannelGlyph, ChannelName, HeaderActions, LifecycleBadge, RiskBadge, SectionTitle, TagChip } from '../shared/ui'

const LOCALE: Record<string, string> = { bn: 'Bengali', en: 'English', banglish: 'Banglish' }

export function Component() {
  const { contactId } = useParams()
  const q = useOwletlyQuery(crmKeys.contact(contactId ?? ''), (c, { signal }) => crm.getContact(c, contactId!, { signal }), { enabled: Boolean(contactId) })
  const style = productStyle('keeper')
  return (
    <div style={style}>
      <PageContainer width="wide">
        {q.isError ? (
          <>
            <Back />
            {q.error.status === 404 ? (
              <EmptyState title="Contact not found" description="It may have been erased, or the link is mistyped." action={<Link to="/crm" className={buttonClass({ variant: 'secondary' })}>All contacts</Link>} />
            ) : (
              <ProblemNotice error={q.error} title="This contact could not be loaded" onRetry={() => void q.refetch()} className="mt-6" />
            )}
          </>
        ) : !q.data ? (
          <>
            <Back />
            <div className="mt-4 flex items-center gap-4">
              <Skeleton className="size-14 rounded-full" />
              <div className="flex-1">
                <Skeleton className="h-7 w-64" />
                <Skeleton className="mt-2 h-4 w-40" />
              </div>
            </div>
            <Skeleton className="mt-8 h-28" />
            <div className="mt-6 grid grid-cols-1 gap-6 xl:grid-cols-[minmax(0,1fr)_340px]">
              <Skeleton className="h-96" />
              <Skeleton className="h-96" />
            </div>
          </>
        ) : (
          <ContactView contact={q.data} />
        )}
      </PageContainer>
    </div>
  )
}

function Back() {
  return (
    <Link to="/crm" className="inline-flex items-center gap-1.5 rounded-sm text-sm text-fg-subtle outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-focus">
      <ArrowLeft className="size-4" aria-hidden="true" />
      Contacts
    </Link>
  )
}

function useContactWritten() {
  const qc = useQueryClient()
  return (c: Contact) => {
    qc.setQueryData(crmKeys.contact(c.id), c)
    void qc.invalidateQueries({ queryKey: ['crm', 'contacts'] })
    void qc.invalidateQueries({ queryKey: crmKeys.timeline(c.id) })
  }
}

function ContactView({ contact: c }: { contact: Contact }) {
  const perms = usePermissions()
  const navigate = useNavigate()
  const { toast } = useToast()
  const written = useContactWritten()
  const userName = useUserName()
  const [tab, setTab] = useState('timeline')
  const [dialog, setDialog] = useState<'edit' | 'activity' | 'deal' | 'archive' | null>(null)
  const [openDeal, setOpenDeal] = useState<string | null>(null)
  const canContact = perms.can(PERM.contactManage)
  const canDeal = perms.can(PERM.dealManage)
  const canAct = perms.can(PERM.activityManage)
  const canOrder = perms.can(PERM.orderManage)
  const inactive = Boolean(c.archived_at || c.merged_into_id || c.anonymized_at)

  const dealParams = { contact_id: c.id, limit: 50 }
  const deals = useOwletlyQuery(crmKeys.deals(dealParams), (cl, { signal }) => crm.listDeals(cl, dealParams, { signal }))
  const orders = useOwletlyQuery(crmKeys.contactOrders(c.id), (cl, { signal }) => crm.contactOrders(cl, c.id, { signal }))
  // crm's projection only follows placed/dispatched/delivered-type events, so an order waiting on an advance
  // still reads "Verifying" there (reported). Overlay the live status from sales when this role can read it.
  const liveParams = { contact_id: c.id, limit: 100 }
  const live = useOwletlyQuery(salesKeys.orders(liveParams), (cl, { signal }) => sales.listOrders(cl, liveParams, { signal }), {
    enabled: perms.can(PERM.salesRead),
    retry: false,
    staleTime: 30_000,
  })
  const liveStatus = new Map((live.data?.data ?? []).map((o) => [o.id, o.status] as const))
  const orderRows = orders.data?.data.map((o) => {
    const st = o.source === 'sales' ? liveStatus.get(o.order_id) : undefined
    return st && st !== o.status ? { ...o, status: st } : o
  })
  const taskParams = { contact_id: c.id, type: 'task' as const, open: true, limit: 50 }
  const tasks = useOwletlyQuery(crmKeys.activities(taskParams), (cl, { signal }) => crm.listActivities(cl, taskParams, { signal }))

  const restore = useOwletlyMutation((cl) => crm.restoreContact(cl, c.id), {
    onSuccess: (n) => {
      written(n)
      toast({ title: 'Contact restored', tone: 'ok' })
    },
    onError: (e) => toast({ title: 'Could not restore', description: problemMessage(e), tone: 'down' }),
  })
  const archive = useOwletlyMutation((cl) => crm.archiveContact(cl, c.id))

  const more: MenuEntry[] = [
    { id: 'merge', label: 'Merge a duplicate into this contact', icon: <GitMerge />, disabled: !canContact || inactive, onSelect: () => navigate(`/crm/merge?primary=${c.id}`) },
    { type: 'separator', id: 's1' },
    c.archived_at
      ? { id: 'restore', label: 'Restore contact', icon: <ArchiveRestore />, disabled: !canContact || Boolean(c.merged_into_id) || Boolean(c.anonymized_at), onSelect: () => restore.mutate() }
      : { id: 'archive', label: 'Archive contact', icon: <Archive />, danger: true, disabled: !canContact, onSelect: () => setDialog('archive') },
  ]

  const name = c.name || formatPhone(c.phone) || 'Unnamed contact'
  return (
    <>
      <PageHeader
        crumbs={<Back />}
        title={
          <span className="flex items-center gap-3">
            <Avatar name={name} size={44} />
            <Bn className="min-w-0">{name}</Bn>
          </span>
        }
        meta={
          <>
            <LifecycleBadge lifecycle={c.lifecycle} />
            {c.kind === 'company' ? <Badge>Company</Badge> : null}
            {c.risk ? <RiskBadge score={c.risk.score} decision={c.risk.decision} /> : null}
            {c.marketing_opt_in ? <Badge tone="ok">Gets offers</Badge> : null}
            {c.archived_at ? <Badge tone="degraded">Archived</Badge> : null}
            {c.source_channel ? <ChannelName channel={c.source_channel} className="text-sm" /> : null}
            <span className="text-sm text-fg-subtle">
              First seen <DateTime value={c.first_seen_at} format="date" />
            </span>
          </>
        }
        actions={
          <HeaderActions>
            {canOrder && !inactive ? (
              <Link to={`/sales/orders/new?contact=${c.id}`} className={buttonClass({ variant: 'secondary' })}>
                <ShoppingBag aria-hidden="true" />
                New order
              </Link>
            ) : null}
            <Button variant="secondary" icon={<CalendarClock />} onClick={() => setDialog('activity')} disabled={!canAct || inactive} title={canAct ? undefined : NO_PERMISSION}>
              Log activity
            </Button>
            <Button variant="primary" icon={<Pencil />} onClick={() => setDialog('edit')} disabled={!canContact || inactive} title={canContact ? undefined : NO_PERMISSION}>
              Edit
            </Button>
            <Menu
              align="end"
              width={280}
              items={more}
              trigger={(p) => (
                <Button {...p} variant="ghost" icon={<MoreHorizontal />} iconEnd={<ChevronDown />} aria-label="More actions">
                  <span className="sr-only">More</span>
                </Button>
              )}
            />
          </HeaderActions>
        }
      />
      <CrmNav />

      {c.merged_into_id ? (
        <div className="mb-6 flex flex-wrap items-center justify-between gap-3 rounded-lg border border-line bg-surface-2 px-4 py-3 text-sm">
          <span className="text-fg">This contact was merged into another one. Its orders, chats and deals moved there.</span>
          <Link to={`/crm/contacts/${c.merged_into_id}`} className={buttonClass({ variant: 'secondary', size: 'sm' })}>
            Open the merged contact
          </Link>
        </div>
      ) : c.anonymized_at ? (
        <p className="mb-6 rounded-lg border border-line bg-surface-2 px-4 py-3 text-sm text-fg">Personal data was erased on request. Order totals remain for reporting.</p>
      ) : null}

      <DeliveryRecord stats={c.stats} />

      <div className="mt-6 grid grid-cols-1 items-start gap-6 xl:grid-cols-[minmax(0,1fr)_340px]">
        <Card className="min-w-0">
          <CardBody>
            <Tabs value={tab} onValueChange={setTab}>
              <TabList
                aria-label="Contact history"
                className="mb-5"
                items={[
                  { value: 'timeline', label: 'Timeline' },
                  { value: 'orders', label: 'Orders', count: orders.data?.data.length },
                  { value: 'deals', label: 'Deals', count: deals.data?.data.length },
                  { value: 'tasks', label: 'Open tasks', count: tasks.data?.data.length },
                ]}
              />
              <TabPanel value="timeline">
                <ContactTimeline contactId={c.id} />
              </TabPanel>
              <TabPanel value="orders">
                <OrdersTab rows={orderRows} loading={orders.isPending} error={orders.error} onRetry={() => void orders.refetch()} />
              </TabPanel>
              <TabPanel value="deals">
                <div className="mb-3 flex justify-end">
                  <Button size="sm" variant="secondary" icon={<Plus />} onClick={() => setDialog('deal')} disabled={!canDeal || inactive} title={canDeal ? undefined : NO_PERMISSION}>
                    New deal
                  </Button>
                </div>
                {deals.isError ? (
                  <ProblemNotice error={deals.error} onRetry={() => void deals.refetch()} />
                ) : deals.isPending ? (
                  <Skeleton className="h-24" />
                ) : deals.data.data.length === 0 ? (
                  <p className="py-6 text-center text-sm text-fg-subtle">No deals with this contact. Deals track wholesale and bulk orders that take a few conversations.</p>
                ) : (
                  <ul className="flex flex-col divide-y divide-line">
                    {deals.data.data.map((d) => (
                      <li key={d.id}>
                        <button type="button" onClick={() => setOpenDeal(d.id)} className="flex w-full items-center justify-between gap-3 rounded-sm py-2.5 text-left outline-none hover:bg-surface-2/60 focus-visible:ring-2 focus-visible:ring-focus">
                          <span className="min-w-0">
                            <Bn className="block truncate text-sm font-medium text-fg">{d.title}</Bn>
                            <span className="text-xs text-fg-subtle">
                              {d.stage_name}, {userName(d.owner_user_id)}
                            </span>
                          </span>
                          <span className="flex shrink-0 items-center gap-3">
                            <DealStatusBadge deal={d} />
                            <Money fraction="auto" minor={d.value_minor} currency={d.currency} className="text-sm text-fg" />
                          </span>
                        </button>
                      </li>
                    ))}
                  </ul>
                )}
              </TabPanel>
              <TabPanel value="tasks">
                <div className="mb-3 flex justify-end">
                  <Button size="sm" variant="secondary" icon={<Plus />} onClick={() => setDialog('activity')} disabled={!canAct || inactive}>
                    Add task
                  </Button>
                </div>
                {tasks.isError ? (
                  <ProblemNotice error={tasks.error} onRetry={() => void tasks.refetch()} />
                ) : tasks.isPending ? (
                  <Skeleton className="h-24" />
                ) : tasks.data.data.length === 0 ? (
                  <p className="py-6 text-center text-sm text-fg-subtle">No open tasks for this contact.</p>
                ) : (
                  <ul className="flex flex-col divide-y divide-line">
                    {tasks.data.data.map((t) => (
                      <li key={t.id} className="flex items-center justify-between gap-3 py-2.5">
                        <span className="min-w-0">
                          <Bn className="block truncate text-sm text-fg">{t.subject}</Bn>
                          <span className="text-xs text-fg-subtle">
                            {t.overdue ? <span className="font-medium text-down">Overdue, </span> : null}
                            {t.due_at ? <>due <DateTime value={t.due_at} format="relative" /></> : 'No due date'}, {userName(t.user_id)}
                          </span>
                        </span>
                        <Link to="/crm/tasks" className="shrink-0 text-xs text-fg-muted underline underline-offset-4">
                          In my tasks
                        </Link>
                      </li>
                    ))}
                  </ul>
                )}
              </TabPanel>
            </Tabs>
          </CardBody>
        </Card>

        <aside className="grid min-w-0 grid-cols-1 content-start gap-4 md:grid-cols-2 xl:grid-cols-1" aria-label="Contact details">
          <ProfileCard contact={c} canEdit={canContact && !inactive} />
          <TagsCard contact={c} canEdit={canContact && !inactive} />
          <AddressesCard contact={c} onEdit={canContact && !inactive ? () => setDialog('edit') : undefined} />
          <IdentitiesCard contact={c} canEdit={canContact && !inactive} />
          {c.notes ? (
            <Card>
              <CardBody className="flex flex-col gap-2">
                <SectionTitle>Notes</SectionTitle>
                <Bn as="p" className="whitespace-pre-line text-sm text-fg-muted">
                  {c.notes}
                </Bn>
              </CardBody>
            </Card>
          ) : null}
        </aside>
      </div>

      <ContactFormDialog open={dialog === 'edit'} onClose={() => setDialog(null)} contact={c} />
      <ActivityDialog open={dialog === 'activity'} onClose={() => setDialog(null)} contact={c} />
      <DealDialog open={dialog === 'deal'} onClose={() => setDialog(null)} contact={c} onSaved={(d) => setOpenDeal(d.id)} />
      <DealDrawer dealId={openDeal} onClose={() => setOpenDeal(null)} />
      <ConfirmDialog
        open={dialog === 'archive'}
        onClose={() => setDialog(null)}
        title={`Archive ${name}?`}
        description="The contact leaves lists and segments and gets no campaign messages. Orders and history stay; you can restore it any time."
        confirmLabel="Archive contact"
        tone="danger"
        onConfirm={async () => {
          try {
            await archive.mutateAsync()
          } catch (e) {
            throw new Error(problemMessage(e), { cause: e })
          }
          written({ ...c, archived_at: new Date().toISOString() })
          toast({ title: `${name} archived`, tone: 'neutral' })
        }}
      />
    </>
  )
}

/**
 * The memorable strip: how this customer's parcels ended. One stacked bar (delivered, refused, returned,
 * cancelled; status colours each with its word) beside the money and the rate. Cash-on-delivery merchants
 * decide on this line whether to ship the next order without an advance.
 */
function DeliveryRecord({ stats: s }: { stats: ContactStats }) {
  const parts = [
    { key: 'delivered', label: 'Delivered', n: s.delivered_count, cls: 'bg-ok' },
    { key: 'refused', label: 'Refused', n: s.refused_count, cls: 'bg-down' },
    { key: 'returned', label: 'Returned', n: s.returned_count, cls: 'bg-degraded' },
    { key: 'cancelled', label: 'Cancelled', n: s.cancelled_count, cls: 'bg-fg-faint' },
  ]
  const finished = parts.reduce((n, p) => n + p.n, 0)
  const inFlight = Math.max(0, s.orders_count - finished)
  return (
    <Card>
      <CardBody className="grid gap-6 md:grid-cols-[minmax(0,1.4fr)_minmax(0,1fr)] md:items-center">
        <div className="min-w-0">
          <div className="mb-3 flex flex-wrap items-baseline gap-x-3 gap-y-1">
            <h2 className="font-display text-md font-medium text-fg">Delivery record</h2>
            <span className="text-sm text-fg-muted">
              {s.orders_count === 0 ? 'No orders yet' : `${s.orders_count} ${s.orders_count === 1 ? 'order' : 'orders'}${inFlight ? `, ${inFlight} on the way` : ''}`}
            </span>
          </div>
          {finished > 0 ? (
            <>
              <div className="flex h-3 w-full gap-[2px] overflow-hidden rounded-[4px]" role="img" aria-label={parts.map((p) => `${p.n} ${p.label.toLowerCase()}`).join(', ')}>
                {parts
                  .filter((p) => p.n > 0)
                  .map((p) => (
                    <span key={p.key} className={cn('h-full', p.cls)} style={{ flexGrow: p.n }} title={`${p.label}: ${p.n}`} />
                  ))}
              </div>
              <ul className="mt-2.5 flex flex-wrap gap-x-4 gap-y-1 text-sm">
                {parts.map((p) => (
                  <li key={p.key} className={cn('flex items-center gap-1.5', p.n === 0 ? 'text-fg-faint' : 'text-fg-muted')}>
                    <span aria-hidden="true" className={cn('size-2 rounded-full', p.n === 0 ? 'bg-line-strong' : p.cls)} />
                    <span className="tabular-nums font-medium text-fg">{p.n}</span> {p.label.toLowerCase()}
                  </li>
                ))}
              </ul>
            </>
          ) : (
            <p className="text-sm text-fg-subtle">Outcomes appear here once parcels are delivered, refused or returned.</p>
          )}
        </div>
        <dl className="grid grid-cols-3 gap-4 md:border-l md:border-line md:pl-6">
          <div>
            <dt className="text-xs text-fg-subtle">Lifetime value</dt>
            <dd className="mt-1 font-display text-xl font-semibold tabular-nums text-fg">
              <Money fraction="auto" minor={s.ltv_minor} currency={s.currency} compact />
            </dd>
          </div>
          <div>
            <dt className="text-xs text-fg-subtle">Delivery rate</dt>
            <dd className="mt-1 font-display text-xl font-semibold tabular-nums text-fg">{bpPercent(s.delivery_rate_bp)}</dd>
          </div>
          <div>
            <dt className="text-xs text-fg-subtle">Last order</dt>
            <dd className="mt-1.5 text-sm text-fg">{s.last_order_at ? <DateTime value={s.last_order_at} format="relative" /> : 'Never'}</dd>
          </div>
        </dl>
      </CardBody>
    </Card>
  )
}

const ORDER_COLUMNS: Column<ContactOrder>[] = [
  {
    id: 'number',
    header: 'Order',
    cell: (o) =>
      o.source === 'sales' ? (
        <Link to={`/sales/orders/${o.order_id}`} className="font-medium text-fg underline-offset-4 hover:underline" onClick={(e) => e.stopPropagation()}>
          {o.number}
        </Link>
      ) : (
        <span className="text-fg-muted" title="Imported from before owletly">
          {o.number}
        </span>
      ),
  },
  { id: 'status', header: 'Status', cell: (o) => <OrderStatusPill status={o.status} className="whitespace-nowrap" /> },
  { id: 'placed', header: 'Placed', hideOnMobile: true, cell: (o) => <span className="whitespace-nowrap text-fg-muted">{o.placed_at ? shortStamp(o.placed_at) : '—'}</span> },
  { id: 'source', header: 'Source', hideOnMobile: true, cell: (o) => <span className="text-fg-subtle">{o.source === 'import' ? 'Imported' : 'owletly'}</span> },
  { id: 'total', header: 'Total', align: 'right', cell: (o) => <Money fraction="auto" minor={o.total_minor} currency={o.currency} /> },
]

function OrdersTab({ rows, loading, error, onRetry }: { rows: ContactOrder[] | undefined; loading: boolean; error: unknown; onRetry: () => void }) {
  const navigate = useNavigate()
  if (error) return <ProblemNotice error={error} onRetry={onRetry} />
  return (
    <DataTable
      columns={ORDER_COLUMNS}
      rows={rows}
      loading={loading}
      getRowId={(o) => o.order_id}
      onRowClick={(o) => (o.source === 'sales' ? navigate(`/sales/orders/${o.order_id}`) : undefined)}
      density="compact"
      caption="Orders of this contact"
      empty={<p className="py-6 text-center text-sm text-fg-subtle">No orders yet.</p>}
    />
  )
}

function ProfileCard({ contact: c, canEdit }: { contact: Contact; canEdit: boolean }) {
  const { toast } = useToast()
  const written = useContactWritten()
  const userName = useUserName()
  const optIn = useOwletlyMutation((cl, v: boolean) => crm.updateContact(cl, c.id, { marketing_opt_in: v, version: c.version }), {
    onSuccess: (n) => {
      written(n)
      toast({ title: n.marketing_opt_in ? 'Opted in to offers' : 'Opted out of offers', tone: 'ok' })
    },
    onError: (e) => toast({ title: 'Consent not saved', description: problemMessage(e), tone: 'down' }),
  })
  return (
    <Card>
      <CardBody className="flex flex-col gap-3">
        <SectionTitle>Profile</SectionTitle>
        <dl className="flex flex-col gap-2 text-sm">
          <div className="flex items-center justify-between gap-2">
            <dt className="text-fg-subtle">Phone</dt>
            <dd className="flex items-center gap-1">
              {c.phone ? (
                <>
                  <a href={`tel:${c.phone}`} className="inline-flex items-center gap-1 tabular-nums text-fg underline-offset-4 hover:underline">
                    <Phone className="size-3.5 text-fg-subtle" aria-hidden="true" />
                    {formatPhone(c.phone)}
                  </a>
                  <CopyButton size="xs" text={c.phone} label="Copy phone" />
                </>
              ) : (
                <span className="text-fg-faint">Chat only</span>
              )}
            </dd>
          </div>
          <div className="flex items-center justify-between gap-2">
            <dt className="text-fg-subtle">Email</dt>
            <dd className="min-w-0 truncate text-fg">
              {c.email ? (
                <a href={`mailto:${c.email}`} className="inline-flex items-center gap-1 underline-offset-4 hover:underline">
                  <Mail className="size-3.5 text-fg-subtle" aria-hidden="true" />
                  {c.email}
                </a>
              ) : (
                <span className="text-fg-faint">—</span>
              )}
            </dd>
          </div>
          <div className="flex justify-between gap-2">
            <dt className="text-fg-subtle">Language</dt>
            <dd className="text-fg">{c.locale ? LOCALE[c.locale] ?? c.locale : 'Not set'}</dd>
          </div>
          <div className="flex justify-between gap-2">
            <dt className="text-fg-subtle">Owner</dt>
            <dd className="text-fg">{userName(c.owner_user_id)}</dd>
          </div>
          {c.risk ? (
            <div className="flex justify-between gap-2">
              <dt className="text-fg-subtle">Last risk check</dt>
              <dd className="text-fg">
                <DateTime value={c.risk.assessed_at} format="relative" />
              </dd>
            </div>
          ) : null}
        </dl>
        <div className="flex items-start justify-between gap-3 border-t border-line pt-3">
          <div>
            <p id="optin-label" className="text-sm font-medium text-fg">
              Offers and campaigns
            </p>
            <p className="text-xs text-fg-subtle">
              {c.marketing_opt_in && c.opted_in_at ? (
                <>
                  Agreed <DateTime value={c.opted_in_at} format="date" />
                </>
              ) : (
                'Has not agreed to receive offers.'
              )}
            </p>
          </div>
          <Switch checked={c.marketing_opt_in} onCheckedChange={(v) => optIn.mutate(v)} disabled={!canEdit || optIn.isPending} aria-describedby="optin-label" aria-label="Agreed to receive offers" />
        </div>
      </CardBody>
    </Card>
  )
}

function TagsCard({ contact: c, canEdit }: { contact: Contact; canEdit: boolean }) {
  const written = useContactWritten()
  const qc = useQueryClient()
  const [text, setText] = useState('')
  const tag = useOwletlyMutation((cl, change: { add?: string[]; remove?: string[] }) => crm.tagContact(cl, c.id, change), {
    onSuccess: (n) => {
      written(n)
      void qc.invalidateQueries({ queryKey: crmKeys.tags() })
    },
  })
  const add = () => {
    const t = normTag(text)
    if (t && !c.tags.includes(t)) tag.mutate({ add: [t] })
    setText('')
  }
  return (
    <Card>
      <CardBody className="flex flex-col gap-3">
        <SectionTitle>Tags</SectionTitle>
        {c.tags.length ? (
          <div className="flex flex-wrap gap-1.5">
            {c.tags.map((t) => (
              <TagChip key={t} tag={t} onRemove={canEdit && !t.startsWith('risk:') ? () => tag.mutate({ remove: [t] }) : undefined} />
            ))}
          </div>
        ) : (
          <p className="text-sm text-fg-subtle">No tags.</p>
        )}
        {canEdit ? (
          <form
            className="flex gap-2"
            onSubmit={(e) => {
              e.preventDefault()
              add()
            }}
          >
            <label htmlFor="add-tag" className="sr-only">
              Add a tag
            </label>
            <input
              id="add-tag"
              value={text}
              onChange={(e) => setText(e.target.value)}
              placeholder="Add a tag"
              className="h-8 min-w-0 flex-1 rounded-md border border-line-strong bg-surface px-2.5 text-sm text-fg outline-none placeholder:text-fg-faint focus-visible:border-focus focus-visible:ring-2 focus-visible:ring-focus/20"
            />
            <Button type="submit" size="sm" variant="secondary" disabled={!normTag(text)} loading={tag.isPending}>
              Add
            </Button>
          </form>
        ) : null}
        {tag.error ? <ProblemNotice error={tag.error} compact /> : null}
        {c.tags.includes('risk:high') ? <p className="text-xs text-fg-subtle">“Risk high” is set by Order risk from recent checks and clears when a later check scores lower.</p> : null}
      </CardBody>
    </Card>
  )
}

function AddressesCard({ contact: c, onEdit }: { contact: Contact; onEdit?: () => void }) {
  return (
    <Card>
      <CardBody className="flex flex-col gap-3">
        <SectionTitle
          aside={
            onEdit ? (
              <Button size="sm" variant="ghost" onClick={onEdit}>
                Edit
              </Button>
            ) : null
          }
        >
          Addresses
        </SectionTitle>
        {c.addresses.length === 0 ? (
          <p className="text-sm text-fg-subtle">No address yet. It is saved from the first order.</p>
        ) : (
          <ul className="flex flex-col gap-3">
            {c.addresses.map((a, i) => (
              <li key={i} className="flex gap-2 text-sm">
                <MapPin className="mt-0.5 size-4 shrink-0 text-fg-subtle" aria-hidden="true" />
                <div className="min-w-0">
                  <p className="flex items-center gap-2 text-xs text-fg-subtle">
                    {a.label || `Address ${i + 1}`}
                    {a.is_default ? <Badge>Default</Badge> : null}
                  </p>
                  <Bn as="p" className="text-fg">
                    {addressLine(a)}
                  </Bn>
                </div>
              </li>
            ))}
          </ul>
        )}
      </CardBody>
    </Card>
  )
}

function IdentitiesCard({ contact: c, canEdit }: { contact: Contact; canEdit: boolean }) {
  const { toast } = useToast()
  const qc = useQueryClient()
  const [unlinking, setUnlinking] = useState<ChannelIdentity | null>(null)
  const unlink = useOwletlyMutation((cl, id: string) => crm.unlinkIdentity(cl, c.id, id))
  const ids = c.identities ?? []
  return (
    <Card>
      <CardBody className="flex flex-col gap-3">
        <SectionTitle>Channels</SectionTitle>
        {ids.length === 0 ? (
          <p className="text-sm text-fg-subtle">Not linked to Messenger, Instagram or WhatsApp yet. Links appear when they message your page.</p>
        ) : (
          <ul className="flex flex-col divide-y divide-line">
            {ids.map((i) => (
              <li key={i.id} className="flex items-center gap-2.5 py-2 first:pt-0 last:pb-0">
                <span className="flex size-8 shrink-0 items-center justify-center rounded-md bg-surface-2 text-fg-muted">
                  <ChannelGlyph channel={i.channel} />
                </span>
                <div className="min-w-0 flex-1">
                  <p className="text-sm text-fg">
                    {channelLabel(i.channel)}
                    {i.profile.name ? <Bn className="text-fg-muted">{` as ${i.profile.name}`}</Bn> : null}
                  </p>
                  <p className="truncate text-xs text-fg-subtle">
                    <span className="font-mono">{i.external_id}</span>
                    {i.last_seen_at ? `, seen ${shortStamp(i.last_seen_at)}` : ''}
                  </p>
                </div>
                {canEdit ? (
                  <Button size="sm" variant="ghost" aria-label={`Unlink ${channelLabel(i.channel)} ${i.external_id}`} onClick={() => setUnlinking(i)}>
                    <Unlink className="size-4" aria-hidden="true" />
                  </Button>
                ) : null}
              </li>
            ))}
          </ul>
        )}
      </CardBody>
      <ConfirmDialog
        open={Boolean(unlinking)}
        onClose={() => setUnlinking(null)}
        title="Unlink this channel?"
        description={unlinking ? `New messages from this ${channelLabel(unlinking.channel)} account will start a separate contact. Past conversations stay where they are.` : undefined}
        confirmLabel="Unlink"
        tone="danger"
        onConfirm={async () => {
          if (!unlinking) return
          try {
            await unlink.mutateAsync(unlinking.id)
          } catch (e) {
            throw new Error(problemMessage(e), { cause: e })
          }
          void qc.invalidateQueries({ queryKey: crmKeys.contact(c.id) })
          toast({ title: `${channelLabel(unlinking.channel)} unlinked`, tone: 'neutral' })
        }}
      />
    </Card>
  )
}

