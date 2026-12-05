import type { CSSProperties, ReactNode } from 'react'
import { Bot, KeyRound, Webhook } from 'lucide-react'
import { PageContainer, PageHeader } from '@owletly/ui'
import { productStyle } from '../../../shell/productStyle'
import { AreaNav, type AreaNavItem } from '../../crm/shared/ui'

/** Developer belongs to the owletly parent (`productOf('developer')` is `platform`): the owl-teal accent. */
export const DEVELOPER_STYLE = { ...productStyle('platform') } as CSSProperties

const NAV: AreaNavItem[] = [
  { to: '/developer', label: 'API keys', icon: KeyRound, match: (p) => p === '/developer' || p === '/developer/keys' },
  { to: '/developer/webhooks', label: 'Webhooks', icon: Webhook },
  { to: '/developer/mcp', label: 'AI assistants (MCP)', icon: Bot },
]

export interface DeveloperPageProps {
  title?: ReactNode
  description?: ReactNode
  actions?: ReactNode
  crumbs?: ReactNode
  meta?: ReactNode
  /** Hide the area tabs (detail pages carry a back link instead). */
  nav?: boolean
  children: ReactNode
}

/** Frame of every Developer screen: header, the three tabs, then the content. */
export function DeveloperPage({ title = 'Developer', description, actions, crumbs, meta, nav = true, children }: DeveloperPageProps) {
  return (
    <div style={DEVELOPER_STYLE} className="min-h-full">
      <PageContainer>
        <PageHeader
          title={title}
          description={description ?? 'Connect your own tools and AI assistants to owletly with keys you control. Every key, webhook and assistant action is recorded in the audit log.'}
          actions={actions}
          crumbs={crumbs}
          meta={meta}
          className="pb-4"
        />
        {nav ? <AreaNav items={NAV} label="Developer" /> : null}
        <div className="flex flex-col gap-6">{children}</div>
      </PageContainer>
    </div>
  )
}
