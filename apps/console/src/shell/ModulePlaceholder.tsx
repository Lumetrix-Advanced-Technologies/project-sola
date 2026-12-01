import type { CSSProperties } from 'react'
import { Link } from 'react-router'
import { Command } from 'lucide-react'
import { Button, buttonClass, EmptyState, Kbd, PageContainer, PageHeader, StatusPill, Wordmark, productOf } from '@sola/ui'
import { usePalette } from './palette'

export interface ModulePlaceholderProps {
  /** Technical module id (books, crm, …). */
  module: string
  /** Page name as shown in the sidebar. */
  title: string
  /** What this area will do, in the merchant's words. */
  blurb: string
}

/**
 * Stand-in page for a module whose UI has not shipped yet: the product lockup, what the page will do,
 * and a way back. Module teams replace their `pages/Overview.tsx`; this component stays in the shell.
 */
export function ModulePlaceholder({ module, title, blurb }: ModulePlaceholderProps) {
  const product = productOf(module)
  const palette = usePalette()
  return (
    <PageContainer>
      <div style={{ '--product': product.color } as CSSProperties}>
        <PageHeader
          crumbs={<Wordmark product={product.id} size="xs" />}
          title={title}
          description={blurb}
          meta={<StatusPill status="neutral" label="Coming online" />}
        />
        <div className="rounded-xl border border-dashed border-line-strong bg-surface/60">
          <EmptyState
            size="lg"
            color={product.color}
            title={`${title} is coming online`}
            description={`The ${product.name} team is building this page. Everything else in your workspace keeps working in the meantime.`}
            action={
              <>
                <Button variant="secondary" onClick={palette.open} icon={<Command />}>
                  Jump to another page
                </Button>
                <Link to="/" className={buttonClass({ variant: 'ghost' })}>
                  Back to home
                </Link>
              </>
            }
          />
          <p className="pb-8 text-center text-xs text-fg-subtle">
            Tip: press <Kbd>Ctrl</Kbd> <Kbd>K</Kbd> anywhere to search pages.
          </p>
        </div>
      </div>
    </PageContainer>
  )
}
