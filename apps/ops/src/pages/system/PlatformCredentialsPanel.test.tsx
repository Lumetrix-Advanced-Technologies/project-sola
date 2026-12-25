import { afterEach, describe, expect, it } from 'vitest'
import { cleanup, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { fakeCore, opsMe, renderOps, type Handler } from '../../test/alphaHarness'
import { PROVIDER_LABEL, PlatformCredentialsPanel, providerState, variableState } from './PlatformCredentialsPanel'

// D-1676: the System page shows the presence of Owletly's own credentials at providers as the server environment
// holds them — never a secret value.

const VIEW = {
  template: 'deploy/prod/.env.example §5.7',
  configured: ['meta', 'stripe'],
  providers: [
    {
      provider: 'meta',
      configured: true,
      variables: [
        { env: 'OWLETLY_META_APP_ID', key: 'app_id', set: true, optional: false, public: true, hint: '••••9012', value: '123456789012' },
        { env: 'OWLETLY_META_APP_SECRET', key: 'app_secret', set: true, optional: false, public: false, hint: '••••3a9c' },
        { env: 'OWLETLY_META_VERIFY_TOKEN', key: 'verify_token', set: false, optional: true, public: false },
      ],
    },
    {
      provider: 'stripe',
      configured: true,
      variables: [
        { env: 'OWLETLY_STRIPE_SECRET_KEY', key: 'secret_key', set: true, optional: false, public: false, hint: '••••N0cw' },
        { env: 'OWLETLY_STRIPE_PUBLISHABLE_KEY', key: 'publishable_key', set: false, optional: true, public: true },
        { env: 'OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET', key: 'connect_webhook_secret', set: false, optional: true, public: false },
      ],
    },
    {
      provider: 'bkash',
      configured: false,
      variables: [
        { env: 'OWLETLY_BKASH_APP_KEY', key: 'app_key', set: true, optional: false, public: false, hint: '••••4k2m' },
        { env: 'OWLETLY_BKASH_APP_SECRET', key: 'app_secret', set: false, optional: false, public: false },
      ],
    },
    { provider: 'sip', configured: false, variables: [{ env: 'OWLETLY_SIP_HOST', key: 'host', set: false, optional: false, public: true }] },
  ],
}

const view: Handler = ({ path }) => (path === '/ops/v1/credentials' ? { body: VIEW } : undefined)

afterEach(cleanup)

describe('ops → System: platform credentials (D-1676)', () => {
  it('lists every provider with its state and, opened, each variable as set (hint or public value), missing or optional', async () => {
    const user = userEvent.setup()
    const core = fakeCore([opsMe(['ops.integration.read', 'ops.system.read']), view])
    renderOps(<PlatformCredentialsPanel />, { core, path: '/system' })
    expect(await screen.findByText('2 of 4 providers configured.')).toBeInTheDocument()
    const meta = document.getElementById('cred-meta') as HTMLElement
    expect(within(meta).getByText('Configured')).toBeInTheDocument()
    expect(within(document.getElementById('cred-bkash') as HTMLElement).getByText('Half set')).toBeInTheDocument()
    expect(within(document.getElementById('cred-sip') as HTMLElement).getByText('Not set')).toBeInTheDocument()
    await user.click(within(meta).getByRole('button', { name: /Meta app/ }))
    expect(within(meta).getByText('123456789012')).toBeInTheDocument() // a public identifier, in full
    expect(within(meta).getByText('••••3a9c')).toBeInTheDocument() // a secret: last four characters only
    expect(within(meta).getByText('optional, empty')).toBeInTheDocument()
    await user.click(within(document.getElementById('cred-bkash') as HTMLElement).getByRole('button', { name: /bKash/ }))
    expect(screen.getByText('missing')).toBeInTheDocument()
    // only the presence endpoint was read, never a settings or secrets route
    expect(core.calls.map((c) => c.path)).toEqual(['/ops/v1/credentials'])
  })

  it('names every provider config.CredentialProviders lists in plain words', () => {
    // services/core/internal/platform/config/credentials.go, sorted (the voice gateway joined with beta A13)
    const providers = ['aliexpress', 'amazon', 'bkash', 'daraz', 'google', 'meta', 'nagad', 'shopify', 'sip', 'sms_alphasms',
      'sms_sslwireless', 'sms_twilio', 'sslcommerz', 'stripe', 'voice_gateway', 'whop', 'woocommerce']
    expect(Object.keys(PROVIDER_LABEL).sort()).toEqual(providers)
    expect(PROVIDER_LABEL.voice_gateway).toBe('Voice gateway (automated confirmation calls)')
  })

  it('words a provider and a variable the same way the Go view does', () => {
    expect(providerState(VIEW.providers[0]!)).toEqual({ label: 'Configured', tone: 'ok' })
    expect(providerState(VIEW.providers[2]!)).toEqual({ label: 'Half set', tone: 'down' })
    expect(providerState(VIEW.providers[3]!)).toEqual({ label: 'Not set', tone: 'neutral' })
    expect(variableState(VIEW.providers[0]!.variables[0]!)).toBe('123456789012')
    expect(variableState(VIEW.providers[0]!.variables[1]!)).toBe('••••3a9c')
    expect(variableState(VIEW.providers[0]!.variables[2]!)).toBe('optional, empty')
    expect(variableState(VIEW.providers[2]!.variables[1]!)).toBe('missing')
  })
})
