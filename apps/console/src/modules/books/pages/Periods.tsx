import { useState } from 'react'
import { Lock, LockOpen } from 'lucide-react'
import { books, booksKeys, type FiscalPeriod } from '@owletly/sdk/modules/books'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { Badge, Button, ConfirmDialog, DateTime, Dialog, Field, Skeleton, Textarea, cn, useToast } from '@owletly/ui'
import { BooksPage, GatedButton, Note, Panel, SectionTitle } from '../components/ui'
import { formatBizDate, formatMonth, todayDhaka } from '../lib/dates'
import { createdByLabel } from '../lib/labels'
import { PERM, usePermissions } from '../lib/permissions'
import { ProblemNotice, fieldError, problemMessage } from '../lib/problem'
import { useBooksWritten, useCompany } from '../lib/queries'

/** Monthly fiscal periods; locking closes every month up to a date so nothing can post into it. */
export function Component() {
  const perms = usePermissions()
  const company = useCompany()
  const periods = useOwletlyQuery(booksKeys.periods(), (c, { signal }) => books.listPeriods(c, undefined, { signal }).then((r) => r.data), { staleTime: 60_000 })
  const [lockTarget, setLockTarget] = useState<FiscalPeriod | null>(null)
  const [reopenTarget, setReopenTarget] = useState<FiscalPeriod | null>(null)
  const today = todayDhaka()
  const canLock = perms.can(PERM.lock)

  const years = new Map<number, FiscalPeriod[]>()
  for (const p of periods.data ?? []) years.set(p.fiscal_year, [...(years.get(p.fiscal_year) ?? []), p])
  const sortedYears = [...years.entries()].sort((a, b) => b[0] - a[0])
  const all = [...(periods.data ?? [])].sort((a, b) => a.starts_on.localeCompare(b.starts_on))
  const firstOpen = all.find((p) => !p.locked)
  const lastLocked = [...all].reverse().find((p) => p.locked)
  const c = company.data

  return (
    <BooksPage
      title="Fiscal periods"
      description="The books run on the Bangladesh fiscal year, July to June. Lock a month once its VAT return is filed and its numbers are final: nothing can post into it afterwards, and automatic postings move to the first open day."
      meta={
        c ? (
          c.lock_date ? (
            <Badge tone="neutral" icon={<Lock />}>
              Locked through {formatBizDate(c.lock_date)}
            </Badge>
          ) : (
            <Badge tone="neutral" icon={<LockOpen />}>
              Nothing locked
            </Badge>
          )
        ) : null
      }
    >
      {c?.soft_lock_date ? (
        <p className="mb-4 text-sm text-fg-muted">
          Manual entries are also blocked on or before {formatBizDate(c.soft_lock_date)} (the soft lock in books settings).
        </p>
      ) : null}
      {periods.isError ? (
        <ProblemNotice error={periods.error} title="Periods could not be loaded" onRetry={() => void periods.refetch()} />
      ) : periods.isPending ? (
        <Panel className="p-5">
          <div className="grid gap-3 sm:grid-cols-3 lg:grid-cols-4">
            {Array.from({ length: 12 }, (_, i) => (
              <Skeleton key={i} className="h-16" />
            ))}
          </div>
        </Panel>
      ) : (
        <div className="flex flex-col gap-8">
          {sortedYears.map(([fy, ps]) => (
            <section key={fy} aria-labelledby={`fy-${fy}`}>
              <SectionTitle
                id={`fy-${fy}`}
                className="mb-3"
                aside={
                  <span className="text-sm text-fg-subtle">
                    {ps.filter((p) => p.locked).length} of {ps.length} months locked
                  </span>
                }
              >
                FY {fy}-{String((fy + 1) % 100).padStart(2, '0')}
              </SectionTitle>
              <ol className="grid gap-2 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4">
                {ps
                  .sort((a, b) => a.starts_on.localeCompare(b.starts_on))
                  .map((p) => {
                    const ended = p.ends_on <= today
                    const current = p.starts_on <= today && today <= p.ends_on
                    const isNextToLock = firstOpen?.id === p.id
                    const lockable = !p.locked && ended
                    return (
                      <li
                        key={p.id}
                        className={cn(
                          'flex min-h-[92px] flex-col justify-between gap-2 rounded-lg border px-4 py-3',
                          p.locked ? 'border-line bg-sunken/60' : 'border-line bg-surface',
                          current && 'border-product',
                        )}
                      >
                        <div className="flex items-start justify-between gap-2">
                          <div>
                            <p className="font-medium text-fg">{formatMonth(p.name)}</p>
                            <p className="text-xs text-fg-subtle">
                              {formatBizDate(p.starts_on)} to {formatBizDate(p.ends_on)}
                            </p>
                          </div>
                          {p.locked ? (
                            <Badge tone="neutral" icon={<Lock />}>
                              Locked
                            </Badge>
                          ) : current ? (
                            <Badge tone="product">This month</Badge>
                          ) : !ended ? (
                            <span className="text-xs text-fg-subtle">Not started</span>
                          ) : (
                            <Badge tone="ok" icon={<LockOpen />}>
                              Open
                            </Badge>
                          )}
                        </div>
                        {p.locked ? (
                          <div className="flex items-end justify-between gap-2">
                            <p className="text-xs text-fg-subtle">
                              {p.locked_at ? <DateTime value={p.locked_at} format="date" /> : null}
                              {p.locked_by ? `, ${createdByLabel(p.locked_by)}` : ''}
                            </p>
                            {lastLocked?.id === p.id ? (
                              <GatedButton allowed={canLock} size="sm" variant="ghost" icon={<LockOpen />} onClick={() => setReopenTarget(p)}>
                                Reopen
                              </GatedButton>
                            ) : null}
                          </div>
                        ) : lockable ? (
                          <div className="flex justify-end">
                            <GatedButton
                              allowed={canLock}
                              size="sm"
                              variant={isNextToLock ? 'secondary' : 'ghost'}
                              icon={<Lock />}
                              onClick={() => setLockTarget(p)}
                            >
                              {isNextToLock ? 'Lock' : 'Lock through here'}
                            </GatedButton>
                          </div>
                        ) : null}
                      </li>
                    )
                  })}
              </ol>
            </section>
          ))}
          {!perms.loading && !canLock ? <Note>Only the owner, admins and accountants can lock or reopen periods.</Note> : null}
        </div>
      )}
      {lockTarget ? <LockDialog period={lockTarget} periods={all} onClose={() => setLockTarget(null)} /> : null}
      {reopenTarget ? <ReopenDialog period={reopenTarget} onClose={() => setReopenTarget(null)} /> : null}
    </BooksPage>
  )
}

