import { useMemo, useState, type FormEvent, type ReactNode } from 'react'
import { Link, useNavigate, useParams } from 'react-router'
import { Disc3, Info, Ticket, TriangleAlert } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { ProblemError } from '@owletly/sdk'
import { play, playKeys, type CampaignDetail, type CampaignKind, type PlayMeta, type Theme } from '@owletly/sdk/modules/play'
import { useOwletlyMutation } from '@owletly/sdk/react'
import {
  Button,
  Card,
  CardBody,
  CardHeader,
  Checkbox,
  Field,
  Input,
  Money,
  Skeleton,
  Switch,
  TagInput,
  buttonClass,
  cn,
  parseMoneyInput,
  useToast,
} from '@owletly/ui'
import { CampaignsCrumb, PLAY_BUTTON, PlayPage } from '../components/PlayPage'
import { GamePreview, type PreviewPrize } from '../components/GamePreview'
import { PrizeEditor } from '../components/PrizeEditor'
import { PhaseBadge } from '../components/bits'
import {
  campaignDraftFrom,
  campaignInputFrom,
  campaignPatchFrom,
  expectedCost,
  newCampaignDraft,
  oddsPrizesFrom,
  prizeInputFrom,
  prizePatchFrom,
  prizeValueMinor,
  validateDraft,
  type CampaignDraft,
} from '../lib/draft'
import { contrast, isHex } from '../lib/color'
import { pct } from '../lib/format'
import { oddsOf } from '../lib/odds'
import { KIND } from '../lib/labels'
import { NO_PERMISSION, PERM, usePermissions } from '../lib/permissions'
import { ProblemNotice } from '../lib/problem'
import { useCampaign, useInvalidatePlay, useMeta } from '../lib/queries'

const FALLBACK_SETTINGS = { assumed_order_value_minor: 250000, assumed_delivery_cost_minor: 12000, default_voucher_validity_days: 14 }

/** Prefix a prize endpoint's field errors ("value") with the prize's place in the form ("prizes[2].value"). */
function atPrize(err: unknown, index: number): unknown {
  if (!(err instanceof ProblemError)) return err
  return new ProblemError({ ...err.problem, errors: err.errors.map((e) => ({ ...e, field: e.field && e.field !== '$' ? `prizes[${index}].${e.field}` : e.field })) })
}

function KindOption({ kind, selected, disabled, off, onSelect }: { kind: CampaignKind; selected: boolean; disabled: boolean; off: boolean; onSelect: () => void }) {
  const Icon = kind === 'spin_wheel' ? Disc3 : Ticket
  return (
    <label
      className={cn(
        'flex cursor-pointer items-start gap-3 rounded-lg border p-3 transition-colors has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-[var(--play-ink)]',
        selected ? 'border-[var(--play-ink)] bg-product-soft' : 'border-line hover:border-line-strong',
        disabled && 'cursor-not-allowed opacity-60',
      )}
    >
      <input type="radio" name="kind" className="sr-only" checked={selected} disabled={disabled} onChange={onSelect} />
      <Icon className={cn('mt-0.5 size-5 shrink-0', selected ? 'text-[var(--play-ink)]' : 'text-fg-muted')} aria-hidden="true" strokeWidth={1.75} />
      <span className="flex flex-col">
        <span className="text-sm font-medium text-fg">{KIND[kind].label}</span>
        <span className="text-xs text-fg-muted">
          {off ? 'Switched off for your workspace' : kind === 'spin_wheel' ? 'Customers spin a wheel of your prizes.' : 'Customers scratch a card to reveal one prize.'}
        </span>
      </span>
    </label>
  )
}

function ColorField({ label, value, onChange, disabled, error }: { label: string; value: string | undefined; onChange: (v: string) => void; disabled: boolean; error?: string }) {
  return (
    <Field label={label} error={error}>
      <div className="flex items-center gap-2">
        <label className="relative inline-flex size-8.5 shrink-0 cursor-pointer overflow-hidden rounded-md border border-line-strong focus-within:ring-2 focus-within:ring-[var(--play-ink)]">
          <span className="sr-only">Pick {label.toLowerCase()}</span>
          <span aria-hidden="true" className="absolute inset-0" style={{ background: isHex(value) ? value : 'transparent' }} />
          <input type="color" value={isHex(value) ? value.slice(0, 7) : '#ffffff'} onChange={(e) => onChange(e.target.value.toUpperCase())} disabled={disabled} className="absolute inset-0 size-full cursor-pointer opacity-0" />
        </label>
        <Input value={value ?? ''} onChange={(e) => onChange(e.target.value)} placeholder="Default" disabled={disabled} className="font-mono uppercase" spellCheck={false} aria-label={`${label} hex`} />
      </div>
    </Field>
  )
}

