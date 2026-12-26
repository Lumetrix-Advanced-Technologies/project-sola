import { useState } from 'react'
import { Link } from 'react-router'
import { Pencil, Plus } from 'lucide-react'
import { useQueryClient, type InfiniteData } from '@tanstack/react-query'
import { crm, crmKeys, type Activity, type ActivityListParams, type ActivityType, type MyTasksParams, type TaskScope } from '@owletly/sdk/modules/crm'
import type { Page } from '@owletly/sdk'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { Button, Card, Checkbox, DateTime, EmptyState, IconButton, PageContainer, PageHeader, Select, Skeleton, TabList, Tabs, cn, useToast } from '@owletly/ui'
import { useCursorList } from '@owletly/ui/query'
import { productStyle } from '../../../shell/productStyle'
import { ACTIVITY_TYPE, ActivityDialog } from '../components/ActivityDialog'
import { CrmNav } from '../components/CrmNav'
import { addDays, formatPhone } from '../shared/format'
import { useWorkspaceZone, zoneDay, zonePlace, zoneToday } from '../../../lib/zone'
import { useParamState } from '../../../lib/hooks'
import { NO_PERMISSION, PERM, usePermissions, useUserName } from '../shared/permissions'
import { ProblemNotice, problemMessage } from '../shared/problem'
import { Bn } from '../shared/ui'

const SCOPES: { value: TaskScope | 'team'; label: string }[] = [
  { value: 'today', label: 'Due today' },
  { value: 'overdue', label: 'Overdue' },
  { value: 'upcoming', label: 'Upcoming' },
  { value: 'open', label: 'All open' },
  { value: 'done', label: 'Done' },
  { value: 'team', label: 'Team activity' },
]

/** Overdue / Today / Tomorrow / This week / Later / No due date, by calendar day of tz, the workspace's zone (BUG-1043). */
function bucket(a: Activity, tz: string): string {
  if (a.done) return 'Done'
  if (!a.due_at) return 'No due date'
  if (a.overdue) return 'Overdue'
  const day = zoneDay(a.due_at, tz)
  const today = zoneToday(tz)
  if (day <= today) return 'Today'
  if (day === addDays(today, 1)) return 'Tomorrow'
  if (day <= addDays(today, 7)) return 'This week'
  return 'Later'
}
const BUCKET_ORDER = ['Overdue', 'Today', 'Tomorrow', 'This week', 'Later', 'No due date', 'Done']

/** A contact's name for a row (cached per contact; activities carry only the id). */
function ContactRef({ id }: { id: string }) {
  const q = useOwletlyQuery(crmKeys.contact(id), (c, { signal }) => crm.getContact(c, id, { signal }), { staleTime: 5 * 60_000, retry: false })
  return (
    <Link to={`/crm/contacts/${id}`} className="truncate text-fg-muted underline-offset-4 hover:text-fg hover:underline">
      {q.data ? <Bn>{q.data.name || formatPhone(q.data.phone) || 'Contact'}</Bn> : q.isError ? 'Contact' : <Skeleton className="inline-block h-3 w-20 align-middle" />}
    </Link>
  )
}

