import { useEffect, useReducer, useRef, useState, type ReactNode } from 'react'
import { Link, useParams } from 'react-router'
import { ArrowLeft, ArrowRight, Check, Clock, RotateCw } from 'lucide-react'
import { type CompleteResult, type EduLanguage, type Lesson, type LessonSummary } from '@owletly/sdk/modules/edu'
import { Markdown, type MarkdownLinkProps } from '@owletly/ui/markdown'
import { Button, EmptyState, OwlLoader, PageContainer, SuccessBurst, buttonClass, cn, prefersReducedMotion } from '@owletly/ui'
import { productStyle } from '../../../shell/productStyle'
import { LessonStep, ProductName, T, difficultyLabel } from '../components/CourseCard'
import { LanguageToggle } from '../components/LanguageToggle'
import { Quiz } from '../components/Quiz'
import { EDU_COPY, minutesLabel, useEduLanguage, pick } from '../lib/lang'
import { brandProduct, lessonAfter } from '../lib/progress'
import { eduProblem } from '../lib/problem'
import { initialQuiz, quizReducer } from '../lib/quiz'
import { useCompleteLesson, useCourse, useCourses, useInvalidateEdu, useLesson, useStartLesson, useSubmitQuiz } from '../lib/queries'

const COPY = {
  en: {
    academy: 'Academy',
    read: 'read',
    markDone: 'Mark lesson as done',
    markDoneHint: 'Done reading? Mark it to keep your streak and move on.',
    doneTitle: 'Lesson done.',
    doneNext: (title: string, minutes: string) => `Next: ${title} (${minutes}).`,
    courseDone: 'Course complete. Every lesson in this course is done.',
    nextBtn: 'Next lesson',
    backToCourse: 'Back to the course',
    alreadyDone: 'You have completed this lesson.',
    prev: 'Previous',
    next: 'Next',
    outline: 'In this course',
  },
  bn: {
    academy: 'একাডেমি',
    read: 'পড়া',
    markDone: 'পাঠ শেষ হিসেবে চিহ্নিত করুন',
    markDoneHint: 'পড়া শেষ? চিহ্নিত করুন, ধারা চালু থাকবে আর পরের পাঠে যাবেন।',
    doneTitle: 'পাঠ শেষ।',
    doneNext: (title: string, minutes: string) => `এরপর: ${title} (${minutes})।`,
    courseDone: 'কোর্স শেষ। এই কোর্সের সব পাঠ শেষ হয়েছে।',
    nextBtn: 'পরের পাঠ',
    backToCourse: 'কোর্সে ফিরে যান',
    alreadyDone: 'এই পাঠটি আপনি শেষ করেছেন।',
    prev: 'আগের',
    next: 'পরের',
    outline: 'এই কোর্সে',
  },
} as const

/** Previous / next lesson: quiet links whose long titles truncate instead of widening a phone screen. */
const STEP_LINK =
  'owl-press inline-flex min-w-0 max-w-full items-center gap-2 rounded-md px-2.5 py-2 font-medium text-fg-muted outline-none transition-colors duration-150 hover:bg-surface-2 hover:text-fg focus-visible:ring-2 focus-visible:ring-focus'

/** Internal links in lesson bodies ("/stock/products") open in the console; everything else stays an <a>. */
function LessonLink({ href, className, children }: MarkdownLinkProps) {
  if (href.startsWith('/') && !href.startsWith('//')) {
    return (
      <Link to={href} className={className}>
        {children}
      </Link>
    )
  }
  return (
    <a href={href} className={className}>
      {children}
    </a>
  )
}

