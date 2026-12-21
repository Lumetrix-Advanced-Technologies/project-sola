import { useDeferredValue, useEffect, useMemo, useRef, useState, type KeyboardEvent, type ReactNode } from 'react'
import { Link, useBlocker, useNavigate, useParams } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { Clock, Eye, Lightbulb, Save, Trash2, TriangleAlert, X } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { eduOps, eduOpsKeys, type AcademyLesson, type AcademyLessonInput, type Difficulty, type EduProduct } from '@owletly/sdk/modules/edu'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import {
  Button,
  Card,
  CardBody,
  CardHeader,
  ConfirmDialog,
  DateTime,
  Dialog,
  Drawer,
  EmptyState,
  Field,
  Input,
  PageContainer,
  PageHeader,
  Select,
  Skeleton,
  SuccessBurst,
  TabList,
  Tabs,
  Textarea,
  Tooltip,
  buttonClass,
  cn,
  useToast,
} from '@owletly/ui'
import { Markdown } from '@owletly/ui/markdown'
import { PageSkeleton, ProblemNotice } from '../../components/QueryState'
import { NO_PERMISSION, useCan } from '../../lib/access'
import {
  DIFFICULTIES,
  EDU_PRODUCTS,
  LIMITS,
  SUGGESTED_CONTEXTS,
  draftOf,
  lessonPatch,
  parseContexts,
  suggestedMinutes,
  validateLesson,
  type FieldErrors,
  type LessonDraft,
} from '../../lib/academy'
import { plural } from '../../lib/format'
import { LessonPreview } from './LessonPreview'
import { QuizBuilder } from './QuizBuilder'
import { AcademyCrumbs, Bn, EDU_STYLE, ProductTag, StatusBadge, serverFieldErrors, useAcademyRefresh } from './parts'

/**
 * The lesson editor: the lesson's facts (product, level, minutes, screens), its titles and summaries and the markdown
 * body in Bangla and English side by side (write, preview, or both), the quiz builder, publish / unpublish and a
 * preview of the lesson as a workspace member sees it. PATCH sends only what changed; Ctrl+S saves.
 */
export function LessonEditorPage() {
  const { lid = '' } = useParams()
  const q = useOwletlyQuery(eduOpsKeys.lesson(lid), (c, { signal }) => eduOps.getLesson(c, lid, { signal }))
  if (q.isError && q.error instanceof ProblemError && (q.error.status === 404 || q.error.status === 400)) {
    return (
      <PageContainer width="narrow">
        <EmptyState
          size="lg"
          title="This lesson is not in the academy"
          description="It may have been deleted."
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
            <PageHeader crumbs={<AcademyCrumbs>Lesson</AcademyCrumbs>} title={<Skeleton className="h-8 w-80" />} />
            <PageSkeleton tiles={0} />
          </>
        ) : !q.data ? (
          <ProblemNotice error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} />
        ) : (
          <Editor lesson={q.data} />
        )}
      </div>
    </PageContainer>
  )
}

type BodyView = 'write' | 'split' | 'preview'

