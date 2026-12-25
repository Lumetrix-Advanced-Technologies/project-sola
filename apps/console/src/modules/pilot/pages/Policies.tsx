import { useMemo, useState, type ReactNode } from 'react'
import { Bot, Lock, OctagonX, CirclePause, ShieldAlert } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { identity, identityKeys } from '@owletly/sdk'
import { useOwletlyMutation, useOwletlyQuery, useSession } from '@owletly/sdk/react'
import { pilot, pilotKeys, type PilotPolicies, type PilotPolicyView } from '@owletly/sdk/modules/pilot'
import { stock, stockKeys } from '@owletly/sdk/modules/stock'
import { Badge, Button, Card, CardBody, EmptyState, PageContainer, PageHeader, Skeleton, cn, useToast, type Tone } from '@owletly/ui'
import { productStyle } from '../../../shell/productStyle'
import { hasPermission } from '../../connect/lib/access'
import { LangSwitch, PilotTabs } from '../components/LangSwitch'
import { PolicyDialog, type PolicyTarget } from '../components/PolicyDialog'
import { ACTION_TITLE_BN, COPY, MODE_LABEL, PROBLEM_TEXT, digits, formatMoney, pausedText, usePilotLang, type PilotLang } from '../lib/copy'

const MODE_TONE: Record<string, Tone> = { off: 'neutral', dry_run: 'info', suggest: 'info', approve: 'product', act: 'ok' }

/**
 * Autopilot → Policies (public beta C3; kb/architecture/modules/pilot.md §6): per catalogue action what the autopilot
 * may do — off, dry run, suggest, ask first, act on its own — with its limits and quiet hours, for the whole workspace
 * and per branch. Every action starts off. The server decides who may change what (`caller_allowed`): owners and admins
 * the workspace's policies, a branch manager its own branches'; "act" needs the plan and seven dry-run days. The
 * safety stops (C7, §10): one tap stops the autopilot (every action off and the flag off; an owner releases it), and an
 * action the anomaly stop paused shows why and can be resumed.
 */