/** The lesson player: markdown in bn or en, the time it takes, a quiz with instant feedback, then the next lesson. */
export function Component() {
  const { lessonRef } = useParams()
  const lesson = useLesson(lessonRef)
  const courses = useCourses()
  const fallback: EduLanguage = courses.data?.settings.default_language ?? 'en'
  const [lang, setLang] = useEduLanguage(fallback)

  if (lesson.isPending) {
    return (
      <PageContainer>
        <OwlLoader product="edu" label="Opening the lesson…" />
      </PageContainer>
    )
  }
  if (lesson.isError) {
    return (
      <PageContainer width="narrow">
        <EmptyState
          size="lg"
          mood="static"
          title="This lesson did not open"
          description={eduProblem(lesson.error)}
          action={
            <>
              <Button icon={<RotateCw />} onClick={() => lesson.refetch()}>
                Try again
              </Button>
              <Link to="/edu" className={buttonClass({ variant: 'ghost' })}>
                Back to the academy
              </Link>
            </>
          }
        />
      </PageContainer>
    )
  }
  // keyed: a new lesson starts with a fresh quiz and no celebration
  return <Player key={lesson.data.id} lesson={lesson.data} lang={lang} setLang={setLang} quizPass={courses.data?.settings.quiz_pass_percent ?? 60} />
}

