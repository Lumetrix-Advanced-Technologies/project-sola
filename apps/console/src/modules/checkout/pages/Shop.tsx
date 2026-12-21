import { useId, useState, type FormEvent } from 'react'
import { Link } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { ArrowLeft, CircleCheck, CircleDashed } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { checkout, checkoutKeys, POLICY_KINDS, type PolicyKind, type ShopPolicy, type ShopView } from '@owletly/sdk/modules/checkout'
import { shield, shieldKeys } from '@owletly/sdk/modules/shield'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { Badge, Button, Card, CardBody, CardHeader, Checkbox, DateTime, Field, Input, PageContainer, PageHeader, Select, Skeleton, Textarea, buttonClass, cn } from '@owletly/ui'
import { productStyle } from '../../../shell/productStyle'
import { ProblemNotice } from '../../closer/components/ProblemNotice'
import { PERM, usePermissions } from '../../closer/lib/permissions'
import { CHECKLIST_LABEL, IDENTITY_TYPES, POLICY_LABEL, blankWords, blanksIn, checklistSummary, inBangladesh, policyHelp, publishBlocker } from '../lib/shop'

/** shield owns the business identity number (one number for the advance-fee page and these pages, DCOG ৩.১.১২). */
const SHIELD_SETTINGS = 'shield.settings.manage'

/**
 * `/checkout/shop`: what the shop's checkout pages tell shoppers about the shop (BUG-0600, founders' default of
 * 2026-12-18 for Q73; SSLCommerz's website review). The merchant gives its legal name, address and contacts, its
 * registration number, and writes its terms, refund, privacy and delivery policies, or starts from a plain template
 * whose blanks it fills and whose text it confirms it reviewed. Nothing is filled in for it: the checklist says what is
 * missing, and in Bangladesh card payments through SSLCommerz wait until every item is done. Outside Bangladesh no
 * registration number is asked for (shield's identity types and the trade licence are Bangladesh's).
 */
export function Component() {
  const perms = usePermissions()
  const shop = useOwletlyQuery(checkoutKeys.shop(), (c, { signal }) => checkout.shop(c, { signal }))
  const canChange = perms.can(PERM.checkoutSettings)
  return (
    <div style={productStyle('keeper')}>
      <PageContainer>
        <PageHeader
          title="Shop details and policies"
          description="Shown at the foot of your checkout pages, so shoppers know who they buy from. Shoppers who pay online first tick a box agreeing to your terms, refund and privacy policies."
          actions={
            <Link to="/checkout" className={buttonClass({ variant: 'secondary' })}>
              <ArrowLeft className="size-4" aria-hidden="true" />
              Checkout links
            </Link>
          }
        />
        {shop.isError ? (
          <ProblemNotice error={shop.error} title="Your shop details did not load" onRetry={() => void shop.refetch()} />
        ) : !shop.data ? (
          <div className="flex flex-col gap-4">
            <Skeleton className="h-40" />
            <Skeleton className="h-64" />
          </div>
        ) : (
          <div className="flex flex-col gap-6">
            <Checklist view={shop.data} />
            <DetailsCard key={detailsKey(shop.data)} view={shop.data} canChange={canChange} />
            {inBangladesh(shop.data) ? <IdentityCard key={JSON.stringify(shop.data.identity)} view={shop.data} canChange={perms.can(SHIELD_SETTINGS)} /> : null}
            <section aria-labelledby="policies-h" className="flex flex-col gap-4">
              <h2 id="policies-h" className="font-display text-lg font-medium text-fg">
                Your policies
              </h2>
              {POLICY_KINDS.map((k) => {
                const published = shop.data.policies.find((p) => p.kind === k)
                return <PolicyCard key={`${k}:${published?.version ?? 0}`} kind={k} published={published} canChange={canChange} bangladesh={inBangladesh(shop.data)} />
              })}
            </section>
            {!canChange ? <p className="text-xs text-fg-subtle">Only the owner, admins and sales staff can change these.</p> : null}
          </div>
        )}
      </PageContainer>
    </div>
  )
}

