import { useState, type FormEvent } from 'react'
import { ExternalLink, KeyRound, LifeBuoy, LogIn, ShieldCheck } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { useQueryClient } from '@tanstack/react-query'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { connect, connectKeys, type ConnectApiKey, type PlatformSettingSpec, type PlatformView, type SettingsPatch, type StartConnect } from '@owletly/sdk/modules/connect'
import { Button, Dialog, Field, Input, Select, SuccessBurst, TextField, cn, useToast } from '@owletly/ui'
import { capabilityWords, gateLine, infoOf, moneyLine, shopifyShop, shopPrompt, validateShop } from '../lib/platforms'
import { browser, RETURN_PATH, safeConsentUrl } from '../lib/returns'
import { fieldError, problemMessage, ProblemNotice } from '../lib/problem'
import { useRefreshConnect } from '../lib/queries'
import { ModeBadge, PlatformTile } from './bits'

/** Validate one platform setting the way the API will (enum, pattern, comma-separated list). */
export function settingError(spec: PlatformSettingSpec, raw: string): string | null {
  const v = raw.trim()
  if (!v) return null
  const parts = spec.list ? v.split(',').map((s) => s.trim()).filter(Boolean) : [v]
  for (const part of parts) {
    if (spec.enum && !spec.enum.includes(part)) return `Choose one of ${spec.enum.join(', ')}.`
    if (spec.pattern) {
      try {
        if (!new RegExp(spec.pattern).test(part)) return spec.list ? `“${part}” is not a valid value.` : 'That value is not valid here.'
      } catch {
        // the pattern is the server's; if the browser cannot compile it, the server still checks
      }
    }
  }
  return null
}

/** Only the settings the owner filled in, trimmed (`""` would remove one on the server). */
export function platformSettings(specs: readonly PlatformSettingSpec[] | undefined, values: Record<string, string>): Record<string, string> | undefined {
  const out: Record<string, string> = {}
  for (const s of specs ?? []) {
    const v = (values[s.key] ?? '').trim()
    if (v) out[s.key] = s.list ? v.split(',').map((x) => x.trim()).filter(Boolean).join(',') : v
  }
  return Object.keys(out).length ? out : undefined
}

/** The API's answer about the shop address, as a sentence under the field (field errors and unsafe_url). */
export function shopApiError(error: unknown): string | undefined {
  if (!(error instanceof ProblemError)) return undefined
  const field = error.fieldErrors()['shop_domain']
  if (field) return /\s/.test(field.trim()) ? field.charAt(0).toUpperCase() + field.slice(1) : `That address is not valid here. For example: ${field}`
  if (error.code === 'unsafe_url') return `Owletly cannot use that address${error.detail ? ` (${error.detail})` : ''}. Use your shop’s public https address.`
  if (error.code === 'invalid_shop' || error.code === 'shopify_shop_invalid') return problemMessage(error)
  return undefined
}

type Method = 'oauth' | 'api_key'

interface ConnectDialogProps {
  platform: PlatformView | null
  onClose: () => void
  /** Called after an API-key connection was created (no consent round trip). */
  onConnected?: (connectionId: string) => void
}

/**
 * Connect a commerce platform: what it syncs and its gate, the shop address where one is needed, the platform's own
 * settings (Daraz country, Amazon marketplaces, Google feed, AliExpress ship-to), then off to the consent page (the
 * TEST page in simulator mode). Whop also takes a pasted account API key.
 */
export function ConnectDialog({ platform, onClose, onConnected }: ConnectDialogProps) {
  if (!platform) return null
  return <ConnectDialogBody key={platform.platform} platform={platform} onClose={onClose} onConnected={onConnected} />
}

