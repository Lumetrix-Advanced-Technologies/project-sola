import { useEffect, useMemo, useRef, useState } from 'react'
import { Link, useSearchParams } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { ArrowLeft, Download, ShieldAlert, Trash2 } from 'lucide-react'
import { ProblemError, hasRole, identity, identityKeys } from '@owletly/sdk'
import { closureCancellable, closureTokenFromSearch, exportDownloadable, privacy, privacyKeys } from '@owletly/sdk/modules/privacy'
import { closer, closerKeys } from '@owletly/sdk/modules/closer'
import type { PrivacyView, WorkspaceClosure, WorkspaceExport } from '@owletly/sdk/modules/privacy'
import { useAuthStore, useOwletlyClient, useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { Badge, Button, Card, CardBody, CardHeader, ConfirmDialog, DateTime, Field, PageContainer, PageHeader, Skeleton, Switch, Textarea, buttonClass, useToast } from '@owletly/ui'

/**
 * Settings → Privacy (beta E7; security.md §6.7): the two requests an owner makes about the workspace itself.
 * "Export my workspace" queues an archive (one a day) and shows the signed link for 24 hours. "Close workspace"
 * asks for an emailed confirmation (this page, opened from the link with ?closure=<token>, confirms it), schedules
 * the deletion 30 days later and lets any owner cancel until then. Owletly's invoices to the business stay.
 * "Improve Owletly's AI" (beta D5) is the owner's opt-in of terms of service §9.6, shown once the programme is open
 * for the workspace (flag closer.training_opt_in).
 */
export function Component() {
  const c = useOwletlyClient()
  const auth = useAuthStore()
  const qc = useQueryClient()
  const { toast } = useToast()
  const [params, setParams] = useSearchParams()
  const owner = hasRole(auth.getSession(), 'owner')
  const view = useOwletlyQuery(privacyKeys.view(), (cl, { signal }) => privacy.get(cl, { signal }), { enabled: owner, refetchInterval: pendingPoll })
  const refresh = () => qc.invalidateQueries({ queryKey: privacyKeys.all })

  // the emailed confirmation link lands here: confirm once, then drop the token from the address bar
  const token = useMemo(() => closureTokenFromSearch(params.toString() ? '?' + params.toString() : ''), [params])
  const [confirmState, setConfirmState] = useState<'idle' | 'done' | 'failed'>('idle')
  const confirming = useRef<string | null>(null) // the token being confirmed: once per link, whatever re-renders
  useEffect(() => {
    if (!token || confirming.current === token) return
    confirming.current = token
    privacy
      .confirmClosure(c, token)
      .then(() => {
        setConfirmState('done')
        toast({ title: 'Closing the workspace is confirmed', description: 'Everything is deleted in 30 days unless an owner cancels.', tone: 'ok' })
      })
      .catch(() => setConfirmState('failed'))
      .finally(() => {
        params.delete('closure')
        setParams(params, { replace: true })
        void refresh()
      })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [token])

  return (
    <PageContainer width="narrow">
      <PageHeader
        title="Privacy"
        description="Take a copy of everything in this workspace, or close it for good. Both are owners' decisions."
        actions={
          <Link to="/settings" className={buttonClass({ variant: 'ghost', size: 'sm' })}>
            <ArrowLeft aria-hidden="true" />
            Settings
          </Link>
        }
      />
      {confirmState === 'failed' ? (
        <p role="alert" className="mb-6 rounded-lg border border-down/35 bg-down/8 px-4 py-3 text-sm text-fg">
          This confirmation link is not valid any more: it was used, it expired after 24 hours, or a newer one replaced it. Ask for the closure again below to get a fresh one.
        </p>
      ) : null}
      {!owner ? (
        <p className="rounded-lg border border-line bg-surface px-4 py-3 text-sm text-fg-muted">Only a workspace owner can export or close the workspace.</p>
      ) : view.isPending ? (
        <Skeleton className="h-40 w-full" />
      ) : view.isError ? (
        <p role="alert" className="text-sm text-down">
          {view.error.detail || view.error.title}
        </p>
      ) : (
        <>
          <ExportCard view={view.data} onChange={refresh} />
          <TrainingCard />
          <ClosureCard view={view.data} onChange={refresh} />
        </>
      )}
    </PageContainer>
  )
}

/** Poll while an export is being built. */
function pendingPoll(query: { state: { data?: PrivacyView } }): number | false {
  const st = query.state.data?.export?.status
  return st === 'pending' || st === 'running' ? 5000 : false
}

const problemText = (e: unknown, fallback: string): string => (e instanceof ProblemError ? e.detail || e.title : fallback)

/** The clock, refreshed every half minute (the link's remaining time, the next allowed export). */
function useNow(every = 30_000): number {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    const id = setInterval(() => setNow(Date.now()), every)
    return () => clearInterval(id)
  }, [every])
  return now
}