export function Component() {
  const session = useSession()
  const me = useOwletlyQuery(identityKeys.me(), (c, { signal }) => identity.me(c, { signal }), { enabled: Boolean(session), staleTime: 5 * 60_000 })
  const [lang, setLang] = usePilotLang(me.data?.tenant?.country === 'BD' ? 'bn' : 'en')
  const t = COPY[lang]
  const policies = useOwletlyQuery(pilotKeys.policies(), (c, { signal }) => pilot.listPolicies(c, { signal }), { staleTime: 15_000 })
  const actions = useOwletlyQuery(pilotKeys.actions(), (c, { signal }) => pilot.listActions(c, { signal }), { staleTime: 60_000 })
  const branches = useOwletlyQuery(stockKeys.branches(), (c, { signal }) => stock.listBranches(c, undefined, { signal }), {
    staleTime: 5 * 60_000,
    retry: false,
  })
  const [editing, setEditing] = useState<PolicyTarget | null>(null)
  const canManage = hasPermission(me.data?.permissions, 'pilot.policy.manage')

  const branchName = useMemo(() => {
    const m = new Map<string, string>()
    for (const b of branches.data?.data ?? []) m.set(b.id, b.name)
    return m
  }, [branches.data])
  // the branches the caller may write a policy for (all for an owner or admin, their own for a branch manager)
  const myBranches = useMemo(() => {
    const scope = policies.data?.branch_ids
    return (branches.data?.data ?? []).filter((b) => !scope || scope.includes(b.id)).map((b) => ({ id: b.id, name: b.name }))
  }, [branches.data, policies.data])

  const groups = useMemo(() => {
    const out: { ws: PilotPolicyView; branches: PilotPolicyView[] }[] = []
    for (const p of policies.data?.data ?? []) {
      if (p.branch_id === null) out.push({ ws: p, branches: [] })
      else out.find((g) => g.ws.action === p.action)?.branches.push(p)
    }
    return out
  }, [policies.data])

  const v = policies.data
  return (
    <div style={productStyle('keeper')} className="min-h-full" lang={lang}>
      <PageContainer>
        <PageHeader
          title={t.title}
          description={t.description}
          actions={
            <div className="flex flex-wrap items-center gap-2">
              <PilotTabs lang={lang} />
              <LangSwitch lang={lang} onChange={setLang} label={t.lang} />
            </div>
          }
          meta={
            v ? (
              <>
                <Badge tone={v.enabled ? 'ok' : 'neutral'} icon={<Bot className="size-3.5" aria-hidden="true" />}>
                  {v.enabled ? t.flagOn : t.flagOff}
                </Badge>
                <Badge tone={v.act_available ? 'ok' : 'degraded'} icon={v.act_available ? undefined : <Lock className="size-3.5" aria-hidden="true" />}>
                  {v.act_available ? t.planAct : t.planNoAct}
                </Badge>
              </>
            ) : null
          }
        />
        {policies.isError ? (
          <EmptyState title={t.failed} description={PROBLEM_TEXT[lang][policies.error.code] ?? policies.error.message} />
        ) : !v ? (
          <div className="flex flex-col gap-3">
            {[0, 1, 2].map((i) => (
              <Skeleton key={i} className="h-24 rounded-xl" />
            ))}
          </div>
        ) : (
          <div className="flex flex-col gap-4">
            <StopCard v={v} lang={lang} />
            <Card>
              <CardBody className="flex flex-col gap-1.5 text-sm text-fg-muted">
                <p className="flex items-start gap-2">
                  <ShieldAlert className="mt-0.5 size-4 shrink-0 text-product" aria-hidden="true" />
                  <span>{t.threshold(formatMoney(v.two_step_threshold_minor, v.currency, lang))}</span>
                </p>
                <p>{t.dryRunRule}</p>
                <p>{t.branchRule}</p>
                {!canManage ? <p>{t.readOnly}</p> : null}
              </CardBody>
            </Card>
            <HelpCard lang={lang} />
            <ul className="flex flex-col gap-3">
              {groups.map((g) => {
                const action = actions.data?.data.find((a) => a.code === g.ws.action)
                const free = myBranches.filter((b) => !g.branches.some((p) => p.branch_id === b.id))
                const canBranch = canManage && Boolean(action?.caller_allowed) && free.length > 0 && myBranches.length > (v.branch_ids ? 0 : 1)
                return (
                  <li key={g.ws.action}>
                    <Card>
                      <CardBody className="flex flex-col gap-3">
                        <PolicyRow
                          p={g.ws}
                          lang={lang}
                          heading={
                            <>
                              <span className="font-medium text-fg">{lang === 'bn' ? (ACTION_TITLE_BN[g.ws.action] ?? g.ws.title) : g.ws.title}</span>
                              {lang === 'bn' ? <span className="ml-2 text-xs text-fg-subtle" lang="en">{g.ws.title}</span> : null}
                            </>
                          }
                          scope={t.workspace}
                          onEdit={() => setEditing({ action: g.ws.action, title: g.ws.title, moneyOut: g.ws.money_out, current: g.ws, branchId: null })}
                        />
                        {action ? <p className="text-xs text-fg-subtle" lang="en">{action.description}</p> : null}
                        {g.branches.map((b) => (
                          <div key={b.id ?? b.branch_id} className="border-t border-line pt-3">
                            <PolicyRow
                              p={b}
                              lang={lang}
                              heading={<span className="text-fg">{branchName.get(b.branch_id ?? '') ?? t.branch}</span>}
                              scope={t.branch}
                              onEdit={() => setEditing({ action: b.action, title: b.title, moneyOut: b.money_out, current: b, branchId: b.branch_id })}
                              removable
                            />
                          </div>
                        ))}
                        {canBranch ? (
                          <div>
                            <Button
                              size="sm"
                              variant="ghost"
                              onClick={() => setEditing({ action: g.ws.action, title: g.ws.title, moneyOut: g.ws.money_out, branches: free })}
                            >
                              {t.addBranch}
                            </Button>
                          </div>
                        ) : null}
                      </CardBody>
                    </Card>
                  </li>
                )
              })}
            </ul>
          </div>
        )}
        {editing && v ? <PolicyDialog target={editing} meta={v} lang={lang} onClose={() => setEditing(null)} /> : null}
      </PageContainer>
    </div>
  )
}