function Editor({ lesson }: { lesson: AcademyLesson }) {
  const can = useCan()
  const canWrite = can('ops.edu.manage')
  const navigate = useNavigate()
  const qc = useQueryClient()
  const { toast } = useToast()
  const refresh = useAcademyRefresh()
  const course = useOwletlyQuery(eduOpsKeys.course(lesson.course_id), (c, { signal }) => eduOps.getCourse(c, lesson.course_id, { signal }), { staleTime: 30_000 })

  const [base, setBase] = useState<LessonDraft>(() => draftOf(lesson))
  const [draft, setDraft] = useState<LessonDraft>(() => draftOf(lesson))
  const [showErrors, setShowErrors] = useState(false)
  const [previewing, setPreviewing] = useState(false)
  const [deleting, setDeleting] = useState(false)
  const [burst, setBurst] = useState(0)
  const [view, setView] = useState<BodyView>('write')

  const patch = useMemo(() => lessonPatch(base, draft), [base, draft])
  const dirty = Object.keys(patch).length > 0
  const clientErrors = useMemo(() => validateLesson(draft), [draft])

  // the server copy changed (a save here, or another operator): take it, keeping unsaved edits (adjusting state
  // while rendering, React's pattern for state derived from props)
  const [seen, setSeen] = useState(lesson.updated_at)
  if (lesson.updated_at !== seen) {
    setSeen(lesson.updated_at)
    const next = draftOf(lesson)
    setBase(next)
    if (!dirty) setDraft(next)
  }

  const save = useOwletlyMutation((c, input: AcademyLessonInput) => eduOps.updateLesson(c, lesson.id, input), {
    onSuccess: (l, input) => {
      qc.setQueryData(eduOpsKeys.lesson(l.id), l)
      const next = draftOf(l)
      setBase(next)
      setDraft(next)
      setShowErrors(false)
      refresh()
      if (input.status === 'published' && lesson.status !== 'published') {
        setBurst((b) => b + 1)
        toast({ tone: 'ok', title: 'Lesson published', description: course.data?.course.status === 'published' ? 'Every workspace can take it now.' : 'It reaches workspaces once its course is published too.' })
      } else if (input.status === 'draft') {
        toast({ tone: 'neutral', title: 'Lesson unpublished', description: 'Workspaces no longer see it. Learners keep their progress.' })
      } else {
        toast({ tone: 'neutral', title: 'Lesson saved' })
      }
    },
  })
  const remove = useOwletlyMutation((c) => eduOps.deleteLesson(c, lesson.id))

  const fe: FieldErrors = { ...(showErrors ? clientErrors : {}), ...serverFieldErrors(save.error) }
  const errorCount = Object.keys(fe).length
  const set = <K extends keyof LessonDraft>(k: K, v: LessonDraft[K]) => setDraft((d) => ({ ...d, [k]: v }))

  const submit = (extra: AcademyLessonInput = {}) => {
    if (!canWrite) return
    if (Object.keys(clientErrors).length) {
      setShowErrors(true)
      toast({ tone: 'degraded', title: 'Some fields need a look', description: `${plural(Object.keys(clientErrors).length, 'problem')} to fix before saving.` })
      return
    }
    const input = { ...patch, ...extra }
    if (!Object.keys(input).length) return
    save.mutate(input)
  }
  const published = lesson.status === 'published'
  const togglePublish = () => submit({ status: published ? 'draft' : 'published' })

  // Ctrl / Cmd + S saves (no motion: a keyboard action)
  const onKeyDown = (e: KeyboardEvent) => {
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 's') {
      e.preventDefault()
      if (dirty) submit()
    }
  }

  // leaving with unsaved edits asks first (in-app navigation and closing the tab)
  const leaving = useRef(false)
  const blocker = useBlocker(({ currentLocation, nextLocation }) => !leaving.current && dirty && currentLocation.pathname !== nextLocation.pathname)
  useEffect(() => {
    if (!dirty) return
    const warn = (e: BeforeUnloadEvent) => e.preventDefault()
    window.addEventListener('beforeunload', warn)
    return () => window.removeEventListener('beforeunload', warn)
  }, [dirty])

  const courseData = course.data?.course
  return (
    <div onKeyDown={onKeyDown}>
      <PageHeader
        crumbs={
          <AcademyCrumbs>
            <Link to="/academy" className="hover:text-fg">
              Academy
            </Link>
            <span aria-hidden="true" className="text-fg-faint">
              /
            </span>
            <Link to={`/academy/courses/${lesson.course_id}`} className="max-w-64 truncate hover:text-fg">
              {courseData?.title_en ?? lesson.course_id.slice(0, 8)}
            </Link>
          </AcademyCrumbs>
        }
        title={draft.title_en || 'Untitled lesson'}
        description={draft.title_bn ? <Bn className="text-fg-muted">{draft.title_bn}</Bn> : undefined}
        meta={
          <>
            {burst ? (
              <SuccessBurst particlesOnly playKey={burst} product="edu">
                <StatusBadge status={lesson.status} />
              </SuccessBurst>
            ) : (
              <StatusBadge status={lesson.status} />
            )}
            <ProductTag product={draft.product} />
            <span className="inline-flex items-center gap-1 text-xs text-fg-subtle">
              <Clock className="size-3" aria-hidden="true" />
              {draft.minutes} min
            </span>
            <span className="text-xs text-fg-subtle">{draft.quiz.length ? plural(draft.quiz.length, 'quiz question') : 'No quiz'}</span>
            {published && courseData?.status === 'draft' ? <span className="text-xs text-degraded">Its course is a draft: workspaces do not see it yet</span> : null}
          </>
        }
        actions={
          <>
            <Button variant="ghost" icon={<Eye />} aria-label="Preview as merchant" onClick={() => setPreviewing(true)}>
              <span className="sm:hidden">Preview</span>
              <span className="hidden sm:inline">Preview as merchant</span>
            </Button>
            <Tooltip content={canWrite ? (published ? 'Workspaces stop seeing it; progress is kept' : 'Saves your changes and publishes') : NO_PERMISSION}>
              <Button variant="secondary" disabled={!canWrite} loading={save.isPending && save.variables?.status !== undefined} onClick={togglePublish}>
                {published ? 'Unpublish' : dirty ? 'Save and publish' : 'Publish'}
              </Button>
            </Tooltip>
            <Button variant="primary" icon={<Save />} disabled={!canWrite || !dirty} loading={save.isPending && save.variables?.status === undefined} onClick={() => submit()}>
              Save
            </Button>
          </>
        }
      />

      {errorCount ? (
        <p role="alert" className="mb-6 flex items-start gap-2 rounded-lg border border-down/30 bg-down/6 px-4 py-3 text-sm text-fg">
          <TriangleAlert className="mt-0.5 size-4 shrink-0 text-down" aria-hidden="true" />
          {plural(errorCount, 'field needs', 'fields need')} a look before this lesson can be saved. They are marked below.
        </p>
      ) : save.error && !(save.error instanceof ProblemError && save.error.errors.length) ? (
        <ProblemNotice error={save.error} className="mb-6" />
      ) : null}

      <fieldset disabled={!canWrite} className="flex min-w-0 flex-col gap-6">
        <Card>
          <CardHeader title="About this lesson" description="What it teaches, for whom, how long it takes and where it shows up as a tip." />
          <CardBody className="grid gap-4 md:grid-cols-2 xl:grid-cols-4">
            <Field label="Product" error={fe.product} help={EDU_PRODUCTS.find((p) => p.value === draft.product)?.hint}>
              <Select value={draft.product} onChange={(e) => set('product', e.target.value as EduProduct)} options={EDU_PRODUCTS.map((p) => ({ value: p.value, label: p.label }))} />
            </Field>
            <Field label="Level" error={fe.difficulty}>
              <Select value={draft.difficulty} onChange={(e) => set('difficulty', e.target.value as Difficulty)} options={DIFFICULTIES} />
            </Field>
            <MinutesField draft={draft} error={fe.minutes} onChange={(m) => set('minutes', m)} />
            <Field label="Slug" error={fe.slug} help="Unique across the academy.">
              <Input className="font-mono" value={draft.slug} onChange={(e) => set('slug', e.target.value.toLowerCase())} />
            </Field>
            <div className="md:col-span-2 xl:col-span-4">
              <ContextsField value={draft.contexts} error={fe.contexts} onChange={(c) => set('contexts', c)} />
            </div>
          </CardBody>
        </Card>

        <Card>
          <CardHeader title="Title and summary" description="Bangla first: most learners read it. Both languages are required." />
          <CardBody className="grid gap-4 md:grid-cols-2">
            <Field label="Title in Bangla" required error={fe.title_bn}>
              <Input lang="bn" className="font-bengali" value={draft.title_bn} maxLength={LIMITS.title} onChange={(e) => set('title_bn', e.target.value)} />
            </Field>
            <Field label="Title in English" required error={fe.title_en}>
              <Input value={draft.title_en} maxLength={LIMITS.title} onChange={(e) => set('title_en', e.target.value)} />
            </Field>
            <Field label="Summary in Bangla" error={fe.summary_bn} help="One sentence on the course page and in tips.">
              <Textarea lang="bn" className="font-bengali" rows={2} value={draft.summary_bn} maxLength={LIMITS.summary} onChange={(e) => set('summary_bn', e.target.value)} />
            </Field>
            <Field label="Summary in English" error={fe.summary_en} help="One sentence on the course page and in tips.">
              <Textarea rows={2} value={draft.summary_en} maxLength={LIMITS.summary} onChange={(e) => set('summary_en', e.target.value)} />
            </Field>
          </CardBody>
        </Card>

        <section aria-labelledby="body-h" className="rounded-lg border border-line bg-surface">
          <Tabs value={view} onValueChange={(v) => setView(v as BodyView)}>
            <div className="flex flex-wrap items-end justify-between gap-x-6 gap-y-2 px-5 pt-4">
              <div className="pb-3">
                <h2 id="body-h" className="font-display text-md font-medium text-fg">
                  The lesson
                </h2>
                <p className="mt-0.5 text-sm text-fg-muted">
                  Markdown: <code className="font-mono text-xs">## heading</code>, <code className="font-mono text-xs">**bold**</code>, <code className="font-mono text-xs">- list</code>,{' '}
                  <code className="font-mono text-xs">[link](https://…)</code>. Write both languages; compare them side by side.
                </p>
              </div>
              <TabList
                aria-label="How to show the lesson text"
                items={[
                  { value: 'write', label: 'Write' },
                  { value: 'split', label: 'Write and preview' },
                  { value: 'preview', label: 'Preview' },
                ]}
              />
            </div>
            <div className="border-t border-line">
              <BodyEditor view={view} draft={draft} errors={fe} onChange={set} />
            </div>
          </Tabs>
        </section>

        <section aria-labelledby="quiz-h">
          <div className="mb-3 flex flex-wrap items-end justify-between gap-x-4 gap-y-1">
            <div>
              <h2 id="quiz-h" className="font-display text-lg font-medium text-fg">
                Quiz
              </h2>
              <p className="mt-0.5 text-sm text-fg-muted">Graded on the server; the answers never reach a workspace. Passing it completes the lesson.</p>
            </div>
          </div>
          <QuizBuilder quiz={draft.quiz} onChange={(qz) => set('quiz', qz)} errors={fe} disabled={!canWrite} />
        </section>
      </fieldset>

      <div className="mt-10 flex flex-wrap items-center justify-between gap-4 border-t border-line pt-6">
        <p className="text-xs text-fg-subtle">
          {dirty ? (
            <span className="font-medium text-fg">Unsaved changes. Ctrl+S saves.</span>
          ) : (
            <>
              Saved <DateTime value={lesson.updated_at} format="relative" /> by {lesson.updated_by || 'unknown'}
              {lesson.source === 'starter' ? '. A starter lesson: restoring the starter text in the academy would replace these words.' : ''}
            </>
          )}
        </p>
        <Tooltip content={canWrite ? 'Refused once learners have started it: unpublish instead' : NO_PERMISSION}>
          <Button variant="ghost" icon={<Trash2 />} disabled={!canWrite} onClick={() => setDeleting(true)}>
            Delete lesson
          </Button>
        </Tooltip>
      </div>

      <Drawer open={previewing} onClose={() => setPreviewing(false)} width={600} title="Preview as merchant" description={dirty ? 'Showing your unsaved changes.' : undefined}>
        <div className="p-5 sm:p-6" style={EDU_STYLE}>
          <LessonPreview draft={draft} courseTitle={courseData ? { en: courseData.title_en, bn: courseData.title_bn } : undefined} />
        </div>
      </Drawer>

      <ConfirmDialog
        open={deleting}
        onClose={() => setDeleting(false)}
        tone="danger"
        title={`Delete “${lesson.title_en}”?`}
        description="The lesson is removed for good. If any learner has started it this is refused: unpublish it instead, and their progress stays."
        requireText={lesson.slug}
        confirmLabel="Delete lesson"
        onConfirm={async () => {
          try {
            await remove.mutateAsync()
          } catch (e) {
            if (e instanceof ProblemError && e.is('has_progress')) throw new Error('Learners have started this lesson, so it cannot be deleted. Unpublish it instead: their progress stays.', { cause: e })
            throw e
          }
          qc.removeQueries({ queryKey: eduOpsKeys.lesson(lesson.id) })
          refresh()
          toast({ tone: 'neutral', title: 'Lesson deleted', description: lesson.title_en })
          // nothing left to save: leave without the unsaved-changes question
          leaving.current = true
          navigate(`/academy/courses/${lesson.course_id}`, { replace: true })
        }}
      />

      <Dialog
        open={blocker.state === 'blocked'}
        onClose={() => blocker.reset?.()}
        size="sm"
        title="Leave without saving?"
        description={`${plural(Object.keys(patch).length, 'field has', 'fields have')} unsaved changes. They are lost if you leave.`}
        footer={
          <>
            <Button variant="ghost" onClick={() => blocker.proceed?.()}>
              Leave and lose them
            </Button>
            <Button variant="primary" onClick={() => blocker.reset?.()}>
              Keep editing
            </Button>
          </>
        }
      />
    </div>
  )
}

