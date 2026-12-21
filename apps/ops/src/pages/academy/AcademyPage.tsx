import { useRef, useState } from 'react'
import { Link } from 'react-router'
import { ArrowDown, ArrowUp, ChevronRight, Clock, Plus, RotateCcw, Sparkles } from 'lucide-react'
import { eduOps, eduOpsKeys, type AcademyCourse, type AcademyStats } from '@owletly/sdk/modules/edu'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { Button, ConfirmDialog, EmptyState, IconButton, Menu, PageContainer, PageHeader, Skeleton, StatTile, Tooltip, cn, useToast } from '@owletly/ui'
import { PageSkeleton, ProblemNotice, SectionTitle } from '../../components/QueryState'
import { NO_PERMISSION, useCan } from '../../lib/access'
import { DIFFICULTIES, publishedLabel, reorderIds } from '../../lib/academy'
import { count, plural } from '../../lib/format'
import { fromPointer, useFlip } from '../../lib/useFlip'
import { AcademyCrumbs, Bn, EDU_STYLE, NewCourseDialog, ProductTag, StatusBadge, useAcademyRefresh } from './parts'

/**
 * owlEDU authoring (kb/architecture/modules/edu.md §5.2): every course of the merchant academy, drafts included, in
 * the order workspaces see them. Platform admins with ops.edu.manage write; read-only operators see everything.
 */
export function AcademyPage() {
  const can = useCan()
  const canWrite = can('ops.edu.manage')
  const courses = useOwletlyQuery(eduOpsKeys.courses(), (c, { signal }) => eduOps.listCourses(c, { signal }))
  const stats = useOwletlyQuery(eduOpsKeys.stats(), (c, { signal }) => eduOps.stats(c, { signal }), { staleTime: 30_000 })
  const [creating, setCreating] = useState(false)
  const [restoring, setRestoring] = useState(false)
  const { toast } = useToast()
  const refresh = useAcademyRefresh()
  const starter = useOwletlyMutation((c, overwrite: boolean) => eduOps.installStarter(c, overwrite), {
    onSuccess: (r, overwrite) => {
      refresh()
      const made = r.courses_created + r.lessons_created
      const updated = r.courses_updated + r.lessons_updated
      // without overwrite, rows are updated only by an upgrade: the ones nobody edited here get the new starter text
      const refreshed = !overwrite && updated > 0
      const kept = r.courses_kept + r.lessons_kept
      toast({
        tone: 'ok',
        title: overwrite ? 'Starter text restored' : made ? 'Starter academy installed' : refreshed ? 'Starter academy updated' : 'The starter academy was already here',
        description:
          `${plural(r.courses_created, 'course')} and ${plural(r.lessons_created, 'lesson')} created, ` +
          (refreshed
            ? `${plural(updated, 'row')} given the new starter text${kept ? `, ${plural(kept, 'row')} edited here kept` : ''}.`
            : `${plural(updated, 'row')} restored.`) +
          ' Courses you wrote here were not touched.',
      })
    },
    onError: (e) => toast({ tone: 'down', title: 'The starter academy was not installed', description: e.detail || e.title }),
  })
  const list = courses.data?.data ?? []
  const empty = courses.isSuccess && list.length === 0

  return (
    <PageContainer width="wide">
      <div style={EDU_STYLE}>
        <PageHeader
          crumbs={<AcademyCrumbs />}
          title="Academy"
          description="The merchant academy every workspace learns from: short lessons in Bangla and English, quizzes and tips on the screens where people work. A lesson reaches workspaces once it and its course are published."
          actions={
            <>
              <Menu
                align="end"
                width={300}
                items={[
                  {
                    id: 'install',
                    label: 'Install missing starter lessons',
                    icon: <Sparkles />,
                    disabled: !canWrite,
                    onSelect: () => starter.mutate(false),
                  },
                  {
                    id: 'restore',
                    label: 'Restore starter text…',
                    icon: <RotateCcw />,
                    disabled: !canWrite,
                    onSelect: () => setRestoring(true),
                  },
                ]}
                trigger={(p) => (
                  <Button {...p} loading={starter.isPending}>
                    Starter academy
                  </Button>
                )}
              />
              <Tooltip content={canWrite ? 'A course groups lessons about one product' : NO_PERMISSION}>
                <Button variant="primary" icon={<Plus />} disabled={!canWrite} onClick={() => setCreating(true)}>
                  New course
                </Button>
              </Tooltip>
            </>
          }
        />

        {stats.data ? <Stats stats={stats.data} /> : stats.isPending ? <TilesSkeleton /> : null}

        <section aria-labelledby="courses-h" className="mt-10">
          <SectionTitle
            id="courses-h"
            description={
              list.length
                ? 'In the order workspaces see them. Move a course to change its place; open it to edit its lessons.'
                : undefined
            }
          >
            Courses
          </SectionTitle>
          {courses.isPending ? (
            <PageSkeleton tiles={0} />
          ) : courses.isError ? (
            <ProblemNotice error={courses.error} onRetry={() => void courses.refetch()} retrying={courses.isFetching} />
          ) : empty ? (
            <EmptyState
              size="lg"
              title="The academy is empty"
              description="Install the starter academy (9 courses, 31 lessons in Bangla and English), or write the first course yourself."
              action={
                <>
                  <Button variant="primary" icon={<Sparkles />} loading={starter.isPending} disabled={!canWrite} onClick={() => starter.mutate(false)}>
                    Install the starter academy
                  </Button>
                  <Button icon={<Plus />} disabled={!canWrite} onClick={() => setCreating(true)}>
                    New course
                  </Button>
                </>
              }
            />
          ) : (
            <CourseList courses={list} canWrite={canWrite} />
          )}
        </section>
      </div>

      <NewCourseDialog open={creating} onClose={() => setCreating(false)} />
      <ConfirmDialog
        open={restoring}
        onClose={() => setRestoring(false)}
        title="Restore the starter text?"
        description="Every starter course and lesson gets its original Bangla and English text back; edits made to them here are lost. Their published state and order stay as they are. Courses and lessons written in ops are never touched."
        confirmLabel="Restore starter text"
        tone="danger"
        onConfirm={() => starter.mutateAsync(true).then(() => undefined)}
      />
    </PageContainer>
  )
}

