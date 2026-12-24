import { useEffect, useState } from 'react'
import { Link, useNavigate } from 'react-router'
import { ArrowLeft, CloudOff, RefreshCw, Settings2 } from 'lucide-react'
import { identity, identityKeys } from '@owletly/sdk'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { pos, posKeys, type Register } from '@owletly/sdk/modules/pos'
import { stock, stockKeys } from '@owletly/sdk/modules/stock'
import { Badge, Button, EmptyState, Kbd, OwlLoader, Wordmark, buttonClass } from '@owletly/ui'
import { hasPermission } from '../../modules/stock/lib/permissions'
import { useActiveBranch } from '../../shell/branch'
import { openPosStore } from '../lib/db'
import { useOnline } from '../lib/online'
import { applyUpdate, useUpdateReady } from '../lib/sw'
import { usePosCopy } from '../lib/i18n'
import { LanguageSwitch } from '../components/LanguageSwitch'

const CACHE = 'pos:registers'

/**
 * Picks the register to sell at: the registers of my branches (the server narrows a cashier's list to their branch,
 * B2), for the console's active branch when one is chosen. Remembered on this device for an offline start. Number keys
 * open the first nine.
 */
export function Component() {
  const [branch] = useActiveBranch()
  const online = useOnline()
  const navigate = useNavigate()
  const update = useUpdateReady()
  const copy = usePosCopy()
  const c = copy.picker
  const offlineLabel = copy.common.offline
  const me = useOwletlyQuery(identityKeys.me(), (c, { signal }) => identity.me(c, { signal }), { staleTime: 5 * 60_000, retry: false })
  const regs = useOwletlyQuery(posKeys.registers(branch || undefined), (c, { signal }) => pos.listRegisters(c, { branch_id: branch || undefined }, { signal }), { retry: false })
  const branches = useOwletlyQuery(stockKeys.branches(), (c, { signal }) => stock.listBranches(c, undefined, { signal }), { staleTime: 5 * 60_000, retry: false })
  const [cached, setCached] = useState<Register[] | null>(null)
  const [waiting, setWaiting] = useState<Record<string, number>>({})

  useEffect(() => {
    let live = true
    void openPosStore().then(async (s) => {
      if (regs.data) await s.put('kv', CACHE, regs.data.data)
      const list = regs.data?.data ?? (await s.get<Register[]>('kv', CACHE)) ?? []
      const counts: Record<string, number> = {}
      for (const r of list) counts[r.id] = (await s.list('queue', `${r.id}:`)).length
      if (live) {
        setCached(list)
        setWaiting(counts)
      }
    })
    return () => {
      live = false
    }
  }, [regs.data])

  const list = regs.data?.data ?? cached
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const n = Number(e.key)
      const tag = (e.target as HTMLElement | null)?.tagName
      if (!list || !Number.isInteger(n) || n < 1 || n > 9 || tag === 'INPUT' || tag === 'TEXTAREA') return
      const r = list[n - 1]
      if (r) navigate(`/pos/r/${r.id}`)
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [list, navigate])

  const branchName = (id: string) => branches.data?.data.find((b) => b.id === id)?.name ?? ''
  const manage = hasPermission(me.data?.permissions, 'pos.register.manage')

  return (
    <main className="mx-auto flex min-h-dvh max-w-4xl flex-col gap-6 px-4 py-6">
      <header className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-3">
          <Link to="/" className={buttonClass({ variant: 'ghost', size: 'sm' })} aria-label={c.back}>
            <ArrowLeft />
          </Link>
          <Wordmark product="erp" size="sm" />
          <h1 className="font-display text-xl font-semibold">{c.title}</h1>
        </div>
        <div className="flex items-center gap-2">
          {!online && (
            <Badge tone="degraded" icon={<CloudOff />}>
              {offlineLabel}
            </Badge>
          )}
          {manage && (
            <Link to="/pos/setup" className={buttonClass({ size: 'sm' })}>
              <Settings2 /> {c.registers}
            </Link>
          )}
          <LanguageSwitch />
        </div>
      </header>
      {update && (
        <div role="status" className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-line bg-surface p-3 text-sm">
          {c.updateReady}
          <Button size="sm" icon={<RefreshCw />} onClick={() => applyUpdate()}>
            {c.updateNow}
          </Button>
        </div>
      )}
      {!list ? (
        <OwlLoader label={c.finding} />
      ) : list.length === 0 ? (
        <EmptyState
          title={c.noRegister}
          description={manage ? c.noRegisterManage : c.noRegisterAsk}
          action={
            manage ? (
              <Link to="/pos/setup" className={buttonClass({ variant: 'accent' })}>
                {c.setUp}
              </Link>
            ) : undefined
          }
        />
      ) : (
        <ul className="grid gap-3 sm:grid-cols-2" aria-label={c.list}>
          {list.map((r, i) => (
            <li key={r.id}>
              <Link
                to={`/pos/r/${r.id}`}
                className="flex h-full flex-col gap-2 rounded-xl border border-line bg-surface p-4 shadow-xs transition-colors hover:border-line-strong focus-visible:outline-2 focus-visible:outline-focus"
              >
                <span className="flex items-center justify-between gap-2">
                  <span className="font-display text-lg font-semibold">{r.name}</span>
                  {i < 9 && <Kbd>{i + 1}</Kbd>}
                </span>
                <span className="text-sm text-fg-subtle">
                  {r.code}
                  {branchName(r.branch_id) && ` · ${branchName(r.branch_id)}`}
                </span>
                <span className="flex flex-wrap gap-2">
                  {r.open_session_id ? <Badge tone="ok">{c.sessionOpen}</Badge> : <Badge tone="neutral">{c.closed}</Badge>}
                  {r.allow_negative && <Badge tone="degraded">{c.sellsPast}</Badge>}
                  {(waiting[r.id] ?? 0) > 0 && <Badge tone="info">{c.notSynced(waiting[r.id] ?? 0)}</Badge>}
                </span>
              </Link>
            </li>
          ))}
        </ul>
      )}
      {regs.isError && list && <p className="text-sm text-fg-subtle">{c.remembered}</p>}
    </main>
  )
}
