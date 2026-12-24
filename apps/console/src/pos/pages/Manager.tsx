import { useState } from 'react'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { pos, posKeys, type Sale } from '@owletly/sdk/modules/pos'
import { Badge, Button, ConfirmDialog, EmptyState, formatDateTime, formatMoney } from '@owletly/ui'
import { usePosCopy } from '../lib/i18n'
import { discardHeld, reringHeld, retryHeld, type QueuedSale } from '../lib/queue'
import { useTill } from '../till'

/**
 * The manager's view of this till (D-1680: nothing sold offline is silently accepted): sales the server refused (held:
 * send again, ring up again in the open session, or give up by hand), sales sold past the last synced stock, sales
 * still waiting to be sent, and from the server the register's sales sold past the stock, those synced after their
 * session closed and those whose receipt shows another seller than the branch had when they synced (B9: printed before
 * a BIN, name or address change reached the till).
 *
 * Ringing a held sale up again: a branch manager (pos.register.manage) rings it up at the price the customer paid
 * (`priced_at`: the instant it was sold, within max_offline_hours), so a price that changed since does not refuse it
 * again; a cashier's re-ring is priced now.
 */
/**
 * Refusals a resend cannot cure, because the sale itself carries the cause: a wallet TrxID already recorded for another
 * sale (B5). Sending it again or ringing it up again sends the same TrxID, so the manager can only give it up and sell
 * it again with the right one (runbook §5).
 */
const GIVE_UP_ONLY = new Set(['reference_taken'])

