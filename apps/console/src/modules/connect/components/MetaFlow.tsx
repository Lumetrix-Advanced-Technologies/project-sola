import { useEffect, useRef, useState, type FormEvent } from 'react'
import { Link } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { ExternalLink, ShieldCheck, X } from 'lucide-react'
import { useOwletlyMutation } from '@owletly/sdk/react'
import {
  connectMeta,
  connectMetaKeys,
  type MetaConnectStatus,
  type MetaKind,
  type MetaStart,
  type MetaWhatsAppComplete,
} from '@owletly/sdk/modules/connectMeta'
import { connectKeys } from '@owletly/sdk/modules/connect'
import { Button, Dialog, Field, IconButton, Input, SuccessBurst, buttonClass, cn, formatDateTime } from '@owletly/ui'
import { canOpenPopupNow, loadedFacebookSdk, openLiveConsent, preloadFacebookSdk } from '../lib/metaSdk'
import { useMetaStatus } from '../lib/queries'
import { browser, META_RETURN_PATH, safeConsentUrl, type ReturnParams } from '../lib/returns'
import { ProblemNotice } from '../lib/problem'

/** WhatsApp numbers need a 6-digit two-step verification PIN (Meta: register within 14 days of the signup). */
export function pinError(pin: string): string | null {
  if (!pin) return 'Enter the 6-digit PIN, or let owletly create one.'
  return /^\d{6}$/.test(pin) ? null : 'The PIN is exactly 6 digits.'
}

/** A consent state is single use: never complete the same one twice (React's strict mode runs effects twice). */
const completed = new Set<string>()

export interface WhatsAppPending {
  state: string
  code: string
  waba_id: string
  phone_number_id: string
  business_id?: string
}

type Outcome = { kind: MetaKind; status: MetaConnectStatus } | { kind: MetaKind; error: unknown }

/** A live session is single use and lasts 15 minutes; one this close to its end is started again instead. */
const START_MARGIN_MS = 60_000

/**
 * Starts Meta consent (TEST page in simulator mode, Meta's own popup in live mode) and finishes it when the owner comes
 * back: Facebook & Instagram complete at once; WhatsApp asks for the number's PIN first. Shows the outcome inline.
 *
 * Live mode and popup blockers: Meta's window must open while the click still counts as the owner's (about 1 s in
 * Safari and iOS). So the Facebook SDK is loaded as soon as the page renders in live mode, and after the start call
 * the window opens at once if the browser still allows it; otherwise the console asks for one more click ("Open
 * Meta's window"), which opens it synchronously.
 */
