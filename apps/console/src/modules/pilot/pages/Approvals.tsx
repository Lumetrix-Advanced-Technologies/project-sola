import { useState } from 'react'
import { Link, useSearchParams } from 'react-router'
import { Bot, ChevronRight, PackageX, ShieldAlert, Sparkles } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { identity, identityKeys } from '@owletly/sdk'
import { useOwletlyMutation, useOwletlyQuery, useSession } from '@owletly/sdk/react'
import { connect, connectKeys } from '@owletly/sdk/modules/connect'
import { developer, developerKeys } from '@owletly/sdk/modules/developer'
import { pilot, pilotKeys, type PilotApprovalStatus, type PilotApprovalView } from '@owletly/sdk/modules/pilot'
import { shield, shieldKeys } from '@owletly/sdk/modules/shield'
import { Badge, Button, Card, CardBody, Dialog, EmptyState, Field, PageContainer, PageHeader, Select, Skeleton, Textarea, cn, useToast, type Tone } from '@owletly/ui'
import { productStyle } from '../../../shell/productStyle'
import { hasPermission } from '../../connect/lib/access'
import { LangSwitch, PilotTabs } from '../components/LangSwitch'
import { ACTION_TITLE_BN, APPROVALS, COPY, PROBLEM_TEXT, REASON_TEXT, digits, formatMoney, usePilotLang, type PilotLang } from '../lib/copy'

type Filter = 'pending' | 'decided' | 'all'

const STATUS_TONE: Record<PilotApprovalStatus, Tone> = { pending: 'product', approved: 'ok', rejected: 'neutral', expired: 'neutral' }

const STATUS_TEXT: Record<PilotLang, Record<PilotApprovalStatus, string>> = {
  en: { pending: 'Waiting', approved: 'Approved', rejected: 'Rejected', expired: 'Not answered in time' },
  bn: { pending: 'অপেক্ষায়', approved: 'অনুমোদিত', rejected: 'বাতিল', expired: 'সময়মতো উত্তর আসেনি' },
}

/**
 * Autopilot → Approvals (public beta C5; kb/architecture/modules/pilot.md §8): what the autopilot asks a person before
 * it acts. Approve runs exactly the proposal shown (its job, as the agent principal, after the policy is decided again);
 * Reject does nothing. Deciding needs pilot.approve and the action's own permission; money out above the two-step
 * threshold is approved only in a session with two-step login (the card says so; rejecting never needs it). The other
 * queues that wait for a person — shield's review, connect's assistant orders and last-unit decisions — are listed
 * read only, with links to their own pages. Owners and admins also get every approval by email and SMS with a link.
 */
export function Component() {
  const session = useSession()
  const me = useOwletlyQuery(identityKeys.me(), (c, { signal }) => identity.me(c, { signal }), { enabled: Boolean(session), staleTime: 5 * 60_000 })
  const [lang, setLang] = usePilotLang(me.data?.tenant?.country === 'BD' ? 'bn' : 'en')
  const t = APPROVALS[lang]
  const [params] = useSearchParams()
  const highlight = params.get('approval')
  const [filter, setFilter] = useState<Filter>('pending')
  const status = filter === 'pending' ? 'pending' : 'all'
  const list = useOwletlyQuery(pilotKeys.approvals(status), (c, { signal }) => pilot.listApprovals(c, status, { signal }), { staleTime: 10_000 })
  const v = list.data
  const rows = v ? (filter === 'decided' ? v.data.filter((a) => a.status !== 'pending') : v.data) : undefined

  return (
    <div style={productStyle('keeper')} className="min-h-full" lang={lang}>
      <PageContainer>
        <PageHeader
          title={t.title}
          description={t.description}
          actions={
            <div className="flex flex-wrap items-center gap-2">
              <PilotTabs lang={lang} />
              <LangSwitch lang={lang} onChange={setLang} label={COPY[lang].lang} />
            </div>
          }
          meta={
            v ? (
              <Badge tone={v.enabled ? 'ok' : 'neutral'} icon={<Bot className="size-3.5" aria-hidden="true" />}>
                {v.enabled ? COPY[lang].flagOn : t.flagOff}
              </Badge>
            ) : null
          }
        />
        <div className="mb-4 max-w-xs">
          <Field label={t.show}>
            <Select
              value={filter}
              onChange={(e) => setFilter(e.target.value as Filter)}
              options={[
                { value: 'pending', label: v && v.pending > 0 ? `${t.pending} (${digits(v.pending, lang)})` : t.pending },
                { value: 'decided', label: t.decided },
                { value: 'all', label: t.all },
              ]}
            />
          </Field>
        </div>
        {list.isError ? (
          <EmptyState title={t.loadFailed} description={PROBLEM_TEXT[lang][list.error.code] ?? list.error.message} />
        ) : !rows ? (
          <div className="flex flex-col gap-3">
            {[0, 1].map((i) => (
              <Skeleton key={i} className="h-24 rounded-xl" />
            ))}
          </div>
        ) : rows.length === 0 ? (
          <EmptyState title={t.empty} description={t.emptyHelp} />
        ) : (
          <ul className="flex flex-col gap-3" aria-label={t.title}>
            {rows.map((a) => (
              <li key={a.id}>
                <ApprovalCard a={a} lang={lang} highlighted={a.id === highlight} />
              </li>
            ))}
          </ul>
        )}
        <OtherQueues lang={lang} perms={me.data?.permissions} />
      </PageContainer>
    </div>
  )
}

