import { Link, useLocation } from 'react-router'
import { EmptyState, PageContainer, buttonClass } from '@owletly/ui'

export function NotFoundPage() {
  const { pathname } = useLocation()
  return (
    <PageContainer width="narrow">
      <EmptyState
        size="lg"
        title="No control-plane page here"
        description={`Nothing lives at ${pathname}.`}
        action={
          <Link to="/" className={buttonClass({ variant: 'primary' })}>
            Back to overview
          </Link>
        }
      />
    </PageContainer>
  )
}
