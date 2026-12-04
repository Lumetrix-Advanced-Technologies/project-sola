import { Link } from 'react-router'
import { ArrowRight, Flame } from 'lucide-react'
import { ProductMark, Skeleton, cn } from '@owletly/ui'
import { productStyle } from '../../../shell/productStyle'
import { minutesLabel, useEduLanguage, pick } from '../lib/lang'
import { percentOf } from '../lib/progress'
import { useEduProgress } from '../lib/queries'
import { ProgressRing } from './ProgressRing'

/**
 * The home dashboard's owlEDU card: the learning streak, lessons done as a ring, and the one lesson to continue
 * with its length. Hidden when the academy is unavailable to this person (it is never an error on the home page).
 */
export function LearningCard({ className }: { className?: string }) {
  const q = useEduProgress()
  const [lang] = useEduLanguage(q.data?.settings.default_language ?? 'en')
  if (q.isError) return null
  const s = q.data
  if (s && s.lessons_total === 0) return null
  const pct = s ? percentOf(s.lessons_completed, s.lessons_total) : 0
  const streak = s?.streak.current ?? 0
  return (
    <section aria-labelledby="home-learning-h" style={productStyle('edu')} className={cn('flex min-w-0 flex-col rounded-xl border border-line bg-surface', className)}>
      <header className="flex items-center justify-between gap-3 px-4 pb-2 pt-3.5">
        <h3 id="home-learning-h" className="inline-flex items-center gap-2 text-sm font-medium text-fg">
          <ProductMark product="edu" size={14} decorative />
          Learning
        </h3>
        <Link
          to="/edu"
          className="inline-flex items-center gap-1 rounded-sm text-xs font-medium text-fg-muted underline-offset-4 outline-none hover:text-fg hover:underline focus-visible:ring-2 focus-visible:ring-focus"
        >
          Academy
          <ArrowRight className="size-3" aria-hidden="true" />
        </Link>
      </header>
      <div className="flex-1 px-4 pb-4">
        {q.isPending ? (
          <div className="flex items-center gap-3 pt-1" aria-busy="true" aria-label="Loading your learning">
            <Skeleton className="size-12 rounded-full" />
            <div className="flex flex-1 flex-col gap-2">
              <Skeleton className="h-4 w-24" />
              <Skeleton className="h-3 w-2/3" />
            </div>
          </div>
        ) : s ? (
          <>
            <div className="flex items-center gap-3">
              <ProgressRing percent={pct} size={52} stroke={5} label={`${s.lessons_completed} of ${s.lessons_total} lessons done`}>
                <span className="text-xs font-semibold tabular-nums">{pct}%</span>
              </ProgressRing>
              <div className="min-w-0">
                <p className="flex items-center gap-1.5 text-md font-medium text-fg">
                  <Flame className={cn('size-4', s.streak.active_today ? 'text-degraded' : 'text-fg-faint')} aria-hidden="true" />
                  {streak === 0 ? 'No streak yet' : `${streak}-day streak`}
                </p>
                <p className="text-xs text-fg-subtle">
                  {s.lessons_completed} of {s.lessons_total} lessons done
                  {s.streak.longest > streak ? `, best ${s.streak.longest} days` : ''}
                </p>
              </div>
            </div>
            {s.next ? (
              <Link
                to={`/edu/lessons/${encodeURIComponent(s.next.slug)}`}
                className="mt-3 flex items-center gap-2 rounded-md border border-line bg-surface-2/60 px-3 py-2 text-sm outline-none transition-colors duration-150 hover:border-line-strong hover:bg-surface-2 focus-visible:ring-2 focus-visible:ring-focus"
              >
                <span className="min-w-0 flex-1">
                  <span className="block text-xs text-fg-subtle">{s.lessons_started || s.lessons_completed ? 'Continue' : 'Start with'}</span>
                  <span lang={lang} className={cn('block truncate font-medium text-fg', lang === 'bn' && 'font-bengali')}>
                    {pick(s.next, 'title', lang)}
                  </span>
                </span>
                <span className="shrink-0 text-xs text-fg-subtle">{minutesLabel(s.next.minutes, 'en')}</span>
              </Link>
            ) : null}
          </>
        ) : null}
      </div>
    </section>
  )
}