export function Component() {
  const perms = usePermissions()
  const tz = useWorkspaceZone()
  const [scope, setScope] = useParamState('scope', 'today')
  const [team, setTeam] = useParamState('team', '1')
  const [type, setType] = useParamState('type')
  const [creating, setCreating] = useState(false)
  const [editing, setEditing] = useState<Activity | null>(null)
  const canAct = perms.can(PERM.activityManage)
  const sc = (SCOPES.some((s) => s.value === scope) ? scope : 'today') as TaskScope | 'team'
  const includeTeam = team === '1'

  const taskParams: MyTasksParams = { scope: sc === 'team' ? 'open' : sc, include_unassigned: includeTeam, limit: 100 }
  const tasks = useCursorList(crmKeys.myTasks(taskParams), (c, cursor, signal) => crm.myTasks(c, { ...taskParams, cursor }, { signal }), { enabled: sc !== 'team' })
  const actParams: ActivityListParams = { limit: 50, ...(type ? { type: type as ActivityType } : {}) }
  const acts = useCursorList(crmKeys.activities(actParams), (c, cursor, signal) => crm.listActivities(c, { ...actParams, cursor }, { signal }), { enabled: sc === 'team' })
  const list = sc === 'team' ? acts : tasks

  const rows = list.rows ?? []
  const groups = sc === 'team' ? [{ name: '', items: rows }] : BUCKET_ORDER.map((name) => ({ name, items: rows.filter((a) => bucket(a, tz) === name) })).filter((g) => g.items.length)

  return (
    <div style={productStyle('keeper')}>
      <PageContainer>
        <PageHeader
          title="My tasks"
          description={`Follow-ups assigned to you, by due date in ${zonePlace(tz)} time. Tick a task when it is done.`}
          actions={
            <Button variant="primary" icon={<Plus />} onClick={() => setCreating(true)} disabled={!canAct} title={canAct ? undefined : NO_PERMISSION}>
              New task
            </Button>
          }
        />
        <CrmNav />
        <div className="mb-4 flex flex-wrap items-end justify-between gap-3">
          <Tabs value={sc} onValueChange={setScope}>
            <TabList aria-label="Which tasks" items={SCOPES.map((s) => ({ value: s.value, label: s.label }))} />
          </Tabs>
          {sc === 'team' ? (
            <Select
              aria-label="Type"
              value={type}
              onChange={(e) => setType(e.target.value)}
              className="w-40"
              options={[{ value: '', label: 'Every type' }, ...Object.entries(ACTIVITY_TYPE).map(([v, t]) => ({ value: v, label: t.label }))]}
            />
          ) : (
            <Checkbox checked={includeTeam} onChange={(e) => setTeam(e.target.checked ? '1' : '0')} label="Include the team queue" description="Tasks nobody owns yet" />
          )}
        </div>

        {list.isError ? (
          list.error?.code === 'user_required' ? (
            <EmptyState size="sm" title="Only signed-in teammates have a task list" description="This session is an API key." />
          ) : (
            <ProblemNotice error={list.error} title="Tasks could not be loaded" onRetry={list.refetch} />
          )
        ) : list.isPending ? (
          <Card>
            {[1, 2, 3, 4].map((i) => (
              <div key={i} className="flex items-center gap-3 border-b border-line px-4 py-3 last:border-0">
                <Skeleton className="size-4" />
                <Skeleton className="h-4 flex-1" />
                <Skeleton className="h-4 w-20" />
              </div>
            ))}
          </Card>
        ) : rows.length === 0 ? (
          <EmptyState
            title={sc === 'today' ? 'Nothing due today' : sc === 'overdue' ? 'Nothing overdue' : sc === 'done' ? 'No finished tasks yet' : sc === 'team' ? 'No activity logged yet' : 'No tasks'}
            description={sc === 'today' || sc === 'overdue' ? 'You are on top of your follow-ups.' : !includeTeam && sc !== 'team' ? 'Tick “Include the team queue” to see unassigned tasks.' : undefined}
            action={canAct ? <Button variant="secondary" onClick={() => setCreating(true)}>New task</Button> : null}
          />
        ) : (
          <div className="flex flex-col gap-5">
            {groups.map((g) => (
              <section key={g.name || 'all'} aria-label={g.name || 'Activities'}>
                {g.name ? (
                  <h2 className={cn('mb-2 flex items-center gap-2 text-sm font-medium', g.name === 'Overdue' ? 'text-down' : 'text-fg')}>
                    {g.name}
                    <span className="rounded-sm bg-fg/6 px-1.5 text-xs font-normal tabular-nums text-fg-muted">{g.items.length}</span>
                  </h2>
                ) : null}
                <Card>
                  <ul className="divide-y divide-line">
                    {g.items.map((a) => (
                      <TaskRow key={a.id} a={a} canAct={canAct} onEdit={() => setEditing(a)} listKey={sc === 'team' ? crmKeys.activities(actParams) : crmKeys.myTasks(taskParams)} />
                    ))}
                  </ul>
                </Card>
              </section>
            ))}
            {list.hasMore ? (
              <Button variant="secondary" className="self-start" onClick={list.loadMore} loading={list.loadingMore}>
                Load more
              </Button>
            ) : null}
          </div>
        )}
      </PageContainer>
      <ActivityDialog open={creating} onClose={() => setCreating(false)} defaultType="task" />
      <ActivityDialog open={Boolean(editing)} onClose={() => setEditing(null)} activity={editing ?? undefined} />
    </div>
  )
}

