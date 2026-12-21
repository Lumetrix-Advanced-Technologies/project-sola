import { Link } from 'react-router'
import { Check, HelpCircle } from 'lucide-react'
import { type Course, type EduLanguage, type LessonSummary } from '@owletly/sdk/modules/edu'
import { ProductMark, Wordmark, cn } from '@owletly/ui'
import { productStyle } from '../../../shell/productStyle'
import { EDU_COPY, bnDigits, minutesLabel, pick } from '../lib/lang'
import { brandProduct } from '../lib/progress'
import { ProgressRing } from './ProgressRing'

/** Text in the reader's language, with the right font and `lang` for Bangla. */
export function T({ lang, children, className, as: As = 'span' }: { lang: EduLanguage; children: React.ReactNode; className?: string; as?: 'span' | 'p' | 'h1' | 'h2' | 'h3' }) {
  return (
    <As lang={lang} className={cn(lang === 'bn' && 'font-bengali', className)}>
      {children}
    </As>
  )
}

export function difficultyLabel(d: Course['difficulty'], lang: EduLanguage): string {
  return EDU_COPY[lang][d] ?? d
}

/** One course on a shelf: the product's owl, title, summary, size, and the reader's progress as a ring. */
export function CourseCard({ course, lang }: { course: Course; lang: EduLanguage }) {
  const copy = EDU_COPY[lang]
  const done = course.status === 'completed'
  const state = done ? copy.completed : course.status === 'in_progress' ? copy.done(course.completed, course.lessons) : copy.notStarted
  return (
    <Link
      to={`/edu/courses/${encodeURIComponent(course.slug)}`}
      style={productStyle(brandProduct(course.product))}
      className="owl-card group flex min-w-0 flex-col gap-3 rounded-lg border border-line bg-surface p-4 outline-none hover:border-line-strong hover:shadow-md focus-visible:ring-2 focus-visible:ring-focus"
    >
      <div className="flex items-start gap-3">
        <div className="min-w-0 flex-1">
          <T lang={lang} as="h3" className="font-display text-[15px] font-medium leading-6 text-fg">
            {pick(course, 'title', lang)}
          </T>
          <T lang={lang} as="p" className="mt-1 line-clamp-2 text-sm text-fg-muted">
            {pick(course, 'summary', lang)}
          </T>
        </div>
        <ProgressRing percent={course.percent} size={44} label={`${state}, ${course.percent}%`}>
          {done ? (
            <Check className="size-4 text-[var(--product-ink)]" strokeWidth={2.5} aria-hidden="true" />
          ) : (
            <span className="text-2xs font-semibold tabular-nums text-fg-muted">{lang === 'bn' ? bnDigits(course.percent) : course.percent}%</span>
          )}
        </ProgressRing>
      </div>
      <div className="mt-auto flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-fg-subtle">
        <T lang={lang}>{copy.lessons(course.lessons)}</T>
        <T lang={lang}>{minutesLabel(course.minutes, lang)}</T>
        <T lang={lang}>{difficultyLabel(course.difficulty, lang)}</T>
        <T lang={lang} className={cn('ml-auto font-medium', done ? 'text-[var(--product-ink)]' : 'text-fg-muted')}>
          {state}
        </T>
      </div>
    </Link>
  )
}

/** A lesson in a course outline. The outline IS a sequence, so its steps are numbered (a tick once done). */
export function LessonStep({
  lesson,
  index,
  lang,
  current,
  compact,
}: {
  lesson: LessonSummary
  index: number
  lang: EduLanguage
  current?: boolean
  compact?: boolean
}) {
  const copy = EDU_COPY[lang]
  const done = lesson.status === 'completed'
  const started = lesson.status === 'started'
  return (
    <Link
      to={`/edu/lessons/${encodeURIComponent(lesson.slug)}`}
      aria-current={current ? 'page' : undefined}
      className={cn(
        'group flex min-w-0 items-start gap-3 rounded-md outline-none transition-colors duration-150 focus-visible:ring-2 focus-visible:ring-focus',
        compact ? 'px-2 py-2' : 'px-3 py-3',
        current ? 'bg-product-soft' : 'hover:bg-surface-2',
      )}
    >
      <span
        className={cn(
          'mt-0.5 flex size-6 shrink-0 items-center justify-center rounded-full border text-2xs font-semibold tabular-nums',
          done
            ? 'border-transparent bg-[var(--product-ink)] text-white dark:text-[var(--color-bg)]'
            : started
              ? 'border-[var(--product-ink)] text-[var(--product-ink)]'
              : 'border-line-strong text-fg-subtle',
        )}
        aria-hidden="true"
      >
        {done ? <Check className="size-3.5" strokeWidth={3} /> : lang === 'bn' ? bnDigits(index + 1) : index + 1}
      </span>
      <span className="min-w-0 flex-1">
        <T lang={lang} className={cn('block text-sm', current ? 'font-medium text-fg' : 'text-fg group-hover:text-fg')}>
          {pick(lesson, 'title', lang)}
        </T>
        {!compact ? (
          <T lang={lang} className="mt-0.5 block text-sm text-fg-muted">
            {pick(lesson, 'summary', lang)}
          </T>
        ) : null}
        <span className="mt-1 flex flex-wrap items-center gap-x-3 text-xs text-fg-subtle">
          <T lang={lang}>{minutesLabel(lesson.minutes, lang)}</T>
          {lesson.has_quiz ? (
            <span className="inline-flex items-center gap-1">
              <HelpCircle className="size-3" aria-hidden="true" />
              <T lang={lang}>{copy.quiz}</T>
            </span>
          ) : null}
          <span className="sr-only">{done ? copy.completed : started ? copy.started : copy.notStarted}</span>
        </span>
      </span>
    </Link>
  )
}

/** The product a course belongs to, as its wordmark (owlERP, owlKEEPER, …); payments as the parent owl + its name. */
export function ProductName({ product, className }: { product: Course['product']; className?: string }) {
  if (product === 'payments') {
    return (
      <span className={cn('inline-flex items-center gap-1.5 text-sm font-medium text-fg', className)}>
        <ProductMark product="platform" size={14} decorative />
        Payments
      </span>
    )
  }
  return <Wordmark product={brandProduct(product)} size="xs" className={cn('text-fg', className)} />
}
