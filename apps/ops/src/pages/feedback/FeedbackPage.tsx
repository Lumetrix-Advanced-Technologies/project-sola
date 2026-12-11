import { useEffect, useState } from 'react'
import { Link, useSearchParams } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { ExternalLink, ImageIcon, MessageSquareText, RefreshCw } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { useOwletlyClient, useSession } from '@owletly/sdk/react'
import { Badge, Button, Checkbox, DataTable, DateTime, Drawer, Field, IconButton, Input, PageContainer, PageHeader, Select, TabList, Tabs, Textarea, Tooltip, useToast, type Column } from '@owletly/ui'
import { ProblemNotice } from '../../components/QueryState'
import { NO_PERMISSION, useAccessReason, useCan } from '../../lib/access'
import { FeedbackBoard } from './FeedbackBoard'
import {
  FEEDBACK_STATUSES,
  KIND_LABEL,
  OPEN_STATUSES,
  REASON_LABEL,
  SEVERITY_LOOK,
  feedbackApi,
  isBugRef,
  statusLook,
  triageDiff,
  withoutScreenSize,
  type FeedbackItem,
  type FeedbackSeverity,
  type FeedbackStatus,
} from '../../lib/feedback'
import { usePaged } from '../../lib/paged'
import { useTenantLookup } from '../../lib/tenants'
import { shortId } from '../../lib/format'

const STATUS_FILTERS = [
  { value: 'open', label: 'Open (new, triaged, in progress)' },
  ...FEEDBACK_STATUSES.map((s) => ({ value: s.value, label: s.label })),
  { value: 'all', label: 'Every status' },
]
const SEVERITY_FILTERS = [{ value: '', label: 'Every severity' }, ...Object.entries(SEVERITY_LOOK).map(([value, l]) => ({ value, label: l.label }))]

/**
 * ops → Feedback: the testers’ in-app reports (A-19) from every workspace. Owletly sorts them itself (D-1127, no named
 * sorter): the Board (default) shows the clusters of similar reports for a person to override and move to fixed and
 * released; Reports lists every report, where triage sets the status, the assignee, the BUG-NNNN of kb/logbook/bugs.md
 * and a note, and may tell the submitter. Opening a screenshot is an audited view of that workspace's data with the
 * operator's access reason. ?view=reports opens the list; ?cluster=<id> (the on-call alert's link) opens a cluster.
 */
export function FeedbackPage() {
  const [params, setParams] = useSearchParams()
  const view = params.get('view') === 'reports' ? 'reports' : 'board'
  const clusterId = params.get('cluster')
  const go = (next: { view?: string; cluster?: string | null }) => {
    const p = new URLSearchParams(params)
    if (next.view !== undefined) {
      if (next.view === 'board') p.delete('view')
      else p.set('view', next.view)
    }
    if (next.cluster !== undefined) {
      if (next.cluster) p.set('cluster', next.cluster)
      else p.delete('cluster')
    }
    setParams(p, { replace: true })
  }
  return (
    <PageContainer width="wide">
      <Tabs value={view} onValueChange={(v) => go({ view: v, cluster: null })}>
        <PageHeader
          title="Feedback"
          description="What testers report from the console, ops and checkout, in Bangla or English. Owletly sorts every report on arrival — area, kind, severity, the owning team, similar reports grouped — tells the tester, and alerts on-call for high ones. Override what it decided and move clusters to fixed and released."
        >
          <TabList
            aria-label="Feedback view"
            className="mt-2 border-b-0"
            items={[
              { value: 'board', label: 'Board' },
              { value: 'reports', label: 'Reports' },
            ]}
          />
        </PageHeader>
        {view === 'board' ? <FeedbackBoard clusterId={clusterId} onOpenCluster={(id) => go({ cluster: id })} /> : <FeedbackReports onOpenCluster={(id) => go({ view: 'board', cluster: id })} />}
      </Tabs>
    </PageContainer>
  )
}

