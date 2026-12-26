import { useMemo, useState } from 'react'
import { Link } from 'react-router'
import { Archive, ArchiveRestore, ChevronDown, ChevronRight, ChevronsDownUp, ChevronsUpDown, Pencil, Plus, ScrollText, Search, X } from 'lucide-react'
import { books, type AccountType, type AccountView } from '@owletly/sdk/modules/books'
import { useOwletlyMutation } from '@owletly/sdk/react'
import {
  Badge,
  Button,
  ConfirmDialog,
  Drawer,
  EmptyState,
  IconButton,
  Input,
  KeyValue,
  Money,
  Select,
  Skeleton,
  Switch,
  buttonClass,
  cn,
  useToast,
} from '@owletly/ui'
import { AccountDialog } from '../components/AccountDialog'
import { BooksPage, Bn, CheckMark, GatedButton, Note } from '../components/ui'
import { formatBizDate } from '../lib/dates'
import { useFilterParams } from '../../../lib/hooks'
import { ACCOUNT_TYPE, ACCOUNT_TYPES, subtypeLabel } from '../lib/labels'
import { PERM, usePermissions } from '../lib/permissions'
import { ProblemNotice, problemMessage } from '../lib/problem'
import { useAccounts, useBooksWritten } from '../lib/queries'
import { buildAccountTree, flattenTree, parentIds, type AccountNode } from '../lib/tree'

