import { useState, type FormEvent } from 'react'
import { Link } from 'react-router'
import { ArrowLeft, BellRing, FlaskConical, MessageSquarePlus, Plus, RefreshCw, ShieldCheck, Unplug } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { useOwletlyClient, useOwletlyMutation } from '@owletly/sdk/react'
import {
  connectMeta,
  connectMetaKeys,
  metaNeedsAttention,
  type MetaAsset,
  type MetaConnectStatus,
  type MetaDisconnect,
  type MetaLogin,
  type MetaSubscriptionState,
} from '@owletly/sdk/modules/connectMeta'
import { Badge, Button, Card, CardBody, CardHeader, ConfirmDialog, DateTime, Dialog, EmptyState, Field, OwlLoader, Select, StatusPill, Textarea, buttonClass, formatDateTime, useToast } from '@owletly/ui'
import { NO_PERMISSION, READ_ONLY_NOTE, useConnectAccess } from '../lib/access'
import { metaGateLine } from '../lib/platforms'
import { problemMessage, ProblemNotice } from '../lib/problem'
import { useMetaStatus } from '../lib/queries'
import { useNow } from '../lib/time'
import { ConnectPage, Notice, PlatformTile } from '../components/bits'
import { MetaOutcome, WhatsAppPinDialog, useMetaConnect } from '../components/MetaFlow'

const SUB: Record<MetaSubscriptionState, { label: string; pill: 'ok' | 'degraded' | 'down' | 'neutral' }> = {
  subscribed: { label: 'Receiving messages', pill: 'ok' },
  partial: { label: 'Partly subscribed', pill: 'degraded' },
  failed: { label: 'Not subscribed', pill: 'down' },
  unsubscribed: { label: 'Not subscribed', pill: 'down' },
  unknown: { label: 'Not checked yet', pill: 'neutral' },
}

/** Why an asset needs the owner, in one sentence (null = fine). Exported for tests. */
export function attentionText(a: MetaAsset, now: Date = new Date()): string | null {
  if (!metaNeedsAttention(a, now)) return null
  if (a.reauth_required || !a.token_valid) return 'Meta no longer accepts owletly’s access. Connect again to restore it.'
  if (a.subscription_state === 'failed' || a.subscription_state === 'unsubscribed') return 'Messages are not arriving: Meta is not sending them to owletly. Re-subscribe.'
  if (a.subscription_state === 'partial') return 'Some message types are not arriving. Re-subscribe.'
  if (a.registration_state === 'expired') return 'WhatsApp registration was not finished within 14 days. Run “Connect WhatsApp” again.'
  return a.register_by ? `WhatsApp registration must finish by ${formatDateTime(a.register_by, 'date')}. owletly retries it on every check.` : 'Needs attention.'
}

/** What disconnecting removes and keeps (D-795). Exported for tests. */
export function metaDisconnectEffects(a: Pick<MetaAsset, 'channel' | 'name'>, igName?: string): { removed: string[]; kept: string[] } {
  const removed =
    a.channel === 'whatsapp'
      ? [
          'Messages to this number stop reaching your inbox (owletly unsubscribes from the WhatsApp Business account once none of its numbers is connected)',
          'owletly’s sealed access token and the number’s sealed PIN',
        ]
      : [
          `Messages and comments from ${a.name} stop reaching your inbox (owletly unsubscribes from the page)`,
          'owletly’s sealed access token for the page',
          ...(a.channel === 'messenger' && igName ? [`The Instagram account ${igName} disconnects with its page`] : []),
        ]
  return {
    removed,
    kept: [
      'Every conversation, message, contact and order',
      'owletly in your Meta Business Integrations: remove it there if you want. owletly does not, because that would also cut your Meta catalog connection.',
    ],
  }
}

