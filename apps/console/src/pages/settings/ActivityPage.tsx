import { useMemo, useState } from 'react'
import { Link } from 'react-router'
import { useInfiniteQuery } from '@tanstack/react-query'
import { ArrowLeft } from 'lucide-react'
import { ProblemError, hasRole, identity, identityKeys } from '@owletly/sdk'
import type { AuditActor, AuditEvent, AuditListParams, Page } from '@owletly/sdk'
import { useAuthStore, useOwletlyClient, useOwletlyQuery } from '@owletly/sdk/react'
import { Badge, DataTable, DateTime, EmptyState, Field, PageContainer, PageHeader, Select, buttonClass, type Column } from '@owletly/ui'

/**
 * Settings → Activity (beta E17): what was done in this workspace, for its owners and admins. Rows come from
 * GET /v1/identity/audit, which carries who (a member, a key or assistant, a job, or Owletly support), what (the
 * action), which resource and when — never the payloads or client addresses, which stay with Owletly's operators.
 * Narrowed by who did it and by area (the action's module), paged with "Load more".
 */
export function Component() {
  const auth = useAuthStore()
  const reader = hasRole(auth.getSession(), 'owner', 'admin')
  const [actor, setActor] = useState('')
  const [area, setArea] = useState('')
  const params = useMemo<AuditListParams>(() => ({ limit: PAGE, ...(actor ? { actor } : {}), ...(area ? { action: area } : {}) }), [actor, area])
  const log = useAuditLog(params, reader)
  const members = useOwletlyQuery(identityKeys.users({ limit: 200 }), (c, { signal }) => identity.listUsers(c, { limit: 200 }, { signal }), { enabled: reader })
  const keys = useOwletlyQuery(identityKeys.apiKeys(), (c, { signal }) => identity.listApiKeys(c, { signal }), { enabled: reader })
  const names = useMemo(() => {
    const m = new Map<string, string>()
    for (const u of members.data?.data ?? []) m.set(u.user_id, u.name || u.email)
    for (const k of keys.data?.data ?? []) m.set(k.id, k.name)
    return m
  }, [members.data, keys.data])

  const columns: Column<AuditEvent>[] = [
    { id: 'at', header: 'When', width: 170, cell: (e) => <DateTime value={e.at} format="relative" className="text-fg-muted" /> },
    { id: 'who', header: 'Who', cell: (e) => <Who actor={e.actor} names={names} /> },
    { id: 'what', header: 'What', cell: (e) => <span className="font-medium text-fg">{describeAction(e.action)}</span> },
    { id: 'area', header: 'Area', hideOnMobile: true, cell: (e) => <span className="text-fg-muted">{areaLabel(moduleOf(e.action))}</span> },
    {
      id: 'resource',
      header: 'Resource',
      hideOnMobile: true,
      cell: (e) =>
        e.resource ? (
          <span className="text-fg-muted">
            {humanize(e.resource.split('.').slice(1).join(' ') || e.resource)}
            {e.resource_id ? <span className="ml-1.5 font-mono text-xs text-fg-subtle">{shortId(e.resource_id)}</span> : null}
          </span>
        ) : (
          <span className="text-fg-faint">—</span>
        ),
    },
  ]

  return (
    <PageContainer width="wide">
      <PageHeader
        title="Activity"
        description="Who did what in this workspace. Owletly keeps this log for seven years; nobody can edit it."
        actions={
          <Link to="/settings" className={buttonClass({ variant: 'ghost', size: 'sm' })}>
            <ArrowLeft aria-hidden="true" />
            Settings
          </Link>
        }
      />
      {!reader ? (
        <p className="rounded-lg border border-line bg-surface px-4 py-3 text-sm text-fg-muted">Only a workspace owner or admin can read the activity log.</p>
      ) : (
        <>
          <div className="mb-4 flex flex-wrap gap-4">
            <Field label="Who" className="w-full sm:w-64">
              <Select value={actor} onChange={(ev) => setActor(ev.target.value)} aria-label="Who">
                <option value="">Everyone</option>
                {members.data?.data.length ? (
                  <optgroup label="Members">
                    {members.data.data.map((u) => (
                      <option key={u.user_id} value={u.user_id}>
                        {u.name || u.email}
                      </option>
                    ))}
                  </optgroup>
                ) : null}
                {keys.data?.data.length ? (
                  <optgroup label="Keys and assistants">
                    {keys.data.data.map((k) => (
                      <option key={k.id} value={k.id}>
                        {k.name}
                      </option>
                    ))}
                  </optgroup>
                ) : null}
              </Select>
            </Field>
            <Field label="Area" className="w-full sm:w-64">
              <Select value={area} onChange={(ev) => setArea(ev.target.value)} aria-label="Area" options={[{ value: '', label: 'Everything' }, ...AREAS.map((a) => ({ value: a.prefix, label: a.label }))]} />
            </Field>
          </div>
          {log.error ? (
            <p role="alert" className="mb-4 text-sm text-down">
              {log.error instanceof ProblemError ? log.error.detail || log.error.title : 'The activity log could not be loaded.'}
            </p>
          ) : null}
          <DataTable<AuditEvent>
            columns={columns}
            rows={log.rows}
            loading={log.isPending}
            getRowId={(e) => e.id}
            caption="Activity"
            density="compact"
            hasMore={log.hasNextPage}
            onLoadMore={() => void log.fetchNextPage()}
            loadingMore={log.isFetchingNextPage}
            empty={<EmptyState size="sm" title="Nothing here yet" description={actor || area ? 'Nothing matches these filters.' : 'Sign-ins, invitations, keys and changes to your workspace appear here as they happen.'} />}
          />
        </>
      )}
    </PageContainer>
  )
}