export function useMetaConnect() {
  const qc = useQueryClient()
  const metaStatus = useMetaStatus()
  const [pendingWa, setPendingWa] = useState<WhatsAppPending | null>(null)
  const [outcome, setOutcome] = useState<Outcome | null>(null)
  const [leaving, setLeaving] = useState<MetaKind | null>(null)
  /** A live session waiting for the click that opens Meta's window. */
  const [ready, setReady] = useState<MetaStart | null>(null)
  /** Meta's window is open (live): waiting for the owner to finish there. */
  const [waiting, setWaiting] = useState<MetaKind | null>(null)

  const live = metaStatus.data?.mode === 'live' && metaStatus.data.enabled && metaStatus.data.app_ready
  useEffect(() => {
    // a failed load is reported when the owner clicks (the start step loads it again)
    if (live) preloadFacebookSdk().catch(() => undefined)
  }, [live])

  const done = (kind: MetaKind) => ({
    onSuccess: (status: MetaConnectStatus) => {
      qc.setQueryData(connectMetaKeys.status(), status)
      void qc.invalidateQueries({ queryKey: connectKeys.all })
      setOutcome({ kind, status })
    },
    onError: (error: unknown) => setOutcome({ kind, error }),
  })
  const completeFb = useOwletlyMutation((c, input: { state: string; code: string }) => connectMeta.completeFacebook(c, input), done('facebook'))
  const completeWa = useOwletlyMutation((c, input: MetaWhatsAppComplete) => connectMeta.completeWhatsApp(c, input), {
    ...done('whatsapp'),
    onSettled: () => setPendingWa(null),
  })

  /** Opens Meta's window now: only from a click handler or right after one (see canOpenPopupNow). */
  function consent(s: MetaStart) {
    const FB = loadedFacebookSdk()
    if (!FB) return setOutcome({ kind: s.kind, error: new Error('Facebook’s sign-in has not loaded yet. Try again in a moment.') })
    setReady(null)
    setOutcome(null)
    setWaiting(s.kind)
    openLiveConsent(s, FB)
      .then((r) => {
        if (s.kind === 'facebook') completeFb.mutate({ state: s.state, code: r.code })
        else if (r.signup) setPendingWa({ state: s.state, code: r.code, ...r.signup })
      })
      .catch((e: unknown) => setOutcome({ kind: s.kind, error: e }))
      .finally(() => setWaiting((w) => (w === s.kind ? null : w)))
  }

  const start = useOwletlyMutation(
    async (c, kind: MetaKind) => {
      const s = await connectMeta.start(c, kind, META_RETURN_PATH)
      // live: the SDK is normally loaded already (preloaded); load it before handing the session over
      if (s.mode === 'live' && s.app_id && !loadedFacebookSdk()) await preloadFacebookSdk()
      return s
    },
    {
      onSuccess: (s: MetaStart) => {
        setOutcome(null)
        setReady(null)
        if (s.mode === 'simulator') {
          const url = safeConsentUrl(s.consent_url)
          if (!url) return setOutcome({ kind: s.kind, error: new Error('The TEST consent page address is missing. Try again.') })
          setLeaving(s.kind)
          browser.go(url)
          return
        }
        if (!s.app_id) return setOutcome({ kind: s.kind, error: new Error('owletly’s Meta app is not set up yet, so live connect is not available.') })
        if (canOpenPopupNow()) consent(s)
        else setReady(s)
      },
      onError: (error, kind) => setOutcome({ kind, error }),
    },
  )

  return {
    start: (kind: MetaKind) => start.mutate(kind),
    starting: start.isPending ? start.variables : leaving,
    /** A live session that needs one more click to open Meta's window (the browser would block it otherwise). */
    ready,
    /** Open Meta's window for the ready session. Call it straight from the click handler. */
    openReady: () => {
      if (!ready) return
      if (new Date(ready.expires_at).getTime() - Date.now() < START_MARGIN_MS) {
        setReady(null)
        start.mutate(ready.kind)
        return
      }
      consent(ready)
    },
    cancelReady: () => setReady(null),
    /** Meta's window is open for this kind. */
    waiting,
    stopWaiting: () => setWaiting(null),
    completing: completeFb.isPending ? ('facebook' as const) : completeWa.isPending ? ('whatsapp' as const) : null,
    completeFacebook: (state: string, code: string) => {
      if (completed.has(state)) return
      completed.add(state)
      completeFb.mutate({ state, code })
    },
    pendingWa,
    setPendingWa,
    completeWhatsApp: (input: MetaWhatsAppComplete) => {
      if (completed.has(input.state)) return
      completed.add(input.state)
      completeWa.mutate(input)
    },
    outcome,
    dismiss: () => setOutcome(null),
  }
}

export type MetaConnectApi = ReturnType<typeof useMetaConnect>

/** Pick up the TEST page's answer (`?meta=…`) once. */
export function useMetaReturn(ret: ReturnParams['meta'], api: MetaConnectApi) {
  const handled = useRef(false)
  const { completeFacebook, setPendingWa } = api
  useEffect(() => {
    if (handled.current || ret.result === 'none') return
    handled.current = true
    if (ret.result === 'denied') return
    if (ret.kind === 'facebook') completeFacebook(ret.state, ret.code)
    else setPendingWa({ state: ret.state, code: ret.code, waba_id: ret.waba_id, phone_number_id: ret.phone_number_id, business_id: ret.business_id || undefined })
  }, [ret, completeFacebook, setPendingWa])
}

