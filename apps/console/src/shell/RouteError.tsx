import { Link, isRouteErrorResponse, useRouteError } from 'react-router'
import { EmptyState, PageContainer, buttonClass } from '@owletly/ui'

/**
 * Error boundary for a route: say what broke and offer the two ways out (reload, go home). The owl holds still here
 * (no blink, no hop: brand motion.md §5) and the sentence carries the meaning.
 */
export function RouteError() {
  const error = useRouteError()
  // A new deploy renamed a lazy chunk: a reload fetches the new one.
  const chunk = error instanceof Error && /dynamically imported module|Failed to fetch|Importing a module script/i.test(error.message)
  const detail = isRouteErrorResponse(error) ? `${error.status} ${error.statusText}` : error instanceof Error ? error.message : undefined
  return (
    <PageContainer width="narrow">
      <EmptyState
        size="lg"
        mood="static"
        title={chunk ? 'Owletly was updated' : 'This page failed to load'}
        description={chunk ? 'Reload to get the latest version. Your data is safe.' : 'Reload to try again. If it keeps happening, send the details below to support.'}
        action={
          <>
            <button type="button" className={buttonClass({ variant: 'primary' })} onClick={() => window.location.reload()}>
              Reload
            </button>
            <Link to="/" className={buttonClass({ variant: 'ghost' })}>
              Back to home
            </Link>
          </>
        }
      >
        {detail && !chunk ? <code className="mt-6 block max-w-full truncate text-xs text-fg-subtle">{detail}</code> : null}
      </EmptyState>
    </PageContainer>
  )
}
