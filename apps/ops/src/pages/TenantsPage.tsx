import { useDeferredValue, useState } from 'react'
import { useNavigate } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { Plus, Search } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { ops, opsKeys, type CreateTenantInput, type CreatedTenant, type TenantRow, type TenantStatus } from '@owletly/sdk/modules/ops'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { Badge, Button, CopyButton, DataTable, DateTime, Dialog, Field, Input, PageContainer, PageHeader, Select, Textarea, Tooltip, type Column } from '@owletly/ui'
import { ProblemNotice } from '../components/QueryState'
import { NO_PERMISSION, useCan } from '../lib/access'
import { count } from '../lib/format'
import { usePaged } from '../lib/paged'
import { TenantStatusBadge } from '../lib/status'

const PLANS = ['trial', 'demo', 'starter', 'growth', 'scale', 'enterprise', 'internal'] as const

/** Businesses on owletly: who they are, their plan and status, and what is switched off for them. */
export function TenantsPage() {
  const navigate = useNavigate()
  const can = useCan()
  const [needle, setNeedle] = useState('')
  const [status, setStatus] = useState<TenantStatus | ''>('')
  const [createOpen, setCreateOpen] = useState(false)
  const query = useDeferredValue(needle.trim())
  const params = { q: query || undefined, status: status || undefined, limit: 50 }
  const q = usePaged(opsKeys.tenants({ ...params, list: true }), (c, cursor, signal) => ops.listTenants(c, { ...params, cursor }, { signal }))

  const columns: Column<TenantRow>[] = [
    {
      id: 'name',
      header: 'Tenant',
      cell: (t) => (
        <span className="flex min-w-0 flex-col">
          <span className="truncate font-medium text-fg">{t.name}</span>
          <span className="font-mono text-2xs text-fg-subtle">{t.slug}</span>
        </span>
      ),
    },
    { id: 'status', header: 'Status', cell: (t) => <TenantStatusBadge status={t.status} /> },
    { id: 'plan', header: 'Plan', hideOnMobile: true, cell: (t) => <span className="capitalize text-fg-muted">{t.plan}</span> },
    {
      id: 'locale',
      header: 'Region',
      hideOnMobile: true,
      cell: (t) => (
        <span className="text-xs text-fg-muted">
          {t.country}, {t.currency}, {t.locale}
          <span className="block text-fg-subtle">{t.timezone}</span>
        </span>
      ),
    },
    {
      id: 'off',
      header: 'Modules off',
      align: 'right',
      hideOnMobile: true,
      cell: (t) => (t.disabled_modules ? <span className="tabular-nums text-fg">{count(t.disabled_modules)}</span> : <span className="text-fg-faint">None</span>),
    },
    {
      id: 'kills',
      header: 'Kill switches',
      align: 'right',
      cell: (t) => (t.kill_switches ? <Badge tone="down">{count(t.kill_switches)}</Badge> : <span className="text-fg-faint">None</span>),
    },
    { id: 'created', header: 'Joined', align: 'right', hideOnMobile: true, cell: (t) => <span className="text-xs text-fg-muted"><DateTime value={t.created_at} format="date" /></span> },
  ]

  return (
    <PageContainer width="wide">
      <PageHeader
        title="Tenants"
        description="Businesses on owletly: plan, status and which modules each one has on. Opening a tenant is recorded in its audit log."
        actions={
          <Tooltip content={can('ops.tenant.manage') ? 'Provision a new business with its first owner' : NO_PERMISSION}>
            <Button variant="primary" icon={<Plus />} disabled={!can('ops.tenant.manage')} onClick={() => setCreateOpen(true)}>
              New tenant
            </Button>
          </Tooltip>
        }
      />
      <div className="mb-4 flex flex-wrap items-center gap-3">
        <Input aria-label="Search tenants" placeholder="Search by name or slug" value={needle} onChange={(e) => setNeedle(e.target.value)} leading={<Search className="size-4" />} className="w-full sm:w-72" />
        <Select
          aria-label="Tenant status"
          value={status}
          onChange={(e) => setStatus(e.target.value as TenantStatus | '')}
          options={[
            { value: '', label: 'Any status' },
            { value: 'active', label: 'Active' },
            { value: 'suspended', label: 'Suspended' },
            { value: 'archived', label: 'Archived' },
          ]}
        />
      </div>
      {q.isError ? <ProblemNotice error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} className="mb-4" /> : null}
      <div className="overflow-hidden rounded-lg border border-line bg-surface">
        <DataTable
          columns={columns}
          rows={q.isError ? [] : q.rows}
          getRowId={(t) => t.id}
          loading={q.isPending}
          hasMore={q.hasNextPage}
          onLoadMore={() => void q.fetchNextPage()}
          loadingMore={q.isFetchingNextPage}
          onRowClick={(t) => navigate(`/tenants/${t.id}`)}
          empty={query || status ? 'No tenant matches these filters.' : 'No tenants yet. Create the first one.'}
          caption="Tenants"
        />
      </div>
      <CreateTenantDialog open={createOpen} onClose={() => setCreateOpen(false)} onCreated={(t) => navigate(`/tenants/${t.tenant.id}`)} />
    </PageContainer>
  )
}