/**
 * Minutes (1-120): the time to read the lesson and try it. When the English text alone takes longer to read (≈180 words a
 * minute) than the minutes set, it offers the reading time instead.
 */
function MinutesField({ draft, error, onChange }: { draft: LessonDraft; error?: string; onChange: (m: number) => void }) {
  const suggestion = suggestedMinutes(draft.body_en)
  return (
    <Field
      label="Minutes"
      error={error}
      help={
        Number.isFinite(draft.minutes) && suggestion > draft.minutes ? (
          <button type="button" className="underline underline-offset-2 hover:text-fg" onClick={() => onChange(suggestion)}>
            Reading alone takes about {suggestion} min. Use it
          </button>
        ) : (
          'To read it and try it. Lessons take 3 to 7.'
        )
      }
    >
      <Input type="number" inputMode="numeric" min={LIMITS.minutes.min} max={LIMITS.minutes.max} value={Number.isFinite(draft.minutes) ? draft.minutes : ''} onChange={(e) => onChange(e.target.value === '' ? Number.NaN : Math.round(Number(e.target.value)))} />
    </Field>
  )
}

/** The screens where the lesson appears as a tip: chips, a free-text input and the console's known screens. */
function ContextsField({ value, onChange, error }: { value: string[]; onChange: (v: string[]) => void; error?: string }) {
  const [text, setText] = useState('')
  const add = (raw: string) => {
    const next = [...value]
    for (const c of parseContexts(raw)) if (!next.includes(c)) next.push(c)
    onChange(next.slice(0, LIMITS.contexts))
    setText('')
  }
  const suggestions = SUGGESTED_CONTEXTS.filter((c) => !value.includes(c))
  return (
    <Field label="Shown as a tip on" error={error} help="Screen ids of the merchant console. Unread lessons tagged with a screen appear there as tips (at most 3).">
      <div className="flex flex-col gap-2">
        <div className="flex min-h-8.5 flex-wrap items-center gap-1.5 rounded-md border border-line-strong bg-surface px-2 py-1 focus-within:border-accent focus-within:ring-3 focus-within:ring-accent/20">
          {value.map((c) => (
            <span key={c} className="inline-flex h-6 items-center gap-1 rounded-full bg-product-soft pl-2.5 pr-1 font-mono text-xs text-fg">
              {c}
              <button type="button" aria-label={`Remove ${c}`} onClick={() => onChange(value.filter((x) => x !== c))} className="grid size-4.5 place-items-center rounded-full text-fg-muted hover:bg-fg/10 hover:text-fg">
                <X className="size-3" aria-hidden="true" />
              </button>
            </span>
          ))}
          <input
            aria-label="Add a screen"
            value={text}
            placeholder={value.length ? '' : 'inbox, orders…'}
            onChange={(e) => {
              const v = e.target.value
              if (/[\s,]$/.test(v)) add(v)
              else setText(v)
            }}
            onKeyDown={(e) => {
              if (e.key === 'Enter') {
                e.preventDefault()
                if (text.trim()) add(text)
              } else if (e.key === 'Backspace' && !text && value.length) onChange(value.slice(0, -1))
            }}
            onBlur={() => text.trim() && add(text)}
            className="h-6 min-w-24 flex-1 bg-transparent font-mono text-xs text-fg outline-none placeholder:text-fg-faint"
          />
        </div>
        {suggestions.length ? (
          <div className="flex flex-wrap items-center gap-1.5">
            <Lightbulb className="size-3.5 text-fg-subtle" aria-hidden="true" />
            {suggestions.slice(0, 10).map((c) => (
              <button
                key={c}
                type="button"
                onClick={() => add(c)}
                className="owl-press h-6 rounded-full border border-dashed border-line-strong px-2 font-mono text-2xs text-fg-muted hover:border-fg-faint hover:text-fg"
              >
                + {c}
              </button>
            ))}
          </div>
        ) : null}
      </div>
    </Field>
  )
}