function TilesSkeleton() {
  return (
    <div className="grid grid-cols-2 gap-3 md:grid-cols-3 xl:grid-cols-5" aria-busy="true" aria-label="Loading academy numbers">
      {Array.from({ length: 5 }, (_, i) => (
        <Skeleton key={i} className="h-[104px] rounded-lg" />
      ))}
    </div>
  )
}

/** Platform-wide counts only (no tenant or user ids, edu.md §10). */
function Stats({ stats }: { stats: AcademyStats }) {
  const passRate = stats.quiz_attempts ? Math.round((stats.quiz_passed / stats.quiz_attempts) * 100) : null
  return (
    <div className="grid grid-cols-2 gap-3 md:grid-cols-3 xl:grid-cols-5">
      <StatTile label="Published courses" value={count(stats.published_courses)} hint={`of ${count(stats.courses)}`} />
      <StatTile label="Published lessons" value={count(stats.published_lessons)} hint={`of ${count(stats.lessons)}`} />
      <StatTile label="Learners" value={count(stats.learners)} hint={`in ${plural(stats.workspaces, 'workspace')}`} />
      <StatTile label="Lessons completed" value={count(stats.lessons_completed)} hint={`${count(stats.courses_completed)} courses finished`} />
      <StatTile
        label="Quizzes passed"
        value={passRate === null ? '—' : `${passRate}%`}
        hint={stats.quiz_attempts ? `${count(stats.quiz_passed)} of ${plural(stats.quiz_attempts, 'attempt')}` : 'No attempts yet'}
        className="col-span-2 md:col-span-1"
      />
    </div>
  )
}

/**
 * The courses in academy order. Moving one saves the whole order (PUT /courses/order) and the rows glide to their
 * new places (FLIP, transform only; instant from the keyboard and under reduced motion).
 */