function TaskRow({ a, canAct, onEdit, listKey }: { a: Activity; canAct: boolean; onEdit: () => void; listKey: readonly unknown[] }) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const userName = useUserName()
  const Icon = ACTIVITY_TYPE[a.type]?.icon
  const isTask = a.type === 'task' || a.type === 'meeting'
  const toggle = useOwletlyMutation((c, done: boolean) => crm.completeTask(c, a.id, done), {
    onMutate: (done) => {
      // Tick at once; the list refetches after the server answers.
      qc.setQueryData<InfiniteData<Page<Activity>>>([...listKey, 'pages'], (d) =>
        d ? { ...d, pages: d.pages.map((p) => ({ ...p, data: p.data.map((x) => (x.id === a.id ? { ...x, done, overdue: done ? false : x.overdue } : x)) })) } : d,
      )
    },
    onSuccess: (n) => {
      toast({ title: n.done ? 'Task done' : 'Task reopened', tone: 'ok', action: { label: 'Undo', onClick: () => toggle.mutate(!n.done) } })
    },
    onError: (e) => toast({ title: 'Could not update the task', description: problemMessage(e), tone: 'down' }),
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: ['crm', 'tasks'] })
      void qc.invalidateQueries({ queryKey: ['crm', 'activities'] })
      void qc.invalidateQueries({ queryKey: crmKeys.summary() })
      if (a.contact_id) void qc.invalidateQueries({ queryKey: crmKeys.timeline(a.contact_id) })
    },
  })
  return (
    <li className="flex items-start gap-3 px-4 py-3">
      {isTask ? (
        <input
          type="checkbox"
          checked={a.done}
          disabled={!canAct || toggle.isPending}
          onChange={(e) => toggle.mutate(e.target.checked)}
          aria-label={a.done ? `Reopen: ${a.subject}` : `Mark done: ${a.subject}`}
          className="mt-0.5 size-4 shrink-0 cursor-pointer accent-[var(--color-fg)] disabled:cursor-not-allowed"
        />
      ) : Icon ? (
        <Icon className="mt-0.5 size-4 shrink-0 text-fg-subtle" aria-hidden="true" />
      ) : null}
      <div className="min-w-0 flex-1">
        <Bn className={cn('block text-sm', a.done && isTask ? 'text-fg-subtle line-through' : 'text-fg')}>{a.subject}</Bn>
        {a.body ? <Bn className="mt-0.5 block truncate text-xs text-fg-muted">{a.body}</Bn> : null}
        <div className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-0.5 text-xs text-fg-subtle">
          <span>{ACTIVITY_TYPE[a.type]?.label ?? a.type}</span>
          {a.contact_id ? <ContactRef id={a.contact_id} /> : null}
          <span>{a.user_id ? userName(a.user_id) : 'Team queue'}</span>
        </div>
      </div>
      <div className="flex shrink-0 items-center gap-1">
        <span className={cn('text-xs tabular-nums', a.overdue ? 'font-medium text-down' : 'text-fg-subtle')}>
          {isTask && a.due_at ? <DateTime value={a.due_at} format={a.done ? 'date' : 'relative'} /> : <DateTime value={a.created_at} format="relative" />}
        </span>
        {canAct ? (
          <IconButton size="sm" aria-label={`Edit ${a.subject}`} onClick={onEdit}>
            <Pencil />
          </IconButton>
        ) : null}
      </div>
    </li>
  )
}
