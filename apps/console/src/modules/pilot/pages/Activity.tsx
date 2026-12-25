import { useState } from 'react'
import { Bot } from 'lucide-react'
import { identity, identityKeys } from '@owletly/sdk'
import { useOwletlyQuery, useSession } from '@owletly/sdk/react'
import { pilot, pilotKeys, type PilotProposal, type PilotProposalQuery, type PilotProposalStatus, type PilotShadow } from '@owletly/sdk/modules/pilot'
import { Badge, Button, Card, CardBody, EmptyState, Field, PageContainer, PageHeader, Select, Skeleton, type Tone } from '@owletly/ui'
import { productStyle } from '../../../shell/productStyle'
import { LangSwitch, PilotTabs } from '../components/LangSwitch'
import { ACTION_TITLE_BN, ACTIVITY, COPY, MODE_LABEL, OUTCOME_TEXT, PROBLEM_TEXT, REASON_TEXT, STATUS_LABEL, digits, formatMoney, usePilotLang, type PilotLang } from '../lib/copy'

const STATUS_TONE: Record<PilotProposalStatus, Tone> = {
  queued: 'info',
  executing: 'info',
  executed: 'ok',
  failed: 'down',
  refused: 'degraded',
  awaiting_approval: 'product',
  suggested: 'info',
  dry_run: 'neutral',
  skipped: 'neutral',
  rejected: 'neutral',
  expired: 'neutral',
}

const STATUSES: PilotProposalStatus[] = ['executed', 'failed', 'refused', 'awaiting_approval', 'suggested', 'dry_run', 'queued', 'executing', 'skipped',
  'rejected', 'expired']

/**
 * Autopilot → Activity (public beta C4; kb/architecture/modules/pilot.md §7): what the autopilot proposed from its
 * deterministic rules, what the owner's policy decided and what became of it — done, failed with the command's own
 * answer, not done (a limit, or refused before the call), waiting for an approval, suggested, a dry run's "would
 * have", or skipped. Read only: nothing here runs an action. A branch manager sees its own branches' proposals. Above
 * them, the dry run's shadow log (C6, pilot.md §9): per action what it would have done over the last seven days and for
 * how much.
 */
export function Component() {
  const session = useSession()
  const me = useOwletlyQuery(identityKeys.me(), (c, { signal }) => identity.me(c, { signal }), { enabled: Boolean(session), staleTime: 5 * 60_000 })
  const [lang, setLang] = usePilotLang(me.data?.tenant?.country === 'BD' ? 'bn' : 'en')
  const t = ACTIVITY[lang]
  const [status, setStatus] = useState<PilotProposalStatus | ''>('')
  // the cursors of the pages before this one (newest first): Older pushes, Newest clears
  const [cursors, setCursors] = useState<string[]>([])
  const q: PilotProposalQuery = { limit: 50, ...(status ? { status } : {}), ...(cursors.length ? { before: cursors[cursors.length - 1] } : {}) }
  const list = useOwletlyQuery(pilotKeys.proposals(q), (c, { signal }) => pilot.listProposals(c, q, { signal }), { staleTime: 10_000 })
  const shadow = useOwletlyQuery(pilotKeys.shadow({ days: 7 }), (c, { signal }) => pilot.shadow(c, { days: 7 }, { signal }), { staleTime: 30_000 })
  const v = list.data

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
        {shadow.data && shadow.data.actions.length > 0 ? <ShadowLog s={shadow.data} lang={lang} /> : null}
        <div className="mb-4 max-w-xs">
          <Field label={t.filter}>
            <Select
              value={status}
              onChange={(e) => {
                setStatus(e.target.value as PilotProposalStatus | '')
                setCursors([])
              }}
              options={[{ value: '', label: t.all }, ...STATUSES.map((s) => ({ value: s, label: STATUS_LABEL[lang][s] }))]}
            />
          </Field>
        </div>
        {list.isError ? (
          <EmptyState title={t.failed} description={PROBLEM_TEXT[lang][list.error.code] ?? list.error.message} />
        ) : !v ? (
          <div className="flex flex-col gap-3">
            {[0, 1, 2].map((i) => (
              <Skeleton key={i} className="h-20 rounded-xl" />
            ))}
          </div>
        ) : v.data.length === 0 ? (
          <EmptyState title={t.empty} description={t.emptyHelp} />
        ) : (
          <>
            <ul className="flex flex-col gap-3" aria-label={t.title}>
              {v.data.map((p) => (
                <li key={p.id}>
                  <ProposalCard p={p} lang={lang} />
                </li>
              ))}
            </ul>
            <div className="mt-4 flex gap-2">
              {cursors.length > 0 ? (
                <Button size="sm" variant="ghost" onClick={() => setCursors([])}>
                  {t.newest}
                </Button>
              ) : null}
              {v.next_before ? (
                <Button size="sm" variant="secondary" onClick={() => setCursors((c) => [...c, v.next_before!])}>
                  {t.older}
                </Button>
              ) : null}
            </div>
          </>
        )}
      </PageContainer>
    </div>
  )
}

