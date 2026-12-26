import { describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { McpTool, ScopedApiKey, WebhookDelivery, WebhookEndpoint, WebhookEventType } from '@owletly/sdk/modules/developer'
import { fakeApi, me, renderAt, type Handler } from '../../connect/test/harness'
import { Component as Keys } from './Keys'
import { Component as Webhooks } from './Webhooks'
import { Component as EndpointDetail } from './EndpointDetail'
import { Component as Mcp } from './Mcp'

const OWNER = { roles: ['owner'], permissions: ['*'] }
// a role without identity.api_key.read: `*.read` would grant it, as rbac.Match does on the server (BUG-1545)
const SALES = { roles: ['sales'], permissions: ['connect.read', 'crm.read', 'sales.read'] }

const key = (over: Partial<ScopedApiKey> = {}): ScopedApiKey => ({
  id: 'k1',
  name: 'Zapier',
  prefix: 'owletly_sk_Zap123',
  roles: ['admin'],
  scopes: ['read', 'write', 'webhooks:manage'],
  created_by: 'u1',
  created_at: '2026-12-01T08:00:00Z',
  last_used_at: '2026-12-04T08:00:00Z',
  revoked_at: null,
  ...over,
})

const ev = (type: string, group: WebhookEventType['group']): WebhookEventType => ({ type, group, description: `${type} happened`, fields: ['order_id', 'status'] })
const EVENTS = [ev('sales.order.created', 'orders'), ev('sales.order.dispatched', 'orders'), ev('connect.order.imported', 'connect')]

const endpoint = (over: Partial<WebhookEndpoint> = {}): WebhookEndpoint => ({
  id: 'e1',
  url: 'https://hooks.example.com/owletly?id=7',
  description: 'Zapier: new orders',
  event_types: ['sales.order.created'],
  secret_hint: '••••ab12',
  status: 'active',
  disabled_reason: '',
  consecutive_failures: 0,
  created_by: 'u1',
  created_at: '2026-12-01T08:00:00Z',
  updated_at: '2026-12-01T08:00:00Z',
  version: 4,
  ...over,
})

const delivery = (over: Partial<WebhookDelivery> = {}): WebhookDelivery => ({
  id: 'd1',
  endpoint_id: 'e1',
  event_id: 'ev-1',
  event_type: 'sales.order.created',
  occurred_at: '2026-12-04T08:00:00Z',
  status: 'failed',
  attempts: 12,
  response_status: 500,
  response_ms: 80,
  last_error: 'HTTP 500',
  trigger: 'event',
  created_at: '2026-12-04T08:00:00Z',
  ...over,
})

function api(who: { roles: string[]; permissions: string[] }, extra: Handler[] = []) {
  return fakeApi([
    ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...who, pack: 'BD' }) } : undefined),
    ({ path }) => (path === '/v1/connect/platforms' ? { body: { data: [], mode: 'live' } } : undefined),
    ({ path }) => (path === '/v1/connect/webhook-events' ? { body: { data: EVENTS, api_version: '2026-12-04', signature: { header: 'X-Owletly-Signature', scheme: 't=<unix>,v1=<hex>' } } } : undefined),
    ...extra,
  ])
}

