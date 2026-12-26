import { useState } from 'react'
import { Link } from 'react-router'
import { CircleCheck, KeyRound, Plus, RefreshCcwDot, Settings2, ShieldCheck, Trash2, Undo2 } from 'lucide-react'
import type { ActionView } from '@owletly/sdk/modules/ops'
import { Badge, Button, Card, CardBody, CardHeader, CopyButton, DateTime, Dialog, Field, IconButton, Input, JsonViewer, Skeleton, SuccessBurst, Tooltip, buttonClass, cn, useToast } from '@owletly/ui'
import { AuditTrail } from '../../components/AuditTrail'
import { ProblemNotice, SectionTitle } from '../../components/QueryState'
import { NO_PERMISSION, useCan } from '../../lib/access'
import { PLATFORMS, PLATFORM_EXTRAS, extrasInput, isPlatform, parseRewrap, platformLook, rewrapClean, validateExtrasForm, type ExtrasForm, type RewrapResult } from '../../lib/connect'
import { actorName } from '../../lib/connectJson'
import { appCredentialTone, secretState, type AppCredentialView, type SecretView } from '../../lib/connectReads'
import { count } from '../../lib/format'
import { useAppCredentials } from './data'
import { Fact, PlatformTile, Provenance, ReasonDialog, ToneBadge, useRunAction, type ConnectCtx } from './shared'

/**
 * Owletly's own app at each platform (global). Since D-1676 the app itself (id and secrets) lives in the server
 * environment as OWLETLY_<PLATFORM>_* (deploy/prod/.env; the System page shows what is set) and is never typed into ops
 * or stored in the database; connect keeps only its public extras and an API version override (connect.set_app_extras).
 * The view is connect's own (GET /ops/v1/connect/app-credentials): the environment's client id, each secret's variable
 * name and hint, the extras present.
 */
