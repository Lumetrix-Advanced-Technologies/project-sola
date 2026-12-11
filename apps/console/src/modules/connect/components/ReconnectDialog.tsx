import { useState, type FormEvent } from 'react'
import { ExternalLink, KeyRound, ShieldCheck } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { connect, type Connection, type StartResult } from '@owletly/sdk/modules/connect'
import { Button, Dialog, Field, Input, SuccessBurst, formatDateTime } from '@owletly/ui'
import { connectionName, infoOf } from '../lib/platforms'
import { fieldError, problemMessage, ProblemNotice } from '../lib/problem'
import { usePutConnection } from '../lib/queries'
import { browser, reconnectReturnPath, safeConsentUrl } from '../lib/returns'
import { EffectsList } from './DisconnectDialog'
import { ModeBadge, PlatformTile } from './bits'

/** The account a reconnect must sign in to, in the owner's words ("Dhaka Threads (dhaka.myshopify.com)"). */
export function accountLabel(c: Pick<Connection, 'external_account_name' | 'external_account_id' | 'shop_domain'>): string {
  const name = c.external_account_name?.trim()
  const id = (c.shop_domain || c.external_account_id || '').trim()
  if (name && id && name !== id) return `${name} (${id})`
  return name || id || 'the same account'
}

/** What an in-place reconnect keeps (kb/architecture/modules/connect.md §5, reconnect.go). Exported for tests. */
export function reconnectKeeps(c: Pick<Connection, 'platform'>): string[] {
  const name = infoOf(c.platform).short
  return [
    'This channel, its listing links, buffers and settings',
    'Every imported order, payout and books entry',
    `Customers who came from ${name}`,
  ]
}

/** An OAuth answer of `reconnect` (a consent page to open), as opposed to a pasted-key one (the connection). */
const isStart = (r: StartResult | Connection): r is StartResult => typeof (r as StartResult).authorize_url === 'string'

/**
 * Reconnect a channel in place (`POST /connections/{id}/reconnect`): owletly gets fresh access to the SAME platform
 * account and nothing else changes. OAuth platforms go through the platform's consent page and come back to this
 * connection's page (`?connect=reconnected` or `?connect=error&code=account_mismatch`); pasted-key platforms (Whop)
 * take a new key of the same account here. Replaces the old disconnect-then-connect workaround (D-849, BUG-0694).
 */
export function ReconnectDialog({ connection: c, open, onClose }: { connection: Connection; open: boolean; onClose: () => void }) {
  if (!open) return null
  return c.credential_kind === 'api_key' ? <ApiKeyReconnect connection={c} onClose={onClose} /> : <ConsentReconnect connection={c} onClose={onClose} />
}

function Title({ c }: { c: Connection }) {
  return (
    <span className="flex items-center gap-3">
      <PlatformTile platform={c.platform} size={32} />
      <span className="min-w-0">Reconnect {connectionName(c)}</span>
    </span>
  )
}

/** NEW-35 (P2n): an operator opened a window in which the next reconnect may sign in to ANOTHER account. Exported for tests. */
export function accountMoveOpen(c: Pick<Connection, 'account_move_until'>, now = Date.now()): boolean {
  return Boolean(c.account_move_until && Date.parse(c.account_move_until) > now)
}

/** Platforms whose other account is named by its shop address (the reconnect takes `shop_domain`). */
const MOVE_BY_SHOP = new Set(['shopify', 'woocommerce'])

