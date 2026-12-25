import { useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { Check, PhoneCall, PhoneMissed, X } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import type { Order } from '@owletly/sdk/modules/sales'
import { salesKeys } from '@owletly/sdk/modules/sales'
import { shield, shieldKeys, type CallNumber, type ManualCallResult, type Verification } from '@owletly/sdk/modules/shield'
import { Button, Drawer, Field, Skeleton, Textarea, useToast } from '@owletly/ui'
import { readablePhone } from '../lib/format'
import { ProblemNotice, problemMessage } from '../lib/problem'
import { Bn } from './bits'

/**
 * The manual call queue (D-1683): automated voice stays off until a SIP trunk exists, so an order shield wants
 * confirmed by phone waits in "Needs your review". Staff call the customer from their own phone — the normalised number
 * as a tel: link — reading the Bangla script owletly-brain writes for the automated call, then mark the call. The result
 * moves the order as an automated call's would: confirmed approves it, declined cancels it, no answer keeps it here for
 * the next try until the attempts run out.
 */

/** Whether the order is waiting for its confirmation call (staff may mark one). */
export function awaitsCall(order: Order | undefined): boolean {
  return order?.status === 'voice_confirming'
}

const RESULTS: Array<{ result: ManualCallResult; label: string; done: string; variant: 'primary' | 'danger' | 'secondary'; icon: typeof Check }> = [
  { result: 'confirmed', label: 'Confirmed', done: 'Marked as confirmed: the order is approved for dispatch.', variant: 'primary', icon: Check },
  { result: 'declined', label: 'Declined', done: 'Marked as declined: the order is cancelled.', variant: 'danger', icon: X },
  { result: 'no_answer', label: 'No answer', done: 'Marked as no answer: the order stays here for the next try.', variant: 'secondary', icon: PhoneMissed },
]

/**
 * The customer's number on a review row: readable, and a tel: link to call it. The number is normalised on the server
 * (`listVerifications` with `include: 'call'`, the rule shield uses everywhere), whatever form the order stores.
 */
export function CallLink({ call }: { call: CallNumber | null | undefined }) {
  if (!call?.tel_url) return <span className="text-xs text-fg-subtle">No number that can be called</span>
  return (
    <a
      href={call.tel_url}
      className="inline-flex items-center gap-1 font-mono text-xs tabular-nums text-fg underline decoration-line-strong underline-offset-4 hover:decoration-fg"
    >
      <PhoneCall className="size-3.5" aria-hidden="true" />
      {readablePhone(call.phone)}
    </a>
  )
}

/**
 * The call drawer: number, Bangla script, and "Mark as called". `verification` should be the live review row (the
 * list's latest fetch), so a reload after a refused mark gives the attempt to mark next.
 */
export function ManualCallDrawer({ verification, order, onClose }: { verification: Verification | null; order?: Order; onClose: () => void }) {
  const qc = useQueryClient()
  const { toast } = useToast()
  // the note belongs to the order it was typed for: opening the drawer for another order never carries it over (it is
  // kept as that call's transcript, customer data on the wrong order otherwise)
  const orderId = verification?.order_id ?? ''
  const [draft, setDraft] = useState({ orderId: '', text: '' })
  const note = draft.orderId === orderId ? draft.text : ''
  const setNote = (text: string) => setDraft({ orderId, text })
  // the attempt being marked: a second click or a retry of the same mark is refused (409 attempt_already_marked)
  const attempt = (verification?.voice_attempts ?? 0) + 1
  const script = useOwletlyQuery(shieldKeys.callScript(orderId), (c, { signal }) => shield.callScript(c, orderId, { language: 'bn' }, { signal }), {
    enabled: Boolean(verification),
    staleTime: 5 * 60_000,
  })
  const mark = useOwletlyMutation((c, result: ManualCallResult) => shield.markCalled(c, orderId, { result, attempt, note: note.trim() || undefined }), {
    onSuccess: (_, result) => {
      void qc.invalidateQueries({ queryKey: shieldKeys.all })
      void qc.invalidateQueries({ queryKey: salesKeys.all })
      toast({ tone: 'ok', title: 'Call recorded', description: RESULTS.find((r) => r.result === result)?.done })
      close()
    },
    onError: (e) => {
      // 409: the order moved since this row was loaded (a colleague marked the same attempt, an automated call
      // started, it left the queue): reload it so the drawer marks the attempt the server expects next
      if (e instanceof ProblemError && e.status === 409) {
        void qc.invalidateQueries({ queryKey: shieldKeys.all })
        void qc.invalidateQueries({ queryKey: salesKeys.all })
      }
      toast({ tone: 'down', title: 'The call was not recorded', description: problemMessage(e) })
    },
  })
  const cs = script.data
  function close() {
    setDraft({ orderId: '', text: '' })
    mark.reset()
    onClose()
  }
  return (
    <Drawer
      open={Boolean(verification)}
      onClose={close}
      title={order?.number ? `Call about ${order.number}` : 'Call the customer'}
      description={order?.customer?.name}
      width={520}
      footer={
        <div className="flex w-full flex-wrap justify-end gap-2" role="group" aria-label="Mark as called">
          {RESULTS.map((r) => {
            const Icon = r.icon
            return (
              <Button
                key={r.result}
                variant={r.variant}
                icon={<Icon />}
                loading={mark.isPending && mark.variables === r.result}
                disabled={mark.isPending}
                onClick={() => mark.mutate(r.result)}
              >
                {r.label}
              </Button>
            )
          })}
        </div>
      }
    >
      {verification ? (
        <div className="flex flex-col gap-4 p-5">
          <section aria-labelledby="call-number" className="flex flex-col gap-1">
            <h3 id="call-number" className="text-sm font-medium text-fg">
              Call from your phone
            </h3>
            {script.isPending ? (
              <Skeleton className="h-8 w-48" />
            ) : cs?.tel_url ? (
              <a href={cs.tel_url} className="w-fit font-mono text-lg tabular-nums text-fg underline decoration-line-strong underline-offset-4 hover:decoration-fg">
                {cs.phone_local || cs.phone}
              </a>
            ) : (
              <p className="text-sm text-fg-muted">This order has no number that can be called. Approve or cancel it with Decide.</p>
            )}
            {cs?.phone && cs.phone !== cs.phone_local ? <p className="font-mono text-xs text-fg-subtle">{cs.phone}</p> : null}
          </section>
          <section aria-label="Call script (Bangla)" className="flex flex-col gap-2 rounded-lg border border-line bg-surface-2 p-4">
            <h3 className="text-sm font-medium text-fg">What to say</h3>
            {script.error ? <ProblemNotice error={script.error} title="The script did not load" onRetry={() => void script.refetch()} /> : null}
            {script.isPending ? (
              <Skeleton className="h-24 w-full" />
            ) : (
              <ol className="flex list-decimal flex-col gap-2 pl-5">
                {(cs?.turns ?? []).map((t, i) => (
                  <Bn key={t.id ?? i} as="li" className="text-fg">
                    {t.text}
                  </Bn>
                ))}
              </ol>
            )}
            <p className="text-xs text-fg-subtle">Written for the automated call: skip the "press 1 / 2" lines and ask the customer to say yes or no.</p>
          </section>
          <Field label="What the customer said" help="Optional. Kept with the call.">
            <Textarea value={note} onChange={(e) => setNote(e.target.value)} maxLength={500} rows={3} />
          </Field>
          {mark.error ? <ProblemNotice error={mark.error} /> : null}
        </div>
      ) : null}
    </Drawer>
  )
}