function when(ts: string, lang: PilotLang): string {
  return new Date(ts).toLocaleString(lang === 'bn' ? 'bn-BD' : 'en-GB', { dateStyle: 'medium', timeStyle: 'short' })
}

function ApprovalCard({ a, lang, highlighted }: { a: PilotApprovalView; lang: PilotLang; highlighted: boolean }) {
  const t = APPROVALS[lang]
  const qc = useQueryClient()
  const { toast } = useToast()
  const [rejecting, setRejecting] = useState(false)
  const [reason, setReason] = useState('')
  const done = () => void qc.invalidateQueries({ queryKey: pilotKeys.all })
  const fail = (e: { code: string; message: string }) => {
    if (e.code === 'approval_decided' || e.code === 'approval_expired') done()
    toast({ tone: 'down', title: t.failed, description: PROBLEM_TEXT[lang][e.code] ?? e.message })
  }
  const approve = useOwletlyMutation((c) => pilot.approve(c, a.id), {
    onSuccess: () => {
      done()
      toast({ tone: 'ok', title: t.approved })
    },
    onError: fail,
  })
  const reject = useOwletlyMutation((c) => pilot.reject(c, a.id, reason.trim() || undefined), {
    onSuccess: () => {
      done()
      setRejecting(false)
      toast({ tone: 'neutral', title: t.rejectedToast })
    },
    onError: fail,
  })
  const title = lang === 'bn' ? (ACTION_TITLE_BN[a.action] ?? a.title) : a.title
  const reasons = a.proposal.reasons.map((r) => REASON_TEXT[lang][r] ?? r)
  const pending = a.status === 'pending'
  // rejecting never needs the second step nor another approver: only approving money out above the threshold does
  const canReject = a.caller_can_decide || a.blocked === 'mfa_required' || a.blocked === 'different_approver'
  const via = a.decided_via === 'link' ? t.viaLink : ''
  return (
    <Card className={cn(highlighted && 'ring-2 ring-focus')}>
      <CardBody className="flex flex-col gap-2">
        <div className="flex flex-wrap items-start justify-between gap-2">
          <p className="text-sm font-medium text-fg">{title}</p>
          <Badge tone={STATUS_TONE[a.status]}>{STATUS_TEXT[lang][a.status]}</Badge>
        </div>
        <p className="flex flex-wrap items-center gap-1.5 text-xs text-fg-muted">
          <span>{a.amount_minor !== null && a.currency ? formatMoney(a.amount_minor, a.currency, lang) : t.noAmount}</span>
          {a.money_out ? <Badge tone="degraded">{COPY[lang].moneyOut}</Badge> : null}
          {a.two_step ? <Badge tone="info">{t.twoStep}</Badge> : null}
          <span aria-hidden="true">·</span>
          <span>{when(a.created_at, lang)}</span>
        </p>
        {reasons.length ? <p className="text-xs text-fg-muted">{reasons.join(' · ')}</p> : null}
        {pending ? (
          <p className="text-xs text-fg-muted">{t.expires(when(a.expires_at, lang))}</p>
        ) : (
          <p className="text-xs text-fg-muted">
            {a.decided_via === 'expiry' ? t.viaExpiry : t.decidedBy(a.decided_by_name ?? '', via)}
            {a.decided_at && a.decided_via !== 'expiry' ? ` · ${when(a.decided_at, lang)}` : ''}
            {a.reason ? ` · ${a.reason}` : ''}
          </p>
        )}
        {pending && a.blocked ? (
          <p className="text-xs text-degraded" role="note">
            {t.blocked[a.blocked] ?? a.blocked}
          </p>
        ) : null}
        {pending ? (
          <div className="mt-1 flex flex-wrap gap-2">
            <Button size="sm" variant="primary" disabled={!a.caller_can_decide || approve.isPending} loading={approve.isPending} onClick={() => approve.mutate()}>
              {t.approve}
            </Button>
            <Button size="sm" variant="secondary" disabled={!canReject} onClick={() => setRejecting(true)}>
              {t.reject}
            </Button>
          </div>
        ) : null}
      </CardBody>
      {rejecting ? (
        <Dialog
          open
          onClose={() => setRejecting(false)}
          title={<span lang={lang}>{`${t.reject}: ${title}`}</span>}
          footer={
            <>
              <Button variant="ghost" onClick={() => setRejecting(false)}>
                <span lang={lang}>{t.cancel}</span>
              </Button>
              <Button variant="danger" onClick={() => reject.mutate()} disabled={reject.isPending} loading={reject.isPending}>
                <span lang={lang}>{t.confirmReject}</span>
              </Button>
            </>
          }
        >
          <div lang={lang}>
            <Field label={t.reason}>
              <Textarea value={reason} maxLength={500} onChange={(e) => setReason(e.target.value)} rows={3} />
            </Field>
          </div>
        </Dialog>
      ) : null}
    </Card>
  )
}

