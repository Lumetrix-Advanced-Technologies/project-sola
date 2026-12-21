import { Link, useLocation } from 'react-router'
import { EmptyState, PageContainer, buttonClass } from '@owletly/ui'

export function NotFoundPage() {
  const { pathname } = useLocation()
  return (
    <PageContainer width="narrow">
      {/* the owl glances around for the page: a calm loop, still under reduced motion */}
      <EmptyState
        size="lg"
        mood="look-around"
        title="There is no page here"
        description={`Nothing lives at ${pathname}. The link may be old, or the page moved.`}
        action={
          <Link to="/" className={buttonClass({ variant: 'primary' })}>
            Back to home
          </Link>
        }
      />
    </PageContainer>
  )
}
