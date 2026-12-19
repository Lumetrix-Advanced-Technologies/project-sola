import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { actionCalls, fakeCore, opsAction, opsMe, renderOps, stubDialogs, type Handler } from '../test/alphaHarness'
import { CATALOG, PRICING, publishedOf } from '../test/fixtures'
import { parsePricingSetting, type PricingV2 } from '../lib/pricingV2'
import { PricingPage } from './pricing/PricingPage'
import { BillingDeskPage } from './billing/BillingDeskPage'
import { FeedbackPage } from './feedback/FeedbackPage'
import { MonthEndPanel } from '../components/MonthEndPanel'
import { TaxRateSchedule } from '../components/TaxRateSchedule'

const ALL = ['ops.action.run', 'ops.settings.read', 'ops.settings.write', 'ops.incident.read', 'ops.incident.manage', 'ops.audit.read', 'ops.tenant.read']
const T1 = '01a23fac-20e0-75a0-95ff-467ed45a9cf0'
const T2 = '01a23fac-20e0-75a0-95ff-467ed45a9cf1'
const NOW = new Date('2026-12-08T06:00:00Z')

const tenants: Handler = ({ path }) =>
  path === '/ops/v1/tenants'
    ? {
        body: {
          data: [
            { id: T1, slug: 'dhaka-threads', name: 'Dhaka Threads Ltd.' },
            { id: T2, slug: 'bad-bin', name: 'Bad BIN Traders' },
          ],
          next_cursor: null,
        },
      }
    : undefined
const noAudit: Handler = ({ path }) => (path === '/ops/v1/audit' ? { body: { data: [], next_cursor: null } } : undefined)

beforeEach(stubDialogs)
afterEach(() => vi.unstubAllGlobals())

// ── Pricing (P2a/P2b: proposal prices, audited, founders' approval) ─────────────────────────────

function billingSettings(catalog: Record<string, unknown>, pricing: Record<string, unknown> | null = PRICING): Handler {
  const values = pricing ? { catalog, pricing } : { catalog }
  return ({ path, method, body }) => {
    if (path !== '/ops/v1/modules/billing/settings') return undefined
    if (method === 'PATCH') return { body: { module_id: 'billing', effective: (body as { values: unknown }).values, global_meta: { exists: true, version: 5 } } }
    return { body: { module_id: 'billing', tenant_id: null, schema: { type: 'object' }, defaults: {}, global: values, tenant: null, effective: values, global_meta: { exists: true, version: 4 }, tenant_meta: { exists: false, version: 0 }, secrets: [], secret_paths: [], tenant_overrides: 0, global_only: true } }
  }
}
const patches = (calls: ReturnType<typeof fakeCore>['calls']) => calls.filter((c) => c.method === 'PATCH' && c.path === '/ops/v1/modules/billing/settings')
type Saved = { values: { catalog: typeof CATALOG & { approved_by?: string; approved_on?: string; modules: Array<{ code: string; prices?: Record<string, number> }> } }; reason: string; expected_version: number }

