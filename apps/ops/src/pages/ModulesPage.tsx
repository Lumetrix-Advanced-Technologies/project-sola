import { useMemo, useState } from 'react'
import { Search } from 'lucide-react'
import { ops, opsKeys, type ModuleSummary, type Tier } from '@sola/sdk/modules/ops'
import { useSolaQuery } from '@sola/sdk/react'
import { EmptyState, Input, PageContainer, PageHeader, Skeleton, StatusPill, TabList, Tabs } from '@sola/ui'
import { ModuleCard } from '../panels/ModuleCard'
import { ProblemNotice } from '../components/QueryState'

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

/** Every registered module as a card, from its manifest; filter by tier, id, product or name. */
export function ModulesPage() {
  const q = useSolaQuery(opsKeys.modules(), (c, { signal }) => ops.listModules(c, { signal }), { refetchInterval: 30_000 })
  const [needle, setNeedle] = useState('')
  const [tier, setTier] = useState<'all' | Tier>('all')
  const all = useMemo(() => q.data?.data ?? [], [q.data])
  const modules = useMemo(() => {
    const n = needle.trim().toLowerCase()
    return all.filter(
      (s) =>
        (tier === 'all' || s.manifest.tier === tier) &&
        (!n || [s.manifest.id, s.manifest.name, s.manifest.product, s.manifest.tagline].some((v) => v.toLowerCase().includes(n))),
    )
  }, [all, needle, tier])
  const tally = (st: string) => all.filter((s) => effectiveStatus(s) === st).length

  return (
    <PageContainer width="wide">
      <Tabs value={tier} onValueChange={(v) => setTier(v as 'all' | Tier)}>
        <PageHeader
          title="Modules"
          description="Each module's settings, flags, actions, kill switch and health come from its manifest."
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
        <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-3 2xl:grid-cols-4">
          {Array.from({ length: 8 }, (_, i) => (
            <Skeleton key={i} className="h-[212px] rounded-lg" />
          ))}
        </div>
      ) : q.isError ? (
        <ProblemNotice error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} />
      ) : modules.length === 0 ? (
        <EmptyState title={needle ? `No module matches “${needle}”` : 'No modules in this tier'} description="Clear the filter to see every registered module." />
      ) : (
        <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-3 2xl:grid-cols-4">
          {modules.map((s) => (
            <ModuleCard key={s.manifest.id} module={s} to={`/modules/${s.manifest.id}`} />
          ))}
        </div>
      )}
    </PageContainer>
  )
}
