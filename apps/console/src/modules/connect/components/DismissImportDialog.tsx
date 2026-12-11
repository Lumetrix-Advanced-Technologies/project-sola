import { useState, type FormEvent } from 'react'
import { Ban } from 'lucide-react'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { connect, isDismissalRequested, type OrderLink } from '@owletly/sdk/modules/connect'
import { Button, Dialog, Field, Textarea, cn, useToast } from '@owletly/ui'
import { infoOf } from '../lib/platforms'
import { fieldError, ProblemNotice } from '../lib/problem'
import { useRefreshConnect } from '../lib/queries'

/** The API keeps 3 to 300 characters of the reason (dismiss.go). */
export const REASON_MIN = 3
export const REASON_MAX = 300

/** The reason as the API will take it, or what is wrong with it. Exported for tests. */
export function dismissReasonError(raw: string): string | null {
  const n = [...raw.trim()].length
  if (n < REASON_MIN) return 'Say why in a few words, for example “A test order”.'
  if (n > REASON_MAX) return `At most ${REASON_MAX} characters (this is ${n}).`
  return null
}

/** Quick reasons the owner picks most (they can edit the text after). */
export function reasonPresets(platformName: string): string[] {
  return ['A test order', 'Handled outside Owletly', `Cancelled on ${platformName}`]
}

/** What happens after a dismissal that went to Owletly's team (202, NEW-33). Exported for tests. */
export function dismissalRequestedText(platformName: string): string {
  return `${platformName} may already have paid this order out, so Owletly’s team checks the payout before it is dismissed. Until then it stays under Not imported yet.`
}

/**
 * Give up on a failed channel import (`POST /order-links/{id}/dismiss`): it stops being retried and is never imported
 * later, even if the channel sends it again. Nothing is booked or reversed. The reason is kept with who and when.
 */
export function DismissImportDialog({ order, platform, onClose }: { order: OrderLink | null; platform: string; onClose: () => void }) {
  if (!order) return null
  return <Body key={order.id} order={order} platform={platform} onClose={onClose} />
}

function Body({ order: o, platform, onClose }: { order: OrderLink; platform: string; onClose: () => void }) {
  const name = infoOf(platform).short
  const number = o.external_number || o.external_order_id
  const refresh = useRefreshConnect()
  const { toast } = useToast()
  const [reason, setReason] = useState('')
  const [touched, setTouched] = useState(false)
  const dismiss = useOwletlyMutation((cl, r: string) => connect.dismissImport(cl, o.id, r), {
    onSuccess: (r) => {
      // NEW-33 (P2n): the channel may have paid this order out, so Owletly's team decides (202), not the owner
      toast(
        isDismissalRequested(r)
          ? { tone: 'info', title: `${number}: sent to Owletly’s team`, description: dismissalRequestedText(name) }
          : { tone: 'neutral', title: `${number} dismissed`, description: 'It is listed under Skipped with your reason, and Owletly stops importing it.' },
      )
      void refresh()
      onClose()
    },
    onError: (e) => {
      // someone else imported or dismissed it a moment ago: the list is stale, not the owner
      if ((e as { code?: string }).code === 'not_failed') void refresh()
    },
  })
  const err = touched ? dismissReasonError(reason) : null
  const presets = reasonPresets(name)

  function submit(e: FormEvent) {
    e.preventDefault()
    setTouched(true)
    if (dismissReasonError(reason) || dismiss.isPending) return
    dismiss.mutate(reason.trim())
  }

  return (
    <Dialog
      open
      onClose={() => !dismiss.isPending && onClose()}
      size="md"
      title={`Stop importing ${number}?`}
      description={`Owletly stops retrying this ${name} order and never imports it later, even if ${name} sends it again.`}
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={dismiss.isPending}>
            Keep trying
          </Button>
          <Button type="submit" form="dismiss-import" variant="danger" icon={<Ban />} loading={dismiss.isPending}>
            Dismiss import
          </Button>
        </>
      }
    >
      <form id="dismiss-import" onSubmit={submit} noValidate className="flex flex-col gap-4 pb-2">
        {o.import_error ? (
          <p className="rounded-md bg-surface-2 px-3 py-2 text-sm text-fg-muted">
            <span className="text-fg-subtle">Why it failed: </span>
            {o.import_error}
          </p>
        ) : null}
        <ul className="flex list-disc flex-col gap-1 pl-5 text-sm text-fg-muted">
          <li>No sales order is created and no stock is reserved for it.</li>
          <li>Nothing is booked or reversed. If {name} already paid it out, that money shows as unexplained on the Money tab: settle it in Books.</li>
          <li>If the order should come in after all, fix the cause (for example link its listing) before dismissing.</li>
        </ul>
        <Field
          label="Why"
          required
          help="Kept with your name and the time, so your team knows what happened."
          error={err ?? fieldError(dismiss.error, 'reason')}
          labelAside={<span className={cn('tabular-nums', [...reason.trim()].length > REASON_MAX ? 'text-down' : 'text-fg-subtle')}>{[...reason.trim()].length} / {REASON_MAX}</span>}
        >
          <Textarea value={reason} onChange={(e) => setReason(e.target.value)} onBlur={() => setTouched(true)} rows={3} autoFocus />
        </Field>
        <div role="group" aria-label="Common reasons" className="-mt-2 flex flex-wrap gap-1.5">
          {presets.map((p) => (
            <button
              key={p}
              type="button"
              onClick={() => setReason(p)}
              className="owl-press inline-flex h-7 items-center rounded-full border border-line px-2.5 text-xs text-fg-muted outline-none hover:border-line-strong hover:text-fg focus-visible:ring-2 focus-visible:ring-focus"
            >
              {p}
            </button>
          ))}
        </div>
        {dismiss.error && !fieldError(dismiss.error, 'reason') ? <ProblemNotice error={dismiss.error} title="Not dismissed" compact /> : null}
      </form>
    </Dialog>
  )
}