/** The second step of "Connect WhatsApp": the number's two-step verification PIN. */
export function WhatsAppPinDialog({ api }: { api: MetaConnectApi }) {
  const p = api.pendingWa
  const [mode, setMode] = useState<'owletly' | 'mine'>('owletly')
  const [pin, setPin] = useState('')
  const [touched, setTouched] = useState(false)
  if (!p) return null
  const err = mode === 'mine' && touched ? pinError(pin) : null
  const busy = api.completing === 'whatsapp'
  function submit(e: FormEvent) {
    e.preventDefault()
    setTouched(true)
    if (!p) return
    if (mode === 'mine' && pinError(pin)) return
    api.completeWhatsApp({ ...p, pin: mode === 'mine' ? pin : undefined })
  }
  return (
    <Dialog
      open
      onClose={() => !busy && api.setPendingWa(null)}
      title="Finish connecting WhatsApp"
      description="WhatsApp protects every business number with a 6-digit two-step verification PIN."
      size="sm"
      footer={
        <>
          <Button variant="ghost" onClick={() => api.setPendingWa(null)} disabled={busy}>
            Not now
          </Button>
          <Button type="submit" form="wa-pin" loading={busy}>
            Connect WhatsApp
          </Button>
        </>
      }
    >
      <form id="wa-pin" onSubmit={submit} noValidate className="flex flex-col gap-3 pb-2">
        <fieldset className="flex flex-col gap-2">
          <legend className="sr-only">PIN</legend>
          {(
            [
              { id: 'owletly', title: 'Let owletly create the PIN (recommended)', text: 'owletly makes 6 random digits and keeps them sealed. You can reset the PIN any time in WhatsApp Manager.' },
              { id: 'mine', title: 'Use my own PIN', text: 'If this number already has a two-step PIN, it must be that one.' },
            ] as const
          ).map((o) => (
            <label
              key={o.id}
              className={cn(
                'flex cursor-pointer gap-2.5 rounded-lg border p-3 text-sm has-[:focus-visible]:outline-2 has-[:focus-visible]:outline-focus',
                mode === o.id ? 'border-accent bg-accent-soft' : 'border-line hover:border-line-strong',
              )}
            >
              <input type="radio" name="pin-mode" checked={mode === o.id} onChange={() => setMode(o.id)} className="mt-1 accent-[var(--color-accent-fill)]" />
              <span>
                <span className="block font-medium text-fg">{o.title}</span>
                <span className="text-fg-muted">{o.text}</span>
              </span>
            </label>
          ))}
        </fieldset>
        {mode === 'mine' ? (
          <Field label="6-digit PIN" required error={err}>
            <Input
              type="password"
              inputMode="numeric"
              autoComplete="off"
              maxLength={6}
              value={pin}
              onChange={(e) => setPin(e.target.value.replace(/\D/g, '').slice(0, 6))}
              onBlur={() => setTouched(true)}
              autoFocus
            />
          </Field>
        ) : null}
        <p className="flex items-start gap-2 text-xs text-fg-subtle">
          <ShieldCheck className="mt-0.5 size-3.5 shrink-0" aria-hidden="true" />
          The number stays in your own WhatsApp Business account; Meta bills your business for conversations. owletly never pays for or holds any of it.
        </p>
      </form>
    </Dialog>
  )
}

const KIND_NAME: Record<MetaKind, string> = { facebook: 'Facebook & Instagram', whatsapp: 'WhatsApp' }