function slugify(s: string): string {
  return s
    .toLowerCase()
    .normalize('NFKD')
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 48)
}

const EMPTY: CreateTenantInput = { name: '', slug: '', plan: 'trial', country: 'BD', currency: 'BDT', timezone: 'Asia/Dhaka', locale: 'bn-BD' }

function CreateTenantDialog({ open, onClose, onCreated }: { open: boolean; onClose: () => void; onCreated: (t: CreatedTenant) => void }) {
  const qc = useQueryClient()
  const [form, setForm] = useState<CreateTenantInput>(EMPTY)
  const [slugTouched, setSlugTouched] = useState(false)
  const [owner, setOwner] = useState({ email: '', name: '' })
  const [reason, setReason] = useState('')
  const [created, setCreated] = useState<CreatedTenant | null>(null)
  const create = useOwletlyMutation((c, input: CreateTenantInput) => ops.createTenant(c, input), {
    onSuccess: (res) => {
      setCreated(res)
      void qc.invalidateQueries({ queryKey: ['ops', 'tenants'] })
      void qc.invalidateQueries({ queryKey: opsKeys.overview() })
    },
  })
  const fe = create.error instanceof ProblemError ? create.error.fieldErrors() : {}
  const set = (patch: Partial<CreateTenantInput>) => setForm((f) => ({ ...f, ...patch }))

  const close = () => {
    if (created) onCreated(created)
    setForm(EMPTY)
    setOwner({ email: '', name: '' })
    setReason('')
    setSlugTouched(false)
    setCreated(null)
    create.reset()
    onClose()
  }

  return (
    <Dialog
      open={open}
      onClose={close}
      size="lg"
      dismissible={!create.isPending}
      title={created ? `${created.tenant.name} is ready` : 'New tenant'}
      description={created ? 'The tenant, its modules and its first owner were created and audited.' : 'Creates the workspace, turns its modules on and invites the first owner.'}
      footer={
        created ? (
          <Button variant="primary" onClick={close}>
            Open tenant
          </Button>
        ) : (
          <>
            <Button variant="ghost" onClick={close} disabled={create.isPending}>
              Cancel
            </Button>
            <Button
              variant="primary"
              loading={create.isPending}
              disabled={!form.name.trim() || !form.slug.trim()}
              onClick={() =>
                create.mutate({
                  ...form,
                  name: form.name.trim(),
                  slug: form.slug.trim(),
                  owner: owner.email.trim() ? { email: owner.email.trim(), name: owner.name.trim() || undefined } : undefined,
                  reason: reason.trim() || undefined,
                })
              }
            >
              Create tenant
            </Button>
          </>
        )
      }
    >
      {created ? (
        <div className="flex flex-col gap-3 text-sm">
          <p className="text-fg-muted">
            Slug <span className="font-mono text-fg">{created.tenant.slug}</span>, {Object.values(created.modules).filter(Boolean).length} modules on.
          </p>
          {created.owner ? (
            <div className="rounded-lg border border-line bg-surface-2/60 p-3">
              <p className="text-fg">
                Owner {created.owner.name} ({created.owner.email}) {created.owner.created ? 'was created' : 'already had an account and was added'}.
              </p>
              {created.owner.temporary_password ? (
                <div className="mt-2 flex items-center gap-2">
                  <span className="text-fg-subtle">Temporary password, shown once:</span>
                  <code className="rounded-xs bg-fg/6 px-1.5 py-0.5 font-mono text-xs text-fg">{created.owner.temporary_password}</code>
                  <CopyButton text={created.owner.temporary_password} />
                </div>
              ) : null}
            </div>
          ) : null}
        </div>
      ) : (
        <form
          className="grid gap-4 sm:grid-cols-2"
          onSubmit={(e) => {
            e.preventDefault()
          }}
        >
          <Field label="Business name" required error={fe.name}>
            <Input
              value={form.name}
              autoFocus
              onChange={(e) => {
                const name = e.target.value
                set(slugTouched ? { name } : { name, slug: slugify(name) })
              }}
              placeholder="Rina's Closet"
            />
          </Field>
          <Field label="Slug" required help="Lowercase, used in URLs and sign-in." error={fe.slug}>
            <Input
              value={form.slug}
              spellCheck={false}
              onChange={(e) => {
                setSlugTouched(true)
                set({ slug: e.target.value })
              }}
            />
          </Field>
          <Field label="Plan" error={fe.plan}>
            <Select value={form.plan} onChange={(e) => set({ plan: e.target.value as CreateTenantInput['plan'] })} options={PLANS.map((p) => ({ value: p, label: p[0]?.toUpperCase() + p.slice(1) }))} />
          </Field>
          <Field label="Locale" help="BCP 47, e.g. bn-BD or en-BD." error={fe.locale}>
            <Input value={form.locale} onChange={(e) => set({ locale: e.target.value })} />
          </Field>
          <Field label="Country" error={fe.country}>
            <Input value={form.country} maxLength={2} onChange={(e) => set({ country: e.target.value.toUpperCase() })} />
          </Field>
          <Field label="Currency" error={fe.currency}>
            <Input value={form.currency} maxLength={3} onChange={(e) => set({ currency: e.target.value.toUpperCase() })} />
          </Field>
          <Field label="Time zone" help="IANA name." error={fe.timezone} className="sm:col-span-2">
            <Input value={form.timezone} onChange={(e) => set({ timezone: e.target.value })} />
          </Field>
          <Field label="Owner email" help="Optional. Gets owner access; a new account receives a temporary password." error={fe['owner.email']}>
            <Input type="email" value={owner.email} onChange={(e) => setOwner((o) => ({ ...o, email: e.target.value }))} autoComplete="off" />
          </Field>
          <Field label="Owner name" error={fe['owner.name']}>
            <Input value={owner.name} onChange={(e) => setOwner((o) => ({ ...o, name: e.target.value }))} autoComplete="off" />
          </Field>
          <Field label="Reason" help="Recorded in the audit log." className="sm:col-span-2">
            <Textarea rows={2} value={reason} onChange={(e) => setReason(e.target.value)} />
          </Field>
          {create.error ? (
            <ProblemNotice error={create.error} compact className="sm:col-span-2" shownOnFields={['name', 'slug', 'plan', 'locale', 'country', 'currency', 'timezone', 'owner.email', 'owner.name']} />
          ) : null}
        </form>
      )}
    </Dialog>
  )
}