/**
 * The older queues that wait for a person, read only with a count and a link to each one's own page: shield's review
 * (manual_review verifications), connect's assistant orders above the confirmation amount and its last-unit
 * decisions. A queue the caller may not read is left out.
 */
function OtherQueues({ lang, perms }: { lang: PilotLang; perms: readonly string[] | undefined }) {
  const t = APPROVALS[lang]
  const canShield = hasPermission(perms, 'shield.read')
  const canSales = hasPermission(perms, 'sales.read')
  const canConnect = hasPermission(perms, 'connect.read')
  const review = useOwletlyQuery(
    shieldKeys.verifications(['manual_review']),
    (c, { signal }) => shield.listVerifications(c, { state: 'manual_review', limit: 200 }, { signal }),
    { enabled: canShield, staleTime: 30_000, retry: false },
  )
  const mcp = useOwletlyQuery(developerKeys.confirmations('pending'), (c, { signal }) => developer.listMcpConfirmations(c, 'pending', { signal }), {
    enabled: canSales,
    staleTime: 30_000,
    retry: false,
  })
  const lastUnit = useOwletlyQuery(connectKeys.lastUnit('pending_approval'), (c, { signal }) => connect.listLastUnit(c, 'pending_approval', { signal }), {
    enabled: canConnect,
    staleTime: 30_000,
    retry: false,
  })
  const cards = [
    canShield && {
      to: '/shield/verification?tab=review',
      icon: <ShieldAlert />,
      title: t.shieldReview,
      text: t.shieldReviewText,
      // the page's `total` is not carried through the SDK's page envelope: count the page (at most 200)
      n: review.isError ? undefined : (review.data?.total ?? review.data?.data.length),
      failed: review.isError,
    },
    canSales && {
      to: '/developer/mcp',
      icon: <Sparkles />,
      title: t.mcp,
      text: t.mcpText,
      n: mcp.isError ? undefined : mcp.data?.data.length,
      failed: mcp.isError,
    },
    canConnect && {
      to: '/apps/last-unit',
      icon: <PackageX />,
      title: t.lastUnit,
      text: t.lastUnitText,
      n: lastUnit.isError ? undefined : lastUnit.data?.data.length,
      failed: lastUnit.isError,
    },
  ].filter((c): c is Exclude<typeof c, false> => Boolean(c))
  if (cards.length === 0) return null
  return (
    <section aria-labelledby="pilot-other-queues" className="mt-8 flex flex-col gap-3">
      <div>
        <h2 id="pilot-other-queues" className="text-lg font-semibold text-fg">
          {t.others}
        </h2>
        <p className="text-sm text-fg-muted">{t.othersHelp}</p>
      </div>
      <ul className="grid gap-3 sm:grid-cols-3">
        {cards.map((q) => (
          <li key={q.to}>
            <Link
              to={q.to}
              className={cn(
                'group flex h-full items-start gap-3 rounded-xl border bg-surface p-3 outline-none transition-colors duration-150 hover:border-line-strong focus-visible:ring-2 focus-visible:ring-focus',
                q.n ? 'border-degraded/40' : 'border-line',
              )}
            >
              <span className={cn('mt-0.5 shrink-0 [&_svg]:size-5', q.n ? 'text-degraded' : 'text-fg-subtle')} aria-hidden="true">
                {q.icon}
              </span>
              <span className="min-w-0 flex-1">
                <span className="flex flex-wrap items-center gap-2">
                  <span className="font-medium text-fg">{q.title}</span>
                  {q.failed ? (
                    <Badge>{t.notLoaded}</Badge>
                  ) : q.n === undefined ? null : (
                    <Badge tone={q.n ? 'degraded' : 'neutral'}>{q.n ? t.waiting(digits(q.n, lang)) : t.nothing}</Badge>
                  )}
                </span>
                <span className="mt-0.5 block text-sm text-fg-muted">{q.text}</span>
              </span>
              <ChevronRight className="mt-0.5 size-4 shrink-0 text-fg-faint transition-transform duration-150 group-hover:translate-x-0.5" aria-hidden="true" />
            </Link>
          </li>
        ))}
      </ul>
    </section>
  )
}
