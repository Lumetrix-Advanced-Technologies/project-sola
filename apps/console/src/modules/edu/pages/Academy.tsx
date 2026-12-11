import { Link } from 'react-router'
import { BookOpen, Flame, RotateCw } from 'lucide-react'
import { type Course, type EduLanguage, type Summary } from '@owletly/sdk/modules/edu'
import { Button, EmptyState, PageContainer, PageHeader, Skeleton, Wordmark, buttonClass, cn } from '@owletly/ui'
import { productStyle } from '../../../shell/productStyle'
import { CourseCard, ProductName, T } from '../components/CourseCard'
import { LanguageToggle } from '../components/LanguageToggle'
import { Perch } from '../components/Perch'
import { EDU_COPY, bnDigits, minutesLabel, useEduLanguage, pick } from '../lib/lang'
import { SHELF_TITLE, percentOf, shelves, streakHint } from '../lib/progress'
import { eduProblem } from '../lib/problem'
import { useCourses, useEduProgress } from '../lib/queries'
import { TeamProgress } from '../components/TeamProgress'
import { useWorkspace } from '../../payments/lib/access'

const PAGE = {
  en: {
    title: 'Academy',
    description: 'Short lessons for running your shop with Owletly, in Bangla and English. A few minutes each, with a quick quiz.',
    continueH: 'Continue where you left off',
    startH: 'Start here',
    allDoneH: 'You finished every lesson',
    allDone: 'New lessons arrive as Owletly grows. Revisit any course to refresh what you learned.',
    continueBtn: 'Continue lesson',
    startBtn: 'Start lesson',
    shelvesH: 'Courses',
  },
  bn: {
    title: 'একাডেমি',
    description: 'Owletly দিয়ে দোকান চালানোর ছোট ছোট পাঠ, বাংলা আর ইংরেজিতে। প্রতিটি কয়েক মিনিটের, সাথে ছোট একটি কুইজ।',
    continueH: 'যেখানে থেমেছিলেন, সেখান থেকে',
    startH: 'এখান থেকে শুরু করুন',
    allDoneH: 'সব পাঠ শেষ করেছেন',
    allDone: 'Owletly বাড়ার সাথে নতুন পাঠ আসবে। যেকোনো কোর্স আবার দেখে নিতে পারেন।',
    continueBtn: 'পাঠ চালিয়ে যান',
    startBtn: 'পাঠ শুরু করুন',
    shelvesH: 'কোর্স',
  },
} as const

/** owlEDU home: where to continue, the reader's streak and progress, then every course by product. */
export function Component() {
  const courses = useCourses()
  const progress = useEduProgress()
  const fallback: EduLanguage = courses.data?.settings.default_language ?? progress.data?.settings.default_language ?? 'en'
  const [lang, setLang] = useEduLanguage(fallback)
  const t = PAGE[lang]
  const ws = useWorkspace()
  const manager = ws.roles.includes('owner') || ws.roles.includes('admin')

  return (
    <div style={productStyle('edu')} className="min-h-full">
      <PageContainer width="wide">
        <PageHeader
          crumbs={<Wordmark product="edu" size="xs" className="text-fg" />}
          title={<T lang={lang}>{t.title}</T>}
          description={<T lang={lang}>{t.description}</T>}
          actions={<LanguageToggle value={lang} onChange={setLang} />}
        />

        <div className="grid gap-4 lg:grid-cols-[minmax(0,1.55fr)_minmax(0,1fr)]">
          <ContinueCard summary={progress.data} loading={progress.isPending} lang={lang} />
          <StreakCard summary={progress.data} loading={progress.isPending} lang={lang} />
        </div>

        {/* B-10 (P2s): owners see their staff's progress */}
        {manager ? <TeamProgress /> : null}

        <section aria-labelledby="edu-courses-h" className="mt-10">
          <h2 id="edu-courses-h" className="sr-only">
            {t.shelvesH}
          </h2>
          {courses.isPending ? (
            <ShelvesSkeleton />
          ) : courses.isError ? (
            <div role="alert" className="flex flex-wrap items-center gap-3 rounded-lg border border-down/25 bg-down/6 px-4 py-3 text-sm">
              <span className="flex-1 text-fg">{eduProblem(courses.error)}</span>
              <Button size="sm" variant="ghost" icon={<RotateCw />} onClick={() => courses.refetch()}>
                Retry
              </Button>
            </div>
          ) : courses.data.data.length === 0 ? (
            <div className="rounded-xl border border-dashed border-line-strong bg-surface/60">
              <EmptyState
                size="lg"
                title="The academy is empty for now"
                description="The Owletly team is writing the first lessons. They will appear here, in Bangla and English, as soon as they are published."
              />
            </div>
          ) : (
            <div className="flex flex-col gap-10">
              {shelves(courses.data.data).map((s) => (
                <Shelf key={s.product} product={s.product} courses={s.courses} lang={lang} />
              ))}
            </div>
          )}
        </section>
      </PageContainer>
    </div>
  )
}