/** The form starts again from what was saved (not on every save of the same values: "Saved." stays). */
function detailsKey(v: ShopView): string {
  const d = v.details
  return [d.legal_name, d.address, d.phone, d.email].join('\u0000')
}

function Checklist({ view }: { view: ShopView }) {
  const { done, total } = checklistSummary(view)
  return (
    <Card>
      <CardHeader
        title="Setup checklist"
        description={
          view.complete
            ? 'Everything is on your checkout pages.'
            : view.card_needs_complete
              ? 'Card payments through SSLCommerz are offered on your checkout pages only once every item is done (SSLCommerz’s website review asks for all of them).'
              : 'Add what is missing so shoppers know who they buy from.'
        }
        actions={<Badge tone={view.complete ? 'ok' : 'degraded'}>{`${done} of ${total} done`}</Badge>}
      />
      <CardBody>
        <ul className="grid gap-x-6 gap-y-2 text-sm sm:grid-cols-2">
          {view.checklist.map((c) => (
            <li key={c.key} className="flex items-center gap-2">
              {c.done ? <CircleCheck className="size-4 shrink-0 text-ok" aria-hidden="true" /> : <CircleDashed className="size-4 shrink-0 text-fg-subtle" aria-hidden="true" />}
              <span className={c.done ? 'text-fg' : 'text-fg-muted'}>{CHECKLIST_LABEL[c.key] ?? c.key}</span>
              <span className="sr-only">{c.done ? '(done)' : '(missing)'}</span>
            </li>
          ))}
        </ul>
      </CardBody>
    </Card>
  )
}

/** The field errors of a refused save, by field. */
function fieldErrors(e: unknown): Record<string, string> {
  const out: Record<string, string> = {}
  if (e instanceof ProblemError) for (const f of e.errors) if (f.field && !out[f.field]) out[f.field] = f.message || f.code
  return out
}

function DetailsCard({ view, canChange }: { view: ShopView; canChange: boolean }) {
  const qc = useQueryClient()
  const [d, setD] = useState(() => ({ legal_name: view.details.legal_name, address: view.details.address, phone: view.details.phone, email: view.details.email }))
  const save = useOwletlyMutation((c, input: typeof d) => checkout.updateShopDetails(c, input), {
    onSuccess: (v) => {
      qc.setQueryData(checkoutKeys.shop(), v)
      // the templates carry these details: one loaded before the save would publish the old name or contact
      for (const lang of ['en', 'bn'] as const) void qc.invalidateQueries({ queryKey: checkoutKeys.shopTemplates(lang) })
    },
  })
  const errs = fieldErrors(save.error)
  const set = (k: keyof typeof d, v: string) => setD((x) => ({ ...x, [k]: v }))
  const onSubmit = (e: FormEvent) => {
    e.preventDefault()
    save.mutate(d)
  }
  return (
    <Card>
      <CardHeader title="Who sells" description={`Your pages show “${view.seller_name || 'your shop'}” at the top; these details sit at the foot, exactly as you write them.`} />
      <CardBody>
        <form onSubmit={onSubmit} className="flex flex-col gap-4" noValidate>
          <div className="grid gap-4 sm:grid-cols-2">
            <Field label="Legal name of the business" error={errs.legal_name}>
              <Input value={d.legal_name} onChange={(e) => set('legal_name', e.target.value)} maxLength={200} disabled={!canChange} />
            </Field>
            <Field label="Phone number for shoppers" error={errs.phone}>
              <Input type="tel" value={d.phone} onChange={(e) => set('phone', e.target.value)} maxLength={40} disabled={!canChange} />
            </Field>
            <Field label="E-mail address for shoppers" error={errs.email}>
              <Input type="email" value={d.email} onChange={(e) => set('email', e.target.value)} maxLength={254} disabled={!canChange} />
            </Field>
            <Field label="Business address" help={inBangladesh(view) ? 'As on your trade licence.' : 'Where your business is registered.'} error={errs.address}>
              <Textarea rows={2} value={d.address} onChange={(e) => set('address', e.target.value)} maxLength={400} disabled={!canChange} />
            </Field>
          </div>
          {save.error && !Object.keys(errs).length ? <ProblemNotice compact error={save.error} title="Could not save your details" /> : null}
          <div className="flex items-center gap-3">
            <Button type="submit" variant="primary" loading={save.isPending} disabled={!canChange}>
              Save details
            </Button>
            {save.isSuccess && !save.isPending ? (
              <span role="status" className="text-sm text-fg-muted">
                Saved.
              </span>
            ) : null}
          </div>
        </form>
      </CardBody>
    </Card>
  )
}

