import { useNavigate } from 'react-router'
import { CircleMinus, CirclePlus } from 'lucide-react'
import { useOwletlyClient } from '@owletly/sdk/react'
import { connect, type Connection } from '@owletly/sdk/modules/connect'
import { ConfirmDialog, useToast } from '@owletly/ui'
import { connectionName, infoOf } from '../lib/platforms'
import { problemMessage } from '../lib/problem'
import { useRefreshConnect } from '../lib/queries'

/** What a disconnect removes and what it keeps (kb/architecture/modules/connect.md §9). Exported for tests. */
export function disconnectEffects(c: Pick<Connection, 'platform' | 'credential_kind' | 'platform_name'>): { removed: string[]; kept: string[] } {
  const name = infoOf(c.platform).short
  return {
    removed: [
      c.credential_kind === 'api_key'
        ? `owletly’s sealed copy of your API key (delete the key itself in ${name} to stop it everywhere)`
        : `owletly’s access to ${name}: revoked where ${name} allows it, and the sealed token deleted`,
      'Syncing: no more orders imported, stock pushed, listings published or payouts read',
      `Buyers who came only from ${name} are erased from your CRM, and orders without a CRM contact lose the buyer’s name and phone (a privacy request records it)`,
      'Platform updates owletly kept while processing them',
    ],
    kept: [
      'Every imported order, with its status and history',
      'Payouts, fees and every books entry, so your accounts still add up',
      `Your listings on ${name}: they stay as they are, but owletly stops updating their stock`,
    ],
  }
}

export function EffectsList({ title, items, tone }: { title: string; items: string[]; tone: 'removed' | 'kept' }) {
  const Icon = tone === 'removed' ? CircleMinus : CirclePlus
  return (
    <div>
      <p className="text-sm font-medium text-fg">{title}</p>
      <ul className="mt-1 flex flex-col gap-1 text-sm text-fg-muted">
        {items.map((i) => (
          <li key={i} className="flex gap-2">
            <Icon className={tone === 'removed' ? 'mt-0.5 size-4 shrink-0 text-down' : 'mt-0.5 size-4 shrink-0 text-ok'} aria-hidden="true" />
            <span>{i}</span>
          </li>
        ))}
      </ul>
    </div>
  )
}

/** Disconnect a commerce connection: exactly what is deleted and what stays, then a typed confirmation. */
export function DisconnectDialog({ connection: c, open, onClose }: { connection: Connection; open: boolean; onClose: () => void }) {
  const client = useOwletlyClient()
  const navigate = useNavigate()
  const refresh = useRefreshConnect()
  const { toast } = useToast()
  const fx = disconnectEffects(c)
  const name = infoOf(c.platform).short
  return (
    <ConfirmDialog
      open={open}
      onClose={onClose}
      tone="danger"
      size="md"
      title={`Disconnect ${connectionName(c)}?`}
      description={`owletly stops working with this ${name} account. You can connect it again later; listings are matched again by SKU.`}
      confirmLabel="Disconnect"
      requireText={name}
      onConfirm={async () => {
        try {
          await connect.disconnect(client, c.id)
        } catch (e) {
          throw new Error(problemMessage(e), { cause: e })
        }
        await refresh()
        toast({ tone: 'neutral', title: `${connectionName(c)} is disconnected`, description: 'Orders, payouts and books entries stay in owletly.' })
        navigate('/apps')
      }}
    >
      <EffectsList title="Removed" items={fx.removed} tone="removed" />
      <EffectsList title="Kept" items={fx.kept} tone="kept" />
      <p className="text-xs text-fg-subtle">Only want owletly’s access back? Use Reconnect instead: it keeps this channel and everything above.</p>
    </ConfirmDialog>
  )
}