function LockDialog({ period: p, periods, onClose }: { period: FiscalPeriod; periods: FiscalPeriod[]; onClose: () => void }) {
  const toast = useToast()
  const written = useBooksWritten()
  const lock = useOwletlyMutation((c) => books.lockPeriods(c, p.ends_on), {
    onSuccess: (r) => {
      written()
      toast.toast({
        tone: 'ok',
        title: `Locked through ${formatBizDate(r.through_date)}`,
        description: `${r.locked_periods.length} ${r.locked_periods.length === 1 ? 'month' : 'months'} locked.`,
      })
    },
  })
  const alsoLocks = periods.filter((x) => !x.locked && x.ends_on <= p.ends_on)
  return (
    <ConfirmDialog
      open
      onClose={onClose}
      tone="danger"
      title={`Lock the books through ${formatBizDate(p.ends_on)}?`}
      description={
        alsoLocks.length > 1
          ? `This locks ${alsoLocks.length} months (${alsoLocks.map((x) => formatMonth(x.name)).join(', ')}). Nothing can be posted on or before ${formatBizDate(p.ends_on)} until someone reopens them.`
          : `Nothing can be posted on or before ${formatBizDate(p.ends_on)} until someone reopens the month. Late automatic postings move to the first open day.`
      }
      requireText={p.name}
      confirmLabel={`Lock ${formatMonth(p.name)}`}
      onConfirm={async () => {
        try {
          await lock.mutateAsync()
        } catch (e) {
          throw new Error(problemMessage(e), { cause: e })
        }
      }}
    >
      <p className="text-sm text-fg-muted">Locking is recorded in the audit log with your name.</p>
    </ConfirmDialog>
  )
}

function ReopenDialog({ period: p, onClose }: { period: FiscalPeriod; onClose: () => void }) {
  const toast = useToast()
  const written = useBooksWritten()
  const [reason, setReason] = useState('')
  const reopen = useOwletlyMutation((c) => books.reopenPeriods(c, p.starts_on, reason.trim()), {
    onSuccess: () => {
      written()
      toast.toast({ tone: 'ok', title: `${formatMonth(p.name)} reopened` })
      onClose()
    },
  })
  return (
    <Dialog
      open
      onClose={() => !reopen.isPending && onClose()}
      title={`Reopen ${formatMonth(p.name)}?`}
      description={`Postings dated from ${formatBizDate(p.starts_on)} are allowed again. If its VAT return was already filed, a change here will not match it.`}
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={reopen.isPending}>
            Keep it locked
          </Button>
          <Button variant="danger" icon={<LockOpen />} loading={reopen.isPending} disabled={!reason.trim()} onClick={() => reopen.mutate()}>
            Reopen month
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-4">
        {reopen.error ? <ProblemNotice error={reopen.error} compact /> : null}
        <Field label="Reason" required help="Recorded in the audit log with your name." error={fieldError(reopen.error, 'reason')}>
          <Textarea rows={2} value={reason} onChange={(e) => setReason(e.target.value)} placeholder="Supplier bill for October arrived late" />
        </Field>
      </div>
    </Dialog>
  )
}