function IdentityCard({ view, canChange }: { view: ShopView; canChange: boolean }) {
  const qc = useQueryClient()
  const [type, setType] = useState(view.identity.type || 'trade_licence')
  const [number, setNumber] = useState(view.identity.number)
  const save = useOwletlyMutation(
    (c, input: { merchant_identity_type: string; merchant_identity_number: string }) =>
      shield.updateSettings(c, input as Parameters<typeof shield.updateSettings>[1]),
    {
      onSuccess: () => {
        void qc.invalidateQueries({ queryKey: checkoutKeys.shop() })
        void qc.invalidateQueries({ queryKey: shieldKeys.settings() })
      },
    },
  )
  const errs = fieldErrors(save.error)
  return (
    <Card>
      <CardHeader
        title="Registration number"
        description="Bangladeshi online sellers show one: a trade licence, TIN, BIN, UBID, DBID or PRA number. The same number appears on your advance payment page."
      />
      <CardBody>
        <form
          noValidate
          className="flex flex-col gap-4"
          onSubmit={(e) => {
            e.preventDefault()
            save.mutate({ merchant_identity_type: number.trim() ? type : '', merchant_identity_number: number.trim() })
          }}
        >
          <div className="grid gap-4 sm:grid-cols-[minmax(0,14rem)_minmax(0,1fr)]">
            <Field label="Kind of number">
              <Select value={type} onChange={(e) => setType(e.target.value)} options={[...IDENTITY_TYPES]} disabled={!canChange} />
            </Field>
            <Field label="Number" error={errs.merchant_identity_number}>
              <Input value={number} onChange={(e) => setNumber(e.target.value)} maxLength={40} disabled={!canChange} />
            </Field>
          </div>
          {save.error && !Object.keys(errs).length ? <ProblemNotice compact error={save.error} title="Could not save the number" /> : null}
          <div className="flex flex-wrap items-center gap-3">
            <Button type="submit" variant="primary" loading={save.isPending} disabled={!canChange}>
              Save number
            </Button>
            {!canChange ? <span className="text-xs text-fg-subtle">Only the owner and admins can change it.</span> : null}
          </div>
        </form>
      </CardBody>
    </Card>
  )
}

const BLOCKER_TEXT = {
  empty: 'Write the policy, or start from a template.',
  unchanged: 'This is the text on your pages now.',
  blanks: (n: number) => `Fill in the ${n} blank${n === 1 ? '' : 's'} marked [[…]] with your shop’s own facts.`,
  review: 'Tick the box to confirm you have read the text.',
}