function ExportCard({ view, onChange }: { view: PrivacyView; onChange: () => void }) {
  const { toast } = useToast()
  const x = view.export
  const request = useOwletlyMutation((cl) => privacy.requestExport(cl), {
    onSuccess: () => {
      toast({ title: 'Export started', description: 'We will email the owners when the archive is ready; the link works for 24 hours.', tone: 'ok' })
      onChange()
    },
    onError: (e) => toast({ title: 'The export was not started', description: problemText(e, 'Try again in a moment.'), tone: 'down' }),
  })
  const now = useNow()
  const downloadable = exportDownloadable(x, new Date(now))
  const tooSoon = Boolean(view.export_next_allowed_at && new Date(view.export_next_allowed_at).getTime() > now)
  return (
    <Card className="mb-6">
      <CardHeader title="Export my workspace" description="One ZIP: a CSV per table for every module, with a manifest. Secrets and credentials are never included." actions={x ? <ExportBadge x={x} /> : null} />
      <CardBody>
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="text-sm text-fg-muted">
            {!x ? (
              <p>No export yet. You can ask for one a day.</p>
            ) : x.status === 'pending' || x.status === 'running' ? (
              <p>Building the archive, requested <DateTime value={x.requested_at} format="relative" />. This page refreshes itself.</p>
            ) : downloadable ? (
              <p>
                Ready: {formatBytes(x.size_bytes)}, {x.row_count.toLocaleString()} rows, {x.modules.length} {x.modules.length === 1 ? 'module' : 'modules'}. The link works until <DateTime value={x.expires_at} />.
              </p>
            ) : x.status === 'failed' ? (
              <p>{x.error || 'The last export could not be built.'} You can ask for it again.</p>
            ) : (
              <p>
                The last export (<DateTime value={x.requested_at} format="date" />) has expired. {tooSoon ? <>The next one can be requested <DateTime value={view.export_next_allowed_at} format="relative" />.</> : null}
              </p>
            )}
          </div>
          <div className="flex items-center gap-2">
            {x && downloadable ? (
              <a href={x.download_url} className={buttonClass({ variant: 'primary', size: 'sm' })} download>
                <Download aria-hidden="true" />
                Download archive
              </a>
            ) : null}
            <Button size="sm" variant={downloadable ? 'secondary' : 'primary'} disabled={tooSoon || request.isPending || x?.status === 'pending' || x?.status === 'running'} onClick={() => request.mutate()}>
              {request.isPending ? 'Starting…' : 'Export my workspace'}
            </Button>
          </div>
        </div>
      </CardBody>
    </Card>
  )
}

/**
 * The training-data opt-in (beta D5; terms of service §9.6). Shown only while the programme is open for the workspace;
 * off by default; the owner switches it, and every change is audited. Platform data never trains a model (D-746).
 */
