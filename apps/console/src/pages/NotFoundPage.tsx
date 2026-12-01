import { Link, useLocation } from 'react-router'
import { EmptyState, PageContainer, buttonClass } from '@sola/ui'

export function NotFoundPage() {
  const { pathname } = useLocation()
  return (
    <PageContainer width="narrow">
      <EmptyState
        size="lg"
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