describe('Developer: API keys', () => {
  it('creates an assistant key with the chosen scopes and shows its secret exactly once', async () => {
    const user = userEvent.setup()
    const created = key({ id: 'k9', name: 'Claude', prefix: 'owletly_sk_Cla999', roles: ['viewer'], scopes: ['mcp:read'], last_used_at: null })
    const { client, calls } = api(OWNER, [
      ({ path, method }) => (path === '/v1/identity/api-keys' && method === 'GET' ? { body: { data: [key(), key({ id: 'k2', name: 'Old courier', revoked_at: '2026-12-02T08:00:00Z' })] } } : undefined),
      ({ path, method }) => (path === '/v1/identity/api-keys' && method === 'POST' ? { status: 201, body: { api_key: created, secret: 'owletly_sk_Cla999SECRETVALUE' } } : undefined),
    ])
    renderAt(<Keys />, { path: '/developer', client, roles: OWNER.roles })

    expect(await screen.findByText('Zapier')).toBeInTheDocument()
    expect(screen.getAllByText('owletly_sk_Zap123…').length).toBeGreaterThan(0)
    expect(screen.queryByText('Old courier')).toBeNull()
    await user.click(screen.getByRole('button', { name: 'Show revoked (1)' }))
    expect(screen.getByText('Old courier')).toBeInTheDocument()

    await user.click(screen.getAllByRole('button', { name: 'Create key' })[0]!)
    const dialog = await screen.findByRole('dialog', { name: 'Create an API key' })
    await user.click(within(dialog).getByRole('button', { name: 'Create key' }))
    expect(within(dialog).getByText(/Give the key a name/)).toBeInTheDocument()
    expect(calls.some((c) => c.method === 'POST')).toBe(false)

    await user.type(within(dialog).getByRole('textbox', { name: /Name/ }), 'Claude')
    await user.click(within(dialog).getByRole('radio', { name: /AI assistant: look only/ }))
    expect(within(dialog).getByRole('combobox', { name: 'Acts as' })).toHaveValue('viewer')
    await user.click(within(dialog).getByRole('button', { name: 'Create key' }))

    const post = await waitFor(() => {
      const c = calls.find((x) => x.method === 'POST' && x.path === '/v1/identity/api-keys')
      expect(c).toBeTruthy()
      return c!
    })
    expect(post.body).toEqual({ name: 'Claude', roles: ['viewer'], scopes: ['mcp:read'] })
    expect(post.headers['idempotency-key']).toBeTruthy()

    const reveal = await screen.findByRole('dialog', { name: 'Key “Claude” created' })
    expect(within(reveal).getByRole('textbox', { name: 'API key secret' })).toHaveValue('owletly_sk_Cla999SECRETVALUE')
    expect(within(reveal).getByText(/shows it only once/)).toBeInTheDocument()
    const done = within(reveal).getByRole('button', { name: 'Done' })
    expect(done).toBeDisabled()
    // the header X (like Esc and the backdrop) cannot drop the secret before the box is ticked: it says why instead
    await user.click(within(reveal).getByRole('button', { name: 'Close' }))
    expect(within(reveal).getByRole('alert')).toHaveTextContent(/Tick “I have copied it and stored it safely” to close/)
    expect(within(reveal).getByRole('textbox', { name: 'API key secret' })).toHaveValue('owletly_sk_Cla999SECRETVALUE')
    await user.click(within(reveal).getByRole('checkbox', { name: /I have copied it/ }))
    expect(within(reveal).queryByRole('alert')).toBeNull()
    expect(within(reveal).getByRole('link', { name: /Set up your assistant/ })).toHaveAttribute('href', '/developer/mcp?key=k9')
    await user.click(done)
    await waitFor(() => expect(screen.queryByDisplayValue('owletly_sk_Cla999SECRETVALUE')).toBeNull())
  })

  it('a create whose secret was lost on the way says so and lists the new key for revoking', async () => {
    const user = userEvent.setup()
    let listed = false
    const { client, calls } = api(OWNER, [
      ({ path, method }) => (path === '/v1/identity/api-keys' && method === 'GET' ? { body: { data: listed ? [key({ id: 'k9', name: 'Claude' })] : [] } } : undefined),
      ({ path, method }) => {
        if (path !== '/v1/identity/api-keys' || method !== 'POST') return undefined
        listed = true
        return { status: 409, body: { type: 'x', title: 'Conflict', status: 409, code: 'idempotent_secret_not_replayable', detail: 'the secret is not kept for a replay' } }
      },
    ])
    renderAt(<Keys />, { path: '/developer', client, roles: OWNER.roles })
    expect(await screen.findByText('No API keys yet')).toBeInTheDocument()
    await user.click(screen.getAllByRole('button', { name: 'Create key' })[0]!)
    const dialog = await screen.findByRole('dialog', { name: 'Create an API key' })
    await user.type(within(dialog).getByRole('textbox', { name: /Name/ }), 'Claude')
    await user.click(within(dialog).getByRole('button', { name: 'Create key' }))
    expect(await within(dialog).findByText(/secret is never shown twice\. Revoke the new key/)).toBeInTheDocument()
    await waitFor(() => expect(calls.filter((c) => c.method === 'GET' && c.path.startsWith('/v1/identity/api-keys')).length).toBeGreaterThan(1))
  })

  it('only the owner may pick the owner role', async () => {
    const user = userEvent.setup()
    const admin = { roles: ['admin'], permissions: ['identity.api_key.read', 'identity.api_key.manage', 'connect.read'] }
    const { client } = api(admin, [({ path }) => (path === '/v1/identity/api-keys' ? { body: { data: [] } } : undefined)])
    renderAt(<Keys />, { path: '/developer', client, roles: admin.roles })
    expect(await screen.findByText('No API keys yet')).toBeInTheDocument()
    await user.click(screen.getAllByRole('button', { name: 'Create key' })[0]!)
    const dialog = await screen.findByRole('dialog', { name: 'Create an API key' })
    const roles = within(within(dialog).getByRole('combobox', { name: 'Acts as' })).getAllByRole('option').map((o) => o.textContent)
    expect(roles).not.toContain('Owner')
    expect(roles).toContain('Admin')
  })

  it('revokes a key after a confirmation that says what stops working', async () => {
    const user = userEvent.setup()
    const { client, calls } = api(OWNER, [
      ({ path, method }) => (path === '/v1/identity/api-keys' && method === 'GET' ? { body: { data: [key({ scopes: ['mcp:read', 'mcp:write'], name: 'Claude' })] } } : undefined),
      ({ path, method }) => (path === '/v1/identity/api-keys/k1' && method === 'DELETE' ? { status: 204, body: null } : undefined),
    ])
    renderAt(<Keys />, { path: '/developer', client, roles: OWNER.roles })
    await user.click(await screen.findByRole('button', { name: 'Revoke Claude' }))
    const confirm = await screen.findByRole('dialog', { name: 'Revoke “Claude”?' })
    expect(within(confirm).getByText(/including AI assistants connected through MCP/)).toBeInTheDocument()
    await user.click(within(confirm).getByRole('button', { name: 'Revoke key' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'DELETE' && c.path === '/v1/identity/api-keys/k1')).toBe(true))
  })

  it('a role without key access sees why, and no key list is requested', async () => {
    const { client, calls } = api(SALES)
    renderAt(<Keys />, { path: '/developer', client, roles: SALES.roles })
    expect(await screen.findByText('Only the owner or an admin sees API keys')).toBeInTheDocument()
    expect(screen.getAllByRole('button', { name: 'Create key' })[0]).toBeDisabled()
    expect(calls.some((c) => c.path.startsWith('/v1/identity/api-keys'))).toBe(false)
  })
})