/** How the autopilot works and what it costs (C8, C10: no token of its own, D-1681), folded away until opened. */
function HelpCard({ lang }: { lang: PilotLang }) {
  const t = COPY[lang]
  return (
    <Card>
      <CardBody className="text-sm">
        <details>
          <summary className="cursor-pointer font-medium text-fg">{t.helpTitle}</summary>
          <ul className="mt-2 flex list-disc flex-col gap-1.5 pl-5 text-fg-muted">
            {t.help.map((h) => (
              <li key={h}>{h}</li>
            ))}
          </ul>
          <h3 className="mt-3 font-medium text-fg">{t.costTitle}</h3>
          <p className="mt-1 text-fg-muted">{t.cost}</p>
          <p className="mt-2 text-xs text-fg-subtle">{t.helpMore}</p>
        </details>
      </CardBody>
    </Card>
  )
}

/** The one-tap stop and, once stopped, who stopped it and the owner's release (C7). */
function StopCard({ v, lang }: { v: PilotPolicies; lang: PilotLang }) {
  const t = COPY[lang]
  const qc = useQueryClient()
  const { toast } = useToast()
  const fail = (e: { code: string; message: string }) => toast({ tone: 'down', title: t.failed, description: PROBLEM_TEXT[lang][e.code] ?? e.message })
  const stop = useOwletlyMutation((c) => pilot.stop(c), {
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: pilotKeys.all })
      toast({ tone: 'neutral', title: t.stoppedToast })
    },
    onError: fail,
  })
  const release = useOwletlyMutation((c) => pilot.release(c), {
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: pilotKeys.all })
      toast({ tone: 'neutral', title: t.releasedToast })
    },
    onError: fail,
  })
  if (v.stopped) {
    const at = new Date(v.stopped.created_at).toLocaleString(lang === 'bn' ? 'bn-BD' : 'en-GB', { dateStyle: 'medium', timeStyle: 'short' })
    return (
      <Card>
        <CardBody className="flex flex-col gap-2 text-sm" role="status">
          <p className="flex items-start gap-2 font-medium text-down">
            <OctagonX className="mt-0.5 size-4 shrink-0" aria-hidden="true" />
            <span>{t.stopped(v.stopped.stopped_by_name || '—', at)}</span>
          </p>
          <p className="text-fg-muted">{t.releaseHelp}</p>
          {v.can_release ? (
            <div>
              <Button size="sm" variant="secondary" loading={release.isPending} onClick={() => release.mutate()}>
                {t.release}
              </Button>
            </div>
          ) : null}
        </CardBody>
      </Card>
    )
  }
  if (!v.can_stop) return null
  return (
    <Card>
      <CardBody className="flex flex-wrap items-center justify-between gap-3 text-sm">
        <p className="min-w-0 flex-1 text-fg-muted">{t.stopHelp}</p>
        <Button size="sm" variant="danger" loading={stop.isPending} onClick={() => stop.mutate()}>
          <OctagonX className="size-4" aria-hidden="true" />
          {t.stop}
        </Button>
      </CardBody>
    </Card>
  )
}

