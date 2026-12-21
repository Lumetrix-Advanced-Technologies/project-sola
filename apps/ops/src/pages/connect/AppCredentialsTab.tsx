import { useState } from 'react'
import { Link } from 'react-router'
import { CircleCheck, KeyRound, Plus, RefreshCcwDot, Settings2, ShieldCheck, Trash2, Undo2 } from 'lucide-react'
import type { ActionView } from '@owletly/sdk/modules/ops'
import { Badge, Button, Card, CardBody, CardHeader, CopyButton, DateTime, Dialog, Field, IconButton, Input, JsonViewer, Skeleton, SuccessBurst, Tooltip, buttonClass, cn, useToast } from '@owletly/ui'
import { AuditTrail } from '../../components/AuditTrail'
import { ProblemNotice, SectionTitle } from '../../components/QueryState'
import { NO_PERMISSION, useCan } from '../../lib/access'
import { PLATFORMS, PLATFORM_EXTRAS, credentialInput, isPlatform, parseRewrap, platformLook, rewrapClean, suggestedSecretEnv, validateCredentialForm, type CredentialForm, type RewrapResult } from '../../lib/connect'
import { actorName, appCredentialTone, secretState, type AppCredentialView, type SecretView } from '../../lib/connectReads'
import { count } from '../../lib/format'
import { useAppCredentials } from './data'
import { Fact, PlatformTile, Provenance, ReasonDialog, ToneBadge, useRunAction, type ConnectCtx } from './shared'

/**
 * owletly's own app at each platform (operator-managed, global). Secrets never pass through ops: the operator names the
 * OWLETLY_CONNECT_* variable on owletly-core and the vault seals the value; only masked hints come back. The view is
 * connect's own (GET /ops/v1/connect/app-credentials): the client id, each secret's hint, the vault key that seals it,
 * the variable it came from and whether that variable still holds the same value.
 */
export function AppCredentialsTab({ ctx }: { ctx: ConnectCtx }) {
  const creds = useAppCredentials()
  const can = useCan()
  const canRun = can('ops.action.run')
  const [editing, setEditing] = useState<string | null>(null)
  const origin = typeof ctx.settings?.callback_base_url === 'string' ? ctx.settings.callback_base_url.replace(/\/+$/, '') : ''
  const live = ctx.health.mode === 'live'
  const rewrapAction = ctx.module.actions?.find((a) => a.key === 'connect.rewrap_secrets') ?? null
  const currentKey = creds.data?.vaultKeyId ?? ctx.health.vaultKeyId
  // the server's list (every platform it knows), else the gallery order while it loads or when it cannot be read
  const platforms = creds.data?.data.length ? creds.data.data.map((d) => d.platform) : [...PLATFORMS]
  const nameOf = (p: string) => creds.data?.byPlatform.get(p)?.name ?? platformLook(p).short

  return (
    <div className="flex flex-col gap-8">
      <div className="grid grid-cols-1 gap-4 xl:grid-cols-[minmax(0,1fr)_420px]">
        <CallbackCard origin={origin} live={live} />
        <RewrapCard ctx={ctx} action={rewrapAction} canRun={canRun} />
      </div>

      <section aria-labelledby="cx-apps">
        <SectionTitle
          id="cx-apps"
          description="One app per platform, shared by every workspace. A secret is never typed here: you name the environment variable on owletly-core that holds it, and the vault seals it. Needed for live mode together with the platform’s gate and its flag."
        >
          Owletly’s app at each platform
        </SectionTitle>
        <div className="mb-3">
          <Provenance>
            From connect’s app credentials. Secrets show as masked hints only, with the vault key that seals them and the variable they were read from.
          </Provenance>
        </div>
        {creds.isError ? <ProblemNotice error={creds.error} onRetry={() => void creds.refetch()} retrying={creds.isFetching} className="mb-4" /> : null}
        <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
          {platforms.map((p) => (
            <CredentialCard
              key={p}
              platform={p}
              name={nameOf(p)}
              view={creds.data?.byPlatform.get(p) ?? null}
              loading={creds.isPending}
              currentKey={currentKey}
              live={live}
              canRun={canRun && !creds.isError}
              onEdit={() => setEditing(p)}
            />
          ))}
        </div>
      </section>

      <AuditTrail title="App credential changes" filter={{ resource: 'action', action: 'connect.set_app_credentials' }} limit={6} />

      {editing ? <SetCredentialsDialog platform={editing} name={nameOf(editing)} previous={creds.data?.byPlatform.get(editing) ?? null} onClose={() => setEditing(null)} /> : null}
    </div>
  )
}