function Player({ lesson, lang, setLang, quizPass }: { lesson: Lesson; lang: EduLanguage; setLang: (l: EduLanguage) => void; quizPass: number }) {
  const t = COPY[lang]
  const course = useCourse(lesson.course_slug)
  const invalidate = useInvalidateEdu()
  const start = useStartLesson()
  const complete = useCompleteLesson()
  const submit = useSubmitQuiz()
  const [quiz, dispatch] = useReducer(quizReducer, initialQuiz)
  const [celebrate, setCelebrate] = useState<{ courseCompleted: boolean } | null>(null)
  const started = useRef(false)

  // Opening a lesson counts as a learning day (idempotent on the server); once per visit.
  useEffect(() => {
    if (started.current || lesson.progress) return
    started.current = true
    start.mutate(lesson.id)
  }, [lesson.id, lesson.progress, start])

  const alreadyDone = lesson.progress?.status === 'completed' && !celebrate
  const next: LessonSummary | undefined = lessonAfter(course.data, lesson.id)
  const prev = course.data ? [...course.data.lesson_list].sort((a, b) => a.position - b.position).find((_, i, list) => list[i + 1]?.id === lesson.id) : undefined
  const nextRef = next?.slug ?? lesson.next_lesson_id ?? undefined
  const prevRef = prev?.slug ?? lesson.prev_lesson_id ?? undefined
  const body = pick(lesson, 'body', lang)
  const hasQuiz = lesson.quiz.length > 0

  const onDone = (res: Pick<CompleteResult, 'course_completed'>) => {
    setCelebrate({ courseCompleted: res.course_completed })
    void invalidate()
  }

  const backToCourse = (
    <Link
      to={`/edu/courses/${encodeURIComponent(lesson.course_slug)}`}
      className="inline-flex items-center gap-1.5 rounded-sm outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-focus"
    >
      <ArrowLeft className="size-3.5" aria-hidden="true" />
      <T lang={lang}>{course.data ? pick(course.data, 'title', lang) : t.academy}</T>
    </Link>
  )

  return (
    <div style={productStyle(brandProduct(lesson.product))} className="min-h-full">
      <PageContainer width="wide">
        <div className="grid gap-8 lg:grid-cols-[minmax(0,1fr)_280px]">
          <article className="min-w-0">
            <header className="flex flex-col gap-4 pb-6">
              <div className="flex items-center gap-1.5 text-sm text-fg-subtle">{backToCourse}</div>
              <div className="flex flex-wrap items-start justify-between gap-x-6 gap-y-3">
                <T lang={lang} as="h1" className="min-w-0 max-w-[30ch] font-display text-2xl font-semibold text-fg sm:text-[28px] sm:leading-9">
                  {pick(lesson, 'title', lang)}
                </T>
                <LanguageToggle value={lang} onChange={setLang} />
              </div>
              <p className="flex flex-wrap items-center gap-x-4 gap-y-1 text-sm text-fg-muted">
                <span className="inline-flex items-center gap-1.5">
                  <Clock className="size-3.5" aria-hidden="true" />
                  <T lang={lang}>
                    {minutesLabel(lesson.minutes, lang)} {t.read}
                  </T>
                </span>
                <T lang={lang}>{difficultyLabel(lesson.difficulty, lang)}</T>
                {hasQuiz ? <T lang={lang}>{EDU_COPY[lang].quiz}</T> : null}
                <ProductName product={lesson.product} />
                {alreadyDone ? (
                  <span className="inline-flex items-center gap-1 font-medium text-ok">
                    <Check className="size-3.5" strokeWidth={2.5} aria-hidden="true" />
                    <T lang={lang}>{EDU_COPY[lang].completed}</T>
                  </span>
                ) : null}
              </p>
            </header>

            <div lang={lang} className={cn('max-w-[68ch] text-[15px] leading-7 text-fg', lang === 'bn' && 'font-bengali leading-8')}>
              <Markdown headingOffset={1} linkComponent={LessonLink} mermaid={false}>
                {body}
              </Markdown>
            </div>

            <div className="mt-10 flex max-w-[68ch] flex-col gap-6">
              {/* the graded quiz stays on screen under the celebration, so the explanations can still be read */}
              {hasQuiz && !alreadyDone ? (
                <Quiz
                  quiz={lesson.quiz}
                  state={quiz}
                  dispatch={dispatch}
                  passPercent={quizPass}
                  lang={lang}
                  submitting={submit.isPending}
                  error={submit.error ? eduProblem(submit.error) : null}
                  onSubmit={() =>
                    submit.mutate(
                      { ref: lesson.id, answers: quiz.answers },
                      {
                        onSuccess: (res) => {
                          dispatch({ type: 'graded', result: res })
                          if (res.lesson_completed || res.passed) onDone(res)
                        },
                      },
                    )
                  }
                />
              ) : null}

              {celebrate ? (
                <Celebration lang={lang} next={next} nextRef={nextRef} courseCompleted={celebrate.courseCompleted} courseSlug={lesson.course_slug} />
              ) : alreadyDone ? (
                <Quiet lang={lang}>
                  <Check className="size-4 text-ok" strokeWidth={2.5} aria-hidden="true" />
                  <T lang={lang} className="flex-1">
                    {t.alreadyDone}
                  </T>
                </Quiet>
              ) : !hasQuiz ? (
                <div className="flex flex-wrap items-center gap-3 rounded-xl border border-line bg-surface p-5">
                  <T lang={lang} as="p" className="min-w-0 flex-1 text-sm text-fg-muted">
                    {t.markDoneHint}
                  </T>
                  <Button
                    variant="primary"
                    icon={<Check />}
                    loading={complete.isPending}
                    className={cn(lang === 'bn' && 'font-bengali')}
                    onClick={() => complete.mutate(lesson.id, { onSuccess: onDone })}
                  >
                    {t.markDone}
                  </Button>
                  {complete.error ? (
                    <p role="alert" className="w-full text-sm text-down">
                      {eduProblem(complete.error)}
                    </p>
                  ) : null}
                </div>
              ) : null}

              <nav aria-label="Lessons" className="grid grid-cols-2 gap-3 border-t border-line pt-4 text-sm">
                {prevRef ? (
                  <Link to={`/edu/lessons/${encodeURIComponent(prevRef)}`} className={cn(STEP_LINK, 'justify-self-start', lang === 'bn' && 'font-bengali')}>
                    <ArrowLeft className="size-4 shrink-0" aria-hidden="true" />
                    <span className="min-w-0 truncate">{prev ? pick(prev, 'title', lang) : t.prev}</span>
                  </Link>
                ) : (
                  <span />
                )}
                {nextRef && !celebrate ? (
                  <Link to={`/edu/lessons/${encodeURIComponent(nextRef)}`} className={cn(STEP_LINK, 'justify-self-end text-right', lang === 'bn' && 'font-bengali')}>
                    <span className="min-w-0 truncate">{next ? pick(next, 'title', lang) : t.next}</span>
                    <ArrowRight className="size-4 shrink-0" aria-hidden="true" />
                  </Link>
                ) : null}
              </nav>
            </div>
          </article>

          <aside aria-label={t.outline} className="hidden self-start lg:sticky lg:top-[calc(var(--topbar-h)+1.5rem)] lg:block">
            <T lang={lang} as="h2" className="mb-2 px-2 text-xs font-medium text-fg-subtle">
              {t.outline}
            </T>
            {course.data ? (
              <ol className="flex flex-col gap-0.5">
                {[...course.data.lesson_list]
                  .sort((a, b) => a.position - b.position)
                  .map((l, i) => (
                    <li key={l.id}>
                      <LessonStep lesson={l.id === lesson.id && celebrate ? { ...l, status: 'completed' } : l} index={i} lang={lang} current={l.id === lesson.id} compact />
                    </li>
                  ))}
              </ol>
            ) : null}
          </aside>
        </div>
      </PageContainer>
    </div>
  )
}

