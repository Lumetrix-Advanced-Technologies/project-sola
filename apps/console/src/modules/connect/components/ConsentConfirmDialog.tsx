import { useState } from 'react'
import { KeyRound, LifeBuoy, Lock, ShieldQuestion } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { ProblemError } from '@owletly/sdk'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { connect, connectKeys, type ConnectReturn, type ConsentConfirmReturn, type ConsentResult, type PendingConsent } from '@owletly/sdk/modules/connect'
import { Button, DateTime, Dialog, Field, Input, Skeleton, useToast } from '@owletly/ui'
import { useConnectAccess } from '../lib/access'
import { infoOf } from '../lib/platforms'
import { ProblemNotice } from '../lib/problem'
import { Notice, PlatformTile } from './bits'

/** The consent return a pending confirmation becomes once the starter confirmed it (the "connected" banner shows). */
export function confirmedReturn(r: ConsentResult): NonNullable<ConnectReturn> {
  return { result: 'connected', platform: r.connection.platform, connectionId: r.connection.id, reconnected: r.outcome === 'reconnected' }
}

/** The account a pending consent is for, in the owner's words ("Dhaka Threads (dhaka.myshopify.com)"). */
export function pendingAccount(p: Pick<PendingConsent, 'account' | 'shop_domain'>): string {
  const name = p.account?.trim()
  const shop = p.shop_domain?.trim()
  if (name && shop && name !== shop) return `${name} (${shop})`
  return name || shop || 'this account'
}

/** Nothing can be done with this token any more (expired, answered, someone else's, another workspace's). */
const isFinal = (e: unknown) => e instanceof ProblemError && (e.status === 403 || e.status === 404 || (e.status === 409 && e.code !== 'shop_code_unavailable'))

/** The 8-digit WooCommerce shop code as typed (spaces and dashes dropped). Exported for tests. */
export function normalizeShopCode(v: string): string {
  return v.replace(/[\s-]/g, '').slice(0, 8)
}

/**
 * A connect approval that came back without the starting browser's binding cookie (`?connect=confirm&confirm=…`,
 * security.md §3.12): nothing is connected until the signed-in person who started the request says so. The question
 * names the platform account, so a shop owner who was sent someone else's consent link sees that it is not theirs
 * and declines (the token resolves to nothing in their own workspace anyway). Declining stores nothing.
 */
