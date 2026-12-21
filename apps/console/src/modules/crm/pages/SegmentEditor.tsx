import { useMemo, useState } from 'react'
import { Link, useNavigate, useParams } from 'react-router'
import { ArrowLeft, Trash2 } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { crm, crmKeys, type ContactBrief, type Segment, type SegmentRules } from '@owletly/sdk/modules/crm'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { Button, Card, CardBody, CardHeader, ConfirmDialog, DataTable, EmptyState, Field, Input, Money, PageContainer, PageHeader, Skeleton, Spinner, Textarea, buttonClass, cn, useToast, type Column } from '@owletly/ui'
import { productStyle } from '../../../shell/productStyle'
import { CrmNav } from '../components/CrmNav'
import { RuleBuilder, cleanRules, describeRules } from '../components/RuleBuilder'
import { formatPhone } from '../shared/format'
import { useDebounced } from '../shared/hooks'
import { useCursorList } from '../shared/paging'
import { NO_PERMISSION, PERM, usePermissions } from '../shared/permissions'
import { ProblemNotice, fieldError, problemMessage } from '../shared/problem'
import { Bn, LifecycleBadge, TagChip } from '../shared/ui'

const SAMPLE_COLUMNS: Column<ContactBrief>[] = [
  {
    id: 'name',
    header: 'Contact',
    cell: (c) => (
      <Link to={`/crm/contacts/${c.id}`} className="block max-w-[220px] truncate font-medium text-fg underline-offset-4 hover:underline" onClick={(e) => e.stopPropagation()}>
        <Bn>{c.name || formatPhone(c.phone) || 'Unnamed contact'}</Bn>
      </Link>
    ),
  },
  { id: 'phone', header: 'Phone', hideOnMobile: true, cell: (c) => <span className="whitespace-nowrap tabular-nums text-fg-muted">{formatPhone(c.phone) || '—'}</span> },
  { id: 'district', header: 'District', hideOnMobile: true, cell: (c) => <Bn className="text-fg-muted">{c.district || '—'}</Bn> },
  { id: 'lifecycle', header: 'Lifecycle', cell: (c) => <LifecycleBadge lifecycle={c.lifecycle} /> },
  {
    id: 'tags',
    header: 'Tags',
    hideOnMobile: true,
    cell: (c) => (
      <div className="flex max-w-[200px] flex-wrap gap-1">
        {c.tags.slice(0, 3).map((t) => (
          <TagChip key={t} tag={t} />
        ))}
      </div>
    ),
  },
  { id: 'ltv', header: 'Lifetime value', align: 'right', cell: (c) => <Money fraction="auto" minor={c.ltv_minor} currency={c.currency} /> },
]

export function Component() {
  const { segmentId } = useParams()
  const isNew = !segmentId
  const q = useOwletlyQuery(crmKeys.segment(segmentId ?? ''), (c, { signal }) => crm.getSegment(c, segmentId!, { signal }), { enabled: !isNew })
  const style = productStyle('keeper')
  return (
    <div style={style}>
      <PageContainer width="wide">
        {!isNew && q.isError ? (
          <>
            <Back />
            {q.error.status === 404 ? (
              <EmptyState title="Segment not found" action={<Link to="/crm/segments" className={buttonClass({ variant: 'secondary' })}>All segments</Link>} />
            ) : (
              <ProblemNotice error={q.error} title="This segment could not be loaded" onRetry={() => void q.refetch()} className="mt-6" />
            )}
          </>
        ) : !isNew && !q.data ? (
          <>
            <Back />
            <Skeleton className="mt-4 h-8 w-64" />
            <div className="mt-8 grid grid-cols-1 gap-6 xl:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]">
              <Skeleton className="h-80" />
              <Skeleton className="h-80" />
            </div>
          </>
        ) : (
          <Editor key={q.data?.id ?? 'new'} segment={q.data} />
        )}
      </PageContainer>
    </div>
  )
}

function Back() {
  return (
    <Link to="/crm/segments" className="inline-flex items-center gap-1.5 rounded-sm text-sm text-fg-subtle outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-focus">
      <ArrowLeft className="size-4" aria-hidden="true" />
      Segments
    </Link>
  )
}

