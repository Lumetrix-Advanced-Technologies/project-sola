import { lazy, Suspense, type ComponentType } from 'react'
import { Skeleton } from '@owletly/ui'
import { ProblemError } from '@owletly/sdk'
import { SHARED } from '../lib/copy'
import type { Lang } from '../lib/lang'

export const DEAD_LINK_CODES = new Set(['link_not_found', 'link_expired', 'link_revoked'])

/** True for the uniform 404 every public module answers for a tampered, expired or revoked link. */
export function isDeadLink(e: unknown): boolean {
  return e instanceof ProblemError && e.status === 404 && (DEAD_LINK_CODES.has(e.code) || e.code === 'not_found')
}

// Dead-link and failure pages live in their own chunk (./Fallbacks): most visits never need them.
const load = () => import('./Fallbacks')
const DeadLinkLazy = lazy(() => load().then((m) => ({ default: m.DeadLink })))
const NoLinkLazy = lazy(() => load().then((m) => ({ default: m.NoLink })))
const LoadErrorLazy = lazy(() => load().then((m) => ({ default: m.LoadError })))

const later = <P extends object>(C: ComponentType<P>) =>
  function Later(props: P) {
    return (
      <Suspense fallback={<div className="min-h-[50vh]" aria-busy="true" />}>
        <C {...props} />
      </Suspense>
    )
  }

export const DeadLink = later(DeadLinkLazy)
export const NoLink = later(NoLinkLazy)
export const LoadError = later(LoadErrorLazy)

export function PageSkeleton({ lang }: { lang: Lang }) {
  return (
    <div aria-busy="true" aria-label={SHARED[lang].loading} className="pt-2">
      <Skeleton className="h-8 w-3/4" />
      <Skeleton className="mt-3 h-4 w-1/2" />
      <div className="mt-8 flex flex-col gap-3">
        {[0, 1].map((i) => (
          <div key={i} className="flex gap-3.5">
            <Skeleton className="size-16 rounded-lg" />
            <div className="flex flex-1 flex-col gap-2 pt-1">
              <Skeleton className="h-4 w-4/5" />
              <Skeleton className="h-3 w-1/3" />
            </div>
          </div>
        ))}
      </div>
      <Skeleton className="mt-10 h-5 w-1/3" />
      <Skeleton className="mt-4 h-12 w-full rounded-lg" />
      <Skeleton className="mt-3 h-12 w-full rounded-lg" />
      <Skeleton className="mt-3 h-12 w-full rounded-lg" />
    </div>
  )
}