function Section({ title, description, children, actions }: { title: string; description?: ReactNode; children: ReactNode; actions?: ReactNode }) {
  return (
    <Card>
      <CardHeader title={title} description={description} actions={actions} />
      {children}
    </Card>
  )
}

function EditorForm({ campaign, meta }: { campaign: CampaignDetail | null; meta: PlayMeta | undefined }) {
  const navigate = useNavigate()
  const qc = useQueryClient()
  const { toast } = useToast()
  const invalidate = useInvalidatePlay()
  const perms = usePermissions()
  const canManage = perms.can(PERM.manage)
  const ended = campaign?.status === 'ended'
  const readOnly = !canManage || ended
  const kindLocked = readOnly || Boolean(campaign && campaign.status !== 'draft')
  const currency = campaign?.currency ?? 'BDT'
  const settings = meta?.settings ?? FALLBACK_SETTINGS
  const [d, setD] = useState<CampaignDraft>(() => (campaign ? campaignDraftFrom(campaign) : newCampaignDraft()))
  const [clientErrors, setClientErrors] = useState<Record<string, string>>({})
  const set = (patch: Partial<CampaignDraft>) => setD((x) => ({ ...x, ...patch }))
  const setTheme = (patch: Partial<Theme>) => setD((x) => ({ ...x, theme: { ...x.theme, ...patch } }))

  // Odds while editing: the server's candidate rule over the draft (stock from the awarded counts, budget left).
  const oddsPrizes = useMemo(() => oddsPrizesFrom(d.prizes, settings, currency), [d.prizes, settings, currency])
  const budgetMinor = d.unlimitedBudget ? null : d.budget.trim() ? Number(parseMoneyInput(d.budget, currency) ?? 0) : 0
  const budgetLeft = budgetMinor === null ? null : Math.max(0, budgetMinor - (campaign?.spent_minor ?? 0))
  const odds = useMemo(() => oddsOf(oddsPrizes, budgetLeft), [oddsPrizes, budgetLeft])
  const costs = useMemo(() => new Map(d.prizes.map((p) => [p.key, expectedCost(p, settings, currency)])), [d.prizes, settings, currency])
  const preview = useMemo<PreviewPrize[]>(
    () =>
      d.prizes.map((p) => ({
        id: p.key,
        label: p.label || 'Prize',
        label_bn: p.label_bn,
        type: p.type,
        value: prizeValueMinor(p, currency),
        max_discount_minor: p.maxDiscount.trim() ? Number(parseMoneyInput(p.maxDiscount, currency) ?? 0) || null : null,
        min_order_minor: p.minOrder.trim() ? Number(parseMoneyInput(p.minOrder, currency) ?? 0) : 0,
        color: isHex(p.color) ? p.color : 'var(--color-fg-faint)',
        chance: odds.chance.get(p.key) ?? 0,
      })),
    [d.prizes, odds, currency],
  )

  const save = useOwletlyMutation(
    async (c, draft: CampaignDraft) => {
      if (!campaign) return play.createCampaign(c, campaignInputFrom(draft, currency))
      const patch = campaignPatchFrom(campaign, draft)
      if (Object.keys(patch).length) await play.updateCampaign(c, campaign.id, { ...patch, version: campaign.version })
      const keep = new Set(draft.prizes.map((p) => p.id).filter(Boolean))
      for (const p of campaign.prizes) if (!keep.has(p.id)) await play.deletePrize(c, campaign.id, p.id)
      for (const [i, p] of draft.prizes.entries()) {
        const input = prizeInputFrom(p, i, currency)
        const orig = p.id ? campaign.prizes.find((x) => x.id === p.id) : undefined
        try {
          if (orig) {
            const pp = prizePatchFrom(orig, input)
            if (Object.keys(pp).length) await play.updatePrize(c, campaign.id, orig.id, pp)
          } else await play.addPrize(c, campaign.id, input)
        } catch (e) {
          throw atPrize(e, i)
        }
      }
      return play.getCampaign(c, campaign.id)
    },
    {
      onSuccess: (saved) => {
        qc.setQueryData(playKeys.campaign(saved.id), saved)
        invalidate(saved.id)
        toast({ title: campaign ? 'Campaign saved' : 'Campaign created', description: campaign ? undefined : 'It is a draft: start it when you are ready.', tone: 'ok' })
        navigate(`/play/campaigns/${saved.id}`)
      },
      onError: () => {
        // a partial save may have landed: refresh the campaign so a retry starts from the truth
        if (campaign) void qc.invalidateQueries({ queryKey: playKeys.campaign(campaign.id) })
      },
    },
  )

  const serverErrors = save.error instanceof ProblemError ? save.error.fieldErrors() : {}
  const errors: Record<string, string> = { ...serverErrors, ...clientErrors }
  const err = (f: string) => errors[f]

  function onSubmit(e: FormEvent) {
    e.preventDefault()
    const v = validateDraft(d, currency)
    setClientErrors(v)
    if (Object.keys(v).length) return
    save.mutate(d)
  }

  const flags = meta?.flags
  const themeText = isHex(d.theme.text) ? d.theme.text : null
  const themeBg = isHex(d.theme.background) ? d.theme.background : null
  const themePrimary = isHex(d.theme.primary) ? d.theme.primary : null
  const textContrast = themeText && themeBg ? contrast(themeText, themeBg) : null
  const winners = d.prizes.filter((p) => p.type !== 'nothing' && p.active && (Number(p.weight) || 0) > 0).length
  const handled = ['name', 'name_bn', 'kind', 'budget_minor', 'max_plays_per_contact', 'starts_at', 'ends_at', 'prizes', 'theme', 'eligibility']

  return (
    <form onSubmit={onSubmit} noValidate className="grid gap-6 xl:grid-cols-[minmax(0,1fr)_minmax(320px,380px)] xl:items-start">
      <div className="flex min-w-0 flex-col gap-6">
        {!canManage && !perms.loading ? <p className="rounded-md border border-line bg-surface-2 px-4 py-3 text-sm text-fg-muted">{NO_PERMISSION} You can look, not change.</p> : null}
        {ended ? <p className="rounded-md border border-line bg-surface-2 px-4 py-3 text-sm text-fg-muted">This campaign has ended. Its setup is kept as a record and can no longer change.</p> : null}

        <Section title="Game" description="What customers play, and what your team calls it.">
          <CardBody className="flex flex-col gap-4">
            <div role="radiogroup" aria-label="Game type" className="grid gap-3 sm:grid-cols-2">
              {(['spin_wheel', 'scratch_card'] as const).map((k) => (
                <KindOption
                  key={k}
                  kind={k}
                  selected={d.kind === k}
                  disabled={kindLocked}
                  off={flags ? !flags[k === 'spin_wheel' ? 'play.spin_wheel' : 'play.scratch_card'] : false}
                  onSelect={() => set({ kind: k, theme: { ...d.theme, cta_label: k === 'spin_wheel' ? 'Spin!' : 'Scratch!', cta_label_bn: k === 'spin_wheel' ? 'ঘুরান!' : 'ঘষুন!' } })}
                />
              ))}
            </div>
            {campaign && campaign.status !== 'draft' ? <p className="text-xs text-fg-subtle">The game type is fixed once a campaign has started.</p> : null}
            <div className="grid gap-4 sm:grid-cols-2">
              <Field label="Name" required error={err('name')}>
                <Input value={d.name} onChange={(e) => set({ name: e.target.value })} placeholder="Eid spin" disabled={readOnly} maxLength={120} />
              </Field>
              <Field label="Bangla name" help="Shown to customers who read Bangla." error={err('name_bn')}>
                <Input value={d.name_bn} onChange={(e) => set({ name_bn: e.target.value })} placeholder="ঈদের স্পিন" disabled={readOnly} lang="bn" className="text-[14px]" maxLength={120} />
              </Field>
            </div>
          </CardBody>
        </Section>

        <Section
          title="Prizes"
          description="Each play lands on one prize. Its weight sets the chance: weight divided by the sum of weights that can come up. Prizes that run out or no longer fit the budget drop out, and the rest become likelier."
        >
          <PrizeEditor
            prizes={d.prizes}
            chances={odds.chance}
            costs={costs}
            errors={errors}
            readOnly={readOnly}
            defaultValidity={settings.default_voucher_validity_days ?? 14}
            currency={currency}
            onChange={(prizes) => set({ prizes })}
          />
          {errors.prizes ? <p className="px-4 pb-3 text-xs text-down">{errors.prizes}</p> : null}
          {d.prizes.length && !winners ? (
            <p className="flex items-center gap-1.5 border-t border-line px-4 py-2.5 text-xs text-degraded">
              <TriangleAlert className="size-3.5" aria-hidden="true" />
              No prize gives a voucher yet: the campaign cannot start until one does.
            </p>
          ) : null}
        </Section>

        <Section title="Budget and limits" description="The budget caps the expected cost of prizes won. When it runs low, expensive prizes stop coming up; it is never exceeded.">
          <CardBody className="grid gap-4 sm:grid-cols-2">
            <Field label="Budget" error={err('budget_minor')} help={campaign ? <>Spent so far <Money minor={campaign.spent_minor} currency={currency} fraction="auto" /></> : 'Zero means only free prizes (Try again) can come up.'}>
              <div className="flex flex-col gap-2">
                <Input value={d.unlimitedBudget ? '' : d.budget} onChange={(e) => set({ budget: e.target.value })} leading="৳" inputMode="decimal" disabled={readOnly || d.unlimitedBudget} placeholder={d.unlimitedBudget ? 'No limit' : '20000'} className="tabular-nums" />
                <Checkbox checked={d.unlimitedBudget} onChange={(e) => set({ unlimitedBudget: e.target.checked })} disabled={readOnly} label="No limit" />
              </div>
            </Field>
            <Field label="Plays per customer" help="Across every link they get for this campaign." error={err('max_plays_per_contact')}>
              <Input value={d.maxPlays} onChange={(e) => set({ maxPlays: e.target.value })} inputMode="numeric" disabled={readOnly} className="tabular-nums" />
            </Field>
            <Field label="Opens" help="Dhaka time. Empty: as soon as you start it." error={err('starts_at')}>
              <Input type="datetime-local" value={d.startsAt} onChange={(e) => set({ startsAt: e.target.value })} disabled={readOnly} />
            </Field>
            <Field label="Closes" help="Dhaka time. Empty: runs until you end it." error={err('ends_at')}>
              <Input type="datetime-local" value={d.endsAt} onChange={(e) => set({ endsAt: e.target.value })} disabled={readOnly} />
            </Field>
          </CardBody>
        </Section>

        <Section title="Who can play" description="Checked when a link is sent and again on every play.">
          <CardBody className="flex flex-col gap-4">
            <label className="flex items-start justify-between gap-4">
              <span className="flex flex-col">
                <span className="text-sm font-medium text-fg">New customers only</span>
                <span className="text-xs text-fg-muted">Customers who have already bought from you cannot play.</span>
              </span>
              <Switch checked={d.newCustomersOnly} onCheckedChange={(v) => set({ newCustomersOnly: v })} disabled={readOnly} tone="product" aria-label="New customers only" />
            </label>
            <Field label="Customer tags" help="Only customers with at least one of these tags can play. Empty: everyone." error={err('eligibility')}>
              <TagInput value={d.tags} onChange={(v) => set({ tags: v.map((t) => String(t).trim().toLowerCase().replace(/\s+/g, '-')).filter(Boolean) })} disabled={readOnly} placeholder="vip, eid-buyer" />
            </Field>
            {d.segmentId ? (
              <p className="flex items-start gap-2 text-xs text-fg-subtle">
                <Info className="mt-px size-3.5 shrink-0" aria-hidden="true" />
                This campaign targets a customer segment ({d.segmentId.slice(0, 8)}). It is kept as set; segment rules are applied when the customer list supports them.
              </p>
            ) : null}
          </CardBody>
        </Section>

        <Section title="Game page" description="Your brand on the page customers open from the link. Empty fields use owletly's defaults.">
          <CardBody className="grid gap-4 sm:grid-cols-2">
            <Field label="Shop name" error={err('theme.brand_name')} className="sm:col-span-2">
              <Input value={d.theme.brand_name ?? ''} onChange={(e) => setTheme({ brand_name: e.target.value })} placeholder="Dhaka Threads" disabled={readOnly} />
            </Field>
            <Field label="Headline" error={err('theme.title')}>
              <Input value={d.theme.title ?? ''} onChange={(e) => setTheme({ title: e.target.value })} placeholder="Spin and win" disabled={readOnly} />
            </Field>
            <Field label="Bangla headline" error={err('theme.title_bn')}>
              <Input value={d.theme.title_bn ?? ''} onChange={(e) => setTheme({ title_bn: e.target.value })} placeholder="স্পিন করুন, জিতুন" lang="bn" className="text-[14px]" disabled={readOnly} />
            </Field>
            <Field label="Line under the headline" error={err('theme.subtitle')}>
              <Input value={d.theme.subtitle ?? ''} onChange={(e) => setTheme({ subtitle: e.target.value })} placeholder="One spin per customer" disabled={readOnly} />
            </Field>
            <Field label="Bangla line" error={err('theme.subtitle_bn')}>
              <Input value={d.theme.subtitle_bn ?? ''} onChange={(e) => setTheme({ subtitle_bn: e.target.value })} lang="bn" className="text-[14px]" disabled={readOnly} />
            </Field>
            <Field label="Button" error={err('theme.cta_label')}>
              <Input value={d.theme.cta_label ?? ''} onChange={(e) => setTheme({ cta_label: e.target.value })} placeholder="Spin!" disabled={readOnly} />
            </Field>
            <Field label="Bangla button" error={err('theme.cta_label_bn')}>
              <Input value={d.theme.cta_label_bn ?? ''} onChange={(e) => setTheme({ cta_label_bn: e.target.value })} placeholder="ঘুরান!" lang="bn" className="text-[14px]" disabled={readOnly} />
            </Field>
            <ColorField label="Button and hub colour" value={d.theme.primary} onChange={(v) => setTheme({ primary: v })} disabled={readOnly} error={err('theme.primary')} />
            <ColorField label="Scratch foil colour" value={d.theme.secondary} onChange={(v) => setTheme({ secondary: v })} disabled={readOnly} error={err('theme.secondary')} />
            <ColorField label="Background" value={d.theme.background} onChange={(v) => setTheme({ background: v })} disabled={readOnly} error={err('theme.background')} />
            <ColorField label="Text" value={d.theme.text} onChange={(v) => setTheme({ text: v })} disabled={readOnly} error={err('theme.text')} />
            {textContrast !== null && textContrast < 4.5 ? (
              <p className="flex items-start gap-2 text-xs text-degraded sm:col-span-2">
                <TriangleAlert className="mt-px size-3.5 shrink-0" aria-hidden="true" />
                Text on this background is hard to read ({textContrast.toFixed(1)}:1; aim for 4.5:1 or more). Customers on budget phones in daylight will struggle.
              </p>
            ) : null}
            {themePrimary && themeBg && contrast(themePrimary, themeBg) < 3 ? (
              <p className="flex items-start gap-2 text-xs text-degraded sm:col-span-2">
                <TriangleAlert className="mt-px size-3.5 shrink-0" aria-hidden="true" />
                The button colour barely stands out from the background ({contrast(themePrimary, themeBg).toFixed(1)}:1; aim for 3:1).
              </p>
            ) : null}
            <div className="flex flex-wrap gap-x-6 gap-y-2 sm:col-span-2">
              <Checkbox checked={d.theme.sound !== false} onChange={(e) => setTheme({ sound: e.target.checked })} disabled={readOnly} label="Sound effects" />
              <Checkbox checked={d.theme.confetti !== false} onChange={(e) => setTheme({ confetti: e.target.checked })} disabled={readOnly} label="Confetti on a win" />
            </div>
          </CardBody>
        </Section>

        {save.isError ? <ProblemNotice error={save.error} handledFields={handled} /> : null}
        {Object.keys(clientErrors).length ? (
          <p role="alert" className="text-sm text-down">
            Fix the highlighted fields, then save again.
          </p>
        ) : null}

        <div className="flex flex-wrap items-center justify-end gap-2 border-t border-line pt-4">
          <Link to={campaign ? `/play/campaigns/${campaign.id}` : '/play'} className={buttonClass({ variant: 'ghost' })}>
            Cancel
          </Link>
          <Button type="submit" variant="primary" className={PLAY_BUTTON} loading={save.isPending} disabled={readOnly}>
            {campaign ? 'Save changes' : 'Create campaign'}
          </Button>
        </div>
      </div>

      <aside className="flex min-w-0 flex-col gap-4 xl:sticky xl:top-[calc(var(--topbar-h)+16px)]" aria-label="Preview and odds">
        <Card className="p-4">
          <GamePreview kind={d.kind} theme={d.theme} prizes={preview} currency={currency} />
        </Card>
        <Card className="p-4">
          <h2 className="font-display text-sm font-medium text-fg">What a play costs</h2>
          <dl className="mt-3 grid grid-cols-2 gap-x-4 gap-y-3 text-sm">
            <div>
              <dt className="text-xs text-fg-subtle">Chance to win</dt>
              <dd className="text-lg font-semibold text-fg">{odds.totalWeight ? pct(odds.winChance) : '—'}</dd>
            </div>
            <div>
              <dt className="text-xs text-fg-subtle">Cost per play</dt>
              <dd className="text-lg font-semibold text-fg">
                <Money minor={Math.round(odds.costPerPlay / 100) * 100} currency={currency} fraction="auto" tabular={false} />
              </dd>
            </div>
            <div>
              <dt className="text-xs text-fg-subtle">1,000 plays cost about</dt>
              <dd className="font-medium text-fg">
                <Money minor={Math.round(odds.costPerPlay * 1000)} currency={currency} compact />
              </dd>
            </div>
            <div>
              <dt className="text-xs text-fg-subtle">The budget covers</dt>
              <dd className="font-medium text-fg">
                {budgetLeft === null ? 'Every play' : odds.costPerPlay > 0 ? `about ${Math.floor(budgetLeft / odds.costPerPlay).toLocaleString('en-IN')} plays` : 'Every play'}
              </dd>
            </div>
          </dl>
          <p className="mt-3 text-xs text-fg-subtle">
            Percent-off prizes are costed on a {settings.assumed_order_value_minor ? <Money minor={settings.assumed_order_value_minor} currency={currency} fraction="auto" /> : 'typical'} order and free delivery at{' '}
            <Money minor={settings.assumed_delivery_cost_minor} currency={currency} fraction="auto" />, your workspace's assumptions.
          </p>
        </Card>
      </aside>
    </form>
  )
}

