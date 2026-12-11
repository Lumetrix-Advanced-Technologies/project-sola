import { ShieldCheck, Unplug } from 'lucide-react'
import { Button, Tooltip, useToast } from '@owletly/ui'
import { NO_PERMISSION, useCan } from '../../lib/access'
import { platformLook } from '../../lib/connect'
import { shortId } from '../../lib/format'
import { useTenantLookup } from '../../lib/tenants'
import { ReasonDialog, useRunAction } from './shared'

/** A flagged connection and what the operator chose to do with it. */
export interface ReviewChoice {
  tenant_id: string
  connection_id: string
  platform: string
  /** The Meta data deletion confirmation code that flagged it. */
  ref: string
  decision: 'disconnect' | 'keep'
}

/** The two decisions for one flagged connection: Disconnect (dangerous) or Keep, each confirmed with a reason. */
export function ReviewActions({ review, onPick, compact = false }: { review: Omit<ReviewChoice, 'decision'>; onPick: (c: ReviewChoice) => void; compact?: boolean }) {
  const can = useCan()
  const canRun = can('ops.action.run')
  const name = platformLook(review.platform).short
  return (
    <span className="flex flex-wrap justify-end gap-1.5">
      <Tooltip content={canRun ? 'Disconnects it: the usual disconnect, with its erasure.' : NO_PERMISSION}>
        <span className="inline-flex">
          <Button size="sm" variant="danger" icon={<Unplug />} disabled={!canRun} onClick={() => onPick({ ...review, decision: 'disconnect' })} aria-label={`Disconnect the ${name} connection ${shortId(review.connection_id)}`}>
            {compact ? 'Disconnect' : 'Disconnect…'}
          </Button>
        </span>
      </Tooltip>
      <Tooltip content={canRun ? 'Clears the flag: the catalog keeps syncing.' : NO_PERMISSION}>
        <span className="inline-flex">
          <Button size="sm" variant="secondary" icon={<ShieldCheck />} disabled={!canRun} onClick={() => onPick({ ...review, decision: 'keep' })} aria-label={`Keep the ${name} connection ${shortId(review.connection_id)}`}>
            {compact ? 'Keep' : 'Keep…'}
          </Button>
        </span>
      </Tooltip>
    </span>
  )
}

/**
 * connect.resolve_privacy_review {connection_id, decision, reason} (dangerous, audited in the workspace). Disconnecting
 * asks for the workspace's slug typed and a reason; keeping asks for a reason.
 */
export function ResolveReviewDialog({ choice, onClose }: { choice: ReviewChoice | null; onClose: () => void }) {
  const run = useRunAction('connect')
  const { toast } = useToast()
  const { byId } = useTenantLookup()
  const t = choice ? byId.get(choice.tenant_id) : undefined
  const ws = t?.name ?? (choice ? shortId(choice.tenant_id) : '')
  const name = choice ? platformLook(choice.platform).short : ''
  const disconnect = choice?.decision === 'disconnect'
  return (
    <ReasonDialog
      open={choice !== null}
      onClose={onClose}
      tone={disconnect ? 'danger' : 'default'}
      title={choice ? (disconnect ? `Disconnect the ${name} connection of ${ws}?` : `Keep the ${name} connection of ${ws}?`) : ''}
      description={
        disconnect
          ? `The person who connected this catalog asked Meta to delete their data (request ${choice?.ref ?? ''}). Owletly revokes its catalog access where Meta allows, deletes the sealed credentials and runs the usual disconnect erasure. The shop’s products, orders and books stay. The shop can connect its catalog again with another admin.`
          : 'The flag is cleared and the catalog keeps syncing. Choose this only when the catalog no longer depends on that person, for example because the shop connected it again with another admin.'
      }
      requireText={disconnect ? (t?.slug ?? 'disconnect') : undefined}
      reasonRequired
      reasonPlaceholder={disconnect ? `Meta data deletion ${choice?.ref ?? ''}` : 'Shop reconnected with another admin, ticket #1234'}
      confirmLabel={disconnect ? 'Disconnect' : 'Keep connected'}
      onConfirm={async (reason) => {
        if (!choice) return
        await run('connect.resolve_privacy_review', {
          input: { connection_id: choice.connection_id, decision: choice.decision, reason },
          tenant_id: choice.tenant_id,
          confirm: true,
          reason,
        })
        toast({
          tone: disconnect ? 'degraded' : 'ok',
          title: disconnect ? `${name} disconnected` : 'Privacy review cleared',
          description: `${ws}. Audited with your reason.`,
        })
        onClose()
      }}
    />
  )
}