/** Facebook pages, Instagram accounts and WhatsApp numbers in the owlKEEPER inbox: health, subscription, tokens. */
export function Component() {
  const access = useConnectAccess()
  const status = useMetaStatus()
  const api = useMetaConnect()
  const client = useOwletlyClient()
  const qc = useQueryClient()
  const { toast } = useToast()
  const nowMs = useNow()
  const [disconnecting, setDisconnecting] = useState<{ asset?: MetaAsset; login?: MetaLogin } | null>(null)
  const [testing, setTesting] = useState<MetaAsset | null>(null)
  const put = (s: MetaConnectStatus) => qc.setQueryData(connectMetaKeys.status(), s)

  const check = useOwletlyMutation((cl, loginId: string | undefined) => connectMeta.check(cl, loginId), {
    onSuccess: (s) => {
      put(s)
      toast({ tone: 'ok', title: 'Access checked', description: s.warnings?.length ? s.warnings.join(' ') : 'Tokens, subscriptions and registrations are up to date.' })
    },
    onError: (e) => toast({ tone: 'down', title: 'Check failed', description: problemMessage(e) }),
  })
  const resub = useOwletlyMutation((cl, assetId: string) => connectMeta.resubscribe(cl, assetId), {
    onSuccess: (s) => {
      put(s)
      toast({ tone: 'ok', title: 'Subscribed again', description: s.warnings?.length ? s.warnings.join(' ') : 'Meta sends this channel’s messages to owletly.' })
    },
    onError: (e) => toast({ tone: 'down', title: 'Not subscribed', description: problemMessage(e) }),
  })

  const s = status.data
  const manage = access.canManage
  const assets = (s?.assets ?? []).filter((a) => a.status !== 'disconnected')
  const pages = assets.filter((a) => a.channel === 'messenger')
  const ig = assets.filter((a) => a.channel === 'instagram')
  const wa = assets.filter((a) => a.channel === 'whatsapp')
  const logins = (s?.logins ?? []).filter((l) => l.status !== 'disconnected')
  const available = Boolean(s?.enabled && (s.mode === 'simulator' || s.app_ready))
  const now = new Date(nowMs)

  const assetRow = (a: MetaAsset) => {
    const why = attentionText(a, now)
    const sub = SUB[a.subscription_state] ?? SUB.unknown
    const igOfPage = a.channel === 'messenger' ? ig.find((x) => x.parent_id === a.account_id) : undefined
    const page = a.channel === 'instagram' ? pages.find((p) => p.account_id === a.parent_id) : undefined
    const info = a.info ?? {}
    return (
      <li key={a.id} className="flex flex-col gap-3 py-4 first:pt-0 last:pb-0">
        <div className="flex flex-wrap items-start gap-3">
          <PlatformTile platform={a.channel === 'messenger' ? 'facebook' : a.channel} size={32} />
          <div className="min-w-0 flex-1 basis-56">
            <p className="font-medium text-fg">{a.channel === 'whatsapp' ? info.display_phone_number || a.name : a.name}</p>
            <p className="text-xs text-fg-subtle">
              {a.channel === 'whatsapp'
                ? [info.verified_name, info.quality_rating ? `quality ${info.quality_rating.toLowerCase()}` : null].filter(Boolean).join(' · ') || 'WhatsApp number'
                : a.channel === 'instagram'
                  ? `Instagram${page ? `, through the page ${page.name}` : ''}`
                  : `Facebook page${igOfPage ? `, with Instagram ${igOfPage.name}` : ''}`}
            </p>
            <p className="font-mono text-xs text-fg-faint">{a.account_id}</p>
          </div>
          <div className="flex flex-wrap items-center gap-1.5">
            {why ? <StatusPill status="down" label="Needs attention" /> : <StatusPill status="ok" label="Healthy" />}
            <StatusPill status={sub.pill} label={sub.label} title={a.subscribed_fields.length ? `Subscribed: ${a.subscribed_fields.join(', ')}` : undefined} />
          </div>
        </div>
        {why ? (
          <p className="flex items-start gap-2 text-sm text-down">
            <BellRing className="mt-0.5 size-4 shrink-0" aria-hidden="true" />
            {why}
          </p>
        ) : null}
        <dl className="grid grid-cols-1 gap-x-6 gap-y-1 text-sm sm:grid-cols-3">
          <div>
            <dt className="text-xs text-fg-subtle">Access</dt>
            <dd className="text-fg">
              <span className="font-mono">{a.token_hint}</span> · {a.token_valid ? 'valid' : <span className="text-down">not valid</span>}
              {a.token_expires_at ? (
                <>
                  , expires <DateTime value={a.token_expires_at} format="date" />
                </>
              ) : (
                ', never expires'
              )}
            </dd>
          </div>
          <div>
            <dt className="text-xs text-fg-subtle">Last checked</dt>
            <dd className="text-fg">{a.token_checked_at ? <DateTime value={a.token_checked_at} format="relative" /> : 'Not yet'}</dd>
          </div>
          {a.channel === 'whatsapp' ? (
            <div>
              <dt className="text-xs text-fg-subtle">Registration</dt>
              <dd className="text-fg">
                {a.registration_state === 'registered'
                  ? 'Registered'
                  : a.registration_state === 'pending'
                    ? 'Pending'
                    : a.registration_state === 'failed'
                      ? 'Failed, retrying'
                      : a.registration_state === 'expired'
                        ? 'Expired'
                        : 'Not needed'}
                {a.register_by && a.registration_state !== 'registered' ? (
                  <>
                    {' '}(by <DateTime value={a.register_by} format="date" />)
                  </>
                ) : null}
              </dd>
            </div>
          ) : null}
        </dl>
        {a.last_error ? <p className="text-xs text-down">Last error: {a.last_error}</p> : null}
        <div className="flex flex-wrap gap-2">
          {a.channel_account_id ? (
            <Link to="/closer" className={buttonClass({ size: 'sm', variant: 'ghost' })}>
              Open the inbox
            </Link>
          ) : null}
          {a.channel !== 'instagram' ? (
            <Button
              size="sm"
              variant="secondary"
              icon={<RefreshCw />}
              loading={resub.isPending && resub.variables === a.id}
              disabled={!manage}
              title={!manage ? NO_PERMISSION : undefined}
              onClick={() => resub.mutate(a.id)}
            >
              Re-subscribe
            </Button>
          ) : null}
          {s?.mode === 'simulator' ? (
            <Button size="sm" variant="ghost" icon={<MessageSquarePlus />} disabled={!manage} onClick={() => setTesting(a)}>
              Send a TEST message
            </Button>
          ) : null}
          {a.channel !== 'instagram' ? (
            <Button size="sm" variant="ghost" icon={<Unplug />} disabled={!manage} title={!manage ? NO_PERMISSION : undefined} onClick={() => setDisconnecting({ asset: a })}>
              Disconnect
            </Button>
          ) : null}
        </div>
      </li>
    )
  }

  const section = (title: string, list: MetaAsset[], empty: string) => (
    <Card>
      <CardHeader title={title} />
      <CardBody>{list.length ? <ul className="flex flex-col divide-y divide-line">{list.map(assetRow)}</ul> : <p className="text-sm text-fg-muted">{empty}</p>}</CardBody>
    </Card>
  )

  return (
    <ConnectPage
      crumbs={
        <Link to="/apps" className="inline-flex items-center gap-1 text-sm text-fg-subtle outline-none hover:text-fg focus-visible:rounded-xs focus-visible:ring-2 focus-visible:ring-focus">
          <ArrowLeft className="size-3.5" aria-hidden="true" />
          Apps & channels
        </Link>
      }
      title="Facebook, Instagram and WhatsApp"
      description="Pages, Instagram accounts and WhatsApp numbers whose chats land in your owlKEEPER inbox."
      meta={
        s?.mode === 'simulator' ? (
          <Badge tone="degraded" icon={<FlaskConical />}>
            TEST
          </Badge>
        ) : undefined
      }
      actions={
        <div className="flex max-w-[calc(100vw-2rem)] flex-wrap gap-2">
          <Button icon={<ShieldCheck />} loading={check.isPending && check.variables === undefined} disabled={!manage || !logins.length} title={!manage ? NO_PERMISSION : undefined} onClick={() => check.mutate(undefined)}>
            Check access now
          </Button>
          <Button variant="primary" icon={<Plus />} loading={api.starting === 'facebook'} disabled={!manage || !available} title={!manage ? NO_PERMISSION : !available ? metaGateLine(s) : undefined} onClick={() => api.start('facebook')}>
            Add pages
          </Button>
          <Button variant="secondary" icon={<Plus />} loading={api.starting === 'whatsapp'} disabled={!manage || !available} title={!manage ? NO_PERMISSION : !available ? metaGateLine(s) : undefined} onClick={() => api.start('whatsapp')}>
            Add a WhatsApp number
          </Button>
        </div>
      }
    >
      {!access.loading && !manage ? <Notice title="View only">{READ_ONLY_NOTE}</Notice> : null}
      <MetaOutcome api={api} />
      {status.isPending ? (
        <OwlLoader label="Loading pages and numbers…" />
      ) : status.isError ? (
        <ProblemNotice error={status.error} title="Facebook, Instagram and WhatsApp could not be loaded" onRetry={() => void status.refetch()} />
      ) : (
        <>
          <p className="text-sm text-fg-muted">{metaGateLine(s)}</p>
          {s?.warnings?.length ? (
            <Notice tone="warn" title="Meta said">
              <ul className="list-disc pl-4">
                {s.warnings.map((w) => (
                  <li key={w}>{w}</li>
                ))}
              </ul>
            </Notice>
          ) : null}
          {assets.length === 0 ? (
            <div className="rounded-xl border border-dashed border-line-strong">
              <EmptyState
                title="No page or number connected"
                description="Connect your Facebook page (and its Instagram account) or a WhatsApp number: their chats land in your inbox and your AI agent can answer."
                action={
                  <Button variant="primary" icon={<Plus />} disabled={!manage || !available} onClick={() => api.start('facebook')}>
                    Connect Facebook & Instagram
                  </Button>
                }
              />
            </div>
          ) : (
            <>
              {section('Facebook pages', pages, 'No page connected. Use “Add pages”.')}
              {section('Instagram accounts', ig, 'No Instagram account. Connect the Facebook page it is linked to.')}
              {section('WhatsApp numbers', wa, 'No WhatsApp number. Use “Add a WhatsApp number”.')}
            </>
          )}

          {logins.length ? (
            <Card>
              <CardHeader title="Who connected them" description="Each Meta sign-in that granted owletly access. Disconnecting one removes everything it connected." />
              <CardBody>
                <ul className="flex flex-col divide-y divide-line">
                  {logins.map((l) => (
                    <li key={l.id} className="flex flex-wrap items-center gap-3 py-3 first:pt-0 last:pb-0">
                      <div className="min-w-0 flex-1 basis-60">
                        <p className="font-medium text-fg">{l.name}</p>
                        <p className="text-xs text-fg-subtle">
                          {l.kind === 'facebook' ? 'Facebook Login for Business' : 'WhatsApp Embedded Signup'} · <span className="font-mono">{l.token_hint}</span> ·{' '}
                          {l.expires_at ? `renew by ${formatDateTime(l.expires_at, 'date')}` : 'never expires'}
                          {l.last_checked_at ? ` · checked ${formatDateTime(l.last_checked_at, 'datetime')}` : ''}
                        </p>
                        <p className="mt-0.5 text-xs text-fg-faint">{l.scopes.join(', ')}</p>
                        {l.last_error ? <p className="text-xs text-down">{l.last_error}</p> : null}
                      </div>
                      {l.status === 'reauth_required' ? <StatusPill status="down" label="Reconnect needed" /> : <StatusPill status="ok" label="Active" />}
                      <Button size="sm" variant="ghost" icon={<ShieldCheck />} disabled={!manage} loading={check.isPending && check.variables === l.id} onClick={() => check.mutate(l.id)}>
                        Check
                      </Button>
                      <Button size="sm" variant="ghost" icon={<Unplug />} disabled={!manage} onClick={() => setDisconnecting({ login: l })}>
                        Disconnect all
                      </Button>
                    </li>
                  ))}
                </ul>
              </CardBody>
            </Card>
          ) : null}

          {s ? (
            <Card>
              <CardHeader title="Conversions API" description="Purchases from Meta ads, posts and chats reported back to Meta (hashed at send time, never stored)." />
              <CardBody className="flex flex-wrap gap-x-8 gap-y-2 text-sm">
                <span>
                  {s.capi.enabled ? <Badge tone="ok">On</Badge> : <Badge>Off</Badge>}{' '}
                  <span className="text-fg-muted">{s.capi.mode === 'all_orders' ? 'every order' : s.capi.mode === 'meta_sources' ? 'orders from Meta only' : 'off'}</span>
                </span>
                <span className="text-fg-muted">
                  {s.capi.sent_24h} sent, {s.capi.failed_24h} failed, {s.capi.pending} waiting (24 h)
                </span>
              </CardBody>
            </Card>
          ) : null}
        </>
      )}

      <MetaDisconnectDialog
        target={disconnecting}
        igOf={(a) => ig.find((x) => x.parent_id === a.account_id)?.name}
        onClose={() => setDisconnecting(null)}
        onDone={(st) => {
          put(st)
          toast({ tone: 'neutral', title: 'Disconnected', description: 'Conversations and messages stay in your inbox.' })
        }}
        run={(input) => connectMeta.disconnect(client, input)}
      />
      {testing ? <TestMessageDialog asset={testing} onClose={() => setTesting(null)} /> : null}
      <WhatsAppPinDialog api={api} />
    </ConnectPage>
  )
}