function TrainingCard() {
  const qc = useQueryClient()
  const { toast } = useToast()
  const consent = useOwletlyQuery(closerKeys.trainingConsent(), (cl, { signal }) => closer.getTrainingConsent(cl, { signal }), { retry: false })
  const set = useOwletlyMutation((cl, on: boolean) => closer.setTrainingConsent(cl, on), {
    onSuccess: (v) => {
      qc.setQueryData(closerKeys.trainingConsent(), v)
      toast({ title: v.opted_in ? 'Thank you: opted in' : 'Opted out', description: v.opted_in ? 'From now on, content first created in Owletly may improve its models, with personal information removed.' : 'Nothing new is shared, and nothing is exported while you stay opted out. Content consented earlier is exported again if you opt back in.', tone: 'ok' })
    },
    onError: (e) => toast({ title: 'Not changed', description: problemText(e, 'Try again in a moment.'), tone: 'down' }),
  })
  // hidden where the programme is not open, except to an owner who consented: they can always see and withdraw it, so
  // a programme switched back on never opts a workspace in without the owner seeing it
  if (!consent.data || (!consent.data.available && !consent.data.opted_in)) return null
  const on = consent.data.opted_in
  const paused = !consent.data.available
  return (
    <Card className="mb-6">
      <CardHeader
        title="Improve Owletly's AI"
        description="Optional, off by default. Lets content first created in Owletly itself (your sandbox chats, orders taken on Owletly's own pages, listing drafts of products you keep in Owletly) improve Owletly's own models, with names, phone numbers and addresses removed."
        actions={<Badge tone={on ? 'ok' : 'neutral'}>{on ? 'On' : 'Off'}</Badge>}
      />
      <CardBody>
        <div className="flex flex-wrap items-center justify-between gap-3">
          <p id="training-consent-note" className="max-w-prose text-sm text-fg-muted">
            Never your shoppers' personal information, and never anything from Shopify, Facebook, Instagram, WhatsApp, Daraz or another platform. You can opt out at any time.
            {paused && ' The programme is paused for this workspace: nothing is shared while it is, and your consent applies again if it reopens.'}
          </p>
          <Switch checked={on} onCheckedChange={(v) => set.mutate(v)} disabled={set.isPending || (paused && !on)} aria-label="Let content first created in Owletly improve Owletly's AI" aria-describedby="training-consent-note" />
        </div>
      </CardBody>
    </Card>
  )
}

function ExportBadge({ x }: { x: WorkspaceExport }) {
  const tone = x.status === 'ready' ? 'ok' : x.status === 'failed' ? 'down' : x.status === 'expired' ? 'neutral' : 'info'
  const label = x.status === 'ready' ? 'Ready' : x.status === 'failed' ? 'Failed' : x.status === 'expired' ? 'Expired' : 'Building'
  return <Badge tone={tone}>{label}</Badge>
}

function formatBytes(n: number): string {
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  return `${(n / (1024 * 1024)).toFixed(1)} MB`
}

