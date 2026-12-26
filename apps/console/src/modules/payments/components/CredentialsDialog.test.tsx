import { describe, expect, it } from 'vitest'
import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { PaymentSettings } from '@owletly/sdk/modules/payments'
import { fakeApi, renderAt } from '../../../test/harness'
import { CredentialsDialog } from './CredentialsDialog'

type Bkash = PaymentSettings['credentials']['bkash']

const TOPIC = 'arn:aws:sns:ap-southeast-1:354285753755:bpt_01823072645'
const IPN_URL = 'https://core.owletly.test/hooks/payments/bkash/ipn/00000000-0000-4000-8000-000000000001'

const settings = (bkash: Partial<Bkash> = {}): PaymentSettings => ({
  providers_enabled: ['bkash'],
  attempt_ttl_minutes: 30,
  platform_fee_bps: 0,
  statement_descriptor: '',
  return_base_url: '',
  connect_return_url: '',
  credentials: {
    bkash: { app_key: '••••••••1234', app_secret: '••••••••5678', username: 'merchant', password: '••••••••9012', base_url: '', mode: 'test', complete: true, ...bkash },
  },
  platform: { stripe_configured: false, stripe_mode: 'test' },
  operator_only: ['credentials.bkash.base_url', 'credentials.bkash.api_version'],
  pack: { code: 'BD', country: 'BD', providers: ['bkash'], default_provider: 'bkash', methods: ['cod', 'bkash'] },
})

function open(s: PaymentSettings) {
  const api = fakeApi([({ path, method }) => (path === '/v1/payments/settings' && method === 'PUT' ? { body: s } : undefined)])
  renderAt(<CredentialsDialog settings={s} open onClose={() => {}} />, { path: '/payments/providers', client: api.client, roles: ['owner'] })
  return api
}

// BUG-0501: the bKash dialog carries the merchant's IPN topic (with the listener URL to give bKash) and says which bKash
// API Owletly speaks for the workspace (an operator setting: shown, never editable here; v2 flagged as a preview).
describe('CredentialsDialog: bKash API and IPN topic', () => {
  it('shows the listener URL and the API in use, and flags an unvalidated v2', () => {
    open(settings({ api_version: 'v2', api_validated: false, ipn_url: IPN_URL, ipn_subscription: { status: 'off' } }))
    expect(screen.getByText(new RegExp(`Give bKash this listener URL: ${IPN_URL}`))).toBeInTheDocument()
    expect(screen.getByText(/bKash API v2 \(set by Owletly\)\. Preview: Owletly has not yet run API v2 against bKash/)).toBeInTheDocument()
    // the operator-only API is reported, never offered as a control
    expect(screen.queryByRole('combobox', { name: /api/i })).toBeNull()
  })

  it('says v1.2.0-beta without a note by default', () => {
    open(settings())
    expect(screen.getByText('bKash API v1.2.0-beta (set by Owletly).')).toBeInTheDocument()
    expect(screen.queryByText(/Preview:/)).toBeNull()
  })

  it('refuses a topic that is not an SNS topic ARN and sends only the topic once it is one', async () => {
    const user = userEvent.setup()
    const { calls } = open(settings({ ipn_url: IPN_URL }))
    const save = screen.getByRole('button', { name: 'Save credentials' })
    expect(save).toBeDisabled() // nothing changed yet
    const box = screen.getByPlaceholderText('arn:aws:sns:ap-southeast-1:…')
    await user.type(box, 'https://example.com/ipn')
    expect(screen.getAllByText(/An AWS SNS topic ARN, like arn:aws:sns/).length).toBeGreaterThan(0)
    expect(save).toBeDisabled()
    await user.clear(box)
    await user.type(box, ` ${TOPIC} `)
    expect(save).toBeEnabled()
    await user.click(save)
    await waitFor(() => expect(calls.find((c) => c.method === 'PUT')).toBeDefined())
    const put = calls.find((c) => c.method === 'PUT')
    expect(put?.path).toBe('/v1/payments/settings')
    expect(put?.body).toEqual({ credentials: { bkash: { ipn_topic_arn: TOPIC } } })
  })

  it('says a held subscription confirmation waits for its topic to be saved', () => {
    open(settings({ ipn_topic_arn: TOPIC, ipn_subscription: { status: 'held', topic_arn: TOPIC, expires_at: '2026-12-21T04:00:00Z' } }))
    expect(screen.getByRole('status')).toHaveTextContent(/waiting: save to confirm it/)
    // saving is what confirms it: the unchanged topic is sent
    expect(screen.getByRole('button', { name: 'Save credentials' })).toBeEnabled()
  })
})