function MetaDisconnectDialog({
  target,
  igOf,
  onClose,
  onDone,
  run,
}: {
  target: { asset?: MetaAsset; login?: MetaLogin } | null
  igOf: (a: MetaAsset) => string | undefined
  onClose: () => void
  onDone: (s: MetaConnectStatus) => void
  run: (input: MetaDisconnect) => Promise<MetaConnectStatus>
}) {
  const a = target?.asset
  const l = target?.login
  const fx = a ? metaDisconnectEffects(a, igOf(a)) : metaDisconnectEffects({ channel: l?.kind === 'whatsapp' ? 'whatsapp' : 'messenger', name: 'every page it connected' })
  const label = a ? (a.channel === 'whatsapp' ? a.info?.display_phone_number || a.name : a.name) : (l?.name ?? '')
  return (
    <ConfirmDialog
      open={Boolean(target)}
      onClose={onClose}
      tone="danger"
      size="md"
      title={`Disconnect ${label}?`}
      description={l ? 'Everything this Meta sign-in connected is disconnected.' : undefined}
      confirmLabel="Disconnect"
      onConfirm={async () => {
        try {
          onDone(await run(a ? { asset_id: a.id } : { login_id: l!.id }))
        } catch (e) {
          throw new Error(problemMessage(e), { cause: e })
        }
      }}
    >
      <div>
        <p className="text-sm font-medium text-fg">Removed</p>
        <ul className="mt-1 list-disc pl-5 text-sm text-fg-muted">
          {fx.removed.map((r) => (
            <li key={r}>{r}</li>
          ))}
        </ul>
      </div>
      <div>
        <p className="text-sm font-medium text-fg">Kept</p>
        <ul className="mt-1 list-disc pl-5 text-sm text-fg-muted">
          {fx.kept.map((r) => (
            <li key={r}>{r}</li>
          ))}
        </ul>
      </div>
    </ConfirmDialog>
  )
}

