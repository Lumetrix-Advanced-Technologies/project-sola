import { Link, useParams } from 'react-router'
import { ArrowLeft, BookOpen, Check, RotateCw } from 'lucide-react'
import { type EduLanguage } from '@owletly/sdk/modules/edu'
import { Button, EmptyState, OwlLoader, PageContainer, PageHeader, buttonClass, cn } from '@owletly/ui'
import { productStyle } from '../../../shell/productStyle'
import { LessonStep, ProductName, T, difficultyLabel } from '../components/CourseCard'
import { LanguageToggle } from '../components/LanguageToggle'
import { ProgressRing } from '../components/ProgressRing'
import { EDU_COPY, bnDigits, minutesLabel, useEduLanguage, pick } from '../lib/lang'
import { brandProduct, courseAction, resumeLesson } from '../lib/progress'
import { eduProblem } from '../lib/problem'
import { useCourse, useCourses } from '../lib/queries'

/** A course: what it covers, the reader's progress and the numbered lesson outline. */
export function Component() {
  const { courseRef } = useParams()
  const course = useCourse(courseRef)
  const courses = useCourses()
  const fallback: EduLanguage = courses.data?.settings.default_language ?? 'en'
  const [lang, setLang] = useEduLanguage(fallback)
  const copy = EDU_COPY[lang]

  const back = (
    <Link to="/edu" className="inline-flex items-center gap-1.5 rounded-sm outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-focus">
      <ArrowLeft className="size-3.5" aria-hidden="true" />
      <T lang={lang}>{lang === 'bn' ? 'একাডেমি' : 'Academy'}</T>
    </Link>
  )

  if (course.isPending) {
    return (
      <PageContainer>
        <OwlLoader product="edu" label="Opening the course…" />
      </PageContainer>
    )
  }
  if (course.isError) {
    return (
      <PageContainer width="narrow">
        <PageHeader crumbs={back} title="Course not available" />
        <EmptyState
          mood="static"
          title="This course did not open"
          description={eduProblem(course.error)}
          action={
            <>
              <Button icon={<RotateCw />} onClick={() => course.refetch()}>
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

  const c = course.data
  const resume = resumeLesson(c)
  const lessons = [...c.lesson_list].sort((a, b) => a.position - b.position)
  const state = c.status === 'completed' ? copy.completed : c.status === 'in_progress' ? copy.done(c.completed, c.lessons) : copy.notStarted

  return (
    <div style={productStyle(brandProduct(c.product))} className="min-h-full">
      <PageContainer>
        <PageHeader
          crumbs={back}
          title={<T lang={lang}>{pick(c, 'title', lang)}</T>}
          description={<T lang={lang}>{pick(c, 'summary', lang)}</T>}
          meta={
            <span className="flex flex-wrap items-center gap-x-4 gap-y-1 text-sm text-fg-muted">
              <ProductName product={c.product} />
              <T lang={lang}>{copy.lessons(c.lessons)}</T>
              <T lang={lang}>{minutesLabel(c.minutes, lang)}</T>
              <T lang={lang}>{difficultyLabel(c.difficulty, lang)}</T>
            </span>
          }
          actions={<LanguageToggle value={lang} onChange={setLang} />}
        />

        <div className="grid gap-6 lg:grid-cols-[minmax(0,1fr)_260px]">
          <section aria-labelledby="course-outline-h" className="min-w-0 rounded-xl border border-line bg-surface p-2 sm:p-3">
            <h2 id="course-outline-h" className="px-3 pb-1 pt-2 font-display text-md font-medium text-fg">
              <T lang={lang}>{lang === 'bn' ? 'পাঠগুলো' : 'Lessons'}</T>
            </h2>
            {lessons.length === 0 ? (
              <EmptyState size="sm" title="No lessons published yet" description="This course is still being written." />
            ) : (
              <ol className="flex flex-col">
                {lessons.map((l, i) => (
                  <li key={l.id} className={cn(i > 0 && 'border-t border-line/70')}>
                    <LessonStep lesson={l} index={i} lang={lang} />
                  </li>
                ))}
              </ol>
            )}
          </section>

          <aside className="flex flex-col items-center gap-4 self-start rounded-xl border border-line bg-surface p-5 text-center lg:sticky lg:top-[calc(var(--topbar-h)+1.5rem)]">
            <ProgressRing percent={c.percent} size={96} stroke={8} label={`${state}, ${c.percent}%`}>
              {c.status === 'completed' ? (
                <Check className="size-8 text-[var(--product-ink)]" strokeWidth={2.5} aria-hidden="true" />
              ) : (
                <span className="font-display text-xl font-semibold tabular-nums">{lang === 'bn' ? bnDigits(c.percent) : c.percent}%</span>
              )}
            </ProgressRing>
            <T lang={lang} as="p" className="text-sm text-fg-muted">
              {state}
            </T>
            {resume ? (
              <Link
                to={`/edu/lessons/${encodeURIComponent(resume.slug)}`}
                className={cn(buttonClass({ variant: 'primary', fullWidth: true }), lang === 'bn' && 'font-bengali')}
              >
                <BookOpen aria-hidden="true" />
                {courseAction(c, lang)}
              </Link>
            ) : null}
          </aside>
        </div>
      </PageContainer>
    </div>
  )
}
