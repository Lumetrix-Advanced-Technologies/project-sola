import { useState, type FormEvent } from 'react'
import { Hand } from 'lucide-react'
import { live, type LiveComment, type LiveFeatured, type LiveProcessResult } from '@owletly/sdk/modules/live'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { Button, Dialog, Field, Input, Select } from '@owletly/ui'
import { ProblemNotice, fieldError } from '../lib/problem'
import { COMMENT_ACTION, reasonLabel } from '../lib/labels'
import { CommentText } from './CommentText'
import { Bn, StateBadge } from './bits'

/**
 * Staff override of the parser: hold stock for a comment by hand (wrong code, a size to pick, auto-hold off).
 * Pre-filled with what the parser read; the server checks stock, limits and the viewer again.
 */
function ManualClaimForm({
  comment,
  featured,
  currentCode,
  onClose,
  onDone,
}: {
  comment: LiveComment
  featured: LiveFeatured[]
  currentCode: string
  onClose: () => void
  onDone: (r: LiveProcessResult) => void
}) {
  const p = comment.parsed
  const codes = [...featured].sort((a, b) => a.position - b.position)
  const guess = (p?.code && codes.some((f) => f.code === p.code) ? p.code : null) ?? currentCode ?? codes[0]?.code ?? ''
  const [code, setCode] = useState(guess)
  const [qty, setQty] = useState(String(p?.qty && p.qty > 0 ? p.qty : 1))
  const [size, setSize] = useState(p?.size ?? '')
  const [color, setColor] = useState(p?.color ?? '')
  const [qtyError, setQtyError] = useState<string | null>(null)

  const claim = useOwletlyMutation((c, v: { code: string; qty: number; size: string; color: string }) =>
    live.claimComment(c, comment.id, { code: v.code, qty: v.qty, size: v.size || undefined, color: v.color || undefined }),
  )

  function submit(e: FormEvent) {
    e.preventDefault()
    const n = Number(qty)
    if (!/^\d+$/.test(qty.trim()) || n < 1) {
      setQtyError('A whole number, 1 or more.')
      return
    }
    setQtyError(null)
    claim.mutate({ code, qty: n, size: size.trim(), color: color.trim() }, { onSuccess: onDone })
  }

  const meta = COMMENT_ACTION[comment.action] ?? COMMENT_ACTION.none
  return (
    <form onSubmit={submit} className="flex flex-col gap-4" id="manual-claim">
      <div className="rounded-md border border-line bg-surface-2/60 px-3 py-2.5">
        <p className="flex items-baseline gap-2 text-xs text-fg-subtle">
          <Bn className="font-medium text-fg">{comment.author_name || 'Viewer'}</Bn>
        </p>
        <CommentText text={comment.text} parsed={comment.parsed} className="mt-0.5" />
        <p className="mt-1.5 flex flex-wrap items-center gap-2 text-xs text-fg-muted">
          <StateBadge meta={meta} />
          {reasonLabel(comment.action_reason)}
        </p>
      </div>
      <div className="grid gap-3 sm:grid-cols-2">
        <Field label="Product" required error={fieldError(claim.error, 'code', 'product_id')}>
          <Select value={code} onChange={(e) => setCode(e.target.value)} options={codes.map((f) => ({ value: f.code, label: `${f.code}  ${f.name}` }))} />
        </Field>
        <Field label="Quantity" required error={qtyError ?? fieldError(claim.error, 'qty')}>
          <Input value={qty} onChange={(e) => setQty(e.target.value)} inputMode="numeric" className="tabular-nums" />
        </Field>
        <Field label="Size" help="Leave empty for products without sizes." error={fieldError(claim.error, 'size')}>
          <Input value={size} onChange={(e) => setSize(e.target.value)} placeholder="M, XL, 40" />
        </Field>
        <Field label="Colour" error={fieldError(claim.error, 'color')}>
          <Input value={color} onChange={(e) => setColor(e.target.value)} placeholder="black, kalo, লাল" lang="bn" />
        </Field>
      </div>
      {claim.isError ? <ProblemNotice error={claim.error} handledFields={['code', 'product_id', 'qty', 'size', 'color']} compact /> : null}
      <div className="flex justify-end gap-2">
        <Button variant="ghost" onClick={onClose}>
          Cancel
        </Button>
        <Button type="submit" variant="primary" icon={<Hand />} loading={claim.isPending} disabled={!code}>
          Hold stock
        </Button>
      </div>
    </form>
  )
}

export function ManualClaimDialog({
  comment,
  featured,
  currentCode,
  onClose,
  onDone,
}: {
  comment: LiveComment | null
  featured: LiveFeatured[]
  currentCode: string
  onClose: () => void
  onDone: (r: LiveProcessResult) => void
}) {
  return (
    <Dialog
      open={Boolean(comment)}
      onClose={onClose}
      title="Hold stock by hand"
      description="The viewer gets the private checkout link, exactly as if the comment had been read correctly."
    >
      {comment ? <ManualClaimForm key={comment.id} comment={comment} featured={featured} currentCode={currentCode} onClose={onClose} onDone={onDone} /> : null}
    </Dialog>
  )
}
