import { useRef, useState } from 'react'
import { Link, useNavigate, useParams } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { ArrowDown, ArrowUp, ChevronRight, Clock, ListChecks, Plus, Trash2 } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { eduOps, eduOpsKeys, type AcademyCourse, type AcademyCourseInput, type AcademyLesson, type AcademyLessonStats, type Difficulty, type EduProduct } from '@owletly/sdk/modules/edu'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import {
  Button,
  Card,
  CardBody,
  CardHeader,
  ConfirmDialog,
  DateTime,
  EmptyState,
  Field,
  IconButton,
  Input,
  PageContainer,
  PageHeader,
  Select,
  Skeleton,
  SuccessBurst,
  Switch,
  Textarea,
  Tooltip,
  buttonClass,
  cn,
  useToast,
} from '@owletly/ui'
import { PageSkeleton, ProblemNotice, SectionTitle } from '../../components/QueryState'
import { NO_PERMISSION, useCan } from '../../lib/access'
import { DIFFICULTIES, EDU_PRODUCTS, LIMITS, SLUG_RE, moveItem } from '../../lib/academy'
import { count, plural } from '../../lib/format'
import { fromPointer, useFlip } from '../../lib/useFlip'
import { AcademyCrumbs, Bn, EDU_STYLE, NewLessonDialog, ProductTag, StatusBadge, serverFieldErrors, useAcademyRefresh } from './parts'

/** One course: its lessons in order (publish, reorder, open the editor) and the course's own details. */
export function CoursePage() {
  const { cid = '' } = useParams()
  const q = useOwletlyQuery(eduOpsKeys.course(cid), (c, { signal }) => eduOps.getCourse(c, cid, { signal }))
  const stats = useOwletlyQuery(eduOpsKeys.stats(), (c, { signal }) => eduOps.stats(c, { signal }), { staleTime: 30_000 })

  if (q.isError && q.error instanceof ProblemError && (q.error.status === 404 || q.error.status === 400)) {
    return (
      <PageContainer width="narrow">
        <EmptyState
          size="lg"
          title="This course is not in the academy"
          description="It may have been deleted. The academy lists every course, drafts included."
          action={
            <Link to="/academy" className={buttonClass({ variant: 'primary' })}>
              Back to the academy
            </Link>
          }
        />
      </PageContainer>
    )
  }

  return (
    <PageContainer width="wide">
      <div style={EDU_STYLE}>
        {q.isPending ? (
          <>
            <PageHeader crumbs={<AcademyCrumbs>Course</AcademyCrumbs>} title={<Skeleton className="h-8 w-72" />} />
            <PageSkeleton tiles={0} />
          </>
        ) : !q.data ? (
          <ProblemNotice error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} />
        ) : (
          <CourseBody course={q.data.course} lessons={q.data.lessons} perLesson={stats.data?.per_lesson ?? []} />
        )}
      </div>
    </PageContainer>
  )
}