/** Simulator only: a pretend customer writes, through closer's real webhook path. */
function TestMessageDialog({ asset, onClose }: { asset: MetaAsset; onClose: () => void }) {
  const [text, setText] = useState('Hi! Is the lawn three-piece still available in mint?')
  const [kind, setKind] = useState<'message' | 'comment'>('message')
  const sim = useOwletlyMutation((cl, input: { text: string; kind: 'message' | 'comment' }) => connectMeta.simulate(cl, { asset_id: asset.id, ...input, sender_name: 'TEST customer' }))
  function submit(e: FormEvent) {
    e.preventDefault()
    if (text.trim()) sim.mutate({ text: text.trim(), kind })
  }
  return (
    <Dialog
      open
      onClose={onClose}
      size="sm"
      title="Send a TEST message"
      description={`A pretend customer writes to ${asset.name}. It travels Meta’s real webhook path into your inbox.`}
      footer={
        sim.isSuccess ? (
          <>
            <Button variant="ghost" onClick={onClose}>
              Close
            </Button>
            {sim.data.conversation_id ? (
              <Link to={`/closer/c/${sim.data.conversation_id}`} className={buttonClass({ variant: 'primary' })}>
                Open the conversation
              </Link>
            ) : null}
          </>
        ) : (
          <>
            <Button variant="ghost" onClick={onClose}>
              Cancel
            </Button>
            <Button type="submit" form="meta-test" variant="primary" loading={sim.isPending}>
              Send
            </Button>
          </>
        )
      }
    >
      {sim.isSuccess ? (
        <p role="status" className="pb-2 text-sm text-fg">
          {sim.data.stored ? 'Delivered to your inbox.' : sim.data.duplicates ? 'Meta sent this one before; owletly kept it once.' : 'Received, but nothing was stored (the channel may be paused).'}
        </p>
      ) : (
        <form id="meta-test" onSubmit={submit} className="flex flex-col gap-3 pb-2">
          {asset.channel !== 'whatsapp' ? (
            <Field label="As">
              <Select
                value={kind}
                onChange={(e) => setKind(e.target.value as 'message' | 'comment')}
                options={[
                  { value: 'message', label: 'A direct message' },
                  { value: 'comment', label: 'A comment on a post' },
                ]}
              />
            </Field>
          ) : null}
          <Field label="Message" required>
            <Textarea value={text} onChange={(e) => setText(e.target.value)} rows={3} maxLength={500} />
          </Field>
          {sim.isError ? <ProblemNotice error={sim.error} compact /> : null}
        </form>
      )}
    </Dialog>
  )
}