/** Every report, newest first (the audited feedback desk). */
function FeedbackReports({ onOpenCluster }: { onOpenCluster: (id: string) => void }) {
  const can = useCan()
  const { byId } = useTenantLookup()
  const [status, setStatus] = useState('open')
  const [severity, setSeverity] = useState('')
  const [openId, setOpenId] = useState<string | null>(null)
  const statuses: FeedbackStatus[] | undefined = status === 'open' ? OPEN_STATUSES : status === 'all' ? undefined : [status as FeedbackStatus]
  const list = usePaged(['ops', 'desk', 'feedback', { status, severity }], (c, cursor, signal) =>
    feedbackApi.list(c, { status: statuses, severity: severity as FeedbackSeverity | '', cursor, limit: 50 }, { signal }),
  )
  const rows = list.rows as FeedbackItem[]
  const open = rows.find((r) => r.id === openId) ?? null

  const cols: Column<FeedbackItem>[] = [
    {
      id: 'sev',
      header: 'Severity',
      cell: (f) => <Badge tone={(SEVERITY_LOOK[f.severity] ?? SEVERITY_LOOK.normal!).tone}>{SEVERITY_LOOK[f.severity]?.label ?? f.severity}</Badge>,
    },
    {
      id: 'text',
      header: 'Report',
      cell: (f) => (
        <span className="flex min-w-0 flex-col">
          <span className="line-clamp-2 text-fg">{withoutScreenSize(f.text)}</span>
          <span className="text-xs text-fg-subtle">
            {KIND_LABEL[f.kind] ?? f.kind} · {f.app}
            {f.has_screenshot ? ' · screenshot' : ''}
          </span>
        </span>
      ),
    },
    {
      id: 'ws',
      header: 'Workspace',
      hideOnMobile: true,
      cell: (f) => (f.tenant_id ? (byId.get(f.tenant_id)?.name ?? shortId(f.tenant_id)) : <span className="text-fg-subtle">Ops</span>),
    },
    { id: 'at', header: 'Sent', hideOnMobile: true, cell: (f) => <DateTime value={f.created_at} format="relative" /> },
    {
      id: 'status',
      header: 'Status',
      cell: (f) => (
        <span className="flex flex-col gap-0.5">
          <Badge tone={statusLook(f.status).tone}>{statusLook(f.status).label}</Badge>
          {f.assignee ? <span className="text-2xs text-fg-subtle">{f.assignee}</span> : null}
          {f.bug_ref ? <span className="font-mono text-2xs text-fg-subtle">{f.bug_ref}</span> : null}
        </span>
      ),
    },
  ]

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div className="flex flex-wrap items-end gap-3">
          <Field label="Status" className="w-64">
            <Select size="sm" value={status} onChange={(e) => setStatus(e.target.value)} options={STATUS_FILTERS} />
          </Field>
          <Field label="Severity" className="w-44">
            <Select size="sm" value={severity} onChange={(e) => setSeverity(e.target.value)} options={SEVERITY_FILTERS} />
          </Field>
        </div>
        <Tooltip content="Read the newest reports again">
          <IconButton aria-label="Refresh feedback" loading={list.isFetching} onClick={() => void list.refresh()}>
            <RefreshCw />
          </IconButton>
        </Tooltip>
      </div>
      {!can('ops.incident.read') ? (
        <p className="text-sm text-fg-subtle">{NO_PERMISSION}</p>
      ) : list.isError ? (
        <ProblemNotice error={list.error} onRetry={() => void list.refresh()} retrying={list.isFetching} />
      ) : (
        <DataTable
          columns={cols}
          rows={rows}
          loading={list.isPending}
          getRowId={(f) => f.id}
          onRowClick={(f) => setOpenId(f.id)}
          selectedId={openId ?? undefined}
          hasMore={list.hasNextPage}
          onLoadMore={() => void list.fetchNextPage()}
          loadingMore={list.isFetchingNextPage}
          caption="Feedback reports"
          empty={status === 'open' ? 'No open report. Nothing to sort.' : 'No report here.'}
        />
      )}
      <FeedbackDrawer
        item={open}
        workspace={open?.tenant_id ? (byId.get(open.tenant_id)?.name ?? shortId(open.tenant_id)) : 'Ops'}
        onClose={() => setOpenId(null)}
        onOpenCluster={onOpenCluster}
      />
    </div>
  )
}

function FeedbackDrawer({ item, workspace, onClose, onOpenCluster }: { item: FeedbackItem | null; workspace: string; onClose: () => void; onOpenCluster: (id: string) => void }) {
  return (
    <Drawer open={item !== null} onClose={onClose} title={item ? `${KIND_LABEL[item.kind] ?? 'Report'} from ${item.user_name || item.user_email}` : ''} description={item ? `${workspace} · ${item.app} ${item.app_version}` : undefined}>
      {item ? <FeedbackDetail key={item.id} item={item} onDone={onClose} onOpenCluster={onOpenCluster} /> : null}
    </Drawer>
  )
}