function ConsentReconnect({ connection: c, onClose }: { connection: Connection; onClose: () => void }) {
  const name = infoOf(c.platform).short
  const [leaving, setLeaving] = useState(false)
  const moving = accountMoveOpen(c)
  const [shop, setShop] = useState('')
  const start = useOwletlyMutation((cl) => connect.reconnect(cl, c.id, { return_path: reconnectReturnPath(c.id), shop_domain: moving && shop.trim() ? shop.trim() : undefined }), {
    onSuccess: (r) => {
      const url = isStart(r) ? safeConsentUrl(r.authorize_url) : null
      if (!url) return
      setLeaving(true)
      browser.go(url)
    },
  })
  const busy = start.isPending || leaving
  const test = c.mode === 'simulator'
  const noUrl = start.isSuccess && !leaving
  return (
    <Dialog
      open
      onClose={() => !busy && onClose()}
      size="md"
      title={<Title c={c} />}
      description={`You approve Owletly again on ${name}’s ${test ? 'TEST ' : ''}page. This channel stays exactly as it is; only Owletly’s access is renewed.`}
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={busy}>
            Cancel
          </Button>
          <Button variant="primary" icon={<ExternalLink />} loading={busy} onClick={() => start.mutate()}>
            {test ? 'Continue to the TEST page' : `Continue to ${name}`}
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-4 pb-2">
        <div className="rounded-lg border border-line bg-surface-2 px-3 py-2.5 text-sm">
          <div className="flex flex-wrap items-center gap-2">
            <ModeBadge mode={c.mode} />
            <span className="text-fg-muted">{moving ? 'Now on:' : 'Sign in to the same account:'}</span>
          </div>
          <p className="mt-1 break-words font-medium text-fg">{accountLabel(c)}</p>
          <p className="mt-1 text-xs text-fg-subtle">
            {moving
              ? `Owletly’s team allowed moving this channel to another ${name} account until ${formatDateTime(c.account_move_until!, 'datetime')}. Sign in to the new account; orders, money and history stay with this channel.`
              : `If you sign in to a different ${name} account, nothing changes here. Connect that account as a new channel from Apps & channels instead, or ask Owletly’s team to move it.`}
          </p>
        </div>
        {moving && MOVE_BY_SHOP.has(c.platform) ? (
          <Field label={`The new ${name} shop`} help="Its address, for example newshop.myshopify.com. Leave it empty to sign in to the same shop again.">
            <Input value={shop} onChange={(e) => setShop(e.target.value)} placeholder={c.shop_domain ?? 'shop address'} autoComplete="off" spellCheck={false} />
          </Field>
        ) : null}
        <EffectsList title="Kept" items={reconnectKeeps(c)} tone="kept" />
        <p className="flex items-start gap-2 text-xs text-fg-subtle">
          <ShieldCheck className="mt-0.5 size-3.5 shrink-0" aria-hidden="true" />
          {test
            ? 'Next you see a TEST consent page that plays the platform. It never asks for a password. Approve it and you come straight back to this channel.'
            : `Next you sign in on ${name} itself. Owletly never sees your password; the new access is sealed and the old one is replaced.`}
        </p>
        {start.error ? <ProblemNotice error={start.error} title="Reconnect did not start" compact /> : null}
        {noUrl ? (
          <p role="alert" className="rounded-md bg-down/6 px-3 py-2 text-sm text-down">
            {name}’s consent page address is missing. Try again in a moment.
          </p>
        ) : null}
        {leaving ? (
          <p role="status" aria-live="polite" className="text-sm text-fg-muted">
            Opening the {test ? 'TEST ' : ''}consent page…
          </p>
        ) : null}
      </div>
    </Dialog>
  )
}

/** Whop and other pasted-key platforms: a new account API key of the same account, checked, sealed, never shown. */
function ApiKeyReconnect({ connection: c, onClose }: { connection: Connection; onClose: () => void }) {
  const name = infoOf(c.platform).short
  const put = usePutConnection()
  const [key, setKey] = useState('')
  const [touched, setTouched] = useState(false)
  const [done, setDone] = useState(false)
  const save = useOwletlyMutation((cl, apiKey: string) => connect.reconnect(cl, c.id, { api_key: apiKey }), {
    onSuccess: (r) => {
      if (!isStart(r)) put(r)
      setKey('')
      setDone(true)
    },
  })
  const missing = touched && !key.trim() ? 'Paste the new API key.' : null
  const keyRefused = save.error instanceof ProblemError && ['api_key_invalid', 'account_mismatch'].includes(save.error.code)
  const keyError = missing ?? fieldError(save.error, 'api_key') ?? (keyRefused ? problemMessage(save.error) : undefined)

  function submit(e: FormEvent) {
    e.preventDefault()
    setTouched(true)
    if (!key.trim() || save.isPending) return
    save.mutate(key.trim())
  }

  if (done) {
    return (
      <Dialog open onClose={onClose} title={`${connectionName(c)} is reconnected`} size="sm" footer={<Button variant="primary" onClick={onClose}>Done</Button>}>
        <div className="flex flex-col items-center gap-3 py-4 text-center">
          <SuccessBurst size={72} label={`${name} is reconnected.`} />
          <p className="text-sm text-fg-muted">
            Owletly checked the new key with {name}, sealed it and is syncing again. Listings, settings and orders are as they were. You can now delete the old key in {name}.
          </p>
        </div>
      </Dialog>
    )
  }

  return (
    <Dialog
      open
      onClose={() => !save.isPending && onClose()}
      size="md"
      title={<Title c={c} />}
      description={`Paste a new account API key of the same ${name} business. This channel stays exactly as it is; only the key is replaced.`}
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={save.isPending}>
            Cancel
          </Button>
          <Button type="submit" form="reconnect-key" variant="primary" icon={<KeyRound />} loading={save.isPending}>
            Check and reconnect
          </Button>
        </>
      }
    >
      <form id="reconnect-key" onSubmit={submit} noValidate className="flex flex-col gap-4 pb-2">
        <div className="rounded-lg border border-line bg-surface-2 px-3 py-2.5 text-sm">
          <span className="text-fg-muted">The key must belong to:</span>
          <p className="mt-0.5 break-words font-medium text-fg">{accountLabel(c)}</p>
        </div>
        <Field
          label="New account API key"
          required
          help={`Owletly checks it with ${name}, seals it and never shows it again. A key of another business is refused.`}
          error={keyError}
        >
          <Input type="password" value={key} onChange={(e) => setKey(e.target.value)} autoComplete="off" spellCheck={false} autoFocus />
        </Field>
        <EffectsList title="Kept" items={reconnectKeeps(c)} tone="kept" />
        {save.error && !keyError ? <ProblemNotice error={save.error} title="Not reconnected" compact /> : null}
      </form>
    </Dialog>
  )
}
