import { useMemo, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { BellRing, GitMerge, Pin, RefreshCw, Scissors, TriangleAlert } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { NOTIFY_ACTIONS } from '@owletly/sdk/modules/notify'
import { useOwletlyClient } from '@owletly/sdk/react'
import { Badge, Button, Checkbox, DataTable, DateTime, Drawer, Field, IconButton, Input, Select, Skeleton, Textarea, Tooltip, useToast, type Column } from '@owletly/ui'
import { ProblemNotice } from '../../components/QueryState'
import { NO_PERMISSION, useCan } from '../../lib/access'
import { runAction, useReadAction } from '../../lib/actions'
import {
  BOARD_OPEN,
  FEEDBACK_STATUSES,
  KIND_LABEL,
  REASON_LABEL,
  SEVERITY_LOOK,
  boardKeys,
  clusterDiff,
  clusterForm,
  isBugRef,
  isReleaseVersion,
  statusLook,
  testersHear,
  type BoardChoice,
  type ClusterBoard,
  type ClusterDetail,
  type ClusterForm,
  type FeedbackCluster,
  type FeedbackClusterReport,
  type FeedbackStatus,
} from '../../lib/feedback'

const STATUS_FILTERS = [
  { value: 'open', label: 'Not closed (new to fixed)' },
  ...FEEDBACK_STATUSES.map((s) => ({ value: s.value, label: s.label })),
  { value: 'all', label: 'Every status' },
]
const SEVERITY_FILTERS = [{ value: '', label: 'Every severity' }, ...Object.entries(SEVERITY_LOOK).map(([value, l]) => ({ value, label: l.label }))]
const KINDS = Object.entries(KIND_LABEL).map(([value, label]) => ({ value, label }))
const SEVERITIES = Object.entries(SEVERITY_LOOK).map(([value, l]) => ({ value, label: l.label }))
const ALL_STATUSES = FEEDBACK_STATUSES.map((s) => ({ value: s.value, label: s.label }))

const sevBadge = (s: string) => <Badge tone={(SEVERITY_LOOK[s] ?? SEVERITY_LOOK.normal!).tone}>{SEVERITY_LOOK[s]?.label ?? s}</Badge>
const shortRef = (id: string) => id.slice(-8)
/** How many workspaces reported it (operators' own reports belong to none: the ops team). */
const workspacesOf = (n: number) => (n === 0 ? 'the ops team' : `${n} ${n === 1 ? 'workspace' : 'workspaces'}`)

function Reasons({ reasons }: { reasons: string[] }) {
  if (!reasons.length) return null
  return (
    <span className="flex flex-wrap gap-1">
      {reasons.map((r) => (
        <span key={r} className="rounded-sm border border-line px-1.5 py-px text-2xs text-fg-muted">
          {REASON_LABEL[r] ?? r}
        </span>
      ))}
    </span>
  )
}

/**
 * ops → Feedback → Board: Owletly sorts every report itself (D-1127: no person sorts them) — area, kind, severity by
 * explicit rules, the owning team, duplicates and clusters of similar reports. The board shows the clusters, the most
 * severe and the biggest first, and lets a person override what the rules decided and move a cluster through
 * in progress → fixed → released; every tester in it hears about it. Reads are manifest actions (audited), run when
 * the board opens or on Refresh only.
 */
export function FeedbackBoard({ clusterId, onOpenCluster }: { clusterId: string | null; onOpenCluster: (id: string | null) => void }) {
  const can = useCan()
  const canRun = can('ops.action.run')
  const [status, setStatus] = useState('open')
  const [team, setTeam] = useState('')
  const [severity, setSeverity] = useState('')
  const input = useMemo(() => {
    const statuses: FeedbackStatus[] | undefined = status === 'open' ? BOARD_OPEN : status === 'all' ? [...FEEDBACK_STATUSES.map((s) => s.value)] : [status as FeedbackStatus]
    return { status: statuses, ...(team ? { team } : {}), ...(severity ? { severity } : {}) }
  }, [status, team, severity])
  const board = useReadAction<ClusterBoard>(boardKeys.list(input), 'notify', NOTIFY_ACTIONS.feedbackClusters, input, { enabled: canRun })
  const rows = board.data?.data ?? []
  const teams = board.data?.teams ?? []
  const openByTeam = board.data?.open_by_team ?? {}
  const urgent = rows.filter((c) => c.severity === 'high' || c.severity === 'blocker').length

  const cols: Column<FeedbackCluster>[] = [
    {
      id: 'sev',
      header: 'Severity',
      cell: (c) => (
        <span className="flex flex-col items-start gap-1">
          {sevBadge(c.severity)}
          {c.escalated_at ? (
            <span className="inline-flex items-center gap-1 whitespace-nowrap text-2xs text-fg-subtle" title="The on-call alert channel was told">
              <BellRing className="size-3" aria-hidden="true" />
              on-call
            </span>
          ) : null}
        </span>
      ),
    },
    {
      id: 'cluster',
      header: 'Cluster',
      cell: (c) => (
        <span className="flex min-w-0 flex-col gap-1">
          <span className="line-clamp-2 text-fg">{c.title}</span>
          <span className="text-xs text-fg-subtle">
            {KIND_LABEL[c.kind] ?? c.kind} · {c.area_label}
            {c.overridden_at ? (
              <span className="ml-1 inline-flex items-center gap-0.5" title={`Pinned by ${c.overridden_by ?? 'a person'}: automatic triage leaves it alone`}>
                · <Pin className="size-3" aria-hidden="true" /> pinned
              </span>
            ) : null}
          </span>
          <Reasons reasons={c.severity_reasons} />
          <span className="md:hidden">
            <Badge tone={statusLook(c.status).tone}>{statusLook(c.status).label}</Badge>
            <span className="ml-1.5 text-2xs text-fg-subtle">{c.team_label}</span>
          </span>
        </span>
      ),
    },
    { id: 'team', header: 'Team', hideOnMobile: true, cell: (c) => <span className="whitespace-nowrap text-sm">{c.team_label}</span> },
    {
      id: 'reports',
      header: 'Reports',
      align: 'right',
      cell: (c) => (
        <span className="flex flex-col items-end">
          <span className="text-base font-semibold tabular-nums text-fg">{c.reports}</span>
          <span className="whitespace-nowrap text-2xs text-fg-subtle">
            {workspacesOf(c.workspaces)}
            {c.duplicates ? ` · ${c.duplicates} dup.` : ''}
          </span>
        </span>
      ),
    },
    { id: 'seen', header: 'Last report', hideOnMobile: true, cell: (c) => <DateTime value={c.last_seen} format="relative" /> },
    {
      id: 'status',
      header: 'Status',
      hideOnMobile: true,
      cell: (c) => (
        <span className="flex flex-col gap-0.5">
          <Badge tone={statusLook(c.status).tone}>{statusLook(c.status).label}</Badge>
          {c.assignee ? <span className="text-2xs text-fg-subtle">{c.assignee}</span> : null}
          {c.bug_ref ? <span className="font-mono text-2xs text-fg-subtle">{c.bug_ref}</span> : null}
          {c.released_in ? <span className="font-mono text-2xs text-fg-subtle">{c.released_in}</span> : null}
        </span>
      ),
    },
  ]

  if (!canRun) return <p className="text-sm text-fg-subtle">{NO_PERMISSION}</p>

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div className="flex flex-wrap items-end gap-3">
          <Field label="Status" className="w-full sm:w-56">
            <Select size="sm" value={status} onChange={(e) => setStatus(e.target.value)} options={STATUS_FILTERS} />
          </Field>
          <Field label="Team" className="w-full sm:w-48">
            <Select size="sm" value={team} onChange={(e) => setTeam(e.target.value)} options={[{ value: '', label: 'Every team' }, ...teams.map((t) => ({ value: t.id, label: t.label }))]} />
          </Field>
          <Field label="Severity" className="w-full sm:w-40">
            <Select size="sm" value={severity} onChange={(e) => setSeverity(e.target.value)} options={SEVERITY_FILTERS} />
          </Field>
        </div>
        <Tooltip content="Read the board again (an audited action)">
          <IconButton aria-label="Refresh the triage board" loading={board.isFetching} onClick={() => void board.refetch()}>
            <RefreshCw />
          </IconButton>
        </Tooltip>
      </div>
      {teams.length ? (
        <div className="flex flex-wrap items-center gap-2" role="group" aria-label="Open clusters by team">
          {teams.map((t) => {
            const n = openByTeam[t.id] ?? 0
            const on = team === t.id
            return (
              <button
                key={t.id}
                type="button"
                aria-pressed={on}
                onClick={() => setTeam(on ? '' : t.id)}
                className={`inline-flex items-center gap-2 rounded-full border px-3 py-1 text-sm outline-none transition-colors focus-visible:ring-2 focus-visible:ring-focus ${on ? 'border-fg bg-sunken text-fg' : 'border-line text-fg-muted hover:border-line-strong hover:text-fg'}`}
              >
                {t.label}
                <span className={`tabular-nums ${n ? 'font-semibold text-fg' : 'text-fg-faint'}`}>{n}</span>
              </button>
            )
          })}
          {urgent ? (
            <span className="ml-auto inline-flex items-center gap-1.5 text-sm text-fg-muted">
              <TriangleAlert className="size-4 text-degraded" aria-hidden="true" />
              {urgent} high or blocker {urgent === 1 ? 'cluster' : 'clusters'} on this board
            </span>
          ) : null}
        </div>
      ) : null}
      {board.isError ? (
        <ProblemNotice error={board.error} onRetry={() => void board.refetch()} retrying={board.isFetching} />
      ) : (
        <DataTable
          columns={cols}
          rows={rows}
          loading={board.isPending}
          getRowId={(c) => c.id}
          onRowClick={(c) => onOpenCluster(c.id)}
          selectedId={clusterId ?? undefined}
          caption="Feedback clusters"
          empty={status === 'open' ? 'Nothing waiting. Every report is sorted and closed.' : 'No cluster here.'}
        />
      )}
      <ClusterDrawer id={clusterId} board={board.data} onClose={() => onOpenCluster(null)} onOpen={onOpenCluster} />
    </div>
  )
}