const PAGE = 50

/** The log, a page at a time (the same shape as the payments module's cursor lists). */
function useAuditLog(params: AuditListParams, enabled: boolean) {
  const client = useOwletlyClient()
  const q = useInfiniteQuery<Page<AuditEvent>, ProblemError, { pages: Page<AuditEvent>[] }, ReturnType<typeof identityKeys.audit>, string | null>({
    queryKey: identityKeys.audit(params),
    initialPageParam: null,
    queryFn: ({ pageParam, signal }) => identity.listAudit(client, { ...params, cursor: pageParam ?? undefined }, { signal }),
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    enabled,
  })
  const rows = useMemo(() => q.data?.pages.flatMap((p) => p.data), [q.data])
  return { ...q, rows }
}

function Who({ actor, names }: { actor: AuditActor; names: Map<string, string> }) {
  const name = actor.type === 'platform_admin' ? 'Owletly support' : names.get(actor.id) || actor.name || (actor.type === 'system' ? 'Owletly' : 'Former member')
  return (
    <span className="flex flex-wrap items-center gap-1.5">
      <span className="text-fg">{name}</span>
      {actor.type === 'api_key' ? <Badge tone="neutral">Key</Badge> : null}
      {actor.type === 'agent' ? <Badge tone="product">Autopilot</Badge> : null}
      {actor.type === 'system' ? <Badge tone="neutral">Automatic</Badge> : null}
      {actor.type === 'platform_admin' ? <Badge tone="info">Support</Badge> : null}
    </span>
  )
}

/** The areas a merchant may narrow the log to: the module prefix of the action key. */
const AREAS: { prefix: string; label: string }[] = [
  { prefix: 'identity.', label: 'Team, keys and sign-in' },
  { prefix: 'books.', label: 'Books' },
  { prefix: 'sales.', label: 'Orders' },
  { prefix: 'crm.', label: 'Contacts' },
  { prefix: 'stock.', label: 'Stock' },
  { prefix: 'payments.', label: 'Payments' },
  { prefix: 'checkout.', label: 'Checkout' },
  { prefix: 'closer.', label: 'Inbox' },
  { prefix: 'shield.', label: 'Shield' },
  { prefix: 'billing.', label: 'Your Owletly plan' },
  { prefix: 'ops.', label: 'Owletly support' },
]

const moduleOf = (action: string): string => action.split('.')[0] ?? ''
const areaLabel = (module: string): string => AREAS.find((a) => a.prefix === module + '.')?.label ?? humanize(module)

const WORDS: Record<string, string> = { api_key: 'API key', mfa: 'two-step login', totp: 'authenticator', oauth: 'assistant sign-in', two_step: 'two-step login', pii: 'personal data' }

/** "identity.api_key.created" → "API key created". */
export function describeAction(action: string): string {
  const parts = action.split('.').slice(1)
  if (!parts.length) return humanize(action)
  const text = parts.map((p) => WORDS[p] ?? p.replace(/_/g, ' ')).join(' ')
  return text.charAt(0).toUpperCase() + text.slice(1)
}

function humanize(s: string): string {
  const t = s.replace(/[_.]+/g, ' ').trim()
  return t ? t.charAt(0).toUpperCase() + t.slice(1) : s
}

const shortId = (id: string): string => (id.length > 12 ? '…' + id.slice(-8) : id)