/** How Owletly sorted the report (D-1127), with a way to its cluster on the board. */
function AutoTriage({ item, onOpenCluster }: { item: FeedbackItem; onOpenCluster: (id: string) => void }) {
  if (!item.triage_source || item.triage_source === 'pending') return <p className="text-xs text-fg-subtle">Not sorted yet: the automatic triage reaches it within minutes.</p>
  return (
    <div className="flex flex-col gap-1.5 rounded-md border border-line px-3 py-2.5 text-xs text-fg-muted">
      <span>
        {item.triage_source === 'human' ? 'Sorted by a person' : 'Sorted automatically'}: {KIND_LABEL[item.kind] ?? item.kind} in{' '}
        <span className="text-fg">{item.area_label || item.area || 'general'}</span> for the <span className="text-fg">{item.team_label || item.team || 'platform'}</span> team
        {item.reported_severity && item.reported_severity !== item.severity ? ` (the tester said ${item.reported_severity})` : ''}.
      </span>
      {item.severity_reasons?.length ? <span>Why {item.severity}: {item.severity_reasons.map((r) => REASON_LABEL[r] ?? r).join(', ')}.</span> : null}
      {item.cluster_id ? (
        <button type="button" className="self-start text-fg underline" onClick={() => onOpenCluster(item.cluster_id!)}>
          {item.duplicate_of ? 'A duplicate: open its cluster' : 'Open its cluster on the board'}
        </button>
      ) : null}
    </div>
  )
}

function FeedbackDetail({ item, onDone, onOpenCluster }: { item: FeedbackItem; onDone: () => void; onOpenCluster: (id: string) => void }) {
  const can = useCan()
  const canManage = can('ops.incident.manage')
  const client = useOwletlyClient()
  const qc = useQueryClient()
  const { toast } = useToast()
  const [status, setStatus] = useState<string>(item.status)
  const [assignee, setAssignee] = useState(item.assignee)
  const [bugRef, setBugRef] = useState(item.bug_ref)
  const [note, setNote] = useState(item.triage_note)
  const [notify, setNotify] = useState(false)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const body = triageDiff(item, { status, assignee, bug_ref: bugRef, note, notify })
  const badRef = !isBugRef(bugRef)

  const save = async () => {
    if (!body || badRef) return
    setSaving(true)
    setError(null)
    try {
      await feedbackApi.triage(client, item.id, body)
      void qc.invalidateQueries({ queryKey: ['ops', 'desk', 'feedback'] })
      toast({ tone: 'ok', title: 'Report triaged', description: body.notify_submitter ? 'The submitter was told.' : 'Audited with your name.' })
      onDone()
    } catch (e) {
      setError(e)
    } finally {
      setSaving(false)
    }
  }

  return (
    <div className="flex flex-col gap-5 p-5">
      <div className="flex flex-wrap gap-1.5">
        <Badge tone={(SEVERITY_LOOK[item.severity] ?? SEVERITY_LOOK.normal!).tone}>{SEVERITY_LOOK[item.severity]?.label ?? item.severity}</Badge>
        <Badge tone={statusLook(item.status).tone}>{statusLook(item.status).label}</Badge>
        <span className="text-xs text-fg-subtle">
          <DateTime value={item.created_at} format="datetime" /> · {item.locale}
        </span>
      </div>
      <p className="whitespace-pre-wrap break-words rounded-md border border-line bg-sunken px-3 py-2.5 text-sm text-fg">{item.text}</p>
      <dl className="grid gap-2 text-sm sm:grid-cols-2">
        <div>
          <dt className="text-xs text-fg-subtle">From</dt>
          <dd className="break-words text-fg">
            {item.user_name} ({item.user_email})
          </dd>
        </div>
        <div>
          <dt className="text-xs text-fg-subtle">Page</dt>
          <dd className="break-all text-fg">{item.page_url || '—'}</dd>
        </div>
        <div className="sm:col-span-2">
          <dt className="text-xs text-fg-subtle">Browser</dt>
          <dd className="break-words text-xs text-fg-muted">{item.user_agent || '—'}</dd>
        </div>
      </dl>
      <AutoTriage item={item} onOpenCluster={onOpenCluster} />
      {item.has_screenshot ? <Screenshot id={item.id} tenant={Boolean(item.tenant_id)} /> : null}
      <form
        className="flex flex-col gap-3 border-t border-line pt-4"
        onSubmit={(e) => {
          e.preventDefault()
          void save()
        }}
      >
        <h3 className="text-sm font-medium text-fg">Triage</h3>
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label="Status">
            <Select size="sm" value={status} disabled={!canManage} onChange={(e) => setStatus(e.target.value)} options={FEEDBACK_STATUSES.map((s) => ({ value: s.value, label: s.label }))} />
          </Field>
          <Field label="Owner" help="Who works on it.">
            <Input size="sm" value={assignee} maxLength={120} disabled={!canManage} onChange={(e) => setAssignee(e.target.value)} />
          </Field>
          <Field label="Bug" error={badRef ? 'BUG-NNNN, as in kb/logbook/bugs.md' : undefined} help={!badRef ? 'The bug it became (kb/logbook/bugs.md).' : undefined}>
            <Input size="sm" value={bugRef} maxLength={9} placeholder="BUG-0123" disabled={!canManage} onChange={(e) => setBugRef(e.target.value)} />
          </Field>
          <Field label="Note" className="sm:col-span-2" help="For the team; sent to the submitter only if you tick the box below.">
            <Textarea rows={3} value={note} maxLength={2000} disabled={!canManage} onChange={(e) => setNote(e.target.value)} />
          </Field>
        </div>
        <Checkbox label="Tell the submitter (email and in-app notice)" checked={notify} disabled={!canManage} onChange={(e) => setNotify(e.target.checked)} />
        {error ? <ProblemNotice error={error instanceof ProblemError ? error : new Error('The triage could not be saved.')} compact /> : null}
        <div className="flex flex-wrap items-center justify-between gap-2">
          {item.triaged_by ? (
            <span className="text-xs text-fg-subtle">
              Last triaged by {item.triaged_by}
              {item.triaged_at ? (
                <>
                  , <DateTime value={item.triaged_at} format="relative" />
                </>
              ) : null}
            </span>
          ) : (
            <span />
          )}
          <Tooltip content={canManage ? 'Saves only what changed; audited.' : NO_PERMISSION}>
            <span className="inline-flex">
              <Button type="submit" size="sm" loading={saving} disabled={!canManage || !body || badRef}>
                Save triage
              </Button>
            </span>
          </Tooltip>
        </div>
        <Link to="/kb/logbook/bugs.md" className="inline-flex items-center gap-1 self-start text-xs text-fg-muted underline">
          <ExternalLink className="size-3" aria-hidden="true" />
          Bug log
        </Link>
      </form>
    </div>
  )
}