function Quiet({ children }: { lang: EduLanguage; children: ReactNode }) {
  return <div className="flex items-center gap-2.5 rounded-xl border border-line bg-surface px-5 py-4 text-sm text-fg-muted">{children}</div>
}

/**
 * The lesson-complete moment: the owlEDU owl hops once with a puff of feathers and sparkles, and the next lesson is
 * offered with its length (brand §8.3). Rare and earned, so it gets the delight; reduced motion keeps a still,
 * smiling owl.
 */
function Celebration({
  lang,
  next,
  nextRef,
  courseCompleted,
  courseSlug,
}: {
  lang: EduLanguage
  next: LessonSummary | undefined
  nextRef: string | undefined
  courseCompleted: boolean
  courseSlug: string
}) {
  const t = COPY[lang]
  const nextBtn = useRef<HTMLAnchorElement>(null)
  const panel = useRef<HTMLElement>(null)
  // bring the moment into view (a quick glide, instant under reduced motion), then put focus on the next step so
  // keyboard readers can continue at once
  useEffect(() => {
    panel.current?.scrollIntoView({ block: 'nearest', behavior: prefersReducedMotion() ? 'auto' : 'smooth' })
    nextBtn.current?.focus({ preventScroll: true })
  }, [])
  return (
    <section ref={panel} aria-label={t.doneTitle} className="edu-celebrate flex scroll-mb-6 flex-col items-center gap-4 rounded-xl border border-ok/30 bg-surface px-5 py-7 text-center sm:flex-row sm:text-left">
      <SuccessBurst product="edu" size={64} label={courseCompleted ? t.courseDone : t.doneTitle} className="shrink-0 sm:mx-3" />
      <div className="min-w-0 flex-1">
        <T lang={lang} as="p" className="font-display text-lg font-semibold text-fg">
          {courseCompleted ? t.courseDone : t.doneTitle}
        </T>
        {next ? (
          <T lang={lang} as="p" className="mt-1 text-sm text-fg-muted">
            {t.doneNext(pick(next, 'title', lang), minutesLabel(next.minutes, lang))}
          </T>
        ) : null}
      </div>
      {nextRef ? (
        <Link ref={nextBtn} to={`/edu/lessons/${encodeURIComponent(nextRef)}`} className={cn(buttonClass({ variant: 'primary' }), lang === 'bn' && 'font-bengali')}>
          {t.nextBtn}
          <ArrowRight aria-hidden="true" />
        </Link>
      ) : (
        <Link ref={nextBtn} to={`/edu/courses/${encodeURIComponent(courseSlug)}`} className={cn(buttonClass({ variant: 'secondary' }), lang === 'bn' && 'font-bengali')}>
          {t.backToCourse}
        </Link>
      )}
    </section>
  )
}