export function Component() {
  const { campaignId } = useParams()
  const campaign = useCampaign(campaignId)
  const meta = useMeta()
  const creating = !campaignId
  if (creating) {
    return (
      <PlayPage title="New game campaign" crumbs={<CampaignsCrumb>New campaign</CampaignsCrumb>} nav={false}>
        {meta.isPending ? <Skeleton className="h-96 w-full" /> : <EditorForm campaign={null} meta={meta.data} />}
      </PlayPage>
    )
  }
  return (
    <PlayPage
      title={campaign.data ? `Edit: ${campaign.data.name}` : 'Edit campaign'}
      crumbs={<CampaignsCrumb>{campaign.data ? <Link to={`/play/campaigns/${campaign.data.id}`} className="hover:text-fg">{campaign.data.name}</Link> : 'Campaign'}</CampaignsCrumb>}
      meta={campaign.data ? <PhaseBadge phase={campaign.data.phase} /> : null}
      nav={false}
    >
      {campaign.isPending || meta.isPending ? (
        <div className="flex flex-col gap-4">
          <Skeleton className="h-40 w-full" />
          <Skeleton className="h-80 w-full" />
        </div>
      ) : campaign.isError ? (
        <ProblemNotice error={campaign.error} onRetry={() => void campaign.refetch()} />
      ) : (
        <EditorForm key={`${campaign.data.id}:${campaign.data.version}:${campaign.data.updated_at}`} campaign={campaign.data} meta={meta.data} />
      )}
    </PlayPage>
  )
}