function CourseBody({ course, lessons, perLesson }: { course: AcademyCourse; lessons: AcademyLesson[]; perLesson: AcademyLessonStats[] }) {
  const can = useCan()
  const canWrite = can('ops.edu.manage')
  const navigate = useNavigate()
  const qc = useQueryClient()
  const { toast } = useToast()
  const refresh = useAcademyRefresh()
  const [adding, setAdding] = useState(false)
  const [deleting, setDeleting] = useState(false)
  const [burst, setBurst] = useState(0)
  const publish = useOwletlyMutation((c, status: 'draft' | 'published') => eduOps.updateCourse(c, course.id, { status }), {
    onSuccess: (c) => {
      refresh()
      if (c.status === 'published') {
        setBurst((b) => b + 1)
        toast({ tone: 'ok', title: 'Course published', description: c.published_lessons ? `${plural(c.published_lessons, 'published lesson')} now reach every workspace.` : 'Publish its lessons too: workspaces only see published lessons.' })
      } else {
        toast({ tone: 'neutral', title: 'Course unpublished', description: 'Workspaces no longer see it. Learners keep their progress.' })
      }
    },
    onError: (e) => toast({ tone: 'down', title: 'The course was not changed', description: e.detail || e.title }),
  })
  const remove = useOwletlyMutation((c) => eduOps.deleteCourse(c, course.id))

  return (
    <>
      <PageHeader
        crumbs={
          <AcademyCrumbs>
            <Link to="/academy" className="hover:text-fg">
              Academy
            </Link>
          </AcademyCrumbs>
        }
        title={course.title_en}
        description={<Bn className="text-fg-muted">{course.title_bn}</Bn>}
        meta={
          <>
            {burst ? (
              <SuccessBurst particlesOnly playKey={burst} product="edu">
                <StatusBadge status={course.status} />
              </SuccessBurst>
            ) : (
              <StatusBadge status={course.status} />
            )}
            <ProductTag product={course.product} />
            <span className="text-xs text-fg-subtle">{DIFFICULTIES.find((d) => d.value === course.difficulty)?.label}</span>
            <span className="text-xs text-fg-subtle">
              {plural(course.lessons, 'lesson')}, {course.minutes} min
            </span>
          </>
        }
        actions={
          <>
            <Tooltip content={canWrite ? 'Deleting is refused once learners started a lesson: unpublish instead' : NO_PERMISSION}>
              <Button variant="ghost" icon={<Trash2 />} disabled={!canWrite} onClick={() => setDeleting(true)}>
                Delete
              </Button>
            </Tooltip>
            <Button
              variant={course.status === 'published' ? 'secondary' : 'primary'}
              disabled={!canWrite}
              loading={publish.isPending}
              onClick={() => publish.mutate(course.status === 'published' ? 'draft' : 'published')}
            >
              {course.status === 'published' ? 'Unpublish course' : 'Publish course'}
            </Button>
          </>
        }
      />

      <div className="grid items-start gap-8 2xl:grid-cols-[minmax(0,1fr)_400px]">
        <section aria-labelledby="lessons-h" className="min-w-0">
          <SectionTitle
            id="lessons-h"
            description="Lessons in the order learners take them. A lesson reaches workspaces when it and this course are published."
            aside={
              <Tooltip content={canWrite ? 'Added at the end of the course, as a draft' : NO_PERMISSION}>
                <Button size="sm" icon={<Plus />} disabled={!canWrite} onClick={() => setAdding(true)}>
                  New lesson
                </Button>
              </Tooltip>
            }
          >
            Lessons
          </SectionTitle>
          {lessons.length ? (
            <LessonList course={course} lessons={lessons} perLesson={perLesson} canWrite={canWrite} />
          ) : (
            <div className="rounded-lg border border-dashed border-line-strong">
              <EmptyState
                title="No lessons yet"
                description="Write the first one: 3 to 7 minutes, in Bangla and English."
                action={
                  <Button variant="primary" icon={<Plus />} disabled={!canWrite} onClick={() => setAdding(true)}>
                    Write the first lesson
                  </Button>
                }
              />
            </div>
          )}
        </section>
        <CourseDetails course={course} canWrite={canWrite} />
      </div>

      <NewLessonDialog course={course} open={adding} onClose={() => setAdding(false)} />
      <ConfirmDialog
        open={deleting}
        onClose={() => setDeleting(false)}
        tone="danger"
        title={`Delete “${course.title_en}”?`}
        description={`The course and its ${plural(course.lessons, 'lesson')} are removed for good. If any learner has started one of its lessons this is refused: unpublish the course instead, and their progress stays.`}
        requireText={course.slug}
        confirmLabel="Delete course"
        onConfirm={async () => {
          try {
            await remove.mutateAsync()
          } catch (e) {
            if (e instanceof ProblemError && e.is('has_progress')) throw new Error('Learners have started its lessons, so it cannot be deleted. Unpublish it instead: their progress stays.', { cause: e })
            throw e
          }
          qc.removeQueries({ queryKey: eduOpsKeys.course(course.id) })
          refresh()
          toast({ tone: 'neutral', title: 'Course deleted', description: course.title_en })
          navigate('/academy', { replace: true })
        }}
      />
    </>
  )
}

