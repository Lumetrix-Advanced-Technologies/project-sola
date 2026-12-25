import { useMemo, useState, type ReactNode } from 'react'
import { Bot, Lock, ShieldAlert } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { identity, identityKeys } from '@owletly/sdk'
import { useOwletlyMutation, useOwletlyQuery, useSession } from '@owletly/sdk/react'
import { pilot, pilotKeys, type PilotPolicyView } from '@owletly/sdk/modules/pilot'
import { stock, stockKeys } from '@owletly/sdk/modules/stock'
import { Badge, Button, Card, CardBody, EmptyState, PageContainer, PageHeader, Skeleton, cn, useToast, type Tone } from '@owletly/ui'
import { productStyle } from '../../../shell/productStyle'
import { hasPermission } from '../../connect/lib/access'
import { PolicyDialog, type PolicyTarget } from '../components/PolicyDialog'
import { ACTION_TITLE_BN, COPY, MODE_LABEL, PROBLEM_TEXT, digits, formatMoney, usePilotLang, type PilotLang } from '../lib/copy'

const MODE_TONE: Record<string, Tone> = { off: 'neutral', dry_run: 'info', suggest: 'info', approve: 'product', act: 'ok' }

/**
 * Autopilot → Policies (public beta C3; kb/architecture/modules/pilot.md §6): per catalogue action what the autopilot
 * may do — off, dry run, suggest, ask first, act on its own — with its limits and quiet hours, for the whole workspace
 * and per branch. Every action starts off. The server decides who may change what (`caller_allowed`): owners and admins
 * the workspace's policies, a branch manager its own branches'; "act" needs the plan and seven dry-run days.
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
          actions={<LangSwitch lang={lang} onChange={setLang} label={t.lang} />}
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
      </div>
      {p.caller_allowed ? (
        <div className="flex gap-2">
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

function LangSwitch({ lang, onChange, label }: { lang: PilotLang; onChange: (l: PilotLang) => void; label: string }) {
  return (
    <div role="radiogroup" aria-label={label} className="inline-flex h-8.5 items-center rounded-full border border-line bg-surface p-0.5 shadow-xs">
      {(['bn', 'en'] as const).map((l) => (
        <button
          key={l}
          type="button"
          role="radio"
          aria-checked={lang === l}
          lang={l}
          onClick={() => onChange(l)}
          className={cn(
            'owl-press h-7 rounded-full px-3 text-sm outline-none transition-colors duration-150 focus-visible:ring-2 focus-visible:ring-focus',
            l === 'bn' && 'font-bengali',
            lang === l ? 'bg-product-soft font-medium text-[var(--product-ink)]' : 'text-fg-muted hover:text-fg',
          )}
        >
          {l === 'bn' ? 'বাংলা' : 'English'}
        </button>
      ))}
    </div>
  )
}