function CallbackCard({ origin, live }: { origin: string; live: boolean }) {
  const local = /localhost|127\.0\.0\.1|\[::1\]/.test(origin)
  return (
    <Card>
      <CardHeader
        title="What to register at each platform"
        description="Built from connect’s callback origin (setting callback_base_url). Changing it re-registers Shopify and WooCommerce webhooks within about ten minutes."
        actions={
          <Link to="/modules/connect?tab=settings" className={buttonClass({ variant: 'ghost', size: 'sm' })}>
            <Settings2 aria-hidden="true" />
            Settings
          </Link>
        }
      />
      <CardBody className="flex flex-col gap-3">
        {origin ? (
          <>
            <UrlLine label="OAuth redirect URI" value={`${origin}/public/v1/connect/oauth/callback`} />
            <UrlLine label="Platform webhooks" value={`${origin}/hooks/connect/<platform>`} />
            <UrlLine label="Catalog landing links" value={`${origin}/public/v1/connect/l/<slug>`} />
            {local ? (
              <p className={cn('text-xs', live ? 'text-down' : 'text-fg-subtle')}>
                {live ? 'This is a local address: no platform can reach it. Set the public origin before switching a platform on.' : 'A local address: fine for the simulator; live platforms need the public HTTPS origin.'}
              </p>
            ) : null}
          </>
        ) : (
          <p className="text-sm text-degraded">callback_base_url is not set: OAuth consent and platform webhooks cannot reach Owletly.</p>
        )}
      </CardBody>
    </Card>
  )
}

function UrlLine({ label, value }: { label: string; value: string }) {
  return (
    <div className="min-w-0">
      <p className="text-xs text-fg-subtle">{label}</p>
      <p className="flex items-center gap-2">
        <span className="min-w-0 flex-1 truncate font-mono text-xs text-fg" title={value}>
          {value}
        </span>
        <CopyButton text={value} label={`Copy ${label}`} />
      </p>
    </div>
  )
}