export function ConsentConfirmDialog({ ret, onConfirmed, onClose }: { ret: ConsentConfirmReturn; onConfirmed: (r: ConsentResult) => void; onClose: () => void }) {
  const access = useConnectAccess()
  const qc = useQueryClient()
  const info = infoOf(ret.platform)
  const pending = useOwletlyQuery([...connectKeys.all, 'consent', ret.confirm], (c, { signal }) => connect.pendingConsent(c, ret.confirm, { signal }), {
    enabled: access.canManage,
    retry: false,
    staleTime: Infinity,
    gcTime: 0,
  })
  // NEW-22 (P2k): a WooCommerce request is finished only with the one-time code Owletly placed in the shop's admin
  const [code, setCode] = useState('')
  const { toast } = useToast()
  const confirm = useOwletlyMutation((c) => connect.confirmConsent(c, ret.confirm, verification?.required ? code : undefined), {
    onSuccess: (r) => {
      void qc.invalidateQueries({ queryKey: connectKeys.all })
      onConfirmed(r)
    },
    // a wrong code: refetch the request so "tries left" is current
    onError: (e) => (e.code === 'shop_code_invalid' ? void pending.refetch() : undefined),
  })
  const assist = useOwletlyMutation((c) => connect.requestAssist(c, { platform: 'woocommerce', shop: pending.data?.shop_domain, message: 'The shop code could not be placed during connect.' }), {
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: connectKeys.assist() })
      toast({ tone: 'ok', title: 'Owletly’s team will help', description: 'Your request is on Apps & channels. The team gets in touch to connect the shop with you.' })
      onClose()
    },
  })
  const decline = useOwletlyMutation((c) => connect.declineConsent(c, ret.confirm), { onSuccess: onClose })
  const busy = confirm.isPending || decline.isPending || assist.isPending
  const p = pending.data
  const verification = p?.verification
  const needCode = Boolean(verification?.required && verification.placed)
  const reconnect = p?.reconnect ?? Boolean(ret.connectionId)
  const name = p?.platform_name || info.short
  const account = p ? pendingAccount(p) : ''
  const answerError = confirm.error ?? decline.error
  // a token that can no longer be answered: only "OK" (close) is left
  const dead = !access.loading && (!access.canManage || isFinal(pending.error) || isFinal(answerError))

  return (
    <Dialog
      open
      onClose={() => !busy && onClose()}
      size="md"
      dismissible={false}
      title={
        <span className="flex items-center gap-3">
          <PlatformTile platform={ret.platform} size={32} />
          <span className="min-w-0">{reconnect ? `Renew Owletly’s access to ${name}?` : `Connect ${name} to this workspace?`}</span>
        </span>
      }
      description={
        verification?.required || ret.verify
          ? `To prove the shop is yours, Owletly placed a one-time code in its admin. Type it here to ${reconnect ? 'renew access' : 'finish connecting'}.`
          : `You approved Owletly on ${name}, but in a browser that did not start the request (another browser, device or tab). So nothing is ${reconnect ? 'renewed' : 'connected'} yet: confirm only if you started it.`
      }
      footer={
        dead ? (
          <Button variant="primary" onClick={onClose}>
            OK
          </Button>
        ) : (
          <>
            <Button variant="ghost" onClick={() => decline.mutate()} loading={decline.isPending} disabled={busy || !p}>
              No, I did not start this
            </Button>
            {verification?.required && !verification.placed ? (
              <Button variant="primary" icon={<LifeBuoy />} onClick={() => assist.mutate()} loading={assist.isPending} disabled={busy}>
                Assist me
              </Button>
            ) : (
              <Button variant="primary" onClick={() => confirm.mutate()} loading={confirm.isPending} disabled={busy || !p || (needCode && code.length !== 8)}>
                {needCode ? (reconnect ? 'Check the code and renew' : 'Check the code and connect') : reconnect ? 'Yes, renew access' : `Yes, connect ${name}`}
              </Button>
            )}
          </>
        )
      }
    >
      <div className="flex flex-col gap-4 pb-2">
        {access.loading || (access.canManage && pending.isPending) ? (
          <Skeleton className="h-20 rounded-lg" />
        ) : !access.canManage ? (
          <Notice tone="warn" icon={<Lock />} title="Only an owner or admin can confirm this">
            Your role can look at Apps &amp; channels but not connect a channel. Ask the person who started the connection to open this page while signed in.
          </Notice>
        ) : pending.isError ? (
          <ProblemNotice
            error={pending.error}
            title={pending.error.status === 404 ? 'This confirmation is not for this workspace' : `Nothing was ${reconnect ? 'renewed' : 'connected'}`}
            onRetry={isFinal(pending.error) ? undefined : () => void pending.refetch()}
          />
        ) : p ? (
          <>
            <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-1.5 rounded-lg border border-line bg-surface-2 px-3 py-2.5 text-sm">
              <dt className="text-fg-subtle">{name} account</dt>
              <dd className="min-w-0 text-fg">
                <span className="break-words font-medium">{p.account?.trim() || p.shop_domain || account}</span>
                {p.shop_domain && p.account?.trim() && p.shop_domain !== p.account.trim() ? (
                  <span className="block break-all font-mono text-xs text-fg-muted">{p.shop_domain}</span>
                ) : null}
              </dd>
              {p.display_name ? (
                <>
                  <dt className="text-fg-subtle">Name in Owletly</dt>
                  <dd className="min-w-0 break-words text-fg">{p.display_name}</dd>
                </>
              ) : null}
              <dt className="text-fg-subtle">Started</dt>
              <dd className="text-fg">
                <DateTime value={p.started_at} format="relative" />
              </dd>
              <dt className="text-fg-subtle">Expires</dt>
              <dd className="text-fg">
                <DateTime value={p.expires_at} format="relative" />
              </dd>
            </dl>
            {verification?.required ? (
              verification.placed ? (
                <form
                  onSubmit={(e) => {
                    e.preventDefault()
                    if (code.length === 8 && !busy) confirm.mutate()
                  }}
                >
                  <Field
                    label="Code from your shop"
                    help={`${verification.where ? `Find it in ${verification.where}. ` : ''}${verification.attempts_left} ${verification.attempts_left === 1 ? 'try' : 'tries'} left.`}
                  >
                    <Input
                      value={code}
                      onChange={(e) => setCode(normalizeShopCode(e.target.value))}
                      inputMode="numeric"
                      autoComplete="one-time-code"
                      placeholder="12345678"
                      className="font-mono tracking-widest sm:max-w-[12rem]"
                      autoFocus
                    />
                  </Field>
                </form>
              ) : (
                <Notice tone="warn" icon={<KeyRound />} title="Owletly could not place the code in your shop">
                  {verification.error ? `${verification.error} ` : ''}Nothing is connected. Ask Owletly’s team to help: they connect the shop with you and check it is yours.
                </Notice>
              )
            ) : null}
            <p className="flex gap-2 text-sm text-fg-muted">
              <ShieldQuestion className="mt-0.5 size-4 shrink-0 text-fg-subtle" aria-hidden="true" />
              <span>
                If someone sent you a link to approve, or you do not recognise {account}, choose “No”: nothing is stored and no channel is added to
                this workspace.
              </span>
            </p>
          </>
        ) : null}
        {answerError ? <ProblemNotice error={answerError} compact /> : null}
        {assist.error ? <ProblemNotice error={assist.error} compact /> : null}
      </div>
    </Dialog>
  )
}