describe('Developer: webhooks', () => {
  it('validates, then creates an endpoint with the picked events and shows the signing secret once', async () => {
    const user = userEvent.setup()
    const { client, calls } = api(OWNER, [
      ({ path, method }) => (path === '/v1/connect/webhook-endpoints' && method === 'GET' ? { body: { data: [], enabled: true } } : undefined),
      ({ path, method }) =>
        path === '/v1/connect/webhook-endpoints' && method === 'POST' ? { status: 201, body: { endpoint: endpoint({ event_types: ['sales.order.created', 'sales.order.dispatched'] }), secret: 'whsec_TESTSECRET' } } : undefined,
    ])
    renderAt(<Webhooks />, { path: '/developer/webhooks', client, roles: OWNER.roles })
    expect(await screen.findByText('No endpoints yet')).toBeInTheDocument()
    await user.click(screen.getAllByRole('button', { name: 'Add endpoint' })[0]!)
    const dialog = await screen.findByRole('dialog', { name: 'Add a webhook endpoint' })
    await within(dialog).findByRole('checkbox', { name: 'All orders events' })

    await user.type(within(dialog).getByRole('textbox', { name: /Endpoint address/ }), 'http://127.0.0.1:5190/hook')
    await user.click(within(dialog).getByRole('button', { name: 'Add endpoint' }))
    // live mode: no http, and at least one event
    expect(within(dialog).getByText('Owletly sends events to https addresses only.')).toBeInTheDocument()
    expect(within(dialog).getByText('Choose at least one event.')).toBeInTheDocument()

    await user.clear(within(dialog).getByRole('textbox', { name: /Endpoint address/ }))
    await user.type(within(dialog).getByRole('textbox', { name: /Endpoint address/ }), 'https://hooks.example.com/owletly?id=7')
    await user.click(within(dialog).getByRole('checkbox', { name: 'All orders events' }))
    expect(within(dialog).getByText('2 of 3 chosen')).toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: 'Add endpoint' }))

    await waitFor(() => expect(calls.find((c) => c.method === 'POST')?.body).toEqual({ url: 'https://hooks.example.com/owletly?id=7', description: '', event_types: ['sales.order.created', 'sales.order.dispatched'] }))
    const reveal = await screen.findByRole('dialog', { name: 'Endpoint added' })
    expect(within(reveal).getByRole('textbox', { name: 'Signing secret' })).toHaveValue('whsec_TESTSECRET')
    expect(within(reveal).getByRole('button', { name: 'Done' })).toBeDisabled()
    await user.click(within(reveal).getByRole('button', { name: 'Close' }))
    expect(screen.getByRole('dialog', { name: 'Endpoint added' })).toBeInTheDocument()
    expect(within(reveal).getByRole('alert')).toHaveTextContent(/shown only once/)
  })

  it('shows the server’s unsafe-address refusal on the address field', async () => {
    const user = userEvent.setup()
    const { client } = api(OWNER, [
      ({ path, method }) => (path === '/v1/connect/webhook-endpoints' && method === 'GET' ? { body: { data: [], enabled: true } } : undefined),
      ({ path, method }) =>
        path === '/v1/connect/webhook-endpoints' && method === 'POST'
          ? { status: 422, body: { type: 'about:blank', title: 'Unprocessable', status: 422, code: 'unsafe_url', detail: 'private address' } }
          : undefined,
    ])
    renderAt(<Webhooks />, { path: '/developer/webhooks', client, roles: OWNER.roles })
    await user.click((await screen.findAllByRole('button', { name: 'Add endpoint' }))[0]!)
    const dialog = await screen.findByRole('dialog', { name: 'Add a webhook endpoint' })
    await user.type(within(dialog).getByRole('textbox', { name: /Endpoint address/ }), 'https://intranet.local/hook')
    await user.click(await within(dialog).findByRole('checkbox', { name: 'All orders events' }))
    await user.click(within(dialog).getByRole('button', { name: 'Add endpoint' }))
    expect(await within(dialog).findByText(/must be a public https address/)).toBeInTheDocument()
  })

  it('explains an endpoint stopped after failures and switches it back on', async () => {
    const user = userEvent.setup()
    const off = endpoint({ status: 'disabled', disabled_reason: 'failures', consecutive_failures: 15, notice: 'Owletly stopped sending after 15 failed deliveries in 72 hours.' })
    const { client, calls } = api(OWNER, [
      ({ path, method }) => (path === '/v1/connect/webhook-endpoints/e1' && method === 'GET' ? { body: off } : undefined),
      ({ path, method }) => (path === '/v1/connect/webhook-endpoints/e1' && method === 'PATCH' ? { body: endpoint({ version: 5 }) } : undefined),
      ({ path }) => (path === '/v1/connect/webhook-endpoints/e1/deliveries' ? { body: { data: [delivery()], next_cursor: null } } : undefined),
    ])
    renderAt(<EndpointDetail />, { path: '/developer/webhooks/e1', route: '/developer/webhooks/:endpointId', client, roles: OWNER.roles })
    expect(await screen.findByText('Owletly stopped sending after 15 failed deliveries in 72 hours.')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /Send test event/ })).toBeDisabled()
    expect(await screen.findByText('Failed')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Switch it on again' }))
    await waitFor(() => expect(calls.find((c) => c.method === 'PATCH')?.body).toEqual({ enabled: true, version: 4 }))
  })

  it('opens a delivery with its payload and sends it again with the same event', async () => {
    const user = userEvent.setup()
    const d = delivery({ payload: { order_id: 'o1', status: 'created' }, attempt_log: [{ at: '2026-12-04T08:00:00Z', status: 500, ms: 80, error: 'HTTP 500' }] })
    const { client, calls } = api(OWNER, [
      ({ path }) => (path === '/v1/connect/webhook-endpoints/e1' ? { body: endpoint() } : undefined),
      ({ path }) => (path === '/v1/connect/webhook-endpoints/e1/deliveries' ? { body: { data: [delivery()], next_cursor: null } } : undefined),
      ({ path, method }) => (path === '/v1/connect/webhook-deliveries/d1' && method === 'GET' ? { body: d } : undefined),
      ({ path, method }) => (path === '/v1/connect/webhook-deliveries/d1/replay' && method === 'POST' ? { status: 201, body: delivery({ id: 'd2', status: 'pending', attempts: 0, trigger: 'replay' }) } : undefined),
    ])
    renderAt(<EndpointDetail />, { path: '/developer/webhooks/e1', route: '/developer/webhooks/:endpointId', client, roles: OWNER.roles })
    await user.click(await screen.findByText('sales.order.created', { selector: 'td code' }))
    const drawer = await screen.findByRole('dialog')
    expect(await within(drawer).findByText('What was sent')).toBeInTheDocument()
    expect(within(drawer).getAllByText(/HTTP 500/).length).toBeGreaterThan(0)
    await user.click(within(drawer).getByRole('button', { name: 'Send again' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path === '/v1/connect/webhook-deliveries/d1/replay')).toBe(true))
  })
})