/** Bangla and English side by side: two editors, two previews, or each editor over its live preview. */
function BodyEditor({ view, draft, errors, onChange }: { view: BodyView; draft: LessonDraft; errors: FieldErrors; onChange: <K extends keyof LessonDraft>(k: K, v: LessonDraft[K]) => void }) {
  const bn = useDeferredValue(draft.body_bn)
  const en = useDeferredValue(draft.body_en)
  const column = (lang: 'bn' | 'en', label: string, value: string, deferred: string, error?: string) => (
    <div className="flex min-w-0 flex-col">
      <div className="flex items-baseline justify-between gap-3 px-5 pb-2 pt-4">
        <p className="text-sm font-medium text-fg">{label}</p>
        <p className={cn('text-xs tabular-nums', value.length > LIMITS.body ? 'text-down' : 'text-fg-subtle')}>
          {value.length.toLocaleString('en-US')} / {LIMITS.body.toLocaleString('en-US')}
        </p>
      </div>
      {view !== 'preview' ? (
        <div className="px-5">
          <Textarea
            lang={lang}
            aria-label={`Lesson text in ${lang === 'bn' ? 'Bangla' : 'English'} (markdown)`}
            aria-invalid={Boolean(error) || undefined}
            rows={view === 'split' ? 12 : 22}
            value={value}
            onChange={(e) => onChange(lang === 'bn' ? 'body_bn' : 'body_en', e.target.value)}
            className={cn('resize-y py-2.5 text-sm leading-6', lang === 'bn' && 'font-bengali')}
          />
          {error ? <p className="mt-1.5 text-xs text-down">{error}</p> : null}
        </div>
      ) : null}
      {view !== 'write' ? (
        <PreviewPane lang={lang} empty={!deferred.trim()} className={view === 'split' ? 'mt-3' : ''}>
          <Markdown mermaid={false} headingOffset={1}>
            {deferred}
          </Markdown>
        </PreviewPane>
      ) : null}
      <div className="h-5" />
    </div>
  )
  return (
    <div className="grid divide-y divide-line lg:grid-cols-2 lg:divide-x lg:divide-y-0">
      {column('bn', 'বাংলা · Bangla', draft.body_bn, bn, errors.body_bn)}
      {column('en', 'English', draft.body_en, en, errors.body_en)}
    </div>
  )
}

function PreviewPane({ lang, empty, className, children }: { lang: 'bn' | 'en'; empty: boolean; className?: string; children: ReactNode }) {
  return (
    <div lang={lang} className={cn('mx-5 min-h-40 rounded-md border border-dashed border-line bg-bg/40 px-4 py-4', lang === 'bn' && 'font-bengali', className)}>
      {empty ? <p className="text-sm text-fg-subtle">Nothing written yet.</p> : children}
    </div>
  )
}