/** Chart of accounts: a tree per type with current balances; archive instead of delete. */
export function Component() {
  const perms = usePermissions()
  const [params, setParams] = useFilterParams()
  const showArchived = params.get('archived') === '1'
  const typeFilter = (ACCOUNT_TYPES as string[]).includes(params.get('type') ?? '') ? (params.get('type') as AccountType) : ''
  const [q, setQ] = useState('')
  const accounts = useAccounts({ archived: showArchived })
  const active = useAccounts()
  const [collapsed, setCollapsed] = useState<Set<string>>(new Set())
  const [openId, setOpenId] = useState<string | null>(null)
  const [dialog, setDialog] = useState<{ mode: 'new'; type: AccountType } | { mode: 'edit'; account: AccountView } | null>(null)

  const all = accounts.data
  const groups = useMemo(() => buildAccountTree((all ?? []).filter((a) => !typeFilter || a.type === typeFilter)), [all, typeFilter])
  const needle = q.trim().toLowerCase()
  const matches = useMemo(
    () =>
      needle
        ? (all ?? []).filter(
            (a) =>
              (!typeFilter || a.type === typeFilter) &&
              (a.code.toLowerCase().includes(needle) ||
                a.name.toLowerCase().includes(needle) ||
                a.name_bn.includes(q.trim()) ||
                subtypeLabel(a.subtype).toLowerCase().includes(needle)),
          )
        : null,
    [all, needle, q, typeFilter],
  )
  const parents = useMemo(() => parentIds(groups), [groups])
  const allCollapsed = parents.length > 0 && parents.every((id) => collapsed.has(id))
  const opened = (all ?? []).find((a) => a.id === openId) ?? null

  const toggle = (id: string) =>
    setCollapsed((s) => {
      const n = new Set(s)
      if (n.has(id)) n.delete(id)
      else n.add(id)
      return n
    })

  // The accounting identity over current balances: assets = liabilities + equity + (income − expenses).
  const t = Object.fromEntries(buildAccountTree(active.data ?? []).map((g) => [g.type, g.total])) as Record<AccountType, number>
  const profit = (t.income ?? 0) - (t.expense ?? 0)
  const offBy = (t.asset ?? 0) - ((t.liability ?? 0) + (t.equity ?? 0) + profit)

  return (
    <BooksPage
      title="Chart of accounts"
      description="Every account the ledger posts to, grouped by type, with today’s balance. Accounts are archived, never deleted, so history stays intact."
      actions={
        perms.can(PERM.settings) ? (
          <Button variant="primary" icon={<Plus />} onClick={() => setDialog({ mode: 'new', type: typeFilter || 'asset' })}>
            New account
          </Button>
        ) : null
      }
    >
      <div className="mb-4 flex flex-wrap items-center gap-2">
        <div className="min-w-[16rem] flex-1 basis-60">
          <label htmlFor="coa-q" className="sr-only">
            Find an account
          </label>
          <Input
            id="coa-q"
            type="search"
            value={q}
            onChange={(e) => setQ(e.target.value)}
            placeholder="Code, name or kind (1150, bKash, ভ্যাট)"
            leading={<Search />}
            autoComplete="off"
          />
        </div>
        <Select
          aria-label="Account type"
          value={typeFilter}
          onChange={(e) => setParams({ type: e.target.value })}
          className="w-40"
          options={[
            { value: '', label: 'All types' },
            ...ACCOUNT_TYPES.map((x) => ({
              value: x,
              label: ACCOUNT_TYPE[x].plural,
            })),
          ]}
        />
        <label className="flex h-8.5 items-center gap-2 px-1 text-sm text-fg-muted">
          <Switch checked={showArchived} onCheckedChange={(v) => setParams({ archived: v ? '1' : '' })} tone="product" size="sm" />
          Show archived
        </label>
        {!matches && parents.length ? (
          <Button
            variant="ghost"
            icon={allCollapsed ? <ChevronsUpDown /> : <ChevronsDownUp />}
            onClick={() => setCollapsed(allCollapsed ? new Set() : new Set(parents))}
          >
            {allCollapsed ? 'Expand all' : 'Collapse all'}
          </Button>
        ) : null}
        {q || typeFilter ? (
          <Button
            variant="ghost"
            icon={<X />}
            onClick={() => {
              setQ('')
              setParams({ type: '' })
            }}
          >
            Clear
          </Button>
        ) : null}
      </div>

      {accounts.isError ? (
        <ProblemNotice error={accounts.error} title="The chart of accounts could not be loaded" onRetry={() => void accounts.refetch()} />
      ) : (
        <div className="overflow-hidden rounded-lg border border-line bg-surface">
          <div className="owletly-scroll relative overflow-x-auto">
            <table className="w-full border-collapse text-sm">
              <caption className="sr-only">Chart of accounts with current balances</caption>
              <thead>
                <tr className="border-b border-line bg-surface-2/60 text-xs text-fg-subtle">
                  <th scope="col" className="h-9 px-4 text-left font-medium">
                    Account
                  </th>
                  <th scope="col" className="hidden h-9 px-4 text-left font-medium md:table-cell">
                    Kind
                  </th>
                  <th scope="col" className="h-9 px-4 text-right font-medium">
                    Balance
                  </th>
                </tr>
              </thead>
              {accounts.isPending ? (
                <tbody>
                  {Array.from({ length: 10 }, (_, i) => (
                    <tr key={i} className="border-b border-line">
                      <td className="px-4 py-2.5">
                        <Skeleton className="h-3.5 w-64 max-w-full" />
                      </td>
                      <td className="hidden px-4 py-2.5 md:table-cell">
                        <Skeleton className="h-3.5 w-24" />
                      </td>
                      <td className="px-4 py-2.5">
                        <Skeleton className="ml-auto h-3.5 w-24" />
                      </td>
                    </tr>
                  ))}
                </tbody>
              ) : matches ? (
                <tbody>
                  {matches.map((a) => (
                    <AccountRow key={a.id} account={a} depth={0} total={a.balance_minor} onOpen={() => setOpenId(a.id)} />
                  ))}
                </tbody>
              ) : (
                groups
                  .filter((g) => g.nodes.length)
                  .map((g) => (
                    <tbody key={g.type}>
                      <tr className="border-b border-line bg-sunken/60">
                        <th scope="rowgroup" colSpan={2} className="px-4 py-2 text-left">
                          <span className="font-display text-sm font-medium text-fg">{ACCOUNT_TYPE[g.type].plural}</span>
                          <span className="ml-2 text-xs font-normal text-fg-subtle">
                            {g.count} {g.count === 1 ? 'account' : 'accounts'}, {ACCOUNT_TYPE[g.type].normal} balance
                          </span>
                        </th>
                        <td className="px-4 py-2 text-right">
                          <Money minor={g.total} className="font-semibold" />
                        </td>
                      </tr>
                      {flattenTree(g.nodes, collapsed).map((n) => (
                        <AccountRow
                          key={n.account.id}
                          account={n.account}
                          depth={n.depth}
                          total={n.total}
                          node={n}
                          collapsed={collapsed.has(n.account.id)}
                          onToggle={() => toggle(n.account.id)}
                          onOpen={() => setOpenId(n.account.id)}
                        />
                      ))}
                    </tbody>
                  ))
              )}
            </table>
          </div>
          {!accounts.isPending && (matches ? matches.length === 0 : groups.every((g) => g.nodes.length === 0)) ? (
            <EmptyState
              size="sm"
              title={matches ? `No account matches “${q.trim()}”` : 'No accounts yet'}
              description={matches ? 'Try the code (1150) or a word from the name.' : 'The Bangladesh chart is added the first time books is used.'}
            />
          ) : null}
          {!matches && !typeFilter && !showArchived && active.data ? (
            <div className="flex flex-wrap items-center justify-between gap-3 border-t border-line bg-surface-2/40 px-4 py-3 text-sm">
              <p className="text-fg-muted">
                Assets <Money minor={t.asset ?? 0} className="text-fg" /> = Liabilities <Money minor={t.liability ?? 0} className="text-fg" /> + Equity{' '}
                <Money minor={t.equity ?? 0} className="text-fg" /> + profit so far <Money minor={profit} className="text-fg" />
              </p>
              <CheckMark ok={offBy === 0} offBy={offBy} />
            </div>
          ) : null}
        </div>
      )}

      <AccountDrawer
        account={opened}
        onClose={() => setOpenId(null)}
        onEdit={(a) => {
          setOpenId(null)
          setDialog({ mode: 'edit', account: a })
        }}
        canManage={perms.can(PERM.settings)}
        parentName={opened?.parent_id ? (all ?? []).find((a) => a.id === opened.parent_id) : undefined}
      />
      <AccountDialog
        open={dialog !== null}
        onClose={() => setDialog(null)}
        account={dialog?.mode === 'edit' ? dialog.account : null}
        defaultType={dialog?.mode === 'new' ? dialog.type : 'asset'}
        accounts={active.data}
      />
    </BooksPage>
  )
}