function Shelf({ product, courses, lang }: { product: Course['product']; courses: Course[]; lang: EduLanguage }) {
  const title = SHELF_TITLE[product]?.[lang] ?? product
  const id = `edu-shelf-${product}`
  return (
    <section aria-labelledby={id} style={productStyle(product === 'owletly' || product === 'payments' ? 'platform' : product)}>
      <header className="mb-3 flex flex-wrap items-baseline gap-x-3 gap-y-1">
        <h3 id={id} className="flex items-center">
          <ProductName product={product} />
          <span className="sr-only">: {title}</span>
        </h3>
        <T lang={lang} className="text-sm text-fg-muted">
          {title}
        </T>
      </header>
      <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-3">
        {courses.map((c) => (
          <CourseCard key={c.id} course={c} lang={lang} />
        ))}
      </div>
    </section>
  )
}

function ContinueCard({ summary, loading, lang }: { summary: Summary | undefined; loading: boolean; lang: EduLanguage }) {
  const t = PAGE[lang]
  if (loading) {
    return (
      <section className="flex items-center gap-6 rounded-xl border border-line bg-surface p-6" aria-busy="true" aria-label="Loading your progress">
        <Skeleton className="size-16 rounded-full" />
        <div className="flex flex-1 flex-col gap-2">
          <Skeleton className="h-3 w-40" />
          <Skeleton className="h-5 w-3/4" />
          <Skeleton className="h-3 w-1/3" />
        </div>
      </section>
    )
  }
  const next = summary?.next
  const allDone = Boolean(summary && !next && summary.lessons_total > 0 && summary.lessons_completed >= summary.lessons_total)
  const started = (summary?.lessons_started ?? 0) > 0 || (summary?.lessons_completed ?? 0) > 0
  return (
    <section
      aria-labelledby="edu-continue-h"
      className="relative flex min-w-0 flex-col gap-5 overflow-hidden rounded-xl border border-line bg-surface p-5 sm:flex-row sm:items-center sm:gap-7 sm:p-6"
    >
      {/* a quiet sky wash behind the owl: the one accent on this page */}
      <span aria-hidden="true" className="pointer-events-none absolute -left-16 -top-20 size-64 rounded-full bg-product-soft" />
      <div className="relative">
        <Perch size={72} state={allDone ? 'wink' : 'idle-blink'} />
      </div>
      <div className="relative min-w-0 flex-1">
        <T lang={lang} as="h2" className="text-sm font-medium text-[var(--product-ink)]">
          <span id="edu-continue-h">{allDone ? t.allDoneH : started ? t.continueH : t.startH}</span>
        </T>
        {next ? (
          <>
            <T lang={lang} as="p" className="mt-1 font-display text-xl font-semibold leading-7 text-fg">
              {pick(next, 'title', lang)}
            </T>
            <T lang={lang} as="p" className="mt-1 line-clamp-2 text-sm text-fg-muted">
              {pick(next, 'summary', lang)}
            </T>
            <p className="mt-2 flex flex-wrap items-center gap-x-3 text-xs text-fg-subtle">
              <T lang={lang}>{minutesLabel(next.minutes, lang)}</T>
              {next.has_quiz ? <T lang={lang}>{EDU_COPY[lang].quiz}</T> : null}
            </p>
            <Link
              to={`/edu/lessons/${encodeURIComponent(next.slug)}`}
              className={cn(buttonClass({ variant: 'primary' }), 'mt-4', lang === 'bn' && 'font-bengali')}
            >
              <BookOpen aria-hidden="true" />
              {started ? t.continueBtn : t.startBtn}
            </Link>
          </>
        ) : (
          <T lang={lang} as="p" className="mt-1 max-w-[52ch] text-sm text-fg-muted">
            {allDone ? t.allDone : PAGE[lang].description}
          </T>
        )}
      </div>
    </section>
  )
}