function PolicyRow({
  p,
  lang,
  heading,
  scope,
  onEdit,
  removable = false,
}: {
  p: PilotPolicyView
  lang: PilotLang
  heading: ReactNode
  scope: string
  onEdit: () => void
  removable?: boolean
}) {
  const t = COPY[lang]
  const qc = useQueryClient()
  const { toast } = useToast()
  const remove = useOwletlyMutation((c) => pilot.removeBranchPolicy(c, p.action, p.branch_id ?? ''), {
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: pilotKeys.all })
      toast({ tone: 'neutral', title: t.removed })
    },
    onError: (e) => toast({ tone: 'down', title: t.failed, description: PROBLEM_TEXT[lang][e.code] ?? e.message }),
  })
  const resume = useOwletlyMutation((c) => pilot.resumePolicy(c, p.action), {
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: pilotKeys.all })
      toast({ tone: 'neutral', title: t.resumedToast })
    },
    onError: (e) => toast({ tone: 'down', title: t.failed, description: PROBLEM_TEXT[lang][e.code] ?? e.message }),
  })
  const limits: string[] = []
  if (p.max_amount_minor !== null) limits.push(t.perAction(formatMoney(p.max_amount_minor, p.currency, lang)))
  if (p.daily_count !== null) limits.push(t.perDayCount(digits(p.daily_count, lang)))
  if (p.daily_amount_minor !== null) limits.push(t.perDayAmount(formatMoney(p.daily_amount_minor, p.currency, lang)))
  if (p.quiet_hours) limits.push(t.quiet(digits(p.quiet_hours.start, lang), digits(p.quiet_hours.end, lang)))
  return (
    <div className="flex flex-wrap items-start justify-between gap-3">
      <div className="min-w-0">
        <p className="text-sm">{heading}</p>
        <p className="mt-1 flex flex-wrap items-center gap-1.5 text-xs text-fg-muted">
          <span>{scope}</span>
          <Badge tone={MODE_TONE[p.mode] ?? 'neutral'}>{MODE_LABEL[lang][p.mode]}</Badge>
          {p.money_out ? <Badge tone="degraded">{t.moneyOut}</Badge> : null}
          {p.effective_mode !== p.mode ? (
            <span className="text-degraded">{t.capped(MODE_LABEL[lang][p.effective_mode])}</span>
          ) : null}
          {p.mode === 'dry_run' || (p.dry_run_days > 0 && p.mode !== 'act') ? (
            <span className={cn(p.act_ready && 'text-ok')}>{p.act_ready ? t.actReady : t.dryRunDays(digits(p.dry_run_days, lang))}</span>
          ) : null}
        </p>
        <p className="mt-1 text-xs text-fg-subtle">{limits.length ? limits.join(' · ') : t.noLimits}</p>
        {p.caller_held ? <p className="mt-1 text-xs text-fg-muted">{t.held}</p> : null}
        {p.paused_at ? (
          <div className="mt-2 flex flex-col gap-1 text-xs" role="note">
            <p className="flex items-center gap-1.5 font-medium text-degraded">
              <CirclePause className="size-3.5" aria-hidden="true" />
              {t.paused}
            </p>
            <p className="text-fg-muted">{t.pausedWhy(pausedText(p.paused_reason, p.paused_detail, lang))}</p>
            {p.paused_incident ? <p className="text-fg-subtle">{t.pausedIncident(p.paused_incident)}</p> : null}
          </div>
        ) : null}
      </div>
      {p.caller_allowed ? (
        <div className="flex gap-2">
          {p.paused_at && p.branch_id === null ? (
            <Button size="sm" variant="secondary" onClick={() => resume.mutate()} loading={resume.isPending}>
              {t.resume}
            </Button>
          ) : null}
          <Button size="sm" onClick={onEdit} aria-label={`${t.edit}: ${p.title}`}>
            {t.edit}
          </Button>
          {removable && !p.caller_held ? (
            <Button size="sm" variant="ghost" onClick={() => remove.mutate()} loading={remove.isPending}>
              {t.removeBranch}
            </Button>
          ) : null}
        </div>
      ) : null}
    </div>
  )
}