function ClosureCard({ view, onChange }: { view: PrivacyView; onChange: () => void }) {
  const { toast } = useToast()
  const closure = view.closure
  // the typed confirmation is the workspace id (slug), from the shell's cached /me
  const me = useOwletlyQuery(identityKeys.me(), (cl, { signal }) => identity.me(cl, { signal }), { staleTime: 60_000 })
  const slug = me.data?.tenant?.slug ?? 'close'
  const [asking, setAsking] = useState(false)
  const [reason, setReason] = useState('')
  const request = useOwletlyMutation((cl, v: { reason: string }) => privacy.requestClosure(cl, v), {
    onSuccess: () => {
      setAsking(false)
      setReason('')
      toast({ title: 'Check your email', description: 'We sent you a link to confirm closing the workspace. It works for 24 hours.', tone: 'ok' })
      onChange()
    },
  })
  const cancel = useOwletlyMutation((cl) => privacy.cancelClosure(cl), {
    onSuccess: () => {
      toast({ title: 'Closing the workspace was cancelled', description: 'Nothing is deleted.', tone: 'ok' })
      onChange()
    },
    onError: (e) => toast({ title: 'Not cancelled', description: problemText(e, 'Try again.'), tone: 'down' }),
  })
  return (
    <Card>
      <CardHeader
        title="Close workspace"
        description="Deletes the business's data from Owletly: contacts, orders, chats, books, members. Owletly keeps its own invoices to you for the statutory period."
        actions={closure ? <ClosureBadge c={closure} /> : null}
      />
      <CardBody>
        {!closure || closure.status === 'cancelled' ? (
          <div className="flex flex-wrap items-center justify-between gap-3">
            <p className="text-sm text-fg-muted">You confirm from an email, then everything is deleted 30 days later. Any owner can cancel until then. Export your data first.</p>
            <Button size="sm" variant="danger" icon={<Trash2 />} onClick={() => setAsking(true)}>
              Close workspace…
            </Button>
          </div>
        ) : closure.status === 'pending_confirmation' ? (
          <div className="flex flex-wrap items-center justify-between gap-3">
            <p className="text-sm text-fg-muted">
              Waiting for your confirmation: open the link we emailed you{closure.confirm_expires_at ? <> (it works until <DateTime value={closure.confirm_expires_at} />)</> : null}. Nothing happens until then.
            </p>
            <div className="flex items-center gap-2">
              <Button size="sm" variant="ghost" onClick={() => request.mutate({ reason: closure.reason ?? '' })} disabled={request.isPending}>
                Send the link again
              </Button>
              <Button size="sm" variant="secondary" onClick={() => cancel.mutate()} disabled={cancel.isPending}>
                Cancel the request
              </Button>
            </div>
          </div>
        ) : closure.status === 'scheduled' ? (
          <div className="flex flex-wrap items-center justify-between gap-3">
            <p className="flex items-start gap-2 text-sm text-fg">
              <ShieldAlert className="mt-0.5 size-4 shrink-0 text-degraded" aria-hidden="true" />
              <span>
                Everything in this workspace is deleted on <DateTime value={closure.scheduled_for} format="date" /> (<DateTime value={closure.scheduled_for} format="relative" />). Until then the workspace works as before and any owner can cancel.
              </span>
            </p>
            <Button size="sm" variant="secondary" onClick={() => cancel.mutate()} disabled={cancel.isPending || !closureCancellable(closure)}>
              Cancel closing
            </Button>
          </div>
        ) : (
          <p className="text-sm text-fg-muted">The deletion {closure.status === 'done' ? 'is complete' : 'has started and cannot be cancelled'}.</p>
        )}
        {view.kept.length ? (
          <p className="mt-3 text-xs text-fg-subtle">Kept for the statutory period: {view.kept.join(', ')}.</p>
        ) : null}
      </CardBody>
      <ConfirmDialog
        open={asking}
        onClose={() => setAsking(false)}
        title="Close this workspace?"
        description={`Type the workspace id (${slug}) to continue. We then email you a confirmation link; the deletion happens 30 days after you confirm, and any owner can cancel until then.`}
        confirmLabel="Email me the confirmation link"
        tone="danger"
        requireText={slug}
        size="md"
        onConfirm={async () => {
          await request.mutateAsync({ reason })
        }}
      >
        <Field label="Why are you closing it? (optional)" help="Helps us improve Owletly. Never shared.">
          <Textarea value={reason} onChange={(e) => setReason(e.target.value)} rows={3} maxLength={500} />
        </Field>
      </ConfirmDialog>
    </Card>
  )
}

function ClosureBadge({ c }: { c: WorkspaceClosure }) {
  switch (c.status) {
    case 'pending_confirmation':
      return <Badge tone="info">Awaiting confirmation</Badge>
    case 'scheduled':
      return <Badge tone="degraded">Scheduled</Badge>
    case 'purging':
      return <Badge tone="down">Deleting</Badge>
    case 'done':
      return <Badge tone="neutral">Closed</Badge>
    default:
      return null
  }
}