function StreakCard({ summary, loading, lang }: { summary: Summary | undefined; loading: boolean; lang: EduLanguage }) {
  const copy = EDU_COPY[lang]
  if (loading) {
    return (
      <section className="flex flex-col gap-3 rounded-xl border border-line bg-surface p-5" aria-busy="true" aria-label="Loading your streak">
        <Skeleton className="h-8 w-24" />
        <Skeleton className="h-3 w-2/3" />
        <Skeleton className="h-2 w-full" />
      </section>
    )
  }
  const s = summary?.streak
  const n = (v: number) => (lang === 'bn' ? bnDigits(v) : String(v))
  const done = summary?.lessons_completed ?? 0
  const total = summary?.lessons_total ?? 0
  return (
    <section aria-labelledby="edu-streak-h" className="flex min-w-0 flex-col gap-4 rounded-xl border border-line bg-surface p-5">
      <div className="flex items-start justify-between gap-3">
        <div>
          <h2 id="edu-streak-h" className="sr-only">
            Your learning
          </h2>
          <p className="flex items-baseline gap-2">
            <span className="font-display text-[34px] font-semibold leading-none tabular-nums text-fg">{n(s?.current ?? 0)}</span>
            <T lang={lang} className="text-sm text-fg-muted">
              {lang === 'bn' ? 'দিনের ধারা' : (s?.current ?? 0) === 1 ? 'day in a row' : 'days in a row'}
            </T>
          </p>
          <T lang={lang} as="p" className="mt-1.5 text-xs text-fg-subtle">
            {streakHint(s, lang)}
          </T>
        </div>
        <span
          className={cn(
            'flex size-9 items-center justify-center rounded-full',
            s?.active_today ? 'bg-[var(--color-beak)]/25 text-[var(--color-degraded)]' : 'bg-surface-2 text-fg-faint',
          )}
          aria-hidden="true"
        >
          <Flame className="size-4.5" />
        </span>
      </div>
      <div>
        <div className="flex items-baseline justify-between text-xs text-fg-muted">
          <T lang={lang}>{copy.done(done, total)}</T>
          <span className="tabular-nums">{n(percentOf(done, total))}%</span>
        </div>
        {/* a static bar: progress is data, it does not animate */}
        <div className="mt-1.5 h-1.5 overflow-hidden rounded-full bg-sunken" aria-hidden="true">
          <div className="h-full origin-left rounded-full bg-product" style={{ transform: `scaleX(${percentOf(done, total) / 100})` }} />
        </div>
      </div>
      <dl className="grid grid-cols-3 gap-2 border-t border-line pt-3 text-xs">
        <Fact label={lang === 'bn' ? 'শেখা সময়' : 'Time learning'} value={minutesLabel(summary?.minutes_learned ?? 0, lang)} lang={lang} />
        <Fact label={lang === 'bn' ? 'কুইজ পাস' : 'Quizzes passed'} value={n(summary?.quizzes_passed ?? 0)} lang={lang} />
        <Fact label={lang === 'bn' ? 'সেরা ধারা' : 'Best streak'} value={n(s?.longest ?? 0)} lang={lang} />
      </dl>
    </section>
  )
}

function Fact({ label, value, lang }: { label: string; value: string; lang: EduLanguage }) {
  return (
    <div className="min-w-0">
      <dt>
        <T lang={lang} className="text-fg-subtle">
          {label}
        </T>
      </dt>
      <dd className="mt-0.5 font-medium tabular-nums text-fg">
        <T lang={lang}>{value}</T>
      </dd>
    </div>
  )
}

function ShelvesSkeleton() {
  return (
    <div className="flex flex-col gap-8" role="status" aria-busy="true" aria-label="Loading courses">
      {[0, 1].map((i) => (
        <div key={i}>
          <Skeleton className="mb-3 h-4 w-40" />
          <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-3">
            {[0, 1, 2].map((j) => (
              <div key={j} className="flex flex-col gap-2 rounded-lg border border-line bg-surface p-4">
                <Skeleton className="h-4 w-3/4" />
                <Skeleton className="h-3 w-full" />
                <Skeleton className="h-3 w-1/2" />
              </div>
            ))}
          </div>
        </div>
      ))}
    </div>
  )
}
