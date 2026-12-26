import { Link } from 'react-router'
import { ArrowRight, Bell, KeyRound, Landmark, ScrollText, ShieldCheck, Store, Users, type LucideIcon } from 'lucide-react'
import { identity, identityKeys } from '@owletly/sdk'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { Card, CardBody, CardHeader, KeyValue, PageContainer, PageHeader, Skeleton, StatusPill, buttonClass } from '@owletly/ui'
import { useSubscription } from '../modules/billing/lib/queries'
import { canReadBilling } from '../modules/payments/lib/access'
import { TwoStepCard } from './settings/TwoStepCard'

interface Area {
  icon: LucideIcon
  title: string
  text: string
  /** Where the area lives today; without one it is still coming online. */
  to?: string
  linkLabel?: string
}

const AREAS: Area[] = [
  {
    icon: Users,
    title: 'Team',
    text: 'The people who can sign in, what each role lets them do, and which branches each person works in.',
    to: '/settings/team',
    linkLabel: 'Open Team',
  },
  {
    icon: Bell,
    title: 'Notifications',
    text: 'Your own emails and SMS alerts: verify your phone, choose what reaches you and set quiet hours. In Bangla or English.',
    to: '/settings/notifications',
    linkLabel: 'Open Notifications',
  },
  {
    icon: KeyRound,
    title: 'API keys',
    text: 'Keys for your website, Zapier and AI assistants, plus webhooks and the MCP server. Each key is shown once.',
    to: '/developer',
    linkLabel: 'Open Developer',
  },
  { icon: Landmark, title: 'Companies', text: 'Legal entities with their own VAT and trade licence numbers.' },
  {
    icon: Store,
    title: 'Branches',
    text: 'Your shops, outlets and offices: each with its own warehouse, trade licence, BIN and opening hours. Orders, stock moves and the books are reported by branch.',
    to: '/stock/branches',
    linkLabel: 'Open Branches',
  },
  {
    icon: ScrollText,
    title: 'Activity',
    text: 'Who did what in this workspace: sign-ins, invitations, keys, orders and settings (owners and admins).',
    to: '/settings/activity',
    linkLabel: 'Open Activity',
  },
  {
    icon: ShieldCheck,
    title: 'Privacy',
    text: 'Export everything in this workspace, or close it for good (owners only).',
    to: '/settings/privacy',
    linkLabel: 'Open Privacy',
  },
]

/** Workspace settings (identity module). Lazy-loaded; the full screens land with the identity UI. */
export function Component() {
  const me = useOwletlyQuery(identityKeys.me(), (c, { signal }) => identity.me(c, { signal }))
  // The plan is billing's (GET /me has none, BUG-1539), and only the roles that see billing see it (BUG-0439); the
  // shell's billing banner reads the same subscription
  const seesPlan = canReadBilling(me.data?.roles, me.data?.permissions)
  const sub = useSubscription(seesPlan)
  return (
    <PageContainer width="narrow">
      <PageHeader title="Workspace settings" description="Your business details, the people who can sign in, and keys for connected tools." />
      <Card className="mb-6">
        <CardHeader title="Business" />
        <CardBody>
          {me.isPending ? (
            <Skeleton className="h-16 w-full" />
          ) : (
            <KeyValue
              items={[
                { label: 'Name', value: me.data?.tenant?.name },
                { label: 'Workspace id', value: me.data?.tenant?.slug, mono: true, copy: me.data?.tenant?.slug },
                { label: 'Country', value: me.data?.tenant?.country },
                ...(seesPlan ? [{ label: 'Plan', value: sub.data?.plan_name }] : []),
              ]}
            />
          )}
        </CardBody>
      </Card>
      <TwoStepCard />
      <ul className="divide-y divide-line rounded-xl border border-line bg-surface">
        {AREAS.map(({ icon: Icon, title, text, to, linkLabel }) => (
          <li key={title} className="flex flex-wrap items-start gap-x-4 gap-y-2 px-5 py-4">
            <Icon className="mt-0.5 size-4 shrink-0 text-fg-subtle" aria-hidden="true" />
            <div className="min-w-0 flex-1 basis-48">
              <p className="text-sm font-medium text-fg">{title}</p>
              <p className="text-sm text-fg-muted">{text}</p>
            </div>
            {/* under the text on phones (icon width + gap), beside it from sm */}
            <div className="ml-8 sm:ml-0">
              {to ? (
                <Link to={to} className={buttonClass({ variant: 'secondary', size: 'sm' })} aria-label={`${linkLabel}: ${title}`}>
                  {linkLabel}
                  <ArrowRight aria-hidden="true" />
                </Link>
              ) : (
                <StatusPill status="neutral" label="Coming online" />
              )}
            </div>
          </li>
        ))}
      </ul>
    </PageContainer>
  )
}