function AccountRow({
  account: a,
  depth,
  total,
  node,
  collapsed,
  onToggle,
  onOpen,
}: {
  account: AccountView
  depth: number
  total: number
  node?: AccountNode
  collapsed?: boolean
  onToggle?: () => void
  onOpen: () => void
}) {
  const hasChildren = Boolean(node?.children.length)
  return (
    <tr className={cn('border-b border-line transition-colors last:border-0 hover:bg-surface-2/70', a.archived_at && 'text-fg-subtle')}>
      <td className="py-2 pr-4" style={{ paddingLeft: 12 + depth * 20 }}>
        <div className="flex min-w-0 items-start gap-1">
          {hasChildren ? (
            <IconButton
              size="sm"
              aria-label={`${collapsed ? 'Show' : 'Hide'} accounts under ${a.code}`}
              aria-expanded={!collapsed}
              onClick={onToggle}
              className="-my-0.5 shrink-0"
            >
              {collapsed ? <ChevronRight /> : <ChevronDown />}
            </IconButton>
          ) : (
            <span className="w-7 shrink-0" aria-hidden="true" />
          )}
          <button
            type="button"
            onClick={onOpen}
            className="min-w-0 rounded-sm text-left outline-none hover:underline focus-visible:ring-2 focus-visible:ring-focus"
          >
            <span className="mr-2 font-mono text-xs text-fg-subtle">{a.code}</span>
            <span className={cn(a.archived_at ? 'text-fg-subtle line-through decoration-fg-faint' : 'text-fg', hasChildren && 'font-medium')}>{a.name}</span>
            {a.name_bn ? (
              <span className="block">
                <Bn className="text-fg-subtle">{a.name_bn}</Bn>
              </span>
            ) : null}
          </button>
          <span className="ml-1 flex shrink-0 flex-wrap gap-1 pt-0.5">{a.archived_at ? <Badge tone="neutral">Archived</Badge> : null}</span>
        </div>
      </td>
      <td className="hidden px-4 py-2 align-top text-fg-muted md:table-cell">
        {a.subtype ? subtypeLabel(a.subtype) : <span className="text-fg-faint">—</span>}
      </td>
      <td className="px-4 py-2 text-right align-top">
        <Money minor={total} className={cn(hasChildren && 'font-medium', total === 0 && 'text-fg-faint')} />
        {hasChildren && total !== a.balance_minor ? <span className="block text-2xs text-fg-subtle">incl. sub-accounts</span> : null}
      </td>
    </tr>
  )
}