function ClusterDrawer({ id, board, onClose, onOpen }: { id: string | null; board?: ClusterBoard; onClose: () => void; onOpen: (id: string) => void }) {
  const detail = useReadAction<ClusterDetail>(boardKeys.cluster(id ?? ''), 'notify', NOTIFY_ACTIONS.feedbackCluster, { cluster_id: id }, { enabled: id !== null })
  const c = detail.data?.cluster
  return (
    <Drawer
      open={id !== null}
      onClose={onClose}
      width={600}
      title={c ? c.title : 'Feedback cluster'}
      description={c ? `${c.team_label} · ${c.area_label} · ${c.reports} ${c.reports === 1 ? 'report' : 'reports'}` : undefined}
    >
      {detail.isError ? (
        <div className="p-5">
          <ProblemNotice error={detail.error} onRetry={() => void detail.refetch()} retrying={detail.isFetching} />
        </div>
      ) : !c || !detail.data ? (
        <div className="flex flex-col gap-3 p-5">
          <Skeleton className="h-6 w-1/2" />
          <Skeleton className="h-24 w-full" />
          <Skeleton className="h-40 w-full" />
        </div>
      ) : (
        <ClusterDetailView key={`${c.id}:${c.updated_at}`} cluster={c} reports={detail.data.reports} board={board} onDone={onClose} onOpen={onOpen} />
      )}
    </Drawer>
  )
}