function RewrapCard({ ctx, action, canRun }: { ctx: ConnectCtx; action: ActionView | null; canRun: boolean }) {
  const run = useRunAction('connect')
  const { toast } = useToast()
  const [open, setOpen] = useState(false)
  const [result, setResult] = useState<RewrapResult | null>(null)
  const [error, setError] = useState<unknown>(null)
  const clean = result ? rewrapClean(result) : false
  return (
    <Card>
      <CardHeader title="Re-seal every secret" description="After a vault key rotation: re-wraps every sealed value of the platform with the current key." />
      <CardBody className="flex flex-col gap-3">
        <dl className="grid grid-cols-2 gap-3">
          <Fact label="Vault key in use" value={<span className="font-mono text-xs">{ctx.health.vaultKeyId ?? 'not reported'}</span>} />
          <Fact
            label="Last run"
            value={action?.last_run ? <><DateTime value={action.last_run.at} format="relative" />{action.last_run.ok ? '' : ' (failed)'}</> : 'Never'}
          />
        </dl>
        <ol className="list-decimal pl-5 text-xs text-fg-muted">
          <li>Move the old key to OWLETLY_VAULT_OLD_KEYS, set the new OWLETLY_VAULT_KEY, restart owletly-core.</li>
          <li>Run this. It covers connect’s tokens, app secrets and extras, webhook-endpoint secrets, closer’s Meta tokens and WhatsApp PINs, and payments’ credentials.</li>
          <li>Drop the old key only after a clean run (a second run answers 0 everywhere).</li>
        </ol>
        <div>
          <Tooltip content={!canRun ? NO_PERMISSION : undefined}>
            <span className="inline-flex">
              <Button
                variant="secondary"
                icon={<RefreshCcwDot />}
                disabled={!canRun}
                onClick={() => {
                  setError(null)
                  setOpen(true)
                }}
              >
                Re-seal every secret…
              </Button>
            </span>
          </Tooltip>
        </div>
        <div aria-live="polite" className="flex flex-col gap-2">
          {error ? (
            <>
              <ProblemNotice error={error} compact />
              <p className="text-xs text-fg-muted">Keep the old key: a value could not be opened with the configured keys. The error names the module; fix it and run this again.</p>
            </>
          ) : null}
          {result ? (
            <div className={cn('flex flex-col gap-2 rounded-md border p-3', clean ? 'border-ok/30 bg-ok/6' : 'border-down/30 bg-down/6')}>
              <p className="flex items-center gap-2 text-sm text-fg">
                {clean ? (
                  <SuccessBurst particlesOnly label="Every secret re-sealed">
                    <CircleCheck className="size-4 text-ok" aria-hidden="true" />
                  </SuccessBurst>
                ) : null}
                {clean ? `Clean run with key ${result.key_id ?? '?'}: ${count(result.rewrapped)} connect values re-sealed. The old key can be dropped.` : 'Some module reported an error: keep the old key.'}
              </p>
              <ul className="flex flex-col gap-1 text-xs">
                <li className="flex justify-between gap-3">
                  <span className="text-fg">connect</span>
                  <span className="text-fg-muted">{count(result.rewrapped)} re-sealed</span>
                </li>
                {result.modules.map((m) => (
                  <li key={m.module} className="flex justify-between gap-3">
                    <span className="text-fg">{m.module}</span>
                    <span className={m.error ? 'text-down' : 'text-fg-muted'}>{!m.installed ? 'not installed' : m.error ? `error: ${m.error}` : `${count(m.rewrapped ?? 0)} re-sealed`}</span>
                  </li>
                ))}
              </ul>
            </div>
          ) : null}
        </div>
      </CardBody>
      <ReasonDialog
        open={open}
        onClose={() => setOpen(false)}
        title="Re-seal every secret with the current vault key?"
        description="Safe to run twice. Values already sealed with the current key are left alone. If any value cannot be opened the run fails and nothing about the old key changes."
        confirmLabel="Re-seal"
        onConfirm={async (reason) => {
          setResult(null)
          setError(null)
          try {
            const res = await run('connect.rewrap_secrets', { input: {}, reason: reason || undefined })
            const parsed = parseRewrap(res.result)
            setResult(parsed)
            toast({ tone: parsed && rewrapClean(parsed) ? 'ok' : 'degraded', title: 'Re-seal finished', description: parsed ? `${count(parsed.rewrapped)} connect values re-sealed` : undefined })
          } catch (e) {
            setError(e)
          }
          setOpen(false)
        }}
      />
    </Card>
  )
}