const tool = (name: string, scope: McpTool['scope'], description: string): McpTool => ({
  name,
  title: name.replace(/_/g, ' '),
  description,
  inputSchema: {},
  annotations: { title: name, readOnlyHint: scope === 'mcp:read', destructiveHint: false, idempotentHint: true, openWorldHint: false },
  scope,
})

describe('Developer: MCP', () => {
  it('shows the server, setups for the picked key (never a secret) and which tools it may run', async () => {
    const look = key({ id: 'k5', name: 'Claude', prefix: 'owletly_sk_Look55', roles: ['viewer'], scopes: ['mcp:read'], last_used_at: null })
    const { client } = api(OWNER, [
      ({ path }) => (path === '/v1/identity/api-keys' ? { body: { data: [key(), look] } } : undefined),
      ({ path }) =>
        path === '/v1/connect/mcp/tools'
          ? { body: { data: [tool('list_orders', 'mcp:read', 'Lists orders newest first. Filters too.'), tool('adjust_stock', 'mcp:write', 'Corrects stock. Reason required.')], protocol_versions: ['2026-07-28'], endpoint: '/mcp' } }
          : undefined,
    ])
    renderAt(<Mcp />, { path: '/developer/mcp?key=k5', client, roles: OWNER.roles })
    expect(await screen.findByText('http://core.test/mcp')).toBeInTheDocument()
    expect(await screen.findByRole('combobox', { name: 'Key' })).toHaveValue('k5')
    // only MCP keys are offered
    expect(within(screen.getByRole('combobox', { name: 'Key' })).getAllByRole('option')).toHaveLength(1)
    expect(screen.getByText('Look only')).toBeInTheDocument()
    expect(screen.getByText(/this updates when your assistant first connects/)).toBeInTheDocument()
    expect(document.body.textContent).toContain('claude mcp add --transport http Owletly http://core.test/mcp')
    expect(document.body.textContent).toContain('starting owletly_sk_Look55')
    expect(await screen.findByText('Lists orders newest first.')).toBeInTheDocument()
    expect(screen.getByText('The chosen key is look-only: these are refused for it.')).toBeInTheDocument()
  })

  it('offers to create an assistant key when there is none', async () => {
    const { client } = api(OWNER, [
      ({ path }) => (path === '/v1/identity/api-keys' ? { body: { data: [key()] } } : undefined),
      ({ path }) => (path === '/v1/connect/mcp/tools' ? { body: { data: [], protocol_versions: ['2026-07-28'], endpoint: '/mcp' } } : undefined),
    ])
    renderAt(<Mcp />, { path: '/developer/mcp', client, roles: OWNER.roles })
    expect(await screen.findByRole('button', { name: 'Create an assistant key' })).toBeEnabled()
  })
})