function PolicyCard({ kind, published, canChange, bangladesh }: { kind: PolicyKind; published: ShopPolicy | undefined; canChange: boolean; bangladesh: boolean }) {
  const qc = useQueryClient()
  const id = useId()
  const [draft, setDraft] = useState(published?.body ?? '')
  const [source, setSource] = useState<'own' | 'template'>(published?.source ?? 'own')
  const [reviewed, setReviewed] = useState(false)
  // the blanks of the template the text started from: what is left of one (brackets partly deleted) still counts
  const [words, setWords] = useState<string[]>([])
  // always read again (staleTime 0): a template carries the shop's details as saved now, never a cached older copy
  const template = useOwletlyMutation(
    (c, lang: 'en' | 'bn') => qc.fetchQuery({ queryKey: checkoutKeys.shopTemplates(lang), queryFn: () => checkout.shopTemplates(c, lang), staleTime: 0 }),
    {
      onSuccess: (t) => {
        const body = t.templates.find((x) => x.kind === kind)?.body
        if (!body) return
        setDraft(body)
        setSource('template')
        setReviewed(false)
        setWords(blankWords(body))
      },
    },
  )
  const publish = useOwletlyMutation((c, input: { body: string; source: 'own' | 'template' }) => checkout.publishPolicy(c, kind, { ...input, reviewed: true }), {
    onSuccess: (v) => qc.setQueryData(checkoutKeys.shop(), v),
  })
  const withdraw = useOwletlyMutation((c) => checkout.withdrawPolicy(c, kind), { onSuccess: (v) => qc.setQueryData(checkoutKeys.shop(), v) })
  const blocker = publishBlocker(draft, published?.body, reviewed, words)
  const blanks = blanksIn(draft, words)
  const why = blocker === 'blanks' ? BLOCKER_TEXT.blanks(blanks) : blocker ? BLOCKER_TEXT[blocker] : ''
  const edited = draft.trim() !== (published?.body ?? '').trim()
  return (
    <Card role="region" aria-label={POLICY_LABEL[kind]}>
      <CardHeader
        title={POLICY_LABEL[kind]}
        description={policyHelp(kind, bangladesh)}
        actions={
          published ? (
            <Badge tone="ok">Published</Badge>
          ) : (
            <Badge tone="degraded">Not published</Badge>
          )
        }
      />
      <CardBody className="flex flex-col gap-3">
        {published ? (
          <p className="text-xs text-fg-subtle">
            Version {published.version}, published <DateTime value={published.published_at} format="relative" />
            {published.source === 'template' ? ', started from the template' : ''}.
          </p>
        ) : (
          <p className="text-xs text-fg-subtle">Shoppers do not see this policy yet.</p>
        )}
        <Field label={`${POLICY_LABEL[kind]} text`} help="Plain text. Leave an empty line between paragraphs.">
          <Textarea
            rows={8}
            value={draft}
            onChange={(e) => setDraft(e.target.value)}
            maxLength={20000}
            disabled={!canChange}
            aria-describedby={why ? `${id}-why` : undefined}
            className="font-sans text-sm"
          />
        </Field>
        <div className="flex flex-wrap items-center gap-2 text-sm">
          <span className="text-fg-muted">Start from a plain template:</span>
          <Button size="sm" variant="secondary" onClick={() => template.mutate('en')} loading={template.isPending && template.variables === 'en'} disabled={!canChange || template.isPending}>
            English
          </Button>
          <Button size="sm" variant="secondary" onClick={() => template.mutate('bn')} loading={template.isPending && template.variables === 'bn'} disabled={!canChange || template.isPending}>
            বাংলা
          </Button>
          {edited && published ? (
            <Button
              size="sm"
              variant="ghost"
              onClick={() => {
                setDraft(published.body)
                setSource(published.source)
                setReviewed(false)
              }}
              disabled={!canChange}
            >
              Discard changes
            </Button>
          ) : null}
        </div>
        {source === 'template' && edited ? (
          <p className="text-xs text-fg-subtle">A template is only a start: it is not legal advice. Change anything that is not how your shop works.</p>
        ) : null}
        <Checkbox
          label="I have read this text, and it is my shop’s policy."
          checked={reviewed}
          onChange={(e) => setReviewed(e.currentTarget.checked)}
          disabled={!canChange || !edited}
        />
        {why && edited ? (
          <p id={`${id}-why`} className={cn('text-xs', blocker === 'blanks' ? 'font-medium text-degraded' : 'text-fg-subtle')}>
            {why}
          </p>
        ) : null}
        {template.error ? <ProblemNotice compact error={template.error} title="The template did not load" /> : null}
        {publish.error ? <ProblemNotice compact error={publish.error} title="Could not publish the policy" /> : null}
        {withdraw.error ? <ProblemNotice compact error={withdraw.error} title="Could not take the policy off your pages" /> : null}
        <div className="flex flex-wrap items-center gap-2">
          <Button variant="primary" onClick={() => publish.mutate({ body: draft, source })} loading={publish.isPending} disabled={!canChange || Boolean(blocker)}>
            {published ? 'Publish changes' : 'Publish'}
          </Button>
          {published ? (
            <Button variant="ghost" onClick={() => withdraw.mutate()} loading={withdraw.isPending} disabled={!canChange}>
              Take off my pages
            </Button>
          ) : null}
        </div>
      </CardBody>
    </Card>
  )
}