function CredentialCard({
  platform,
  name,
  view: v,
  loading,
  currentKey,
  live,
  canRun,
  onEdit,
}: {
  platform: string
  name: string
  view: AppCredentialView | null
  loading: boolean
  currentKey: string | null
  live: boolean
  canRun: boolean
  onEdit: () => void
}) {
  const set = Boolean(v?.configured)
  const tone = v ? appCredentialTone(v, currentKey) : 'neutral'
  const extras = v ? Object.entries(v.extras).filter(([k]) => k !== '*') : []
  const extrasBroken = v?.extras['*']
  const by = actorName(v?.updated_by)
  return (
    <Card id={`app-${platform}`} className="scroll-mt-20">
      <div className="flex items-start gap-3 px-5 pb-3 pt-4">
        <PlatformTile platform={platform} size={32} />
        <div className="min-w-0 flex-1">
          <h3 className="font-display text-[15px] font-medium leading-6 text-fg">{name}</h3>
          <p className="text-xs text-fg-subtle">
            {loading ? (
              'Reading…'
            ) : set && v?.updated_at ? (
              <>
                Set <DateTime value={v.updated_at} format="relative" />
                {by ? ` by ${by}` : ''}
              </>
            ) : (
              'Never set'
            )}
            {v?.meta_app ? ' · Owletly’s one Meta app: catalog, one-click Meta connect, webhooks, Conversions API, data deletion' : ''}
          </p>
        </div>
        {loading ? null : set ? (
          <ToneBadge tone={tone === 'neutral' ? 'ok' : tone}>
            <ShieldCheck className="size-3.5" aria-hidden="true" />
            {tone === 'down' ? 'Cannot be opened' : tone === 'degraded' ? 'Needs attention' : 'Set'}
          </ToneBadge>
        ) : (
          <Badge tone={live ? 'degraded' : 'neutral'}>Not set</Badge>
        )}
      </div>
      <CardBody className="flex flex-col gap-4 pt-0">
        {loading ? (
          <Skeleton className="h-16" />
        ) : set && v ? (
          <dl className="grid grid-cols-1 gap-x-4 gap-y-3 sm:grid-cols-2">
            <Fact label={platformLook(platform).clientIdLabel} value={<span className="break-all font-mono text-xs">{v.client_id}</span>} />
            <Fact label="API version" value={v.api_version ? <span className="font-mono text-xs">{v.api_version} (override)</span> : 'Adapter’s pinned version'} />
            <SecretFact label="Client secret" s={v.client_secret} currentKey={currentKey} />
            <SecretFact label="Webhook secret" s={v.webhook_secret} currentKey={currentKey} />
            <Fact
              label="Extras"
              className="sm:col-span-2"
              value={
                extras.length || extrasBroken ? (
                  <span className="flex flex-col gap-1.5">
                    {extras.map(([k, x]) => {
                      const st = secretState(x, currentKey)
                      const sealed = Boolean(x.key_id || x.env)
                      return (
                        <span key={k} className="flex flex-wrap items-center gap-x-2 gap-y-0.5">
                          <Badge tone={sealed ? 'accent' : 'neutral'} className="font-mono" icon={sealed ? <KeyRound /> : undefined}>
                            {k}: {x.hint ?? 'set'}
                          </Badge>
                          {sealed || st.tone !== 'ok' ? <span className={cn('text-xs', toneText(st.tone))}>{st.text}</span> : null}
                        </span>
                      )
                    })}
                    {extrasBroken ? <span className="text-xs text-down">{extrasBroken.error ?? 'The sealed extras cannot be opened.'}</span> : null}
                  </span>
                ) : (
                  <span className="text-fg-subtle">None</span>
                )
              }
            />
          </dl>
        ) : (
          <p className="text-sm text-fg-muted">
            {live ? 'Live connections to this platform cannot start until Owletly’s app is set here.' : 'Not needed while connections run on the simulator. Set it when the platform’s gate is cleared.'}
          </p>
        )}
        <div className="flex flex-wrap items-center gap-2 border-t border-line pt-3">
          <Tooltip content={!canRun ? NO_PERMISSION : undefined}>
            <span className="inline-flex">
              <Button size="sm" variant="secondary" icon={<KeyRound />} disabled={!canRun || loading || !isPlatform(platform)} onClick={onEdit}>
                {set ? 'Rotate or change…' : 'Set app credentials…'}
              </Button>
            </span>
          </Tooltip>
        </div>
      </CardBody>
    </Card>
  )
}

const toneText = (t: string) => (t === 'down' ? 'text-down' : t === 'degraded' ? 'text-degraded' : 'text-fg-subtle')

/** One sealed secret: its hint and what to do about it, never the value. */
function SecretFact({ label, s, currentKey }: { label: string; s: SecretView; currentKey: string | null }) {
  const st = secretState(s, currentKey)
  return (
    <Fact
      label={label}
      value={
        s.set ? (
          <span className="flex flex-col gap-0.5">
            <span className="font-mono text-xs">
              {s.hint ?? 'set'}
              {s.key_id ? <span className="font-sans text-fg-subtle"> · key {s.key_id}</span> : null}
            </span>
            <span className={cn('text-xs', toneText(st.tone))}>{st.text}</span>
          </span>
        ) : (
          <span className="text-fg-subtle">Not set</span>
        )
      }
    />
  )
}

function initialForm(platform: string, prev: AppCredentialView | null): CredentialForm {
  const specs = isPlatform(platform) ? (PLATFORM_EXTRAS[platform] ?? []) : []
  const storedPublic = Object.entries(prev?.extras ?? {})
    .filter(([k, x]) => k !== '*' && !x.key_id && !x.env && !specs.find((s) => s.key === k)?.secret)
    .map(([k]) => k)
  const publicKeys = [...new Set([...specs.filter((s) => !s.secret).map((s) => s.key), ...storedPublic])]
  return {
    platform,
    client_id: prev?.client_id ?? '',
    client_secret_env: '',
    webhook_secret_env: '',
    api_version: prev?.api_version ?? '',
    // the API masks stored extras too: never pre-filled, empty keeps them
    extras: publicKeys.map((key) => ({ key, value: '', stored: Boolean(prev?.extras[key]?.set) })),
    secret_extras: specs.filter((s) => s.secret).map((s) => ({ key: s.key, env: '' })),
  }
}

