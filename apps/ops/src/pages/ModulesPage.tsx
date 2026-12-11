import { useMemo, useState } from 'react'
import { Search } from 'lucide-react'
import { ops, opsKeys, type ModuleSummary, type Tier } from '@owletly/sdk/modules/ops'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { EmptyState, Input, PageContainer, PageHeader, Skeleton, StatusPill, TabList, Tabs, Wordmark, buttonClass, productOf } from '@owletly/ui'
import { ModuleCard } from '../panels/ModuleCard'
import { ProblemNotice } from '../components/QueryState'
import { featureName, groupByFamily, type FamilyGroup } from '../lib/family'
import { plural } from '../lib/format'

const TIERS: { value: 'all' | Tier; label: string }[] = [
  { value: 'all', label: 'All' },
  { value: 'platform', label: 'Platform' },
  { value: 'core', label: 'Core' },
  { value: 'suite', label: 'Suite' },
  { value: 'extension', label: 'Extension' },
]

function effectiveStatus(s: ModuleSummary): 'ok' | 'degraded' | 'down' {
  return s.kill_switches.some((k) => k.tenant_id === null) ? 'down' : s.health.status
}

/**
 * Every registered module from its manifest, grouped the way business owners meet them: the owletly parent
 * (identity, payments, billing and ops), then owlERP, owlKEEPER, owlLIVE, owlEDU and owlXR (D-662).
 * Filter by tier, id, product or name.
 */
export function ModulesPage() {
  const q = useOwletlyQuery(opsKeys.modules(), (c, { signal }) => ops.listModules(c, { signal }), { refetchInterval: 30_000 })
  const [needle, setNeedle] = useState('')
  const [tier, setTier] = useState<'all' | Tier>('all')
  const all = useMemo(() => q.data?.data ?? [], [q.data])
  const groups = useMemo(() => {
    const n = needle.trim().toLowerCase()
    const shown = all.filter((s) => {
      if (tier !== 'all' && s.manifest.tier !== tier) return false
      if (!n) return true
      const product = productOf(s.manifest.id)
      return [s.manifest.id, s.manifest.name, s.manifest.product, s.manifest.tagline, product.name, product.tagline].some((v) => v.toLowerCase().includes(n))
    })
    return groupByFamily(shown, (s) => ({ id: s.manifest.id, product: s.manifest.product }))
  }, [all, needle, tier])
  const tally = (st: string) => all.filter((s) => effectiveStatus(s) === st).length

  return (
    <PageContainer width="wide">
      <Tabs value={tier} onValueChange={(v) => setTier(v as 'all' | Tier)}>
        <PageHeader
          title="Modules"
          description="Every Owletly product and the modules inside it. Settings, flags, actions, kill switches and health come from each module's manifest."
          meta={
            q.data ? (
              <>
                <StatusPill status="ok" label={`${tally('ok')} healthy`} />
                {tally('degraded') ? <StatusPill status="degraded" label={`${tally('degraded')} degraded`} /> : null}
                {tally('down') ? <StatusPill status="down" label={`${tally('down')} down or killed`} /> : null}
              </>
            ) : null
          }
          actions={
            <Input
              aria-label="Filter modules"
              placeholder="Filter by id, product or name"
              value={needle}
              onChange={(e) => setNeedle(e.target.value)}
              leading={<Search className="size-4" />}
              className="w-full sm:w-72"
            />
          }
        >
          <TabList
            aria-label="Module tier"
            items={TIERS.map((t) => ({ value: t.value, label: t.label, count: t.value === 'all' ? all.length : all.filter((s) => s.manifest.tier === t.value).length }))}
          />
        </PageHeader>
      </Tabs>
      {q.isPending ? (
        <div className="flex flex-col gap-10" aria-busy="true" aria-label="Loading modules">
          {[4, 3].map((n, g) => (
            <div key={g}>
              <Skeleton className="mb-4 h-6 w-40" />
              <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-3 2xl:grid-cols-4">
                {Array.from({ length: n }, (_, i) => (
                  <Skeleton key={i} className="h-[212px] rounded-lg" />
                ))}
              </div>
            </div>
          ))}
        </div>
      ) : q.isError ? (
        <ProblemNotice error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} />
      ) : groups.length === 0 ? (
        <EmptyState
          title={needle ? `No module matches “${needle}”` : 'No modules in this tier'}
          description="Clear the filter to see every registered module."
          action={
            <button
              type="button"
              className={buttonClass({ size: 'sm' })}
              onClick={() => {
                setNeedle('')
                setTier('all')
              }}
            >
              Clear the filter
            </button>
          }
        />
      ) : (
        <div className="flex flex-col gap-12">
          {groups.map((g) => (
            <FamilySection key={g.id} group={g} />
          ))}
        </div>
      )}
    </PageContainer>
  )
}

/** One product of the family: its wordmark (the parent with its ear tufts), what it does, then its modules. */
function FamilySection({ group }: { group: FamilyGroup<ModuleSummary> }) {
  const { id, product, items } = group
  const headingId = `family-${id}`
  const down = items.filter((s) => effectiveStatus(s) !== 'ok').length
  return (
    <section aria-labelledby={headingId}>
      <div className="mb-4 flex flex-wrap items-end justify-between gap-x-6 gap-y-1 border-b border-line pb-3">
        <div className="flex min-w-0 flex-wrap items-end gap-x-4 gap-y-1">
          <h2 id={headingId} className="leading-none">
            <Wordmark product={id} size="lg" ears={id === 'platform'} title={product.name} className="text-fg" />
          </h2>
          <p className="pb-0.5 text-sm text-fg-muted">{id === 'platform' ? 'The parent: sign-in, payments, billing and this console' : product.tagline}</p>
        </div>
        <p className="pb-0.5 text-xs text-fg-subtle">
          {plural(items.length, 'module')}
          {down ? `, ${down} need a look` : ''}
          <span className="sr-only">: {items.map((s) => featureName(s.manifest.name)).join(', ')}</span>
        </p>
      </div>
      <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-3 2xl:grid-cols-4">
        {items.map((s) => (
          <ModuleCard key={s.manifest.id} module={s} to={`/modules/${s.manifest.id}`} />
        ))}
      </div>
    </section>
  )
}