/** The dry run's shadow log (C6): per action what it would have done, how many times and for how much. */
function ShadowLog({ s, lang }: { s: PilotShadow; lang: PilotLang }) {
  const t = ACTIVITY[lang]
  return (
    <section className="mb-4" aria-label={t.shadow}>
      <Card>
        <CardBody className="flex flex-col gap-3">
          <div>
            <p className="text-sm font-medium text-fg">{t.shadow}</p>
            <p className="text-xs text-fg-muted">{t.shadowHelp}</p>
          </div>
          <ul className="flex flex-col gap-2">
            {s.actions.map((a) => (
              <li key={a.action} className="border-t border-line pt-2 first:border-t-0 first:pt-0">
                <p className="flex flex-wrap items-center gap-1.5 text-sm text-fg">
                  <span>{lang === 'bn' ? (ACTION_TITLE_BN[a.action] ?? a.title) : a.title}</span>
                  {a.money_out ? <Badge tone="degraded">{COPY[lang].moneyOut}</Badge> : null}
                  <span className="text-xs text-fg-muted">{a.act_ready ? t.shadowReady : t.shadowDays(digits(a.dry_run_days, lang))}</span>
                </p>
                <p className="text-xs text-fg-muted">
                  {(['act', 'approve', 'suggest', 'refused'] as const)
                    .filter((o) => a.would_have[o])
                    .map((o) => {
                      const w = a.would_have[o]!
                      return t.shadowLine(digits(w.count, lang), OUTCOME_TEXT[lang][o] ?? o, w.amount_minor ? formatMoney(w.amount_minor, s.currency, lang) : '')
                    })
                    .join(' · ')}
                </p>
              </li>
            ))}
          </ul>
        </CardBody>
      </Card>
    </section>
  )
}

function when(ts: string, lang: PilotLang): string {
  return new Date(ts).toLocaleString(lang === 'bn' ? 'bn-BD' : 'en-GB', { dateStyle: 'medium', timeStyle: 'short' })
}

function ProposalCard({ p, lang }: { p: PilotProposal; lang: PilotLang }) {
  const t = ACTIVITY[lang]
  const title = lang === 'bn' ? (ACTION_TITLE_BN[p.action] ?? p.title) : p.title
  const reasons = p.reasons.map((r) => REASON_TEXT[lang][r] ?? r)
  return (
    <Card>
      <CardBody className="flex flex-col gap-1.5">
        <div className="flex flex-wrap items-start justify-between gap-2">
          <p className="text-sm font-medium text-fg">{title}</p>
          <Badge tone={STATUS_TONE[p.status] ?? 'neutral'}>{STATUS_LABEL[lang][p.status] ?? p.status}</Badge>
        </div>
        <p className="flex flex-wrap items-center gap-1.5 text-xs text-fg-muted">
          <span>{when(p.created_at, lang)}</span>
          <span aria-hidden="true">·</span>
          <span>{MODE_LABEL[lang][p.mode]}</span>
          <span aria-hidden="true">·</span>
          <span>{p.amount_minor !== null && p.currency ? formatMoney(p.amount_minor, p.currency, lang) : t.noAmount}</span>
          {p.money_out ? <Badge tone="degraded">{COPY[lang].moneyOut}</Badge> : null}
        </p>
        {p.dry_run ? <p className="text-sm text-fg">{t.wouldHave(OUTCOME_TEXT[lang][p.outcome] ?? p.outcome)}</p> : null}
        {p.status === 'queued' && p.not_before ? <p className="text-xs text-fg-muted">{t.runsAt(when(p.not_before, lang))}</p> : null}
        {reasons.length ? <p className="text-xs text-fg-muted">{reasons.join(' · ')}</p> : null}
        {p.error ? (
          <p className="text-xs text-down" role="note">
            {PROBLEM_TEXT[lang][p.error.code] ?? p.error.message}
            {p.http_status ? ` (${digits(p.http_status, lang)})` : ''}
          </p>
        ) : null}
        {p.replayed ? <p className="text-xs text-fg-muted">{t.replayed}</p> : null}
        <p className="text-xs text-fg-subtle">
          {t.rule}: <code>{p.rule}</code>
          {p.attempts > 1 ? ` · ${t.attempts(digits(p.attempts, lang))}` : ''}
        </p>
      </CardBody>
    </Card>
  )
}