export function Component() {
  const t = useTill()
  const copy = usePosCopy()
  const c = copy.manager
  const manager = t.can('pos.register.manage')
  const [discarding, setDiscarding] = useState<QueuedSale | null>(null)
  const held = t.queue.filter((q) => q.status === 'held')
  const waiting = t.queue.filter((q) => q.status === 'pending')
  const flagged = [...t.queue.filter((q) => q.oversold.length > 0), ...t.recent.filter((r) => r.oversold)]
  const oversold = useOwletlyQuery(posKeys.sales({ register_id: t.registerId, oversold: true }), (c, { signal }) => pos.listSales(c, { register_id: t.registerId, oversold: true, limit: 50 }, { signal }), {
    enabled: t.online,
    retry: false,
  })
  const late = useOwletlyQuery(posKeys.sales({ register_id: t.registerId, late: true }), (c, { signal }) => pos.listSales(c, { register_id: t.registerId, late: true, limit: 50 }, { signal }), {
    enabled: t.online,
    retry: false,
  })
  const sellerDiffers = useOwletlyQuery(
    posKeys.sales({ register_id: t.registerId, seller_differs: true }),
    (c, { signal }) => pos.listSales(c, { register_id: t.registerId, seller_differs: true, limit: 50 }, { signal }),
    { enabled: t.online, retry: false },
  )
  const m = (minor: number, cur = t.meta?.currency ?? 'BDT') => formatMoney(minor, { currency: cur })
  const act = async (fn: () => Promise<void>) => {
    await fn()
    await t.reload()
    if (t.online) void t.flush()
  }

  return (
    <main className="mx-auto w-full max-w-4xl space-y-6 p-4">
      <h1 className="font-display text-xl font-semibold">{c.title}</h1>

      <section aria-labelledby="held" className="space-y-2">
        <h2 id="held" className="font-medium">
          {c.held(held.length)}
        </h2>
        {held.length === 0 && <p className="text-sm text-fg-subtle">{c.heldNone}</p>}
        <ul className="space-y-2">
          {held.map((q) => (
            <li key={q.key} className="space-y-2 rounded-xl border border-down/40 bg-surface p-3" aria-label={c.heldLabel(q.receipt.number)}>
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="font-medium">
                  {q.receipt.number} · {formatDateTime(q.input.sold_at ?? q.createdAt, 'datetime')}
                </span>
                <span className="font-semibold tabular-nums">{m(q.receipt.totalMinor, q.receipt.currency)}</span>
              </div>
              <p className="text-sm">
                <Badge tone="down">{q.error?.code}</Badge> {c.why[q.error?.code ?? ''] ?? q.error?.detail}
              </p>
              <div className="flex flex-wrap gap-2">
                {!GIVE_UP_ONLY.has(q.error?.code ?? '') && (
                  <Button size="sm" disabled={!t.online} onClick={() => void act(() => retryHeld(t.store, q.key))}>
                    {c.sendAgain}
                  </Button>
                )}
                {t.session && !GIVE_UP_ONLY.has(q.error?.code ?? '') && (
                  <Button
                    size="sm"
                    variant="primary"
                    disabled={!t.online}
                    onClick={() => void act(() => reringHeld(t.store, q.key, t.session!.id, new Date(), { atPaidPrice: manager && q.error?.code !== 'sold_too_long_ago' }))}
                  >
                    {manager && q.error?.code !== 'sold_too_long_ago' ? c.reringPaid : c.rering}
                  </Button>
                )}
                <Button size="sm" variant="ghost" onClick={() => setDiscarding(q)}>
                  {c.giveUp}
                </Button>
              </div>
            </li>
          ))}
        </ul>
      </section>

      <section aria-labelledby="flagged" className="space-y-2">
        <h2 id="flagged" className="font-medium">
          {c.flagged(flagged.length)}
        </h2>
        {flagged.length === 0 ? (
          <p className="text-sm text-fg-subtle">{copy.common.none}</p>
        ) : (
          <ul className="space-y-1 text-sm">
            {flagged.map((f) => (
              <li key={'key' in f ? f.key : f.clientId} className="flex justify-between gap-3">
                <span>
                  {'key' in f ? f.receipt.number : (f.number ?? f.receipt.number)} · {f.receipt.lines.map((l) => l.name).join(', ')}
                </span>
                <span className="tabular-nums">{m(f.receipt.totalMinor, f.receipt.currency)}</span>
              </li>
            ))}
          </ul>
        )}
      </section>

      <section aria-labelledby="waiting" className="space-y-2">
        <h2 id="waiting" className="font-medium">
          {c.waiting(waiting.length)}
        </h2>
        {waiting.length > 0 && (
          <ul className="space-y-1 text-sm">
            {waiting.map((q) => (
              <li key={q.key} className="flex justify-between gap-3">
                <span>
                  {q.receipt.number} · {formatDateTime(q.input.sold_at ?? q.createdAt, 'time')}
                  {q.attempts > 0 && c.tried(q.attempts)}
                </span>
                <span className="tabular-nums">{m(q.receipt.totalMinor, q.receipt.currency)}</span>
              </li>
            ))}
          </ul>
        )}
      </section>

      {t.online ? (
        <>
          <ServerList title={c.serverOversold} sales={oversold.data?.data} failed={oversold.isError} m={m} />
          <ServerList title={c.serverLate} sales={late.data?.data} failed={late.isError} m={m} />
          <ServerList title={c.serverSellerDiffers} sales={sellerDiffers.data?.data} failed={sellerDiffers.isError} m={m} />
        </>
      ) : (
        <EmptyState size="sm" title={c.serverNeedsNetwork} description={c.serverNeedsNetworkHelp} />
      )}

      <ConfirmDialog
        open={discarding !== null}
        onClose={() => setDiscarding(null)}
        tone="danger"
        title={c.giveUpTitle(discarding?.receipt.number ?? '')}
        description={c.giveUpHelp}
        confirmLabel={c.giveUpConfirm}
        onConfirm={async () => {
          if (discarding) await act(() => discardHeld(t.store, discarding.key))
          setDiscarding(null)
        }}
      />
    </main>
  )
}

function ServerList({ title, sales, failed, m }: { title: string; sales: Sale[] | undefined; failed: boolean; m: (minor: number, cur?: string) => string }) {
  const copy = usePosCopy()
  return (
    <section className="space-y-2">
      <h2 className="font-medium">{title}</h2>
      {failed ? (
        <p className="text-sm text-fg-subtle">{copy.common.serverUnreachable}</p>
      ) : !sales || sales.length === 0 ? (
        <p className="text-sm text-fg-subtle">{copy.common.none}</p>
      ) : (
        <ul className="space-y-1 text-sm">
          {sales.map((s) => (
            <li key={s.id} className="flex justify-between gap-3">
              <span>
                {s.number} · {formatDateTime(s.sold_at, 'datetime')}
              </span>
              <span className="tabular-nums">{m(s.total_minor, s.currency)}</span>
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}