/** The lessons, in order: status (with a publish switch), length, quiz, what learners did, reorder and open. */
function LessonList({ course, lessons, perLesson, canWrite }: { course: AcademyCourse; lessons: AcademyLesson[]; perLesson: AcademyLessonStats[]; canWrite: boolean }) {
  const listRef = useRef<HTMLOListElement>(null)
  const [order, setOrder] = useState<string[] | null>(null)
  const { toast } = useToast()
  const refresh = useAcademyRefresh()
  const byId = new Map(lessons.map((l) => [l.id, l]))
  const shown = (order ?? lessons.map((l) => l.id)).map((id) => byId.get(id)).filter((l): l is AcademyLesson => Boolean(l))
  const capture = useFlip(listRef, shown.map((l) => l.id))
  const stat = new Map(perLesson.map((s) => [s.lesson_id, s]))
  const save = useOwletlyMutation((c, ids: string[]) => eduOps.reorderLessons(c, course.id, ids), {
    onSuccess: () => {
      refresh()
      setOrder(null)
    },
    onError: (e) => {
      setOrder(null)
      toast({ tone: 'down', title: 'The new order was not saved', description: e.detail || e.title })
    },
  })
  const status = useOwletlyMutation((c, v: { id: string; status: 'draft' | 'published' }) => eduOps.updateLesson(c, v.id, { status: v.status }), {
    onSuccess: (l) => {
      refresh()
      toast({
        tone: l.status === 'published' ? 'ok' : 'neutral',
        title: l.status === 'published' ? 'Lesson published' : 'Lesson unpublished',
        description: l.status === 'published' && course.status !== 'published' ? 'It reaches workspaces once the course is published too.' : l.title_en,
      })
    },
    onError: (e) => toast({ tone: 'down', title: 'The lesson was not changed', description: e.detail || e.title }),
  })
  const move = (index: number, delta: -1 | 1, animate: boolean) => {
    const ids = moveItem(shown, index, delta).map((l) => l.id)
    capture(animate)
    setOrder(ids)
    save.mutate(ids)
  }

  return (
    <ol ref={listRef} className="overflow-hidden rounded-lg border border-line bg-surface" aria-busy={save.isPending || undefined}>
      {shown.map((l, i) => {
        const s = stat.get(l.id)
        const busy = status.isPending && status.variables?.id === l.id
        return (
          <li key={l.id} data-flip={l.id} className={cn('bg-surface', i > 0 && 'border-t border-line')}>
            <div className="grid grid-cols-[1.75rem_minmax(0,1fr)] items-start gap-x-3 gap-y-2 px-4 py-3.5 lg:grid-cols-[1.75rem_minmax(0,1fr)_auto_auto] lg:items-center">
              <span aria-hidden="true" className="pt-0.5 text-right font-display text-md font-medium tabular-nums text-fg-faint lg:pt-0">
                {i + 1}
              </span>
              <div className="min-w-0">
                <Link to={`/academy/lessons/${l.id}`} className="group flex min-w-0 flex-col rounded-sm outline-none focus-visible:ring-2 focus-visible:ring-focus">
                  <span className="font-medium text-fg group-hover:underline">{l.title_en}</span>
                  <Bn className="text-sm text-fg-muted">{l.title_bn}</Bn>
                </Link>
                <div className="mt-1.5 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-fg-subtle">
                  {l.product !== course.product ? <ProductTag product={l.product} /> : null}
                  <span className="inline-flex items-center gap-1 tabular-nums">
                    <Clock className="size-3" aria-hidden="true" />
                    {l.minutes} min
                  </span>
                  {l.quiz.length ? (
                    <span className="inline-flex items-center gap-1">
                      <ListChecks className="size-3" aria-hidden="true" />
                      {plural(l.quiz.length, 'question')}
                    </span>
                  ) : null}
                  {s ? (
                    <span className="tabular-nums" title="Across every workspace">
                      {count(s.started)} started, {count(s.completed)} completed
                    </span>
                  ) : null}
                </div>
              </div>
              <label className="col-start-2 flex items-center gap-2 text-xs text-fg-muted lg:col-start-auto">
                <Switch
                  size="sm"
                  tone="product"
                  checked={l.status === 'published'}
                  disabled={!canWrite || busy}
                  aria-label={`Publish “${l.title_en}”`}
                  onCheckedChange={(on) => status.mutate({ id: l.id, status: on ? 'published' : 'draft' })}
                />
                <span className="w-16">{l.status === 'published' ? 'Published' : 'Draft'}</span>
              </label>
              <div className="col-start-2 flex items-center gap-1 lg:col-start-auto">
                {canWrite ? (
                  <>
                    <IconButton size="sm" aria-label={`Move “${l.title_en}” up`} disabled={i === 0 || save.isPending} onClick={(e) => move(i, -1, fromPointer(e))}>
                      <ArrowUp />
                    </IconButton>
                    <IconButton size="sm" aria-label={`Move “${l.title_en}” down`} disabled={i === shown.length - 1 || save.isPending} onClick={(e) => move(i, 1, fromPointer(e))}>
                      <ArrowDown />
                    </IconButton>
                  </>
                ) : null}
                <Link
                  to={`/academy/lessons/${l.id}`}
                  className="ml-1 inline-flex h-7 items-center gap-1 rounded-md px-2 text-xs font-medium text-fg-muted outline-none hover:bg-surface-2 hover:text-fg focus-visible:ring-2 focus-visible:ring-focus"
                  aria-label={`Edit “${l.title_en}”`}
                >
                  Edit
                  <ChevronRight className="size-3.5" aria-hidden="true" />
                </Link>
              </div>
            </div>
          </li>
        )
      })}
    </ol>
  )
}

interface CourseForm {
  slug: string
  product: EduProduct
  difficulty: Difficulty
  title_en: string
  title_bn: string
  summary_en: string
  summary_bn: string
}