function Editor({ segment }: { segment?: Segment }) {
  const perms = usePermissions()
  const navigate = useNavigate()
  const qc = useQueryClient()
  const { toast } = useToast()
  const canManage = perms.can(PERM.segmentManage)
  const [name, setName] = useState(segment?.name ?? '')
  const [description, setDescription] = useState(segment?.description ?? '')
  const [rules, setRules] = useState<SegmentRules>(segment?.rules ?? { lifecycle: ['customer'] })
  const [deleting, setDeleting] = useState(false)
  const clean = useMemo(() => cleanRules(rules), [rules])
  const dirty = !segment || name !== segment.name || description !== segment.description || JSON.stringify(clean) !== JSON.stringify(cleanRules(segment.rules))

  // Live preview of the unsaved rules (count + 10 contacts). Nothing is stored.
  const previewRules = useDebounced(clean, 400)
  const previewKey = JSON.stringify(previewRules)
  const preview = useOwletlyQuery(['crm', 'segments', 'preview', previewKey], (c, { signal }) => crm.previewSegment(c, previewRules, { signal }), {
    staleTime: 15_000,
    retry: false,
    placeholderData: (p) => p,
  })
  const stale = previewKey !== JSON.stringify(clean) || preview.isFetching

  const members = useCursorList(crmKeys.segmentMembers(segment?.id ?? ''), (c, cursor, signal) => crm.segmentMembers(c, segment!.id, { limit: 50, cursor }, { signal }), { enabled: Boolean(segment) && !dirty })

  const save = useOwletlyMutation(
    (c) => (segment ? crm.updateSegment(c, segment.id, { name: name.trim(), description: description.trim(), rules: clean }) : crm.createSegment(c, { name: name.trim(), description: description.trim(), rules: clean })),
    {
      onSuccess: (s) => {
        qc.setQueryData(crmKeys.segment(s.id), s)
        void qc.invalidateQueries({ queryKey: crmKeys.segments() })
        void qc.invalidateQueries({ queryKey: crmKeys.segmentMembers(s.id) })
        toast({ title: segment ? 'Segment saved' : `Segment “${s.name}” created`, description: s.count !== undefined ? `${s.count.toLocaleString('en-IN')} contacts match now.` : undefined, tone: 'ok' })
        if (!segment) navigate(`/crm/segments/${s.id}`, { replace: true })
      },
    },
  )
  const del = useOwletlyMutation((c) => crm.deleteSegment(c, segment!.id))

  const parts = describeRules(clean)
  return (
    <>
      <PageHeader
        crumbs={<Back />}
        title={segment ? <Bn>{segment.name}</Bn> : 'New segment'}
        description={parts.length ? `Contacts who are ${parts.join(', ')}.` : 'Every active contact (no conditions yet).'}
        actions={
          <>
            {segment ? (
              <Button variant="ghost" icon={<Trash2 />} onClick={() => setDeleting(true)} disabled={!canManage} title={canManage ? undefined : NO_PERMISSION}>
                Delete
              </Button>
            ) : null}
            <Button variant="primary" onClick={() => save.mutate()} loading={save.isPending} disabled={!canManage || !name.trim() || !dirty} title={canManage ? undefined : NO_PERMISSION}>
              {segment ? 'Save segment' : 'Create segment'}
            </Button>
          </>
        }
      />
      <CrmNav />
      <div className="grid grid-cols-1 items-start gap-6 xl:grid-cols-[minmax(0,1.1fr)_minmax(0,1fr)]">
        <div className="flex min-w-0 flex-col gap-5">
          <Card>
            <CardBody className="grid gap-4">
              <Field label="Name" required error={fieldError(save.error, 'name') ?? (save.error?.code === 'segment_exists' ? problemMessage(save.error) : undefined)}>
                <Input value={name} onChange={(e) => setName(e.target.value)} placeholder="Lapsed Dhaka customers" lang="bn" maxLength={100} disabled={!canManage} />
              </Field>
              <Field label="Description" help="What the list is for, so the team picks the right one for a campaign.">
                <Textarea rows={2} value={description} onChange={(e) => setDescription(e.target.value)} lang="bn" disabled={!canManage} />
              </Field>
            </CardBody>
          </Card>
          <Card>
            <CardHeader title="Who is in it" description="Every condition narrows the list. Archived, merged and erased contacts never match; blocked contacts only when Lifecycle lists Blocked." />
            <CardBody className="pt-0">
              <RuleBuilder rules={rules} onChange={setRules} disabled={!canManage} />
              {fieldError(save.error, 'rules') ? <p className="mt-2 text-xs font-medium text-down">{fieldError(save.error, 'rules')}</p> : null}
              {save.error && save.error.code !== 'segment_exists' ? <ProblemNotice error={save.error} compact className="mt-3" /> : null}
            </CardBody>
          </Card>
        </div>

        <aside className="flex min-w-0 flex-col gap-4 xl:sticky xl:top-20" aria-label="Preview">
          <Card>
            <CardBody className="flex items-center justify-between gap-4">
              <div>
                <p className="text-sm text-fg-muted">{dirty ? 'Would match now' : 'Members now'}</p>
                <p className={cn('font-display text-4xl font-semibold tabular-nums text-fg transition-opacity', stale && 'opacity-50')} aria-live="polite">
                  {preview.data ? preview.data.count.toLocaleString('en-IN') : preview.isError ? '—' : <Skeleton className="h-10 w-16" />}
                </p>
                <p className="text-xs text-fg-subtle">contacts</p>
              </div>
              {stale ? <Spinner className="size-5 text-fg-subtle" label="Counting" /> : null}
            </CardBody>
          </Card>
          {preview.isError ? (
            <ProblemNotice error={preview.error} title={preview.error.code === 'feature_disabled' ? 'Segments are turned off' : 'The preview failed'} compact />
          ) : null}
          {dirty || !segment ? (
            <div>
              <h2 className="mb-2 text-sm font-medium text-fg">{preview.data && preview.data.count > preview.data.sample.length ? `First ${preview.data.sample.length} of ${preview.data.count.toLocaleString('en-IN')}` : 'Who matches'}</h2>
              <DataTable
                columns={SAMPLE_COLUMNS}
                rows={preview.data?.sample}
                loading={!preview.data && !preview.isError}
                getRowId={(c) => c.id}
                density="compact"
                caption="Sample of matching contacts"
                empty={<p className="py-6 text-center text-sm text-fg-subtle">Nobody matches these conditions yet.</p>}
              />
            </div>
          ) : (
            <div>
              <h2 className="mb-2 text-sm font-medium text-fg">Members</h2>
              {members.isError ? (
                <ProblemNotice error={members.error} onRetry={members.refetch} compact />
              ) : (
                <DataTable
                  columns={SAMPLE_COLUMNS}
                  rows={members.rows?.map((m): ContactBrief => ({ id: m.id, name: m.name, phone: m.phone, district: m.district, tags: m.tags, lifecycle: m.lifecycle, marketing_opt_in: m.marketing_opt_in, ltv_minor: m.stats.ltv_minor, currency: m.stats.currency }))}
                  loading={members.isPending}
                  getRowId={(c) => c.id}
                  hasMore={members.hasMore}
                  onLoadMore={members.loadMore}
                  loadingMore={members.loadingMore}
                  density="compact"
                  caption="Segment members"
                  empty={<p className="py-6 text-center text-sm text-fg-subtle">Nobody matches these conditions yet.</p>}
                />
              )}
            </div>
          )}
        </aside>
      </div>
      <ConfirmDialog
        open={deleting}
        onClose={() => setDeleting(false)}
        title={`Delete “${segment?.name}”?`}
        description="The saved rules are removed. Contacts are not touched, and broadcasts already sent keep their audience."
        confirmLabel="Delete segment"
        tone="danger"
        onConfirm={async () => {
          try {
            await del.mutateAsync()
          } catch (e) {
            throw new Error(problemMessage(e), { cause: e })
          }
          void qc.invalidateQueries({ queryKey: crmKeys.segments() })
          toast({ title: 'Segment deleted', tone: 'neutral' })
          navigate('/crm/segments')
        }}
      />
    </>
  )
}