describe('Developer: the key policy (NEW-18, P2p)', () => {
  it('a new key acts as Sales by default; an assistant can never act as the owner', async () => {
    const user = userEvent.setup()
    const { client, calls } = api(OWNER, [
      ({ path, method }) => (path === '/v1/identity/api-keys' && method === 'GET' ? { body: { data: [] } } : undefined),
      ({ path, method }) =>
        path === '/v1/identity/api-keys' && method === 'POST'
          ? { status: 201, body: { api_key: key({ id: 'k7', name: 'Site', roles: ['sales'], scopes: ['read', 'write'] }), secret: 'owletly_sk_x' } }
          : undefined,
    ])
    renderAt(<Keys />, { path: '/developer', client, roles: OWNER.roles })
    await user.click((await screen.findAllByRole('button', { name: 'Create key' }))[0]!)
    const dialog = await screen.findByRole('dialog', { name: 'Create an API key' })
    const actsAs = within(dialog).getByRole('combobox', { name: 'Acts as' })
    expect(actsAs).toHaveValue('sales')
    // the owner may make an owner REST key, but an assistant key never offers the owner role
    expect(within(actsAs).getAllByRole('option').map((o) => o.textContent)).toContain('Owner')
    await user.click(within(dialog).getByRole('radio', { name: /AI assistant: look and act/ }))
    expect(actsAs).toHaveValue('sales')
    expect(within(actsAs).getAllByRole('option').map((o) => o.textContent)).not.toContain('Owner')
    await user.selectOptions(actsAs, 'admin')
    expect(within(dialog).getByText(/Admin is needed only to publish listings/)).toBeInTheDocument()
    await user.click(within(dialog).getByRole('radio', { name: /^Read and write/ }))
    await user.type(within(dialog).getByRole('textbox', { name: /Name/ }), 'Site')
    await user.selectOptions(actsAs, 'sales')
    await user.click(within(dialog).getByRole('button', { name: 'Create key' }))
    await waitFor(() => expect(calls.find((c) => c.method === 'POST')?.body).toEqual({ name: 'Site', roles: ['sales'], scopes: ['read', 'write'] }))
  })

  it('flags keys to re-issue and lists connected assistants with Disconnect, not a secret', async () => {
    const user = userEvent.setup()
    const oldKey = key({ id: 'k1', name: 'Dev everything', roles: ['owner'], scopes: ['read', 'write', 'webhooks:manage', 'mcp:write'], full_access: true, full_access_reason: 'all_scopes' })
    const claude = key({ id: 'k2', name: 'Claude', prefix: 'owletly_oauth', roles: ['sales'], scopes: ['mcp:read', 'mcp:write'], kind: 'oauth', oauth_client_name: 'Claude' })
    const { client, calls } = api(OWNER, [
      ({ path, method }) => (path === '/v1/identity/api-keys' && method === 'GET' ? { body: { data: [oldKey, claude] } } : undefined),
      ({ path, method }) => (path === '/v1/identity/api-keys/k2' && method === 'DELETE' ? { status: 204, body: null } : undefined),
    ])
    renderAt(<Keys />, { path: '/developer', client, roles: OWNER.roles })
    expect(await screen.findByText('One key needs to be re-issued')).toBeInTheDocument()
    expect(screen.getByText(/This key holds every kind of access at once/)).toBeInTheDocument()
    expect(screen.getByText('Connected assistant: Claude · no secret')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Disconnect Claude' }))
    const confirm = await screen.findByRole('dialog', { name: 'Disconnect Claude?' })
    await user.click(within(confirm).getByRole('button', { name: 'Disconnect' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'DELETE' && c.path === '/v1/identity/api-keys/k2')).toBe(true))
  })

  it('lists the autopilot’s agent principal with what it holds, and revoking it says the autopilot stops', async () => {
    const user = userEvent.setup()
    const pilotKey = key({ id: 'k3', name: 'pilot@dhaka-threads', prefix: 'owletly_agent', roles: [], scopes: ['read', 'write'], kind: 'agent', agent: 'pilot',
      agent_permissions: ['sales.order.manage', 'shield.override'], last_used_at: null })
    const { client, calls } = api(OWNER, [
      ({ path, method }) => (path === '/v1/identity/api-keys' && method === 'GET' ? { body: { data: [pilotKey] } } : undefined),
      ({ path, method }) => (path === '/v1/identity/api-keys/k3' && method === 'DELETE' ? { status: 204, body: null } : undefined),
    ])
    renderAt(<Keys />, { path: '/developer', client, roles: OWNER.roles })
    expect(await screen.findByText('Autopilot · no secret · 2 permissions')).toBeInTheDocument()
    expect(screen.queryByText('owletly_agent')).not.toBeInTheDocument() // no key hint: no secret exists
    expect(screen.getAllByText('Autopilot')[0]).toHaveAttribute('title', 'sales.order.manage, shield.override')
    await user.click(screen.getByRole('button', { name: 'Revoke pilot@dhaka-threads' }))
    const confirm = await screen.findByRole('dialog', { name: 'Revoke the autopilot’s access?' })
    expect(within(confirm).getByText(/The autopilot stops at once/)).toBeInTheDocument()
    await user.click(within(confirm).getByRole('button', { name: 'Revoke key' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'DELETE' && c.path === '/v1/identity/api-keys/k3')).toBe(true))
  })

  it('shows assistant orders above the confirmation amount; a person confirms or rejects them', async () => {
    const user = userEvent.setup()
    const pending = {
      id: 'mc1',
      api_key_id: 'k2',
      key_name: 'Claude',
      tool: 'create_manual_order' as const,
      order_id: 'o1',
      order_number: 'SO-1042',
      total_minor: 2500000,
      currency: 'BDT',
      threshold_minor: 2000000,
      status: 'pending' as const,
      created_at: '2026-12-07T08:00:00Z',
      expires_at: '2026-12-08T08:00:00Z',
    }
    let decided = false
    const { client, calls } = api(OWNER, [
      ({ path }) => (path === '/v1/identity/api-keys' ? { body: { data: [] } } : undefined),
      ({ path }) => (path === '/v1/connect/mcp/tools' ? { body: { data: [], protocol_versions: ['2026-07-28'], endpoint: '/mcp' } } : undefined),
      ({ path }) => (path === '/v1/connect/mcp/confirmations' ? { body: { data: decided ? [] : [pending] } } : undefined),
      ({ path, method }) => {
        if (path !== '/v1/connect/mcp/confirmations/mc1/reject' || method !== 'POST') return undefined
        decided = true
        return { body: { ...pending, status: 'rejected' } }
      },
    ])
    renderAt(<Mcp />, { path: '/developer/mcp', client, roles: OWNER.roles })
    expect(await screen.findByText('Assistant orders waiting for you')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Order SO-1042' })).toHaveAttribute('href', '/sales/orders/o1')
    await user.click(screen.getByRole('button', { name: 'Reject' }))
    const dialog = await screen.findByRole('dialog', { name: 'Reject order SO-1042?' })
    await user.type(within(dialog).getByRole('textbox', { name: /Reason/ }), 'not asked for')
    await user.click(within(dialog).getByRole('button', { name: 'Reject and cancel' }))
    await waitFor(() => expect(calls.find((c) => c.path === '/v1/connect/mcp/confirmations/mc1/reject')?.body).toEqual({ reason: 'not asked for' }))
    await waitFor(() => expect(screen.queryByText('Assistant orders waiting for you')).toBeNull())
  })
})