export function AppCredentialsTab({ ctx }: { ctx: ConnectCtx }) {
  const creds = useAppCredentials()
  const can = useCan()
  const canRun = can('ops.action.run')
  const [editing, setEditing] = useState<string | null>(null)
  const origin = typeof ctx.settings?.callback_base_url === 'string' ? ctx.settings.callback_base_url.replace(/\/+$/, '') : ''
  const live = ctx.health.mode === 'live'
  const rewrapAction = ctx.module.actions?.find((a) => a.key === 'connect.rewrap_secrets') ?? null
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
          description="One app per platform, shared by every workspace. The app’s id and secrets are set in the server environment (OWLETLY_<PLATFORM>_* in deploy/prod/.env, D-1676) and read once at start; change them in the file and restart owletly-core. Here you keep what is not a credential: the public extras and an API version override. Needed for live mode together with the platform’s gate and its flag."
        >
          Owletly’s app at each platform
        </SectionTitle>
        <div className="mb-3">
          <Provenance>From the server environment and connect’s extras. Secrets show as masked hints only, with the variable they come from; nothing of the app is in the database.</Provenance>
        </div>
        {creds.isError ? <ProblemNotice error={creds.error} onRetry={() => void creds.refetch()} retrying={creds.isFetching} className="mb-4" /> : null}
        <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
          {platforms.map((p) => (
            <AppCard key={p} platform={p} name={nameOf(p)} view={creds.data?.byPlatform.get(p) ?? null} loading={creds.isPending} live={live} canRun={canRun && !creds.isError} onEdit={() => setEditing(p)} />
          ))}
        </div>
      </section>

      <AuditTrail title="App extras changes" filter={{ resource: 'action', action: 'connect.set_app_extras' }} limit={6} />

      {editing ? <SetExtrasDialog platform={editing} name={nameOf(editing)} previous={creds.data?.byPlatform.get(editing) ?? null} onClose={() => setEditing(null)} /> : null}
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
          <li>Run this. It covers connect’s connection tokens and webhook-endpoint secrets, closer’s Meta tokens and WhatsApp PINs, and merchants’ payment credentials. Owletly’s own app secrets are not sealed anywhere (server environment).</li>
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

/** One platform's app: the environment's state (configured, half set, not set), its public facts, the extras. */
function AppCard({ platform, name, view: v, loading, live, canRun, onEdit }: { platform: string; name: string; view: AppCredentialView | null; loading: boolean; live: boolean; canRun: boolean; onEdit: () => void }) {
  const set = Boolean(v?.configured)
  const tone = v ? appCredentialTone(v) : 'neutral'
  const extras = v ? Object.entries(v.extras) : []
  const by = actorName(v?.updated_by)
  const envPrefix = v?.env ? `OWLETLY_${v.env.provider.toUpperCase()}_*` : null
  const missing = v?.env ? v.env.variables.filter((n) => !v.env!.set.includes(n)) : []
  return (
    <Card id={`app-${platform}`} className="scroll-mt-20">
      <div className="flex items-start gap-3 px-5 pb-3 pt-4">
        <PlatformTile platform={platform} size={32} />
        <div className="min-w-0 flex-1">
          <h3 className="font-display text-[15px] font-medium leading-6 text-fg">{name}</h3>
          <p className="text-xs text-fg-subtle">
            {loading ? (
              'Reading…'
            ) : set ? (
              <>
                From the server environment ({envPrefix})
                {v?.updated_at ? (
                  <>
                    {' · extras set '}
                    <DateTime value={v.updated_at} format="relative" />
                    {by ? ` by ${by}` : ''}
                  </>
                ) : null}
              </>
            ) : tone === 'degraded' ? (
              `Half set in the server environment: ${missing.join(', ')} missing`
            ) : (
              `Not set in the server environment${envPrefix ? ` (${envPrefix})` : ''}`
            )}
            {v?.meta_app ? ' · Owletly’s one Meta app: catalog, one-click Meta connect, webhooks, Conversions API, data deletion' : ''}
          </p>
        </div>
        {loading ? null : set ? (
          <ToneBadge tone="ok">
            <ShieldCheck className="size-3.5" aria-hidden="true" />
            Set
          </ToneBadge>
        ) : (
          <Badge tone={tone === 'degraded' || live ? 'degraded' : 'neutral'}>{tone === 'degraded' ? 'Half set' : 'Not set'}</Badge>
        )}
      </div>
      <CardBody className="flex flex-col gap-4 pt-0">
        {loading ? (
          <Skeleton className="h-16" />
        ) : (
          <dl className="grid grid-cols-1 gap-x-4 gap-y-3 sm:grid-cols-2">
            {set && v ? (
              <>
                <Fact label={platformLook(platform).clientIdLabel} value={<span className="break-all font-mono text-xs">{v.client_id}</span>} />
                <SecretFact label="Client secret" s={v.client_secret} />
                {v.webhook_secret.set ? <SecretFact label="Webhook secret" s={v.webhook_secret} /> : null}
              </>
            ) : (
              <p className="text-sm text-fg-muted sm:col-span-2">
                {live ? 'Live connections to this platform cannot start until Owletly’s app is set' : 'Not needed while connections run on the simulator. Set it when the platform’s gate is cleared'}
                {envPrefix ? ` — in the server environment (${envPrefix}, deploy/prod/.env).` : '.'}
              </p>
            )}
            <Fact label="API version" value={v?.api_version ? <span className="font-mono text-xs">{v.api_version} (override)</span> : 'Adapter’s pinned version'} />
            <Fact
              label="Extras"
              value={
                extras.length ? (
                  <span className="flex flex-col gap-1.5">
                    {extras.map(([k, x]) => (
                      <span key={k} className="flex flex-wrap items-center gap-x-2 gap-y-0.5">
                        <Badge tone={x.source === 'platform_env' ? 'accent' : 'neutral'} className="font-mono" icon={x.source === 'platform_env' ? <KeyRound /> : undefined}>
                          {k}: {x.hint ?? 'set'}
                        </Badge>
                        {x.source === 'platform_env' ? <span className="text-xs text-fg-subtle">{secretState(x).text}</span> : null}
                      </span>
                    ))}
                  </span>
                ) : (
                  <span className="text-fg-subtle">None</span>
                )
              }
            />
          </dl>
        )}
        <div className="flex flex-wrap items-center gap-2 border-t border-line pt-3">
          <Tooltip content={!canRun ? NO_PERMISSION : undefined}>
            <span className="inline-flex">
              <Button size="sm" variant="secondary" icon={<Settings2 />} disabled={!canRun || loading || !isPlatform(platform)} onClick={onEdit}>
                Set extras…
              </Button>
            </span>
          </Tooltip>
        </div>
      </CardBody>
    </Card>
  )
}

/** One secret of the environment's app: its hint and the variable it comes from, never the value. */
function SecretFact({ label, s }: { label: string; s: SecretView }) {
  const st = secretState(s)
  return (
    <Fact
      label={label}
      value={
        s.set ? (
          <span className="flex flex-col gap-0.5">
            <span className="font-mono text-xs">{s.hint ?? 'set'}</span>
            <span className="text-xs text-fg-subtle">{st.text}</span>
          </span>
        ) : (
          <span className="text-fg-subtle">Not set</span>
        )
      }
    />
  )
}

function initialForm(platform: string, prev: AppCredentialView | null): ExtrasForm {
  const specs = isPlatform(platform) ? (PLATFORM_EXTRAS[platform] ?? []) : []
  // the environment's extras (application_id, verify_token) are not editable here; the row's are
  const storedPublic = Object.entries(prev?.extras ?? {})
    .filter(([, x]) => x.source !== 'platform_env')
    .map(([k]) => k)
  const publicKeys = [...new Set([...specs.map((s) => s.key), ...storedPublic])]
  return {
    platform,
    api_version: prev?.api_version ?? '',
    // the API masks stored extras too: never pre-filled, empty keeps them
    extras: publicKeys.map((key) => ({ key, value: '', stored: Boolean(prev?.extras[key]?.set) })),
  }
}

/** Set one platform's public extras and API version override, reviewed and confirmed by typing the platform key. */
function SetExtrasDialog({ platform, name, previous, onClose }: { platform: string; name: string; previous: AppCredentialView | null; onClose: () => void }) {
  const run = useRunAction('connect')
  const { toast } = useToast()
  const [form, setForm] = useState<ExtrasForm>(() => initialForm(platform, previous))
  const [errors, setErrors] = useState<Record<string, string>>({})
  const [review, setReview] = useState<Record<string, unknown> | null>(null)
  const specs = isPlatform(platform) ? (PLATFORM_EXTRAS[platform] ?? []) : []
  const label = (key: string) => specs.find((s) => s.key === key)
  const set = <K extends keyof ExtrasForm>(k: K, v: ExtrasForm[K]) => setForm((f) => ({ ...f, [k]: v }))
  const envPrefix = `OWLETLY_${previous?.env?.provider.toUpperCase() ?? platform.toUpperCase()}_*`

  return (
    <>
      <Dialog
        open={review === null}
        onClose={onClose}
        size="lg"
        title={`Owletly’s ${name} app`}
        description={`The app’s id and secrets come from the server environment (${envPrefix} in deploy/prod/.env) and cannot be entered here. Only its public extras and the API version are kept in Owletly.`}
        footer={
          <>
            <Button variant="ghost" onClick={onClose}>
              Cancel
            </Button>
            <Button
              variant="danger"
              onClick={() => {
                const errs = validateExtrasForm(form)
                setErrors(errs)
                if (Object.keys(errs).length === 0) setReview(extrasInput(form))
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
          <dl className="sm:col-span-2">
            <Fact label={platformLook(platform).clientIdLabel} value={<span className="break-all font-mono text-xs">{previous?.client_id ?? `not set (${envPrefix})`}</span>} />
          </dl>
          <Field label="API version override" error={errors.api_version} help="Empty uses the adapter’s pinned version. Saving replaces any earlier override." className="sm:col-span-2">
            <Input value={form.api_version} maxLength={40} autoComplete="off" spellCheck={false} className="font-mono" onChange={(e) => set('api_version', e.target.value)} />
          </Field>

          <fieldset className="flex flex-col gap-3 sm:col-span-2">
            <legend className="mb-1 text-sm font-medium text-fg">Extras</legend>
            {form.extras.length === 0 ? <p className="text-sm text-fg-subtle">This platform needs none. Add one only if its adapter document asks for it.</p> : null}
            {form.extras.map((x, i) => {
              const spec = label(x.key)
              const stored = x.stored ? previous?.extras[x.key] : undefined
              const update = (patch: Partial<ExtrasForm['extras'][number]>) => set('extras', form.extras.map((y, j) => (j === i ? { ...y, ...patch } : y)))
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
        </form>
      </Dialog>

      <ReasonDialog
        open={review !== null}
        onClose={() => setReview(null)}
        tone="danger"
        title={`Store Owletly’s ${name} app extras?`}
        description={`The app itself stays in the server environment; only these public extras and the API version change for every workspace’s ${name} connections.`}
        requireText={platform}
        reasonRequired
        confirmLabel="Store app extras"
        reasonPlaceholder="F-4 cleared: Daraz ISV app approved"
        onConfirm={async (reason) => {
          if (!review) return
          await run('connect.set_app_extras', { input: review, confirm: true, reason })
          toast({ tone: 'ok', title: `${name} app extras stored`, description: 'The app itself stays in the server environment' })
          setReview(null)
          onClose()
        }}
      >
        {review ? <JsonViewer value={review} maxHeight={240} expandDepth={2} copyable={false} /> : null}
      </ReasonDialog>
    </>
  )
}
