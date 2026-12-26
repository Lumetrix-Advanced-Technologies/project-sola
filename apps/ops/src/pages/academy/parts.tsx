import { useState, type CSSProperties, type ReactNode, type RefObject } from 'react'
import { Link, useNavigate } from 'react-router'
import { useQueryClient, type UseQueryResult } from '@tanstack/react-query'
import { CircleDashed, CircleCheck } from 'lucide-react'
import { ProblemError, type OwletlyClient } from '@owletly/sdk'
import { eduOps, eduOpsKeys, type AcademyCourse, type AcademyCourseInput, type ContentStatus, type Difficulty, type EduProduct } from '@owletly/sdk/modules/edu'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { Badge, Button, Dialog, EmptyState, Field, Input, OwlDot, PageContainer, PageHeader, Select, Skeleton, Textarea, Wordmark, buttonClass, cn, markColor, useToast } from '@owletly/ui'
import { PageSkeleton, ProblemNotice } from '../../components/QueryState'
import { DIFFICULTIES, EDU_PRODUCTS, LIMITS, SLUG_RE, brandOf, productLabel, reorderIds, slugFrom, suggestedMinutes } from '../../lib/academy'
import { useFlip } from '../../lib/useFlip'

/** The owlEDU colour for this section (theme aware), for bg-product / text-product inside the academy. */
export const EDU_STYLE = {
  '--product': markColor('edu'),
  '--color-product': markColor('edu'),
  '--color-product-soft': `color-mix(in oklab, ${markColor('edu')} 12%, transparent)`,
} as CSSProperties

/** Breadcrumb that names the product: owlEDU / Academy / … */
export function AcademyCrumbs({ children }: { children?: ReactNode }) {
  return (
    <>
      <Link to="/academy" className="inline-flex items-center rounded-sm outline-none hover:opacity-80 focus-visible:ring-2 focus-visible:ring-focus" aria-label="owlEDU academy">
        <Wordmark product="edu" size="xs" className="text-fg" />
      </Link>
      {children ? (
        <>
          <span aria-hidden="true" className="text-fg-faint">
            /
          </span>
          {children}
        </>
      ) : null}
    </>
  )
}

/** Bangla text: its own font, never letter-spaced (brand §5). */
export function Bn({ children, className }: { children: ReactNode; className?: string }) {
  return (
    <span lang="bn" className={cn('font-bengali', className)}>
      {children}
    </span>
  )
}

/** Which product a course or lesson teaches: the product's owl and its name (never the colour alone). */
export function ProductTag({ product, className }: { product: EduProduct; className?: string }) {
  return (
    <span className={cn('inline-flex items-center gap-1.5 text-xs text-fg-muted', className)}>
      <OwlDot size={12} color={markColor(brandOf(product))} />
      {productLabel(product)}
    </span>
  )
}

export function StatusBadge({ status }: { status: ContentStatus }) {
  return status === 'published' ? (
    <Badge tone="ok" icon={<CircleCheck />}>
      Published
    </Badge>
  ) : (
    <Badge icon={<CircleDashed />}>Draft</Badge>
  )
}

/**
 * A course's or a lesson's page: "not in the academy" for an id that is gone (404) or malformed (400), the header's
 * outline while it loads, the problem when it failed, and otherwise the page itself.
 */
export function AcademyItemFrame<T>({
  q,
  crumb,
  missing,
  missingText,
  titleWidth,
  children,
}: {
  q: UseQueryResult<T, ProblemError>
  crumb: string
  missing: string
  missingText: string
  titleWidth: string
  children: (data: T) => ReactNode
}) {
  if (q.isError && q.error instanceof ProblemError && (q.error.status === 404 || q.error.status === 400)) {
    return (
      <PageContainer width="narrow">
        <EmptyState
          size="lg"
          title={missing}
          description={missingText}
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
            <PageHeader crumbs={<AcademyCrumbs>{crumb}</AcademyCrumbs>} title={<Skeleton className={cn('h-8', titleWidth)} />} />
            <PageSkeleton tiles={0} />
          </>
        ) : !q.data ? (
          <ProblemNotice error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} />
        ) : (
          children(q.data)
        )}
      </div>
    </PageContainer>
  )
}