function formOf(c: AcademyCourse): CourseForm {
  return { slug: c.slug, product: c.product, difficulty: c.difficulty, title_en: c.title_en, title_bn: c.title_bn, summary_en: c.summary_en, summary_bn: c.summary_bn }
}

/** The course's own fields, saved together (PATCH sends only what changed). */
function CourseDetails({ course, canWrite }: { course: AcademyCourse; canWrite: boolean }) {
  const { toast } = useToast()
  const refresh = useAcademyRefresh()
  const [form, setForm] = useState<CourseForm>(() => formOf(course))
  const base = formOf(course)
  const changed = (Object.keys(form) as (keyof CourseForm)[]).filter((k) => form[k] !== base[k])
  // a save or another operator's change arrives: take it unless the author is mid-edit (state adjusted while rendering)
  const [seen, setSeen] = useState(course.updated_at)
  if (course.updated_at !== seen) {
    setSeen(course.updated_at)
    if (!changed.length) setForm(formOf(course))
  }
  const save = useOwletlyMutation((c, input: AcademyCourseInput) => eduOps.updateCourse(c, course.id, input), {
    onSuccess: (c) => {
      setForm(formOf(c))
      refresh()
      toast({ tone: 'neutral', title: 'Course saved' })
    },
  })
  const fe = serverFieldErrors(save.error)
  const set = <K extends keyof CourseForm>(k: K, v: CourseForm[K]) => setForm((f) => ({ ...f, [k]: v }))
  const slugBad = !SLUG_RE.test(form.slug)
  const submit = () => {
    if (!changed.length || slugBad) return
    save.mutate(Object.fromEntries(changed.map((k) => [k, form[k]])) as AcademyCourseInput)
  }

  return (
    <Card className="2xl:sticky 2xl:top-[calc(var(--topbar-h)+16px)]">
      <CardHeader title="Course details" description={`Last changed by ${course.updated_by || 'unknown'}`} />
      <CardBody>
        <form
          className="flex flex-col gap-4"
          onSubmit={(e) => {
            e.preventDefault()
            submit()
          }}
        >
          <fieldset disabled={!canWrite} className="flex flex-col gap-4">
            <div className="grid grid-cols-2 gap-3">
              <Field label="Product" error={fe.product}>
                <Select value={form.product} onChange={(e) => set('product', e.target.value as EduProduct)} options={EDU_PRODUCTS.map((p) => ({ value: p.value, label: p.label }))} />
              </Field>
              <Field label="Level" error={fe.difficulty}>
                <Select value={form.difficulty} onChange={(e) => set('difficulty', e.target.value as Difficulty)} options={DIFFICULTIES} />
              </Field>
            </div>
            <Field label="Title in Bangla" required error={fe.title_bn}>
              <Input lang="bn" className="font-bengali" value={form.title_bn} maxLength={LIMITS.title} onChange={(e) => set('title_bn', e.target.value)} />
            </Field>
            <Field label="Title in English" required error={fe.title_en}>
              <Input value={form.title_en} maxLength={LIMITS.title} onChange={(e) => set('title_en', e.target.value)} />
            </Field>
            <Field label="Summary in Bangla" error={fe.summary_bn}>
              <Textarea lang="bn" className="font-bengali" rows={3} value={form.summary_bn} maxLength={LIMITS.summary} onChange={(e) => set('summary_bn', e.target.value)} />
            </Field>
            <Field label="Summary in English" error={fe.summary_en}>
              <Textarea rows={3} value={form.summary_en} maxLength={LIMITS.summary} onChange={(e) => set('summary_en', e.target.value)} />
            </Field>
            <Field label="Slug" error={fe.slug ?? (slugBad ? 'Use 2-80 lowercase letters, digits and dashes' : undefined)} help="Changing it breaks links that use the old slug.">
              <Input className="font-mono" value={form.slug} onChange={(e) => set('slug', e.target.value.toLowerCase())} />
            </Field>
          </fieldset>
          {save.error && !Object.keys(fe).length ? <ProblemNotice error={save.error} compact /> : null}
          <div className="flex items-center justify-between gap-3 border-t border-line pt-4">
            <span className="text-xs text-fg-subtle">
              {changed.length ? `${plural(changed.length, 'unsaved change')}` : (
                <>
                  Saved <DateTime value={course.updated_at} format="relative" />
                </>
              )}
            </span>
            <div className="flex gap-2">
              {changed.length ? (
                <Button variant="ghost" size="sm" onClick={() => setForm(base)}>
                  Discard
                </Button>
              ) : null}
              <Button type="submit" size="sm" variant="primary" disabled={!canWrite || !changed.length || slugBad} loading={save.isPending}>
                Save course
              </Button>
            </div>
          </div>
        </form>
      </CardBody>
    </Card>
  )
}