function ConnectDialogBody({ platform: p, onClose, onConnected }: { platform: PlatformView } & Omit<ConnectDialogProps, 'platform'>) {
  const info = infoOf(p.platform)
  const prompt = shopPrompt(p.platform)
  const refresh = useRefreshConnect()
  const [method, setMethod] = useState<Method>('oauth')
  const [shop, setShop] = useState('')
  const [name, setName] = useState('')
  const [values, setValues] = useState<Record<string, string>>({})
  const [apiKey, setApiKey] = useState('')
  const [accountId, setAccountId] = useState('')
  const [touched, setTouched] = useState(false)
  const [leaving, setLeaving] = useState(false)
  const [done, setDone] = useState<string | null>(null)

  const start = useOwletlyMutation((c, input: StartConnect) => connect.startConnect(c, input), {
    onSuccess: (r) => {
      const url = safeConsentUrl(r.authorize_url)
      if (!url) return
      setLeaving(true)
      browser.go(url)
    },
  })
  const qc = useQueryClient()
  const { toast } = useToast()
  const assist = useOwletlyMutation(
    (c) => connect.requestAssist(c, { platform: p.platform, shop: prompt && shop.trim() ? shop.trim() : undefined, message: 'Asked from the connect dialog.' }),
    {
      onSuccess: () => {
        void qc.invalidateQueries({ queryKey: connectKeys.assist() })
        toast({ tone: 'ok', title: 'Owletly’s team will help you connect', description: `Your request for ${info.short} is listed on Apps & channels. The team gets in touch with you.` })
        onClose()
      },
      onError: (e) => toast({ tone: 'down', title: 'The request was not sent', description: problemMessage(e) }),
    },
  )
  const paste = useOwletlyMutation((c, input: ConnectApiKey) => connect.connectApiKey(c, input), {
    onSuccess: (conn) => {
      setDone(conn.id)
      void refresh()
    },
  })

  const shopErr = prompt && touched ? validateShop(p.platform, shop) : null
  // a Shopify store typed as its name or admin link: say which store that is (the API keeps <name>.myshopify.com)
  const shopifyStore = p.platform === 'shopify' ? shopifyShop(shop) : null
  const shopHelp = shopifyStore && shopifyStore !== shop.trim().toLowerCase() ? `Owletly connects ${shopifyStore}.` : prompt?.help
  const shopApiErr = shopApiError(start.error)
  const settingErrs = Object.fromEntries((p.settings ?? []).map((s) => [s.key, settingError(s, values[s.key] ?? '')]))
  const anySettingErr = Object.values(settingErrs).some(Boolean)
  const keyErr = touched && method === 'api_key' ? (!accountId.trim() ? 'Enter the business id.' : !apiKey.trim() ? 'Paste the API key.' : null) : null
  const busy = start.isPending || paste.isPending || leaving
  const error = method === 'oauth' ? start.error : paste.error

  function submit(e: FormEvent) {
    e.preventDefault()
    setTouched(true)
    if (anySettingErr) return
    const settings: SettingsPatch | undefined = (() => {
      const plat = platformSettings(p.settings, values)
      return plat ? { platform: plat } : undefined
    })()
    if (method === 'api_key') {
      if (!accountId.trim() || !apiKey.trim()) return
      paste.mutate({ platform: p.platform, api_key: apiKey.trim(), account_id: accountId.trim(), display_name: name.trim() || undefined, settings })
      return
    }
    if (prompt && validateShop(p.platform, shop)) return
    const regionSpec = p.settings?.find((s) => s.region)
    start.mutate({
      platform: p.platform,
      shop_domain: prompt ? shop.trim() : undefined,
      display_name: name.trim() || undefined,
      region: regionSpec && p.regions?.length ? settings?.platform?.[regionSpec.key] : undefined,
      return_path: RETURN_PATH,
      settings,
    })
  }

  if (done) {
    return (
      <Dialog open onClose={onClose} title={`${info.short} is connected`} size="sm" footer={<Button variant="primary" onClick={() => (onConnected ? onConnected(done) : onClose())}>Open the channel</Button>}>
        <div className="flex flex-col items-center gap-3 py-4 text-center">
          <SuccessBurst size={72} label={`${info.short} is connected.`} />
          <p className="text-sm text-fg-muted">Owletly checked the key with {info.short}, sealed it, and starts syncing now. The key is never shown again.</p>
        </div>
      </Dialog>
    )
  }

  const words = capabilityWords(p.capabilities)
  const money = moneyLine(p)
  return (
    <Dialog
      open
      onClose={() => !busy && onClose()}
      size="md"
      title={
        <span className="flex items-center gap-3">
          <PlatformTile platform={p.platform} size={32} />
          <span>Connect {p.name}</span>
        </span>
      }
      description={info.pitch}
      footer={
        <>
          {/* NEW-22: self-serve first, with Owletly's team one click away (human in the loop) */}
          <Button variant="ghost" icon={<LifeBuoy />} className="sm:mr-auto" onClick={() => assist.mutate()} loading={assist.isPending} disabled={busy}>
            Assist me
          </Button>
          <Button variant="ghost" onClick={onClose} disabled={busy}>
            Cancel
          </Button>
          <Button type="submit" form="connect-start" variant="primary" loading={busy} icon={method === 'api_key' ? <KeyRound /> : <ExternalLink />}>
            {method === 'api_key' ? 'Check and connect' : p.mode === 'simulator' ? 'Continue to the TEST page' : `Continue to ${info.short}`}
          </Button>
        </>
      }
    >
      <form id="connect-start" onSubmit={submit} noValidate className="flex flex-col gap-4 pb-2">
        <div className="rounded-lg border border-line bg-surface-2 px-3 py-2.5 text-sm">
          <div className="flex flex-wrap items-center gap-2">
            <ModeBadge mode={p.mode} />
            <span className="text-fg-muted">{gateLine(p)}</span>
          </div>
          <ul className="mt-2 flex flex-wrap gap-x-4 gap-y-1 text-fg" aria-label="What it syncs">
            {words.map((w) => (
              <li key={w} className="flex items-center gap-1.5">
                <span className="size-1.5 rounded-full bg-product" aria-hidden="true" />
                {w}
              </li>
            ))}
          </ul>
          {money ? <p className="mt-2 text-xs text-fg-subtle">{money}</p> : null}
        </div>

        {p.api_key_paste ? (
          <fieldset className="flex flex-col gap-2">
            <legend className="mb-1 text-sm font-medium text-fg">How do you want to connect?</legend>
            <div className="grid gap-2 sm:grid-cols-2">
              {(
                [
                  { id: 'oauth', icon: LogIn, title: `Sign in with ${info.short}`, text: 'Approve Owletly on the platform’s own page. Best for most businesses.' },
                  { id: 'api_key', icon: KeyRound, title: 'Paste an account API key', text: 'For a single business: create a key in your dashboard and paste it here.' },
                ] as const
              ).map((o) => (
                <label
                  key={o.id}
                  className={cn(
                    'flex cursor-pointer gap-2.5 rounded-lg border p-3 text-sm has-[:focus-visible]:outline-2 has-[:focus-visible]:outline-focus',
                    method === o.id ? 'border-accent bg-accent-soft' : 'border-line hover:border-line-strong',
                  )}
                >
                  <input type="radio" name="method" value={o.id} checked={method === o.id} onChange={() => setMethod(o.id)} className="sr-only" />
                  <o.icon className="mt-0.5 size-4 shrink-0 text-fg-subtle" aria-hidden="true" />
                  <span>
                    <span className="block font-medium text-fg">{o.title}</span>
                    <span className="text-fg-muted">{o.text}</span>
                  </span>
                </label>
              ))}
            </div>
          </fieldset>
        ) : null}

        {method === 'oauth' && prompt ? (
          <Field label={prompt.label} help={shopHelp} required error={shopErr ?? shopApiErr}>
            <Input
              value={shop}
              onChange={(e) => setShop(e.target.value)}
              onBlur={() => setTouched(true)}
              placeholder={prompt.placeholder}
              inputMode="url"
              autoComplete="url"
              spellCheck={false}
              autoFocus
            />
          </Field>
        ) : null}

        {method === 'api_key' ? (
          <>
            <Field label="Business id" help="Starts with biz_. Find it in your Whop dashboard, under Settings." required error={keyErr && !accountId.trim() ? keyErr : fieldError(paste.error, 'account_id')}>
              <Input value={accountId} onChange={(e) => setAccountId(e.target.value)} placeholder="biz_…" spellCheck={false} autoComplete="off" autoFocus />
            </Field>
            <TextField
              label="Account API key"
              help="Owletly checks it with Whop, seals it and never shows it again. To stop access later, delete the key in Whop."
              required
              error={keyErr && accountId.trim() ? keyErr : fieldError(paste.error, 'api_key')}
              type="password"
              value={apiKey}
              onChange={(e) => setApiKey(e.target.value)}
              autoComplete="off"
              spellCheck={false}
            />
          </>
        ) : null}

        {p.settings?.length ? (
          <details className="group rounded-lg border border-line px-3 py-2" open={p.settings.some((s) => s.region && p.regions?.length)}>
            <summary className="cursor-pointer text-sm font-medium text-fg outline-none focus-visible:rounded-xs focus-visible:ring-2 focus-visible:ring-focus">
              {info.short} settings <span className="font-normal text-fg-subtle">(optional, change later in Settings)</span>
            </summary>
            <div className="mt-3 flex flex-col gap-3 pb-1">
              {p.settings.map((s) => (
                <Field key={s.key} label={s.label} help={s.description} error={settingErrs[s.key] ?? fieldError(error, `settings.platform.${s.key}`)}>
                  {s.enum ? (
                    <Select
                      value={values[s.key] ?? ''}
                      onChange={(e) => setValues((v) => ({ ...v, [s.key]: e.target.value }))}
                      options={[{ value: '', label: 'Default' }, ...s.enum.map((x) => ({ value: x, label: x }))]}
                    />
                  ) : (
                    <Input
                      value={values[s.key] ?? ''}
                      onChange={(e) => setValues((v) => ({ ...v, [s.key]: e.target.value }))}
                      placeholder={s.list ? 'Comma-separated' : undefined}
                      spellCheck={false}
                    />
                  )}
                </Field>
              ))}
            </div>
          </details>
        ) : null}

        <TextField label="Name in Owletly" help="Optional. How this channel is named in your lists, for example “Dhaka Threads on Daraz”." value={name} onChange={(e) => setName(e.target.value)} maxLength={80} />

        {error && !(method === 'oauth' && shopApiErr) && !fieldError(error, 'api_key', 'account_id', 'settings') ? <ProblemNotice error={error} compact /> : null}

        {method === 'oauth' ? (
          <p className="flex items-start gap-2 text-xs text-fg-subtle">
            <ShieldCheck className="mt-0.5 size-3.5 shrink-0" aria-hidden="true" />
            {p.mode === 'simulator'
              ? 'Next you see a TEST consent page that plays the platform. It never asks for a password. Approve it and you come straight back here.'
              : `Next you sign in on ${info.short} itself and approve what Owletly may do. Owletly never sees your password, and the access is sealed.`}
          </p>
        ) : null}
        {leaving ? (
          <p role="status" aria-live="polite" className="text-sm text-fg-muted">
            Opening the {p.mode === 'simulator' ? 'TEST ' : ''}consent page…
          </p>
        ) : null}
      </form>
    </Dialog>
  )
}