/** The report's screenshot: an audited read of the workspace's data, on request, with the access reason. */
function Screenshot({ id, tenant }: { id: string; tenant: boolean }) {
  const client = useOwletlyClient()
  const session = useSession()
  const { reason, setReason } = useAccessReason()
  const [draft, setDraft] = useState(reason)
  const [url, setUrl] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [loading, setLoading] = useState(false)
  useEffect(() => () => (url ? URL.revokeObjectURL(url) : undefined), [url])
  const show = async () => {
    const why = (tenant ? draft : draft || 'ops feedback triage').trim()
    if (tenant && why.length < 3) {
      setError('Give your access reason first: viewing a workspace’s screenshot is recorded with it.')
      return
    }
    setReason(why)
    setLoading(true)
    setError(null)
    try {
      setUrl(await feedbackApi.screenshot(client, session?.token ?? '', id, why))
    } catch (e) {
      setError(e instanceof Error ? e.message : 'The screenshot could not be read.')
    } finally {
      setLoading(false)
    }
  }
  if (url) return <img src={url} alt="The tester’s screenshot" className="max-h-96 w-full rounded-md border border-line object-contain" />
  return (
    <div className="flex flex-col gap-2 rounded-md border border-line px-3 py-3">
      <p className="flex items-center gap-2 text-sm text-fg">
        <ImageIcon className="size-4 text-fg-subtle" aria-hidden="true" />
        The tester attached a screenshot.
      </p>
      {tenant ? (
        <Field label="Access reason" help="Recorded in the audit log with this view (it may show the workspace’s data).">
          <Input size="sm" value={draft} maxLength={200} onChange={(e) => setDraft(e.target.value)} placeholder="Feedback triage" />
        </Field>
      ) : null}
      {error ? <p className="text-xs text-down">{error}</p> : null}
      <Button size="sm" variant="secondary" icon={<MessageSquareText />} loading={loading} onClick={() => void show()} className="self-start">
        Show screenshot
      </Button>
    </div>
  )
}
