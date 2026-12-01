import type { CSSProperties } from 'react'
import { Link, useNavigate } from 'react-router'
import { Plus, Users } from 'lucide-react'
import { crm, crmKeys } from '@sola/sdk/modules/crm'
import { useSolaQuery } from '@sola/sdk/react'
import { Card, DateTime, EmptyState, PRODUCTS, PageContainer, PageHeader, Skeleton, buttonClass } from '@sola/ui'
import { CrmNav } from '../components/CrmNav'
import { describeRules } from '../components/RuleBuilder'
import { PERM, usePermissions } from '../shared/permissions'
import { ProblemNotice } from '../shared/problem'
import { Bn } from '../shared/ui'

export function Component() {
  const perms = usePermissions()
  const navigate = useNavigate()
  const segments = useSolaQuery(crmKeys.segments(), (c, { signal }) => crm.listSegments(c, { counts: true }, { signal }), { staleTime: 30_000 })
  const canManage = perms.can(PERM.segmentManage)
  const disabled = segments.error?.code === 'feature_disabled'

  return (
    <div style={{ '--product': PRODUCTS.closer.color } as CSSProperties}>
      <PageContainer>
        <PageHeader
          title="Segments"
          description="Saved audiences for broadcasts and campaigns. Counts are live: contacts join and leave as their orders change."
          actions={
            canManage && !disabled ? (
              <Link to="/crm/segments/new" className={buttonClass({ variant: 'primary' })}>
                <Plus aria-hidden="true" />
                New segment
              </Link>
            ) : null
          }
        />
        <CrmNav />
        {disabled ? (
          <EmptyState title="Segments are turned off" description="The crm.segments flag is off for this workspace. An admin can turn it on in settings." />
        ) : segments.isError ? (
          <ProblemNotice error={segments.error} title="Segments could not be loaded" onRetry={() => void segments.refetch()} />
        ) : segments.isPending ? (
          <div className="grid gap-3 sm:grid-cols-2">
            {[1, 2, 3, 4].map((i) => (
              <Skeleton key={i} className="h-32" />
            ))}
          </div>
        ) : segments.data.data.length === 0 ? (
          <EmptyState
            title="No segments yet"
            description="Group customers by tags, district, last order or lifetime value, for example “Dhaka customers who have not ordered in 90 days”."
            action={
              canManage ? (
                <Link to="/crm/segments/new" className={buttonClass({ variant: 'primary' })}>
                  New segment
                </Link>
              ) : null
            }
          />
        ) : (
          <ul className="grid gap-3 sm:grid-cols-2">
            {segments.data.data.map((s) => {
              const parts = describeRules(s.rules)
              return (
                <li key={s.id}>
                  <Card interactive className="h-full cursor-pointer" onClick={() => navigate(`/crm/segments/${s.id}`)}>
                    <div className="flex h-full flex-col gap-3 p-4">
                      <div className="flex items-start justify-between gap-3">
                        <Link to={`/crm/segments/${s.id}`} className="min-w-0 rounded-sm font-display text-md font-medium text-fg outline-none focus-visible:ring-2 focus-visible:ring-accent/40" onClick={(e) => e.stopPropagation()}>
                          <Bn>{s.name}</Bn>
                        </Link>
                        <span className="flex shrink-0 items-baseline gap-1">
                          <span className="font-display text-2xl font-semibold tabular-nums text-fg">{s.count?.toLocaleString('en-IN') ?? '—'}</span>
                          <Users className="size-3.5 text-fg-subtle" aria-label="contacts" />
                        </span>
                      </div>
                      {s.description ? <Bn as="p" className="text-sm text-fg-muted">{s.description}</Bn> : null}
                      <p className="mt-auto text-xs text-fg-subtle">{parts.length ? parts.join(', ') : 'Every active contact'}</p>
                      <p className="text-xs text-fg-faint">
                        Updated <DateTime value={s.updated_at} format="relative" />
                      </p>
                    </div>
                  </Card>
                </li>
              )
            })}
          </ul>
        )}
      </PageContainer>
    </div>
  )
}