function AccountDrawer({
  account: a,
  onClose,
  onEdit,
  canManage,
  parentName,
}: {
  account: AccountView | null
  onClose: () => void
  onEdit: (a: AccountView) => void
  canManage: boolean
  parentName?: AccountView
}) {
  const toast = useToast()
  const written = useBooksWritten()
  const [confirm, setConfirm] = useState(false)
  const archive = useOwletlyMutation((c, v: { id: string; archive: boolean }) => (v.archive ? books.archiveAccount(c, v.id) : books.restoreAccount(c, v.id)), {
    onSuccess: (acc) => {
      written()
      toast.toast({
        tone: 'ok',
        title: acc.archived_at ? `Archived ${acc.code} ${acc.name}` : `Restored ${acc.code} ${acc.name}`,
      })
    },
  })
  if (!a) return null
  const archiveReason = a.is_system
    ? 'Automation posts to this account, so it cannot be archived. Remap the setting first.'
    : a.balance_minor !== 0
      ? 'Move the balance to another account first: archived accounts take no postings.'
      : undefined
  return (
    <Drawer
      open
      onClose={onClose}
      title={
        <span>
          <span className="mr-2 font-mono text-sm text-fg-subtle">{a.code}</span>
          {a.name}
        </span>
      }
      description={a.name_bn ? <Bn>{a.name_bn}</Bn> : undefined}
      footer={
        <div className="flex w-full flex-wrap items-center justify-end gap-2">
          {a.archived_at ? (
            <GatedButton
              allowed={canManage}
              variant="secondary"
              icon={<ArchiveRestore />}
              loading={archive.isPending}
              onClick={() => archive.mutate({ id: a.id, archive: false })}
            >
              Restore
            </GatedButton>
          ) : (
            <GatedButton
              allowed={canManage && !archiveReason}
              reason={canManage ? archiveReason : undefined}
              variant="ghost"
              icon={<Archive />}
              onClick={() => setConfirm(true)}
            >
              Archive
            </GatedButton>
          )}
          <GatedButton
            allowed={canManage && !a.archived_at}
            reason={a.archived_at ? 'Restore the account to edit it.' : undefined}
            variant="secondary"
            icon={<Pencil />}
            onClick={() => onEdit(a)}
          >
            Edit
          </GatedButton>
        </div>
      }
    >
      <div className="flex flex-col gap-6 px-5 py-5">
        {archive.error ? <ProblemNotice error={archive.error} compact /> : null}
        <div>
          <p className="text-sm text-fg-muted">Balance today</p>
          <Money minor={a.balance_minor} className="font-display text-2xl font-semibold" />
          <p className="mt-0.5 text-xs text-fg-subtle">
            {ACCOUNT_TYPE[a.type].label} account, normally a {ACCOUNT_TYPE[a.type].normal} balance.
          </p>
        </div>
        <div className="flex flex-wrap gap-2">
          <Link to={`/books/reports/general-ledger?account=${encodeURIComponent(a.code)}`} className={buttonClass({ variant: 'secondary', size: 'sm' })}>
            <ScrollText aria-hidden="true" />
            Open ledger
          </Link>
          <Link to={`/books/entries?account=${a.id}`} className={buttonClass({ variant: 'ghost', size: 'sm' })}>
            Journal entries
          </Link>
        </div>
        <KeyValue
          items={[
            { label: 'Type', value: ACCOUNT_TYPE[a.type].label },
            {
              label: 'Kind',
              value: a.subtype ? subtypeLabel(a.subtype) : null,
            },
            {
              label: 'Parent',
              value: parentName ? `${parentName.code} ${parentName.name}` : null,
            },
            {
              label: 'Reconcilable',
              value: a.reconcilable ? 'Yes, matched against statements' : 'No',
            },
            { label: 'Currency', value: a.currency ?? 'Any (base BDT)' },
            { label: 'Used by automation', value: a.is_system ? 'Yes' : 'No' },
            {
              label: 'Archived',
              value: a.archived_at ? formatBizDate(a.archived_at.slice(0, 10)) : null,
            },
            { label: 'Notes', value: a.description || null },
          ]}
        />
        {!canManage ? <Note>Only roles that manage books settings (accountant, admin, owner) can change the chart.</Note> : null}
      </div>
      <ConfirmDialog
        open={confirm}
        onClose={() => setConfirm(false)}
        title={`Archive ${a.code} ${a.name}?`}
        description="It disappears from pickers and takes no new postings. Its history stays in every report, and you can restore it later."
        confirmLabel="Archive account"
        onConfirm={async () => {
          try {
            await archive.mutateAsync({ id: a.id, archive: true })
          } catch (e) {
            throw new Error(problemMessage(e), { cause: e })
          }
        }}
      />
    </Drawer>
  )
}