/**
 * A list the operator reorders with its up and down buttons: the new order shows at once (animated unless the keyboard
 * moved it), is saved, and falls back to the server's when the save fails.
 */
export function useReorder<T extends { id: string }>(items: T[], listRef: RefObject<HTMLElement | null>, saveOrder: (c: OwletlyClient, ids: string[]) => Promise<unknown>) {
  const [order, setOrder] = useState<string[] | null>(null)
  const { toast } = useToast()
  const refresh = useAcademyRefresh()
  const byId = new Map(items.map((x) => [x.id, x]))
  const shown = (order ?? items.map((x) => x.id)).map((id) => byId.get(id)).filter((x): x is T => Boolean(x))
  const capture = useFlip(listRef, shown.map((x) => x.id))
  const save = useOwletlyMutation(saveOrder, {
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
  return { shown, move, saving: save.isPending }
}

/** Invalidate everything authoring shows (lists, counts, the course and the stats). */
export function useAcademyRefresh() {
  const qc = useQueryClient()
  return () => void qc.invalidateQueries({ queryKey: eduOpsKeys.all })
}

/** Field errors from a 400 validation_failed, keyed by field path. */
export function serverFieldErrors(error: unknown): Record<string, string> {
  if (!(error instanceof ProblemError)) return {}
  return Object.fromEntries(error.errors.map((e) => [e.field, e.message]))
}

// ── new course ────────────────────────────────────────────────────────────────────────────────

interface CourseForm {
  product: EduProduct
  difficulty: Difficulty
  title_en: string
  title_bn: string
  summary_en: string
  summary_bn: string
  slug: string
}

const BLANK_COURSE: CourseForm = { product: 'erp', difficulty: 'beginner', title_en: '', title_bn: '', summary_en: '', summary_bn: '', slug: '' }

/** Create a course (a draft until published). The slug follows the English title until the author edits it. */
export function NewCourseDialog({ open, onClose }: { open: boolean; onClose: () => void }) {
  const navigate = useNavigate()
  const { toast } = useToast()
  const refresh = useAcademyRefresh()
  const [form, setForm] = useState<CourseForm>(BLANK_COURSE)
  const [slugEdited, setSlugEdited] = useState(false)
  const create = useOwletlyMutation((c, input: AcademyCourseInput) => eduOps.createCourse(c, input), {
    onSuccess: (course) => {
      refresh()
      toast({ tone: 'ok', title: 'Course created as a draft', description: 'Add its lessons, then publish it.' })
      onClose()
      setForm(BLANK_COURSE)
      setSlugEdited(false)
      navigate(`/academy/courses/${course.id}`)
    },
  })
  const fe = serverFieldErrors(create.error)
  const slug = slugEdited ? form.slug : slugFrom(form.title_en)
  const set = <K extends keyof CourseForm>(k: K, v: CourseForm[K]) => setForm((f) => ({ ...f, [k]: v }))
  const ready = form.title_en.trim() && form.title_bn.trim() && SLUG_RE.test(slug)
  const shown = ['product', 'difficulty', 'title_en', 'title_bn', 'summary_en', 'summary_bn', 'slug']

  return (
    <Dialog
      open={open}
      onClose={onClose}
      size="lg"
      title="New course"
      description="A course groups lessons about one product. It stays a draft, invisible to workspaces, until you publish it."
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" loading={create.isPending} disabled={!ready} onClick={() => create.mutate({ ...form, slug, status: 'draft' })}>
            Create course
          </Button>
        </>
      }
    >
      <form
        className="flex flex-col gap-4"
        onSubmit={(e) => {
          e.preventDefault()
          if (ready) create.mutate({ ...form, slug, status: 'draft' })
        }}
      >
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="Product" error={fe.product} help={EDU_PRODUCTS.find((p) => p.value === form.product)?.hint}>
            <Select value={form.product} onChange={(e) => set('product', e.target.value as EduProduct)} options={EDU_PRODUCTS.map((p) => ({ value: p.value, label: p.label }))} />
          </Field>
          <Field label="Level" error={fe.difficulty}>
            <Select value={form.difficulty} onChange={(e) => set('difficulty', e.target.value as Difficulty)} options={DIFFICULTIES} />
          </Field>
        </div>
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="Title in Bangla" required error={fe.title_bn}>
            <Input lang="bn" className="font-bengali" value={form.title_bn} maxLength={LIMITS.title} onChange={(e) => set('title_bn', e.target.value)} />
          </Field>
          <Field label="Title in English" required error={fe.title_en}>
            <Input value={form.title_en} maxLength={LIMITS.title} autoFocus onChange={(e) => set('title_en', e.target.value)} />
          </Field>
          <Field label="Summary in Bangla" error={fe.summary_bn}>
            <Textarea lang="bn" className="font-bengali" rows={2} value={form.summary_bn} maxLength={LIMITS.summary} onChange={(e) => set('summary_bn', e.target.value)} />
          </Field>
          <Field label="Summary in English" error={fe.summary_en}>
            <Textarea rows={2} value={form.summary_en} maxLength={LIMITS.summary} onChange={(e) => set('summary_en', e.target.value)} />
          </Field>
        </div>
        <Field label="Slug" help="The course's address in the academy. Lowercase letters, digits and dashes." error={fe.slug ?? (slug && !SLUG_RE.test(slug) ? 'Use 2-80 lowercase letters, digits and dashes' : undefined)}>
          <Input
            className="font-mono"
            value={slug}
            onChange={(e) => {
              setSlugEdited(true)
              set('slug', e.target.value.toLowerCase())
            }}
          />
        </Field>
        {create.error ? <ProblemNotice error={create.error} compact shownOnFields={shown} /> : null}
      </form>
    </Dialog>
  )
}

// ── new lesson ────────────────────────────────────────────────────────────────────────────────

/**
 * Create a lesson at the end of a course: the titles and a first paragraph in both languages are enough; the editor
 * takes it from there. It starts as a draft.
 */
export function NewLessonDialog({ course, open, onClose }: { course: AcademyCourse; open: boolean; onClose: () => void }) {
  const navigate = useNavigate()
  const { toast } = useToast()
  const refresh = useAcademyRefresh()
  const [titleEn, setTitleEn] = useState('')
  const [titleBn, setTitleBn] = useState('')
  const create = useOwletlyMutation(
    (c) =>
      eduOps.createLesson(c, course.id, {
        slug: slugFrom(titleEn),
        title_en: titleEn.trim(),
        title_bn: titleBn.trim(),
        body_en: `## ${titleEn.trim()}\n\nWrite the lesson here.`,
        body_bn: `## ${titleBn.trim()}\n\nএখানে পাঠটি লিখুন।`,
        minutes: suggestedMinutes(''),
        product: course.product,
        difficulty: course.difficulty,
      }),
    {
      onSuccess: (lesson) => {
        refresh()
        toast({ tone: 'ok', title: 'Lesson created as a draft', description: 'Write it in both languages, then publish it.' })
        onClose()
        setTitleEn('')
        setTitleBn('')
        navigate(`/academy/lessons/${lesson.id}`)
      },
    },
  )
  const fe = serverFieldErrors(create.error)
  const ready = titleEn.trim() && titleBn.trim() && SLUG_RE.test(slugFrom(titleEn))
  return (
    <Dialog
      open={open}
      onClose={onClose}
      title="New lesson"
      description={`Added at the end of “${course.title_en}” as a draft. Lessons take 3 to 7 minutes.`}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" loading={create.isPending} disabled={!ready} onClick={() => create.mutate()}>
            Create and write
          </Button>
        </>
      }
    >
      <form
        className="flex flex-col gap-4"
        onSubmit={(e) => {
          e.preventDefault()
          if (ready) create.mutate()
        }}
      >
        <Field label="Title in Bangla" required error={fe.title_bn}>
          <Input lang="bn" className="font-bengali" value={titleBn} maxLength={LIMITS.title} onChange={(e) => setTitleBn(e.target.value)} />
        </Field>
        <Field label="Title in English" required error={fe.title_en ?? fe.slug} help={titleEn ? `Slug: ${slugFrom(titleEn) || '—'}` : undefined}>
          <Input value={titleEn} maxLength={LIMITS.title} autoFocus onChange={(e) => setTitleEn(e.target.value)} />
        </Field>
        {create.error ? <ProblemNotice error={create.error} compact shownOnFields={['title_en', 'title_bn', 'slug']} /> : null}
      </form>
    </Dialog>
  )
}