describe('ops → Pricing, module prices (v1)', () => {
  it('shows the proposal per currency; free modules have no price and coming-soon modules are marked', async () => {
    const core = fakeCore([opsMe(ALL), billingSettings(CATALOG), noAudit])
    renderOps(<PricingPage />, { core, path: '/pricing?tab=modules' })
    // N-06: the v1 catalogue is the legacy one, superseded by plans and tokens (v2.2); its prices were never approved
    expect(await screen.findByText('Legacy (v1), not approved')).toBeInTheDocument()
    expect(screen.getByText(/superseded by plans and tokens/)).toBeInTheDocument()
    expect(screen.queryByText(/until the founders approve pricing v2/)).toBeNull()
    const modules = screen.getAllByRole('table')[0]!
    expect(within(modules).getByRole('columnheader', { name: 'BDT a month' })).toBeInTheDocument()
    expect(within(modules).getByRole('columnheader', { name: 'AUD a month' })).toBeInTheDocument()
    expect(within(modules).getAllByText('Free')).toHaveLength(3)
    expect(within(modules).getByText('Coming soon')).toBeInTheDocument()
    expect(screen.getByLabelText('owlKEEPER Checkout in BDT a month')).toHaveValue('990')
    expect(screen.getByLabelText('owlKEEPER Checkout in USD a month')).toHaveValue('12')
  })

  it('saves an edited price as an audited settings write with the reason and the version read', async () => {
    const user = userEvent.setup()
    const core = fakeCore([opsMe(ALL), billingSettings(CATALOG), noAudit])
    renderOps(<PricingPage />, { core, path: '/pricing?tab=modules' })
    const input = await screen.findByLabelText('owlKEEPER Checkout in BDT a month')
    await waitFor(() => expect(input).toBeEnabled())
    await user.clear(input)
    await user.type(input, '1190')
    expect(screen.getByText('1 price changed, not saved.')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Save prices…' }))
    const dlg = await screen.findByRole('dialog', { name: 'Save the new prices?' })
    expect(within(within(dlg).getByRole('list', { name: 'Price changes' })).getByText(/owlKEEPER Checkout/)).toBeInTheDocument()
    await user.click(within(dlg).getByRole('button', { name: 'Save prices' }))
    expect(await within(dlg).findByText(/Give a reason/)).toBeInTheDocument()
    expect(patches(core.calls)).toHaveLength(0)
    await user.type(within(dlg).getByLabelText(/^Reason/), 'D-1120 checkout repriced')
    await user.click(within(dlg).getByRole('button', { name: 'Save prices' }))
    await waitFor(() => expect(patches(core.calls)).toHaveLength(1))
    const sent = patches(core.calls)[0]!.body as Saved
    expect(sent.reason).toBe('D-1120 checkout repriced')
    expect(sent.expected_version).toBe(4)
    expect(sent.values.catalog.status).toBe('proposal')
    expect(sent.values.catalog.modules.find((m) => m.code === 'checkout')?.prices).toEqual({ BDT: 119_000, USD: 1_200, AUD: 1_900 })
    // the arrays are sent whole (they replace the stored ones)
    expect(sent.values.catalog.modules).toHaveLength(CATALOG.modules.length)
  })

  it('a price edit on an approved catalogue makes it a proposal again unless the founders’ approval is recorded with it', async () => {
    const user = userEvent.setup()
    const approved = { ...CATALOG, status: 'approved', approved_by: 'Founders (A, B)', approved_on: '2026-12-07' }
    const core = fakeCore([opsMe(ALL), billingSettings(approved), noAudit])
    renderOps(<PricingPage />, { core, path: '/pricing?tab=modules' })
    expect(await screen.findByText('Approved by the founders')).toBeInTheDocument()
    expect(screen.getByText('Founders (A, B), 2026-12-07')).toBeInTheDocument()
    const input = screen.getByLabelText('owlERP Shield in AUD a month')
    await waitFor(() => expect(input).toBeEnabled())
    await user.clear(input)
    await user.type(input, '45')
    expect(screen.getByText(/Saving makes the catalogue a proposal again/)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Save prices…' }))
    const dlg = await screen.findByRole('dialog', { name: 'Save the new prices?' })
    await user.type(within(dlg).getByLabelText(/^Reason/), 'AUD shield adjusted')
    await user.click(within(dlg).getByRole('button', { name: 'Save prices' }))
    await waitFor(() => expect(patches(core.calls)).toHaveLength(1))
    const sent = (patches(core.calls)[0]!.body as Saved).values.catalog
    expect(sent).toMatchObject({ status: 'proposal', approved_by: '', approved_on: '' })
    expect(sent.modules.find((m) => m.code === 'shield')?.prices?.AUD).toBe(4_500)
  })

  // BUG-0985: the approved branch still said owletly.com/pricing shows the v1 prices as final, and the page header that
  // every catalogue is engineering's proposal, although the site has shown plans and tokens (v2.2, approved) since N-06
  it('an approved v1 catalogue says the console quotes it and the public page shows plans and tokens, not these', async () => {
    const approved = { ...CATALOG, status: 'approved', approved_by: 'Founders (A, B)', approved_on: '2026-12-07' }
    const core = fakeCore([opsMe(ALL), billingSettings(approved), noAudit])
    renderOps(<PricingPage />, { core, path: '/pricing?tab=modules' })
    expect(await screen.findByText('Approved by the founders')).toBeInTheDocument()
    expect(screen.getByText(/The founders approved these v1 prices: the console quotes them without the “proposed” mark\. owletly\.com\/pricing shows plans and tokens, not these\./)).toBeInTheDocument()
    expect(screen.queryByText(/shows them as final/)).toBeNull()
    expect(screen.queryByText(/Engineering’s prices stay a proposal/)).toBeNull()
    expect(screen.getByText(/each catalogue says whether it is approved/)).toBeInTheDocument()
  })

  // BUG-0985 (review): the v1 save dialog, opened by the status card, still said the public page shows the saved prices at
  // its next build, and that marking them a proposal makes it show them as proposed and stop being indexed
  it('the v1 save, approval and proposal dialogs never say the public page shows, marks or indexes these prices', async () => {
    const user = userEvent.setup()
    const stale = /next build|indexed|public pricing page/
    const expectNoPublicClaim = (dlg: HTMLElement) => {
      expect(within(dlg).getByText(/owletly\.com\/pricing shows plans and tokens, not these/)).toBeInTheDocument()
      expect(dlg.textContent).not.toMatch(stale)
    }
    const approved = { ...CATALOG, status: 'approved', approved_by: 'Founders (A, B)', approved_on: '2026-12-07' }
    renderOps(<PricingPage />, { core: fakeCore([opsMe(ALL), billingSettings(approved), noAudit]), path: '/pricing?tab=modules' })
    await user.click(await screen.findByRole('button', { name: 'Mark as a proposal…' }))
    const proposal = await screen.findByRole('dialog', { name: 'Mark the catalogue as a proposal again?' })
    expectNoPublicClaim(proposal)
    expect(within(proposal).getByText(/The console marks these v1 prices as subject to change again/)).toBeInTheDocument()
    cleanup()

    renderOps(<PricingPage />, { core: fakeCore([opsMe(ALL), billingSettings(CATALOG), noAudit]), path: '/pricing?tab=modules' })
    await user.click(await screen.findByRole('button', { name: 'Record the founders’ approval…' }))
    const approval = await screen.findByRole('dialog', { name: 'Record the founders’ approval' })
    expectNoPublicClaim(approval)
    expect(within(approval).getByText(/apply to new module selections and to renewals of workspaces that pay per module/)).toBeInTheDocument()
    cleanup()

    renderOps(<PricingPage />, { core: fakeCore([opsMe(ALL), billingSettings(CATALOG), noAudit]), path: '/pricing?tab=modules' })
    const input = await screen.findByLabelText('owlKEEPER Checkout in BDT a month')
    await waitFor(() => expect(input).toBeEnabled())
    await user.clear(input)
    await user.type(input, '1190')
    await user.click(screen.getByRole('button', { name: 'Save prices…' }))
    expectNoPublicClaim(await screen.findByRole('dialog', { name: 'Save the new prices?' }))
  })

  it('records the founders’ approval: who and when are required', async () => {
    const user = userEvent.setup()
    const core = fakeCore([opsMe(ALL), billingSettings(CATALOG), noAudit])
    renderOps(<PricingPage />, { core, path: '/pricing?tab=modules' })
    await user.click(await screen.findByRole('button', { name: 'Record the founders’ approval…' }))
    const dlg = await screen.findByRole('dialog', { name: 'Record the founders’ approval' })
    await user.type(within(dlg).getByLabelText(/^Reason/), 'Founders approved the list')
    await user.click(within(dlg).getByRole('button', { name: 'Record approval' }))
    expect(await within(dlg).findByText(/Name who approved the prices/)).toBeInTheDocument()
    await user.type(within(dlg).getByLabelText(/^Approved by/), 'Founders (A, B)')
    await user.clear(within(dlg).getByLabelText(/^Approved on/))
    await user.type(within(dlg).getByLabelText(/^Approved on/), '2026-12-08')
    await user.click(within(dlg).getByRole('button', { name: 'Record approval' }))
    await waitFor(() => expect(patches(core.calls)).toHaveLength(1))
    expect((patches(core.calls)[0]!.body as Saved).values.catalog).toMatchObject({ status: 'approved', approved_by: 'Founders (A, B)', approved_on: '2026-12-08' })
  })

  it('refuses a bundle priced above its modules’ sum and an unreadable price, before saving', async () => {
    const user = userEvent.setup()
    const core = fakeCore([opsMe(ALL), billingSettings(CATALOG), noAudit])
    renderOps(<PricingPage />, { core, path: '/pricing?tab=modules' })
    const bundle = await screen.findByLabelText('Social seller in BDT a month')
    await waitFor(() => expect(bundle).toBeEnabled())
    await user.clear(bundle)
    await user.type(bundle, '6000')
    expect(await screen.findByText(/At most its modules’ sum/)).toBeInTheDocument()
    const price = screen.getByLabelText('owlERP Shield in USD a month')
    await user.clear(price)
    await user.type(price, '25,5x')
    expect(screen.getByText('Type an amount like 1490 or 19.50.')).toBeInTheDocument()
    expect(screen.getByText('Fix the marked prices to save.')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Save prices…' })).toBeDisabled()
  })

  it('a read-only operator sees the prices but cannot change them', async () => {
    const core = fakeCore([opsMe(['ops.settings.read']), billingSettings(CATALOG), noAudit])
    renderOps(<PricingPage />, { core, path: '/pricing?tab=modules' })
    expect(await screen.findByLabelText('owlKEEPER Checkout in BDT a month')).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Record the founders’ approval…' })).toBeDisabled()
  })

  it('says so when per-module billing is not configured', async () => {
    const core = fakeCore([opsMe(ALL), billingSettings({ ...CATALOG, modules: [] }), noAudit])
    renderOps(<PricingPage />, { core, path: '/pricing?tab=modules' })
    expect(await screen.findByText(/Per-module billing is not configured/)).toBeInTheDocument()
  })
})

// ── Pricing v2 (ADR-0027: tiers, packs, actions; founders D-1121, D-1124) ─────────────────────────
type SavedV2 = { values: { pricing: PricingV2 }; reason: string; expected_version: number }
const v2 = parsePricingSetting({ pricing: PRICING })!

describe('ops → Pricing, plans and tokens (v2)', () => {
  it('opens on the v2 prices: each product’s tiers per currency, Free start and Pay as you go at no fee, packs, bundles and action tokens', async () => {
    const core = fakeCore([opsMe(ALL), billingSettings(CATALOG), noAudit])
    renderOps(<PricingPage published={publishedOf(v2)} />, { core, path: '/pricing' })
    expect(await screen.findByRole('tab', { name: 'Plans and tokens', selected: true })).toBeInTheDocument()
    expect(await screen.findByText('Proposal, not approved')).toBeInTheDocument()
    const keeper = screen.getByRole('table', { name: 'owlKEEPER tiers' })
    expect(within(keeper).getAllByText('No fee')).toHaveLength(6) // Free start and Pay as you go, three currencies each
    expect(within(keeper).getByText('1,500 once')).toBeInTheDocument()
    expect(screen.getByLabelText('owlKEEPER Keeper in BDT a month')).toHaveValue('1290')
    expect(screen.getByLabelText('owlKEEPER Keeper tokens a month')).toHaveValue('16500')
    expect(screen.getByLabelText('1,000-token pack in AUD')).toHaveValue('4.50')
    expect(screen.getByLabelText('Owletly Business in USD a month')).toHaveValue('45')
    expect(screen.getByLabelText('AI chat tokens')).toHaveValue('15')
    // 2026-12-12: the auto-reply (3) and the AI chat it is replaced by, per customer conversation; no Zatiq anchor
    expect(screen.getByLabelText('Auto-reply tokens')).toHaveValue('3')
    const actions = screen.getByRole('table', { name: 'Metered actions' })
    expect(within(actions).getByText('replaces Auto-reply in the same conversation')).toBeInTheDocument()
    expect(within(actions).getAllByText('per customer conversation')).toHaveLength(2)
    expect(screen.getByLabelText('SMS tokens')).toHaveValue('8')
    expect(document.body.textContent).not.toMatch(/Zatiq/)
    // the plan's tokens are dearer than the biggest pack's but it sells features: a warning, not a refusal
    expect(within(screen.getByRole('table', { name: 'owlERP tiers' })).getAllByText(/its fee also pays for features/).length).toBeGreaterThan(0)
  })

  it('saves edited prices and tokens as one audited write of the whole pricing setting, with the reason and the version read', async () => {
    const user = userEvent.setup()
    const core = fakeCore([opsMe(ALL), billingSettings(CATALOG), noAudit])
    renderOps(<PricingPage published={publishedOf(v2)} />, { core, path: '/pricing' })
    const keeper = await screen.findByLabelText('owlKEEPER Keeper in BDT a month')
    await waitFor(() => expect(keeper).toBeEnabled())
    await user.clear(keeper)
    await user.type(keeper, '1390')
    const chat = screen.getByLabelText('AI chat tokens')
    await user.clear(chat)
    await user.type(chat, '12')
    expect(screen.getByText('2 values changed, not saved.')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Save pricing…' }))
    const dlg = await screen.findByRole('dialog', { name: 'Save pricing v2?' })
    const list = within(dlg).getByRole('list', { name: 'Pricing changes' })
    expect(within(list).getByText(/15 → 12 tokens/)).toBeInTheDocument()
    await user.click(within(dlg).getByRole('button', { name: 'Save pricing' }))
    expect(await within(dlg).findByText(/Give a reason/)).toBeInTheDocument()
    await user.type(within(dlg).getByLabelText(/^Reason/), 'D-1121 price review')
    await user.click(within(dlg).getByRole('button', { name: 'Save pricing' }))
    await waitFor(() => expect(patches(core.calls)).toHaveLength(1))
    const sent = patches(core.calls)[0]!.body as SavedV2
    expect(sent.reason).toBe('D-1121 price review')
    expect(sent.expected_version).toBe(4)
    expect(Object.keys(sent.values)).toEqual(['pricing'])
    expect(sent.values.pricing.status).toBe('proposal')
    expect(sent.values.pricing.products[0]!.tiers.find((t) => t.code === 'keeper')!.prices).toEqual({ BDT: 139_000, USD: 2_900, AUD: 4_500 })
    expect(sent.values.pricing.actions.find((a) => a.code === 'ai_chat')!.tokens).toBe(12)
    // fields the page does not edit are sent as read
    expect((sent.values.pricing as Record<string, unknown>).buckets).toEqual(PRICING.buckets)
  })

  it('refuses a bundle above its plans and an unreadable price before saving; records the founders’ approval', async () => {
    const user = userEvent.setup()
    const core = fakeCore([opsMe(ALL), billingSettings(CATALOG), noAudit])
    renderOps(<PricingPage published={publishedOf(v2)} />, { core, path: '/pricing' })
    const bundle = await screen.findByLabelText('Owletly Business in BDT a month')
    await waitFor(() => expect(bundle).toBeEnabled())
    await user.clear(bundle)
    await user.type(bundle, '2500')
    expect(await screen.findByText(/At most its plans’ sum/)).toBeInTheDocument()
    expect(screen.getByText('Fix the marked values to save.')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Save pricing…' })).toBeDisabled()
    await user.click(screen.getByRole('button', { name: 'Discard' }))
    await user.click(screen.getByRole('button', { name: 'Record the founders’ approval…' }))
    const dlg = await screen.findByRole('dialog', { name: 'Record the founders’ approval of pricing v2' })
    await user.type(within(dlg).getByLabelText(/^Reason/), 'Founders approved v2')
    await user.type(within(dlg).getByLabelText(/^Approved by/), 'Founders (A, B)')
    await user.clear(within(dlg).getByLabelText(/^Approved on/))
    await user.type(within(dlg).getByLabelText(/^Approved on/), '2026-12-12')
    await user.click(within(dlg).getByRole('button', { name: 'Record approval' }))
    await waitFor(() => expect(patches(core.calls)).toHaveLength(1))
    expect((patches(core.calls)[0]!.body as SavedV2).values.pricing).toMatchObject({ status: 'approved', approved_by: 'Founders (A, B)', approved_on: '2026-12-12' })
  })

  it('a read-only operator sees the prices but cannot change them; not configured says so', async () => {
    const core = fakeCore([opsMe(['ops.settings.read']), billingSettings(CATALOG), noAudit])
    renderOps(<PricingPage published={publishedOf(v2)} />, { core, path: '/pricing' })
    expect(await screen.findByLabelText('owlKEEPER Keeper in BDT a month')).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Record the founders’ approval…' })).toBeDisabled()
    cleanup()
    renderOps(<PricingPage />, { core: fakeCore([opsMe(ALL), billingSettings(CATALOG, null), noAudit]), path: '/pricing' })
    expect(await screen.findByText(/Pricing v2 is not configured/)).toBeInTheDocument()
  })

  // Review 2 (S3): owletly.com/pricing is pre-rendered from a committed snapshot when the site is released, so it can be
  // behind what ops approved; the card says how.
  it('says owletly.com/pricing follows a released snapshot, not these prices, and lists what it still shows differently', async () => {
    const approved = { ...PRICING, status: 'approved', approved_by: 'Founders (A, B)', approved_on: '2026-12-12' }
    const page = publishedOf({ ...v2, packs: v2.packs.map((k) => (k.code === 'pack_1k' ? { ...k, prices: { ...k.prices, BDT: 12_000 } } : k)) })
    const core = fakeCore([opsMe(ALL), billingSettings(CATALOG, approved), noAudit])
    renderOps(<PricingPage published={page} />, { core, path: '/pricing' })
    expect(await screen.findByText('Approved by the founders')).toBeInTheDocument()
    const card = screen.getByRole('region', { name: 'owletly.com/pricing' })
    expect(within(card).getByText('Behind these prices')).toBeInTheDocument()
    expect(within(card).getByText(/and shows the prices as proposed and is not indexed/)).toBeInTheDocument()
    expect(within(card).getByText(/^1,000-token pack \(BDT\): .*120 on the page, .*100 here\.$/)).toBeInTheDocument()
    expect(within(card).getByText(/Approval: the page still shows the prices as proposed/)).toBeInTheDocument()
    expect(within(card).getByText(/pricing:snapshot/)).toBeInTheDocument()
    cleanup()
    renderOps(<PricingPage published={publishedOf(v2)} />, { core: fakeCore([opsMe(ALL), billingSettings(CATALOG), noAudit]), path: '/pricing' })
    expect(within(await screen.findByRole('region', { name: 'owletly.com/pricing' })).getByText('Matches these prices')).toBeInTheDocument()
    cleanup()
    renderOps(<PricingPage published={null} />, { core: fakeCore([opsMe(ALL), billingSettings(CATALOG), noAudit]), path: '/pricing' })
    expect(within(await screen.findByRole('region', { name: 'owletly.com/pricing' })).getByText('Snapshot unreadable')).toBeInTheDocument()
  })
})

// ── Billing desk (P2u withholding, P2c refunds) ───────────────────────────────────────────────

const WITHHOLDING = {
  reviews: [
    { tenant_id: T1, workspace: 'dhaka-threads', legal_name: 'Dhaka Threads Ltd.', tax_id: '000123456-0101', bin_valid: true, withholding_review: 'pending', declared_at: '2026-12-01T00:00:00Z' },
    { tenant_id: T2, workspace: 'bad-bin', legal_name: '', tax_id: '12345', bin_valid: false, withholding_review: '' },
  ],
  late_certificates: [
    { tenant_id: T1, workspace: 'dhaka-threads', invoice_id: 'i1', number: 'OWL-BD-2026-000007', vat_withheld_minor: 22_350, currency: 'BDT', paid_at: '2026-01-01T00:00:00Z', due_at: '2026-01-31T00:00:00Z', late: true, reminded_at: '2026-01-24T00:00:00Z', customer_bin: '000123456-0101', customer_name: 'Dhaka Threads Ltd.' },
  ],
  upcoming_certificates: [],
  chaser: { name: '', email: '', named: false },
  certificate_days: 30,
}

describe('ops → Billing desk', () => {
  it('reviews a withholding declaration: approve needs the workspace typed and a note; a bad BIN cannot be approved', async () => {
    const user = userEvent.setup()
    const core = fakeCore([opsMe(ALL), tenants, opsAction('billing.withholding_queue', WITHHOLDING), opsAction('billing.review_withholding', { approved: true })])
    renderOps(<BillingDeskPage />, { core, path: '/billing' })
    expect(await screen.findByText('Nobody is named to chase late certificates yet.')).toBeInTheDocument()
    const reviews = screen.getByRole('table', { name: 'Withholding declarations waiting for review' })
    expect(await within(reviews).findByText('5 digits')).toBeInTheDocument()
    expect(within(reviews).getByRole('button', { name: 'Approve the declaration of bad-bin' })).toBeDisabled()
    const late = screen.getByRole('table', { name: 'Late Mushak-6.6 certificates' })
    expect(within(late).getByText('OWL-BD-2026-000007')).toBeInTheDocument()
    expect(within(late).getByText(/days late/)).toBeInTheDocument()
    expect(within(late).getByText('reminded')).toBeInTheDocument()

    await user.click(within(reviews).getByRole('button', { name: 'Approve the declaration of dhaka-threads' }))
    const dlg = await screen.findByRole('dialog', { name: 'Approve dhaka-threads’s withholding?' })
    const confirm = within(dlg).getByRole('button', { name: 'Approve' })
    expect(confirm).toBeDisabled()
    await user.type(within(dlg).getByLabelText(/Type dhaka-threads to confirm/), 'dhaka-threads')
    await user.click(confirm)
    expect(await within(dlg).findByText(/Note what you checked/)).toBeInTheDocument()
    expect(actionCalls(core.calls, 'billing.review_withholding')).toHaveLength(0)
    await user.type(within(dlg).getByLabelText(/^What you checked/), 'BIN on the NBR register; limited company')
    await user.click(confirm)
    await waitFor(() => expect(actionCalls(core.calls, 'billing.review_withholding')).toHaveLength(1))
    expect(actionCalls(core.calls, 'billing.review_withholding')[0]!.body).toMatchObject({
      input: { approve: true, note: 'BIN on the NBR register; limited company' },
      tenant_id: T1,
      confirm: true,
    })
  })

  it('names the chaser when billing settings name one', async () => {
    const core = fakeCore([opsMe(ALL), tenants, opsAction('billing.withholding_queue', { ...WITHHOLDING, chaser: { name: 'Nusrat', email: 'nusrat@owletly.com', named: true } })])
    renderOps(<BillingDeskPage />, { core, path: '/billing' })
    expect(await screen.findByText('Nusrat')).toBeInTheDocument()
    expect(screen.getByText(/chases late certificates \(nusrat@owletly.com\)/)).toBeInTheDocument()
  })

  it('resolves a refund the provider could not make: a credit needs the merchant’s written request', async () => {
    const user = userEvent.setup()
    const refunds = {
      data: [
        { id: 'r1', tenant_id: T1, reason: 'duplicate_subscription', provider: 'bkash', payment_ref: 'TRX9A1', amount_minor: 149_000, currency: 'BDT', status: 'manual_required', failure: 'wallet closed', attempts: 2, created_at: '2026-12-05T00:00:00Z' },
      ],
    }
    const core = fakeCore([opsMe(ALL), tenants, opsAction('billing.list_refunds', refunds), opsAction('billing.resolve_refund', { id: 'r1', status: 'credit_requested' })])
    renderOps(<BillingDeskPage />, { core, path: '/billing?tab=refunds' })
    const table = await screen.findByRole('table', { name: 'Refunds' })
    expect(await within(table).findByText('Paid twice')).toBeInTheDocument()
    expect(within(table).getByText('wallet closed')).toBeInTheDocument()
    // N-04: the provider by its display name, never the raw id ("bkash")
    expect(within(table).getByText(/^bKash ·/)).toBeInTheDocument()
    expect(within(table).queryByText(/\bbkash\b/)).toBeNull()
    expect(actionCalls(core.calls, 'billing.list_refunds')[0]!.body).toMatchObject({ input: { status: 'manual_required', limit: 200 } })
    await user.click(within(table).getByRole('button', { name: 'Resolve…' }))
    const dlg = await screen.findByRole('dialog', { name: 'Resolve this refund' })
    expect(within(dlg).getByText(/paid with bKash \(TRX9A1\)/)).toBeInTheDocument()
    await user.click(within(dlg).getByLabelText('The merchant asked in writing for a credit instead'))
    await user.click(within(dlg).getByRole('button', { name: 'Resolve' }))
    expect(await within(dlg).findByText(/A credit needs the merchant’s written request/)).toBeInTheDocument()
    expect(actionCalls(core.calls, 'billing.resolve_refund')).toHaveLength(0)
    await user.type(within(dlg).getByLabelText(/^The written request/), 'Email 2026-12-05 “keep it as credit”')
    await user.click(within(dlg).getByRole('button', { name: 'Resolve' }))
    await waitFor(() => expect(actionCalls(core.calls, 'billing.resolve_refund')).toHaveLength(1))
    expect(actionCalls(core.calls, 'billing.resolve_refund')[0]!.body).toMatchObject({
      input: { refund_id: 'r1', resolution: 'credit', written_request_ref: 'Email 2026-12-05 “keep it as credit”' },
      tenant_id: T1,
      confirm: true,
    })
  })

  it('a read-only operator runs no queue action', async () => {
    const core = fakeCore([opsMe(['ops.settings.read']), tenants])
    renderOps(<BillingDeskPage />, { core, path: '/billing' })
    expect(await screen.findByText(/read-only for this/)).toBeInTheDocument()
    expect(core.calls.filter((c) => c.method === 'POST')).toHaveLength(0)
  })
})

// ── Feedback (A-19) ────────────────────────────────────────────────────────────────────────────

const REPORT = {
  id: 'f1',
  tenant_id: T1,
  user_id: 'u9',
  user_name: 'Rahim',
  user_email: 'rahim@dhaka-threads.test',
  kind: 'bug',
  severity: 'high',
  text: 'Checkout link shows the wrong total',
  page_url: 'https://console.owletly.test/sales/orders',
  app: 'console',
  app_version: '0.6.0',
  locale: 'bn-BD',
  user_agent: 'Mozilla/5.0',
  status: 'new',
  assignee: '',
  bug_ref: '',
  triage_note: '',
  has_screenshot: true,
  created_at: '2026-12-07T10:00:00Z',
  updated_at: '2026-12-07T10:00:00Z',
}

function feedbackCore(perms = ALL) {
  const list: Handler = ({ path, method }) => (path === '/ops/v1/feedback' && method === 'GET' ? { body: { data: [REPORT], next_cursor: null } } : undefined)
  const patch: Handler = ({ path, method, body }) => (path === '/ops/v1/feedback/f1' && method === 'PATCH' ? { body: { ...REPORT, ...(body as object) } } : undefined)
  return fakeCore([opsMe(perms), tenants, list, patch])
}

describe('ops → Feedback', () => {
  it('lists the open reports and triages one: only what changed, the bug number as the bug log writes it', async () => {
    const user = userEvent.setup()
    const core = feedbackCore()
    renderOps(<FeedbackPage />, { core, path: '/feedback?view=reports' })
    const table = await screen.findByRole('table', { name: 'Feedback reports' })
    expect(await within(table).findByText('Checkout link shows the wrong total')).toBeInTheDocument()
    expect(core.calls.find((c) => c.path === '/ops/v1/feedback')!.query.get('status')).toBe('new,triaged,in_progress')
    await user.click(within(table).getByText('Checkout link shows the wrong total'))
    const drawer = await screen.findByRole('dialog', { name: 'Bug from Rahim' })
    const save = within(drawer).getByRole('button', { name: 'Save triage' })
    expect(save).toBeDisabled()
    await user.type(within(drawer).getByLabelText(/^Bug/), 'bug-12')
    expect(within(drawer).getByText('BUG-NNNN, as in kb/logbook/bugs.md')).toBeInTheDocument()
    expect(save).toBeDisabled()
    await user.clear(within(drawer).getByLabelText(/^Bug/))
    await user.type(within(drawer).getByLabelText(/^Bug/), 'bug-0612')
    await user.selectOptions(within(drawer).getByLabelText('Status'), 'triaged')
    await user.type(within(drawer).getByLabelText(/^Owner/), 'Nusrat')
    await user.click(within(drawer).getByLabelText(/Tell the submitter/))
    await waitFor(() => expect(save).toBeEnabled())
    await user.click(save)
    await waitFor(() => expect(core.calls.filter((c) => c.method === 'PATCH')).toHaveLength(1))
    expect(core.calls.find((c) => c.method === 'PATCH')!.body).toEqual({ status: 'triaged', assignee: 'Nusrat', bug_ref: 'BUG-0612', notify_submitter: true })
  })

  it('shows a workspace’s screenshot only with an access reason, sent as ?reason= (any text, ’ and Bangla too)', async () => {
    const user = userEvent.setup()
    // checks headers as the browser's fetch does: a value outside ISO-8859-1 throws before any request (review 2, S3)
    const shot = vi.fn(async (_url: string, init?: RequestInit) => {
      new Headers(init?.headers)
      return new Response(new Blob(['png']), { status: 200 })
    })
    vi.stubGlobal('fetch', shot)
    const objectUrl = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:shot')
    renderOps(<FeedbackPage />, { core: feedbackCore(), path: '/feedback?view=reports' })
    await user.click(await screen.findByText('Checkout link shows the wrong total'))
    const drawer = await screen.findByRole('dialog', { name: 'Bug from Rahim' })
    await user.click(within(drawer).getByRole('button', { name: 'Show screenshot' }))
    expect(await within(drawer).findByText(/Give your access reason first/)).toBeInTheDocument()
    expect(shot).not.toHaveBeenCalled()
    await user.type(within(drawer).getByLabelText(/^Access reason/), 'Tester’s blocker')
    await user.click(within(drawer).getByRole('button', { name: 'Show screenshot' }))
    expect(await within(drawer).findByRole('img', { name: 'The tester’s screenshot' })).toHaveAttribute('src', 'blob:shot')
    expect(shot).toHaveBeenCalledWith(`http://ops.test/ops/v1/feedback/f1/screenshot?reason=${encodeURIComponent('Tester’s blocker')}`, {
      headers: { Authorization: expect.stringMatching(/^Bearer /) },
    })
    objectUrl.mockRestore()
  })

  it('a support-only operator reads reports but cannot triage', async () => {
    const user = userEvent.setup()
    renderOps(<FeedbackPage />, { core: feedbackCore(['ops.incident.read']), path: '/feedback?view=reports' })
    await user.click(await screen.findByText('Checkout link shows the wrong total'))
    const drawer = await screen.findByRole('dialog', { name: 'Bug from Rahim' })
    expect(within(drawer).getByLabelText('Status')).toBeDisabled()
    expect(within(drawer).getByRole('button', { name: 'Save triage' })).toBeDisabled()
  })
})

// ── Month-end rates (P2d HITL) ─────────────────────────────────────────────────────────────────

const proposal = (id: string, from: string, to: string, rate: string, status = 'proposed') => ({
  id,
  month: '2026-11',
  from_currency: from,
  to_currency: to,
  rate,
  as_of: '2026-11-28',
  source: from === 'AUD' ? 'RBA F11.1' : 'Bangladesh Bank',
  status,
  fetched_at: '2026-12-01T00:00:00Z',
})

describe('ops → Revenue: month-end rates and closing', () => {
  it('a person approves last month’s proposed rates once it has ended; closing waits for approval', async () => {
    const user = userEvent.setup()
    const core = fakeCore([
      opsMe(ALL),
      opsAction('billing.list_fx_proposals', { data: [proposal('p1', 'AUD', 'USD', '0.651200'), proposal('p2', 'USD', 'BDT', '121.50')] }),
      opsAction('billing.list_revenue_months', { data: [] }),
      opsAction('billing.review_fx_rates', { approved: 2 }),
    ])
    renderOps(<MonthEndPanel now={NOW} />, { core, path: '/revenue' })
    expect(await screen.findByText('Waiting for review')).toBeInTheDocument()
    expect(await screen.findByText('1 AUD = 0.6512 USD')).toBeInTheDocument()
    expect(actionCalls(core.calls, 'billing.list_fx_proposals')[0]!.body).toMatchObject({ input: { month: '2026-11' } })
    expect(screen.getByRole('button', { name: 'Close month…' })).toBeDisabled()
    await user.click(screen.getByRole('button', { name: 'Reject…' }))
    const reject = await screen.findByRole('dialog', { name: 'Reject the rates for November 2026?' })
    await user.click(within(reject).getByRole('button', { name: 'Reject' }))
    expect(await within(reject).findByText(/Say why the rates are wrong/)).toBeInTheDocument()
    await user.click(within(reject).getByRole('button', { name: /Cancel/ }))
    await user.click(screen.getByRole('button', { name: 'Approve rates…' }))
    const dlg = await screen.findByRole('dialog', { name: 'Approve the rates for November 2026?' })
    await user.click(within(dlg).getByRole('button', { name: 'Approve' }))
    await waitFor(() => expect(actionCalls(core.calls, 'billing.review_fx_rates')).toHaveLength(1))
    expect(actionCalls(core.calls, 'billing.review_fx_rates')[0]!.body).toMatchObject({ input: { month: '2026-11', decision: 'approve' } })
  })

  it('closes an approved month with the month typed (dangerous)', async () => {
    const user = userEvent.setup()
    const core = fakeCore([
      opsMe(ALL),
      opsAction('billing.list_fx_proposals', { data: [proposal('p1', 'AUD', 'USD', '0.6512', 'approved'), proposal('p2', 'USD', 'BDT', '121.5', 'approved')] }),
      opsAction('billing.list_revenue_months', { data: [] }),
      opsAction('billing.close_month', { month: '2026-11' }),
    ])
    renderOps(<MonthEndPanel now={NOW} />, { core, path: '/revenue' })
    expect(await screen.findByText('Rates approved')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Approve rates…' })).toBeDisabled()
    await user.click(screen.getByRole('button', { name: 'Close month…' }))
    const dlg = await screen.findByRole('dialog', { name: 'Close November 2026?' })
    await user.type(within(dlg).getByLabelText(/Type 2026-11 to confirm/), '2026-11')
    await user.click(within(dlg).getByRole('button', { name: 'Close month' }))
    await waitFor(() => expect(actionCalls(core.calls, 'billing.close_month')).toHaveLength(1))
    expect(actionCalls(core.calls, 'billing.close_month')[0]!.body).toMatchObject({ input: { month: '2026-11' }, confirm: true })
  })

  it('lists closed months with their frozen total and rates', async () => {
    const core = fakeCore([
      opsMe(ALL),
      opsAction('billing.list_fx_proposals', { data: [] }),
      opsAction('billing.list_revenue_months', {
        data: [{ month: '2026-10', reporting_currency: 'AUD', closed_at: '2026-11-03T00:00:00Z', closed_by: 'Ops lead', rates: [{ from: 'AUD', to: 'USD', rate: '0.66', as_of: '2026-10-31', source: 'RBA' }], totals: { currency: 'AUD', net_revenue_minor: 1_234_500 } }],
      }),
    ])
    renderOps(<MonthEndPanel now={NOW} />, { core, path: '/revenue' })
    const closed = await screen.findByRole('table', { name: 'Closed revenue months' })
    expect(await within(closed).findByText('October 2026')).toBeInTheDocument()
    expect(within(closed).getByText(/12,345/)).toBeInTheDocument()
    expect(within(closed).getByText('AUD→USD 0.66')).toBeInTheDocument()
  })
})

// ── Tax-rate schedule (P2t) ────────────────────────────────────────────────────────────────────

describe('ops → Tax: scheduled rate changes', () => {
  it('shows each change’s state and runs the switch on request', async () => {
    const user = userEvent.setup()
    const changes = [
      { id: 'c1', country: 'BD', code: 'VAT', effective_from: '2027-01-01', from_bps: 1500, to_bps: 1000, source: 'SRO 123/2026', created_at: '2026-12-01T00:00:00Z', workspaces: 0, codes_updated: 0, products_updated: 0 },
      { id: 'c2', country: 'AU', code: 'GST', effective_from: '2026-10-01', from_bps: 1000, to_bps: 1000, source: 'ATO', created_at: '2026-09-01T00:00:00Z', notice_sent_at: '2026-09-01T00:00:00Z', applied_at: '2026-10-01T00:00:00Z', workspaces: 3, codes_updated: 3, products_updated: 41 },
    ]
    const core = fakeCore([opsMe(ALL), opsAction('books.tax_rate_changes', { changes, notice_days: 30 })])
    renderOps(<TaxRateSchedule now={NOW} />, { core, path: '/tax' })
    const table = await screen.findByRole('table', { name: 'Scheduled tax-rate changes' })
    expect(await within(table).findByText('VAT 15 % → 10 %')).toBeInTheDocument()
    expect(within(table).getByText('Notice due')).toBeInTheDocument()
    expect(within(table).getByText('Applied')).toBeInTheDocument()
    expect(within(table).getByText('3 workspaces, 3 tax codes, 41 products')).toBeInTheDocument()
    expect(actionCalls(core.calls, 'books.tax_rate_changes')[0]!.body).toMatchObject({ input: { run: false } })
    await user.click(screen.getByRole('button', { name: 'Run the switch now…' }))
    const dlg = await screen.findByRole('dialog', { name: 'Run the tax-rate switch now?' })
    await user.click(within(dlg).getByRole('button', { name: 'Run now' }))
    await waitFor(() => expect(actionCalls(core.calls, 'books.tax_rate_changes').filter((c) => (c.body as { input: { run: boolean } }).input.run)).toHaveLength(1))
    // the schedule is read again afterwards
    await waitFor(() => expect(actionCalls(core.calls, 'books.tax_rate_changes')).toHaveLength(3))
  })

  it('warns about a rate override without an effective date (BUG-0555)', async () => {
    const core = fakeCore([opsMe(ALL), opsAction('books.tax_rate_changes', { changes: [], undated: ['BD.VAT5 5% → 4%'], notice_days: 30 })])
    renderOps(<TaxRateSchedule now={NOW} />, { core, path: '/tax' })
    const warning = await screen.findByText(/Rate overrides without an effective date: BD\.VAT5 5% → 4%/)
    expect(warning).toHaveTextContent('Give each an effective date')
  })
})
