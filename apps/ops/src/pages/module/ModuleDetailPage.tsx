import { Link, useParams, useSearchParams } from 'react-router'
import { ChevronLeft, Lock, OctagonX } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { ops, opsKeys, type ModuleDetail } from '@owletly/sdk/modules/ops'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { Badge, EmptyState, PageContainer, PageHeader, Skeleton, TabList, TabPanel, Tabs, Wordmark, buttonClass } from '@owletly/ui'
import { productStyle } from '../../components/ModuleName'
import { familyOf, featureName } from '../../lib/family'
import { PageSkeleton, ProblemNotice } from '../../components/QueryState'
import { count } from '../../lib/format'
import { settingCount } from '../../lib/schema'
import { ModuleHealthPill } from '../../lib/status'
import { ActionsTab } from './ActionsTab'
import { EventsTab } from './EventsTab'
import { FlagsTab } from './FlagsTab'
import { JobsTab } from './JobsTab'
import { KillSwitchTab } from './KillSwitchTab'
import { OverviewTab } from './OverviewTab'
import { SettingsTab } from './SettingsTab'
import { TenantsTab } from './TenantsTab'

const TABS = ['overview', 'settings', 'flags', 'actions', 'kill-switch', 'events', 'jobs', 'tenants'] as const
export type ModuleTab = (typeof TABS)[number]

export interface ModuleTabProps {
  module: ModuleDetail
  /** Scope shared by the settings, flags, actions and kill-switch tabs (?tenant=). null = global. */
  tenantId: string | null
  setTenantId: (id: string | null) => void
}

/**
 * Module detail: the manifest rendered generically (contract §11, ADR-0014). Every tab reads and
 * writes /ops/v1; the tab and the tenant scope live in the URL so a link reopens the same view.
 */
export function ModuleDetailPage() {
  const { id = '' } = useParams()
  const [params, setParams] = useSearchParams()
  const raw = params.get('tab') ?? ''
  const tab: ModuleTab = (TABS as readonly string[]).includes(raw) ? (raw as ModuleTab) : 'overview'
  const tenantId = params.get('tenant')
  const q = useOwletlyQuery(opsKeys.module(id), (c, { signal }) => ops.getModule(c, id, { signal }), { refetchInterval: 30_000 })

  const update = (next: { tab?: ModuleTab; tenant?: string | null }) => {
    const sp = new URLSearchParams(params)
    if (next.tab !== undefined) {
      if (next.tab === 'overview') sp.delete('tab')
      else sp.set('tab', next.tab)
    }
    if (next.tenant !== undefined) {
      if (next.tenant) sp.set('tenant', next.tenant)
      else sp.delete('tenant')
    }
    setParams(sp, { replace: true })
  }

  if (q.isError && q.error instanceof ProblemError && q.error.status === 404) {
    return (
      <PageContainer width="narrow">
        <EmptyState
          size="lg"
          title={`No module called “${id}”`}
          description="It is not in the registry. Module ids are lowercase, like books or shield."
          action={
            <Link to="/modules" className={buttonClass({ variant: 'primary' })}>
              All modules
            </Link>
          }
        />
      </PageContainer>
    )
  }

  const m = q.data
  const man = m?.manifest
  const globalKill = m?.kill_switches.find((k) => k.tenant_id === null)
  const tenantKills = m?.kill_switches.filter((k) => k.tenant_id !== null).length ?? 0

  return (
    <PageContainer width="wide">
      <div style={productStyle(id)}>
        <Tabs value={tab} onValueChange={(v) => update({ tab: v as ModuleTab })}>
          <PageHeader
            crumbs={
              <>
                <Link to="/modules" className="inline-flex items-center gap-1 hover:text-fg">
                  <ChevronLeft className="size-4" aria-hidden="true" />
                  Modules
                </Link>
                {/* the product this module belongs to (D-662): owlERP for books, owlKEEPER for closer, … */}
                <span aria-hidden="true" className="text-fg-faint">/</span>
                <Wordmark product={familyOf(id, man?.product)} size="xs" className="text-fg" />
              </>
            }
            title={man ? featureName(man.name) : <Skeleton className="h-8 w-48" />}
            description={man?.tagline}
            meta={
              m && man ? (
                <>
                  <ModuleHealthPill status={m.health.status} killed={Boolean(globalKill)} />
                  <Badge className="font-mono">{man.id}</Badge>
                  <Badge>v{man.version}</Badge>
                  <Badge className="capitalize">{man.tier}</Badge>
                  {m.protected ? <Badge icon={<Lock />}>Protected</Badge> : null}
                  {tenantKills ? (
                    <Badge tone="degraded" icon={<OctagonX />}>
                      Killed for {count(tenantKills)} {tenantKills === 1 ? 'tenant' : 'tenants'}
                    </Badge>
                  ) : null}
                  <span className="text-xs text-fg-subtle">
                    On for {count(m.enablement.enabled)} of {count(m.enablement.enabled + m.enablement.disabled)} tenants
                  </span>
                </>
              ) : null
            }
          >
            <TabList
              aria-label="Module sections"
              items={[
                { value: 'overview', label: 'Overview' },
                { value: 'settings', label: 'Settings', count: man ? settingCount(man.settings.schema) : undefined },
                { value: 'flags', label: 'Flags', count: man?.flags.length },
                { value: 'actions', label: 'Actions', count: man?.actions.length },
                { value: 'kill-switch', label: 'Kill switch', count: m?.kill_switches.length || undefined },
                { value: 'events', label: 'Events' },
                { value: 'jobs', label: 'Jobs', count: m?.job_kinds?.length || undefined },
                { value: 'tenants', label: 'Tenants' },
              ]}
            />
          </PageHeader>
          {q.isPending ? (
            <PageSkeleton />
          ) : !m ? (
            <ProblemNotice error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} />
          ) : (
            <>
              {q.isError ? <ProblemNotice error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} compact className="mb-4" /> : null}
              <TabPanel value="overview">
                <OverviewTab module={m} tenantId={tenantId} setTenantId={(t) => update({ tenant: t })} />
              </TabPanel>
              <TabPanel value="settings">
                <SettingsTab module={m} tenantId={tenantId} setTenantId={(t) => update({ tenant: t })} />
              </TabPanel>
              <TabPanel value="flags">
                <FlagsTab module={m} tenantId={tenantId} setTenantId={(t) => update({ tenant: t })} />
              </TabPanel>
              <TabPanel value="actions">
                <ActionsTab module={m} tenantId={tenantId} setTenantId={(t) => update({ tenant: t })} />
              </TabPanel>
              <TabPanel value="kill-switch">
                <KillSwitchTab module={m} tenantId={tenantId} setTenantId={(t) => update({ tenant: t })} />
              </TabPanel>
              <TabPanel value="events">
                <EventsTab module={m} tenantId={tenantId} setTenantId={(t) => update({ tenant: t })} />
              </TabPanel>
              <TabPanel value="jobs">
                <JobsTab module={m} tenantId={tenantId} setTenantId={(t) => update({ tenant: t })} />
              </TabPanel>
              <TabPanel value="tenants">
                <TenantsTab module={m} tenantId={tenantId} setTenantId={(t) => update({ tenant: t })} />
              </TabPanel>
            </>
          )}
        </Tabs>
      </div>
    </PageContainer>
  )
}