function CourseList({ courses, canWrite }: { courses: AcademyCourse[]; canWrite: boolean }) {
  const listRef = useRef<HTMLOListElement>(null)
  const [order, setOrder] = useState<string[] | null>(null)
  const { toast } = useToast()
  const refresh = useAcademyRefresh()
  const byId = new Map(courses.map((c) => [c.id, c]))
  const shown = (order ?? courses.map((c) => c.id)).map((id) => byId.get(id)).filter((c): c is AcademyCourse => Boolean(c))
  const capture = useFlip(listRef, shown.map((c) => c.id))
  const save = useOwletlyMutation((c, ids: string[]) => eduOps.reorderCourses(c, ids), {
    onSuccess: () => {
      refresh()
      setOrder(null)
    },
    onError: (e) => {
      setOrder(null)
      toast({ tone: 'down', title: 'The new order was not saved', description: e.detail || e.title })
    },
  })
  const move = (index: number, delta: -1 | 1, animate: boolean) => {
    const ids = reorderIds(shown, index, delta)
    capture(animate)
    setOrder(ids)
    save.mutate(ids)
  }

  return (
    <ol ref={listRef} className="overflow-hidden rounded-lg border border-line bg-surface" aria-busy={save.isPending || undefined}>
      {shown.map((c, i) => (
        <li key={c.id} data-flip={c.id} className={cn('bg-surface', i > 0 && 'border-t border-line')}>
          <div className="grid grid-cols-[2rem_minmax(0,1fr)] items-start gap-x-3 gap-y-2 px-4 py-3.5 md:grid-cols-[2rem_minmax(0,1fr)_minmax(0,220px)_auto] md:items-center">
            <span aria-hidden="true" className="pt-0.5 text-right font-display text-lg font-medium tabular-nums text-fg-faint md:pt-0">
              {i + 1}
            </span>
            <div className="min-w-0">
              <Link to={`/academy/courses/${c.id}`} className="group flex min-w-0 flex-col rounded-sm outline-none focus-visible:ring-2 focus-visible:ring-focus">
                <span className="truncate font-medium text-fg group-hover:underline">{c.title_en}</span>
                <Bn className="truncate text-sm text-fg-muted">{c.title_bn}</Bn>
              </Link>
              <div className="mt-1.5 flex flex-wrap items-center gap-x-3 gap-y-1">
                <ProductTag product={c.product} />
                <span className="text-xs text-fg-subtle">{DIFFICULTIES.find((d) => d.value === c.difficulty)?.label}</span>
                {c.source === 'starter' ? <span className="text-xs text-fg-subtle">Starter</span> : null}
              </div>
            </div>
            <div className="col-start-2 flex flex-wrap items-center gap-x-3 gap-y-1 md:col-start-auto">
              <StatusBadge status={c.status} />
              <span className="text-xs text-fg-muted">{publishedLabel(c)}</span>
              {c.minutes ? (
                <span className="inline-flex items-center gap-1 text-xs tabular-nums text-fg-subtle">
                  <Clock className="size-3" aria-hidden="true" />
                  {c.minutes} min
                </span>
              ) : null}
            </div>
            <div className="col-start-2 flex items-center gap-1 md:col-start-auto">
              {canWrite ? (
                <>
                  <IconButton size="sm" aria-label={`Move “${c.title_en}” up`} disabled={i === 0 || save.isPending} onClick={(e) => move(i, -1, fromPointer(e))}>
                    <ArrowUp />
                  </IconButton>
                  <IconButton size="sm" aria-label={`Move “${c.title_en}” down`} disabled={i === shown.length - 1 || save.isPending} onClick={(e) => move(i, 1, fromPointer(e))}>
                    <ArrowDown />
                  </IconButton>
                </>
              ) : null}
              <Link to={`/academy/courses/${c.id}`} className="ml-1 inline-flex h-7 items-center gap-1 rounded-md px-2 text-xs font-medium text-fg-muted outline-none hover:bg-surface-2 hover:text-fg focus-visible:ring-2 focus-visible:ring-focus" aria-label={`Open “${c.title_en}”`}>
                Open
                <ChevronRight className="size-3.5" aria-hidden="true" />
              </Link>
            </div>
          </div>
        </li>
      ))}
    </ol>
  )
}