function ClusterDetailView({
  cluster: c,
  reports,
  board,
  onDone,
  onOpen,
}: {
  cluster: FeedbackCluster
  reports: FeedbackClusterReport[]
  board?: ClusterBoard
  onDone: () => void
  onOpen: (id: string) => void
}) {
  const client = useOwletlyClient()
  const qc = useQueryClient()
  const { toast } = useToast()
  const [form, setForm] = useState<ClusterForm>(() => clusterForm(c))
  const [saving, setSaving] = useState<string | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [mergeInto, setMergeInto] = useState('')
  const set = <K extends keyof ClusterForm>(k: K, v: ClusterForm[K]) => setForm((f) => ({ ...f, [k]: v }))
  const body = clusterDiff(c, form)
  const badRef = !isBugRef(form.bug_ref)
  const badVersion = !isReleaseVersion(form.released_in)
  const hear = testersHear(c, form.status, form.notify)
  const areas: BoardChoice[] = board?.areas ?? [{ id: c.area, label: c.area_label }]
  const teams: BoardChoice[] = board?.teams ?? [{ id: c.team, label: c.team_label }]
  const others = (board?.data ?? []).filter((x) => x.id !== c.id)

  const run = async (what: string, key: string, input: unknown, done: { title: string; description: string }) => {
    setSaving(what)
    setError(null)
    try {
      await runAction(client, 'notify', key, input)
      void qc.invalidateQueries({ queryKey: boardKeys.all })
      void qc.invalidateQueries({ queryKey: ['ops', 'desk', 'feedback'] })
      toast({ tone: 'ok', ...done })
      return true
    } catch (e) {
      setError(e)
      return false
    } finally {
      setSaving(null)
    }
  }

  return (
    <div className="flex flex-col gap-5 p-5">
      <div className="flex flex-wrap items-center gap-1.5">
        {sevBadge(c.severity)}
        <Badge tone={statusLook(c.status).tone}>{statusLook(c.status).label}</Badge>
        <span className="text-xs text-fg-subtle">
          {KIND_LABEL[c.kind] ?? c.kind} · first <DateTime value={c.first_seen} format="relative" /> · last <DateTime value={c.last_seen} format="relative" />
        </span>
      </div>
      <div className="flex flex-col gap-1.5 text-xs text-fg-muted">
        <Reasons reasons={c.severity_reasons} />
        {c.escalated_at ? (
          <span className="inline-flex items-center gap-1">
            <BellRing className="size-3.5" aria-hidden="true" />
            On-call alerted at {c.escalated_severity === 'blocker' ? 'blocker' : 'high'} severity, <DateTime value={c.escalated_at} format="relative" />
          </span>
        ) : null}
        {c.overridden_at ? (
          <span className="inline-flex items-center gap-1">
            <Pin className="size-3.5" aria-hidden="true" />
            Pinned by {c.overridden_by || 'a person'}, <DateTime value={c.overridden_at} format="relative" />: new reports follow it.
          </span>
        ) : null}
      </div>

      <section aria-labelledby={`cl-reports-${c.id}`} className="flex flex-col gap-2">
        <h3 id={`cl-reports-${c.id}`} className="text-sm font-medium text-fg">
          Reports <span className="font-normal text-fg-subtle">({c.reports} from {workspacesOf(c.workspaces)})</span>
        </h3>
        <ul className="flex flex-col divide-y divide-line rounded-md border border-line">
          {reports.map((r) => (
            <li key={r.id} className="flex flex-col gap-1.5 px-3 py-2.5">
              <p className="whitespace-pre-wrap break-words text-sm text-fg">{r.text}</p>
              <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-2xs text-fg-subtle">
                {sevBadge(r.severity)}
                {r.reported_severity && r.reported_severity !== r.severity ? <span>tester said {r.reported_severity}</span> : null}
                <span>
                  {r.app} {r.app_version}
                </span>
                {r.page ? <span className="font-mono">{r.page}</span> : null}
                {r.duplicate_of ? <Badge tone="neutral">Duplicate</Badge> : r.similarity ? <span>{Math.round(r.similarity * 100)}% alike</span> : <span>first report</span>}
                {r.recent_errors ? (
                  <span className="text-degraded">
                    {r.recent_errors} recent {r.recent_errors === 1 ? 'error' : 'errors'}
                  </span>
                ) : null}
                {r.has_screenshot ? <span>screenshot</span> : null}
                <DateTime value={r.created_at} format="relative" />
                {reports.length > 1 ? (
                  <Tooltip content="Not the same issue: take this report into a cluster of its own (audited)">
                    <Button
                      size="sm"
                      variant="ghost"
                      className="ml-auto"
                      icon={<Scissors />}
                      loading={saving === `move:${r.id}`}
                      onClick={() =>
                        void run(`move:${r.id}`, NOTIFY_ACTIONS.feedbackMove, { feedback_id: r.id }, { title: 'Report split out', description: 'It has a cluster of its own now.' })
                      }
                    >
                      Split out
                    </Button>
                  </Tooltip>
                ) : null}
              </div>
            </li>
          ))}
        </ul>
      </section>

      <form
        className="flex flex-col gap-3 border-t border-line pt-4"
        onSubmit={(e) => {
          e.preventDefault()
          if (!body || badRef || badVersion) return
          void run('save', NOTIFY_ACTIONS.feedbackClusterUpdate, body, {
            title: 'Cluster triaged',
            description: hear ?? 'Audited with your name.',
          }).then((ok) => (ok ? onDone() : undefined))
        }}
      >
        <h3 className="text-sm font-medium text-fg">Override and status</h3>
        <Field label="Title" help="How the team names it (the first report's words until someone renames it).">
          <Input size="sm" value={form.title} maxLength={200} onChange={(e) => set('title', e.target.value)} />
        </Field>
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label="Area">
            <Select
              size="sm"
              value={form.area}
              onChange={(e) => {
                const area = areas.find((a) => a.id === e.target.value)
                setForm((f) => ({ ...f, area: e.target.value, team: area?.team && f.team === c.team ? area.team : f.team }))
              }}
              options={areas.map((a) => ({ value: a.id, label: a.label }))}
            />
          </Field>
          <Field label="Team" help="Whose queue it is in.">
            <Select size="sm" value={form.team} onChange={(e) => set('team', e.target.value)} options={teams.map((t) => ({ value: t.id, label: t.label }))} />
          </Field>
          <Field label="Kind">
            <Select size="sm" value={form.kind} onChange={(e) => set('kind', e.target.value)} options={KINDS} />
          </Field>
          <Field label="Severity" help="High or blocker alerts on-call.">
            <Select size="sm" value={form.severity} onChange={(e) => set('severity', e.target.value)} options={SEVERITIES} />
          </Field>
          <Field label="Status">
            <Select size="sm" value={form.status} onChange={(e) => set('status', e.target.value)} options={ALL_STATUSES} />
          </Field>
          <Field label="Owner" help="Who works on it.">
            <Input size="sm" value={form.assignee} maxLength={120} onChange={(e) => set('assignee', e.target.value)} />
          </Field>
          <Field label="Bug" error={badRef ? 'BUG-NNNN, as in kb/logbook/bugs.md' : undefined}>
            <Input size="sm" value={form.bug_ref} maxLength={9} placeholder="BUG-0123" onChange={(e) => set('bug_ref', e.target.value)} />
          </Field>
          <Field label="Released in" error={badVersion ? 'A version such as v0.7.1' : undefined} help={!badVersion ? 'The version the fix shipped in (testers see it).' : undefined}>
            <Input size="sm" value={form.released_in} maxLength={64} placeholder="v0.7.1" onChange={(e) => set('released_in', e.target.value)} />
          </Field>
          <Field label="Note" className="sm:col-span-2" help="For the team; testers read it in their update email when the cluster closes.">
            <Textarea rows={2} value={form.note} maxLength={2000} onChange={(e) => set('note', e.target.value)} />
          </Field>
        </div>
        <Checkbox label="Also email the testers when closing it (resolved, won’t fix, duplicate)" checked={form.notify} onChange={(e) => set('notify', e.target.checked)} />
        {hear ? <p className="text-xs text-fg-muted">{hear}</p> : null}
        {error ? <ProblemNotice error={error instanceof ProblemError ? error : new Error('The change could not be saved.')} compact /> : null}
        <div className="flex flex-wrap items-center justify-between gap-2">
          <span className="text-xs text-fg-subtle">Ref {shortRef(c.id)}</span>
          <Tooltip content="Saves only what changed for every report in the cluster; audited.">
            <span className="inline-flex">
              <Button type="submit" size="sm" loading={saving === 'save'} disabled={!body || badRef || badVersion}>
                Save
              </Button>
            </span>
          </Tooltip>
        </div>
      </form>

      {others.length ? (
        <section aria-labelledby={`cl-merge-${c.id}`} className="flex flex-col gap-2 border-t border-line pt-4">
          <h3 id={`cl-merge-${c.id}`} className="text-sm font-medium text-fg">
            Same issue as another cluster?
          </h3>
          <div className="flex flex-wrap items-end gap-2">
            <Field label="Merge this cluster into" className="min-w-0 flex-1">
              <Select
                size="sm"
                value={mergeInto}
                onChange={(e) => setMergeInto(e.target.value)}
                options={[{ value: '', label: 'Choose a cluster…' }, ...others.map((o) => ({ value: o.id, label: `${o.title.slice(0, 70)} (${o.reports})` }))]}
              />
            </Field>
            <Button
              size="sm"
              variant="secondary"
              icon={<GitMerge />}
              disabled={!mergeInto}
              loading={saving === 'merge'}
              onClick={() =>
                void run('merge', NOTIFY_ACTIONS.feedbackClusterMerge, { into_cluster_id: mergeInto, from_cluster_id: c.id }, { title: 'Clusters merged', description: 'Its reports joined the other cluster.' }).then(
                  (ok) => (ok ? onOpen(mergeInto) : undefined),
                )
              }
            >
              Merge
            </Button>
          </div>
        </section>
      ) : null}
    </div>
  )
}