/** Set or rotate one platform's app: names of variables only, reviewed and confirmed by typing the platform key. */
function SetCredentialsDialog({ platform, name, previous, onClose }: { platform: string; name: string; previous: AppCredentialView | null; onClose: () => void }) {
  const run = useRunAction('connect')
  const { toast } = useToast()
  const [form, setForm] = useState<CredentialForm>(() => initialForm(platform, previous))
  const [errors, setErrors] = useState<Record<string, string>>({})
  const [review, setReview] = useState<Record<string, unknown> | null>(null)
  const specs = isPlatform(platform) ? (PLATFORM_EXTRAS[platform] ?? []) : []
  const label = (key: string) => specs.find((s) => s.key === key)
  const set = <K extends keyof CredentialForm>(k: K, v: CredentialForm[K]) => setForm((f) => ({ ...f, [k]: v }))

  return (
    <>
      <Dialog
        open={review === null}
        onClose={onClose}
        size="lg"
        title={`Owletly’s ${name} app`}
        description="Name the OWLETLY_CONNECT_* environment variables on owletly-core that hold the secrets. Leave a secret empty to keep the one stored. Nothing typed here is a secret."
        footer={
          <>
            <Button variant="ghost" onClick={onClose}>
              Cancel
            </Button>
            <Button
              variant="danger"
              onClick={() => {
                const errs = validateCredentialForm(form)
                setErrors(errs)
                if (Object.keys(errs).length === 0) setReview(credentialInput(form))
              }}
            >
              Review…
            </Button>
          </>
        }
      >
        <form
          className="grid grid-cols-1 gap-4 sm:grid-cols-2"
          onSubmit={(e) => {
            e.preventDefault()
          }}
        >
          <Field label={platformLook(platform).clientIdLabel} required error={errors.client_id} className="sm:col-span-2">
            <Input value={form.client_id} maxLength={300} autoComplete="off" spellCheck={false} onChange={(e) => set('client_id', e.target.value)} />
          </Field>
          <Field
            label="Client secret variable"
            error={errors.client_secret_env}
            help={previous?.client_secret.set ? `Empty keeps the stored secret (${previous.client_secret.hint ?? 'sealed'}${previous.client_secret.env ? `, read from ${previous.client_secret.env}` : ''}).` : 'The variable holding the client secret.'}
          >
            <Input value={form.client_secret_env} autoComplete="off" spellCheck={false} className="font-mono" placeholder={suggestedSecretEnv(platform, 'CLIENT_SECRET')} onChange={(e) => set('client_secret_env', e.target.value.toUpperCase())} />
          </Field>
          <Field
            label="Webhook secret variable"
            error={errors.webhook_secret_env}
            help={previous?.webhook_secret.set ? `Empty keeps the stored webhook secret (${previous.webhook_secret.hint ?? 'sealed'}${previous.webhook_secret.env ? `, read from ${previous.webhook_secret.env}` : ''}).` : 'Only where the platform signs webhooks with a separate secret.'}
          >
            <Input value={form.webhook_secret_env} autoComplete="off" spellCheck={false} className="font-mono" placeholder={suggestedSecretEnv(platform, 'WEBHOOK_SECRET')} onChange={(e) => set('webhook_secret_env', e.target.value.toUpperCase())} />
          </Field>
          <Field label="API version override" error={errors.api_version} help="Empty uses the adapter’s pinned version. Saving replaces any earlier override." className="sm:col-span-2">
            <Input value={form.api_version} maxLength={40} autoComplete="off" spellCheck={false} className="font-mono" onChange={(e) => set('api_version', e.target.value)} />
          </Field>

          <fieldset className="flex flex-col gap-3 sm:col-span-2">
            <legend className="mb-1 text-sm font-medium text-fg">Extras</legend>
            {form.extras.length === 0 ? <p className="text-sm text-fg-subtle">This platform needs none. Add one only if its adapter document asks for it.</p> : null}
            {form.extras.map((x, i) => {
              const spec = label(x.key)
              const stored = x.stored ? previous?.extras[x.key] : undefined
              const update = (patch: Partial<CredentialForm['extras'][number]>) => set('extras', form.extras.map((y, j) => (j === i ? { ...y, ...patch } : y)))
              return (
                <div key={i} className="grid grid-cols-1 gap-2 sm:grid-cols-[200px_minmax(0,1fr)_auto] sm:items-start">
                  {spec || x.stored ? (
                    <span className="pt-2 font-mono text-xs text-fg">{x.key}</span>
                  ) : (
                    <Input size="sm" aria-label={`Extra ${i + 1} name`} value={x.key} className="font-mono" placeholder="name_in_snake_case" onChange={(e) => update({ key: e.target.value })} />
                  )}
                  <Field
                    error={errors[`extras.${i}`]}
                    help={
                      x.remove
                        ? 'Removed when you save.'
                        : [spec ? `${spec.label}. ${spec.help ?? ''}`.trim() : '', stored ? `Stored (${stored.hint ?? 'set'}): empty keeps it.` : ''].filter(Boolean).join(' ') || undefined
                    }
                  >
                    <Input
                      size="sm"
                      aria-label={spec?.label ?? `Extra ${x.key || i + 1} value`}
                      value={x.value}
                      maxLength={500}
                      autoComplete="off"
                      spellCheck={false}
                      disabled={x.remove}
                      placeholder={stored ? `${stored.hint ?? 'Stored'}: empty keeps it` : undefined}
                      onChange={(e) => update({ value: e.target.value })}
                    />
                  </Field>
                  {x.stored ? (
                    <IconButton aria-label={x.remove ? `Keep extra ${x.key}` : `Remove extra ${x.key}`} size="sm" onClick={() => update({ remove: !x.remove, value: '' })}>
                      {x.remove ? <Undo2 /> : <Trash2 />}
                    </IconButton>
                  ) : !spec ? (
                    <IconButton aria-label={`Remove extra ${x.key || i + 1}`} size="sm" onClick={() => set('extras', form.extras.filter((_, j) => j !== i))}>
                      <Trash2 />
                    </IconButton>
                  ) : (
                    <span aria-hidden="true" />
                  )}
                </div>
              )
            })}
            <div>
              <Button size="sm" variant="ghost" icon={<Plus />} onClick={() => set('extras', [...form.extras, { key: '', value: '' }])}>
                Add an extra
              </Button>
            </div>
          </fieldset>

          {form.secret_extras.length ? (
            <fieldset className="flex flex-col gap-3 sm:col-span-2">
              <legend className="mb-1 text-sm font-medium text-fg">Secret extras</legend>
              {form.secret_extras.map((x, i) => {
                const spec = label(x.key)
                const stored = previous?.extras[x.key]
                const isSet = Boolean(stored?.set)
                return (
                  <Field
                    key={x.key}
                    label={
                      <>
                        {spec?.label ?? x.key} <span className="font-mono text-2xs text-fg-subtle">{x.key}</span>
                      </>
                    }
                    error={errors[`secret_extras.${i}`]}
                    help={`${spec?.help ?? ''} ${isSet ? `Empty keeps the sealed value (${stored?.hint ?? 'set'}${stored?.env ? `, read from ${stored.env}` : ''}).` : 'The variable holding it.'}`.trim()}
                  >
                    <Input value={x.env} autoComplete="off" spellCheck={false} className="font-mono" placeholder={suggestedSecretEnv(platform, x.key.toUpperCase())} onChange={(e) => set('secret_extras', form.secret_extras.map((y, j) => (j === i ? { ...y, env: e.target.value.toUpperCase() } : y)))} />
                  </Field>
                )
              })}
            </fieldset>
          ) : null}
        </form>
      </Dialog>

      <ReasonDialog
        open={review !== null}
        onClose={() => setReview(null)}
        tone="danger"
        title={`Store Owletly’s ${name} app?`}
        description={`Every workspace’s ${name} connections use it from now on (live mode). The variables are read on owletly-core and sealed; the audit log keeps only their names and the masked hints.`}
        requireText={platform}
        reasonRequired
        confirmLabel="Store app credentials"
        reasonPlaceholder="F-4 cleared: Daraz ISV app approved"
        onConfirm={async (reason) => {
          if (!review) return
          const res = await run('connect.set_app_credentials', { input: review, confirm: true, reason })
          const r = (res.result ?? {}) as { client_secret?: string }
          toast({ tone: 'ok', title: `${name} app stored`, description: r.client_secret ? `Client secret ${r.client_secret}` : 'No client secret stored' })
          setReview(null)
          onClose()
        }}
      >
        {review ? <JsonViewer value={review} maxHeight={240} expandDepth={2} copyable={false} /> : null}
      </ReasonDialog>
    </>
  )
}