/** The result of a Meta connect, right where the owner started it. */
export function MetaOutcome({ api, denied }: { api: MetaConnectApi; denied?: MetaKind | null }) {
  const o = api.outcome
  if (api.ready) {
    const name = KIND_NAME[api.ready.kind]
    return (
      <section aria-live="polite" aria-label={`Connect ${name}`} className="flex flex-wrap items-center gap-3 rounded-xl border border-line bg-surface px-4 py-3">
        <div className="min-w-0 flex-1 basis-60 text-sm">
          <p className="font-medium text-fg">Meta’s window is ready</p>
          <p className="text-fg-muted">Your browser needs one more click to open it. You sign in and choose what to connect there; owletly never sees your password.</p>
        </div>
        <Button variant="primary" size="sm" iconEnd={<ExternalLink />} onClick={api.openReady}>
          Open Meta’s window
        </Button>
        <IconButton aria-label="Cancel" size="sm" variant="ghost" onClick={api.cancelReady}>
          <X />
        </IconButton>
      </section>
    )
  }
  if (api.waiting && !api.completing) {
    return (
      <section role="status" aria-live="polite" className="flex flex-wrap items-center gap-3 rounded-xl border border-line bg-surface px-4 py-3 text-sm">
        <div className="min-w-0 flex-1 basis-60">
          <p className="font-medium text-fg">Finish in Meta’s window</p>
          <p className="text-fg-muted">
            Connecting {KIND_NAME[api.waiting]}. Not seeing the window? Your browser may have blocked it: allow pop-ups for this site, then connect
            again.
          </p>
        </div>
        <IconButton aria-label="Stop waiting" size="sm" variant="ghost" onClick={api.stopWaiting}>
          <X />
        </IconButton>
      </section>
    )
  }
  if (api.completing) {
    return (
      <div role="status" aria-live="polite" className="rounded-xl border border-line bg-surface px-4 py-3 text-sm text-fg-muted">
        Finishing the {KIND_NAME[api.completing]} connection…
      </div>
    )
  }
  if (!o && denied) {
    return (
      <div role="status" className="rounded-xl border border-line bg-surface px-4 py-3 text-sm">
        <p className="font-medium text-fg">{KIND_NAME[denied]} was not connected</p>
        <p className="text-fg-muted">You chose not to allow access. Nothing changed. Connect again whenever you are ready.</p>
      </div>
    )
  }
  if (!o) return null
  if ('error' in o) {
    return <ProblemNotice error={o.error} title={`${KIND_NAME[o.kind]} was not connected`} onRetry={() => api.start(o.kind)} />
  }
  const assets = o.status.assets.filter((a) => a.status !== 'disconnected')
  const pages = assets.filter((a) => a.channel === 'messenger')
  const ig = assets.filter((a) => a.channel === 'instagram')
  const wa = assets.filter((a) => a.channel === 'whatsapp')
  const summary =
    o.kind === 'facebook'
      ? `${pages.length} ${pages.length === 1 ? 'Facebook page' : 'Facebook pages'} and ${ig.length} Instagram ${ig.length === 1 ? 'account' : 'accounts'} now reach your inbox.`
      : `${wa.length} WhatsApp ${wa.length === 1 ? 'number now reaches' : 'numbers now reach'} your inbox.`
  const pendingReg = o.kind === 'whatsapp' ? wa.filter((a) => a.registration_state === 'pending' || a.registration_state === 'failed') : []
  return (
    <section aria-live="polite" className="flex flex-wrap items-center gap-4 rounded-xl border border-ok/30 bg-ok/6 px-4 py-3">
      <SuccessBurst size={48} label={`${KIND_NAME[o.kind]} is connected.`} />
      <div className="min-w-0 flex-1 basis-60 text-sm">
        <p className="font-medium text-fg">{KIND_NAME[o.kind]} is connected</p>
        <p className="text-fg-muted">{summary}</p>
        {pendingReg.map((a) => (
          <p key={a.id} className="mt-1 text-degraded">
            {a.name}: WhatsApp registration is not finished yet. owletly retries it on every check
            {a.register_by ? `; it must finish by ${formatDateTime(a.register_by, 'date')}` : ''}.
          </p>
        ))}
        {o.status.warnings?.map((w) => (
          <p key={w} className="mt-1 text-degraded">
            {w}
          </p>
        ))}
      </div>
      <Link to="/apps/meta" className={buttonClass({ variant: 'secondary', size: 'sm' })}>
        See pages and numbers
      </Link>
      <IconButton aria-label="Dismiss" size="sm" variant="ghost" onClick={api.dismiss}>
        <X />
      </IconButton>
    </section>
  )
}

