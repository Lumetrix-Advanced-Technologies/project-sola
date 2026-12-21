import { describe, expect, it } from 'vitest'
import { ProblemError } from '@owletly/sdk'
import type { WebhookEventType } from '@owletly/sdk/modules/developer'
import { claudeCodeCommand, claudeCodeJson, claudeDesktopJson, curlCheck, envLine, genericSetup, mcpUrl, splitTools, toolSummary } from './mcp'
import { PRESETS, ROLE_CHOICES, canActMcp, effectiveScopes, isMcpKey, keyNameError, presetById, presetOf, scopeChips } from './scopes'
import { deliveryLabel, endpointState, endpointUrlError, groupEvents, groupState, matchEvent, responseText, splitUrl } from './webhooks'
import { problemMessage } from './problem'

describe('API key roles', () => {
  const help = (r: string) => ROLE_CHOICES.find((c) => c.value === r)!.help
  it('describes what each role may change the way the server grants it (rbac.go), so the smallest role really does the job', () => {
    expect(ROLE_CHOICES.map((c) => c.value)).toEqual(['owner', 'admin', 'sales', 'warehouse', 'accountant', 'marketer', 'viewer'])
    // marketer = pulse.*, play.*, try.*: no checkout.* (Sales) and no stock.product.* (Warehouse)
    expect(help('marketer')).toMatch(/Ad attribution, profit dashboards, try-on/)
    expect(help('marketer')).toMatch(/cannot create checkout links or change products/)
    expect(help('sales')).toMatch(/checkout and try-on links/)
    expect(help('warehouse')).toMatch(/Products and stock/)
    // accountant = books.* only: no payments provider or payout promises
    expect(help('accountant')).toMatch(/^The books/)
    expect(help('accountant')).not.toMatch(/payouts/)
    // identity.owner.* never travels on a key
    expect(help('owner')).toMatch(/The same as Admin/)
    expect(help('owner')).not.toMatch(/workspace itself/)
  })
})

describe('API key access presets', () => {
  it('maps every preset to the SDK scopes and back', () => {
    for (const p of PRESETS) expect(presetOf(p.scopes)?.id).toBe(p.id)
    expect(presetById('assistant').scopes).toEqual(['mcp:write'])
    expect(presetById('zapier').scopes).toEqual(['read', 'write', 'webhooks:manage'])
  })

  it('reads implied scopes the way the server stores them', () => {
    // the API answers the expanded set: write ⇒ read, mcp:write ⇒ mcp:read
    expect(presetOf(['mcp:read', 'mcp:write'])?.id).toBe('assistant')
    expect(presetOf(['read', 'write'])?.id).toBe('rest')
    expect(presetOf(['read', 'mcp:read'])).toBeNull()
    expect([...effectiveScopes(['write'])].sort()).toEqual(['read', 'write'])
  })

  it('shows short chips without the implied scope', () => {
    expect(scopeChips(['read', 'write', 'webhooks:manage'])).toEqual(['REST write', 'Webhooks'])
    expect(scopeChips(['mcp:read', 'mcp:write'])).toEqual(['MCP act'])
    expect(scopeChips(['read', 'mcp:read'])).toEqual(['REST read', 'MCP look'])
  })

  it('tells MCP keys and acting keys apart', () => {
    expect(isMcpKey({ scopes: ['mcp:write'] })).toBe(true)
    expect(isMcpKey({ scopes: ['read', 'write'] })).toBe(false)
    expect(canActMcp({ scopes: ['mcp:read'] })).toBe(false)
    expect(canActMcp({ scopes: ['mcp:write'] })).toBe(true)
  })

  it('checks the key name like the API (1 to 100 characters)', () => {
    expect(keyNameError('  ')).toMatch(/name/)
    expect(keyNameError('x'.repeat(101))).toMatch(/100/)
    expect(keyNameError('Zapier')).toBeNull()
  })
})

describe('MCP setups', () => {
  it('uses the absolute endpoint the API announces', () => {
    expect(mcpUrl({ endpoint: 'http://localhost:8080/mcp', endpoint_path: '/mcp' }, '', 'http://localhost:5173')).toBe('http://localhost:8080/mcp')
    expect(mcpUrl({ endpoint: 'https://api.owletly.com/mcp' }, 'https://other.example', 'x')).toBe('https://api.owletly.com/mcp')
    expect(mcpUrl({ endpoint: 'HTTPS://MCP.Owletly.com/mcp' }, '', 'https://app.owletly.com')).toBe('https://mcp.owletly.com/mcp')
  })

  it('falls back to the path on the API base for an older server, and never shows anything but http(s)', () => {
    expect(mcpUrl({ endpoint: '/mcp' }, '', 'http://localhost:5181')).toBe('http://localhost:5181/mcp')
    expect(mcpUrl({ endpoint: '', endpoint_path: '/mcp' }, 'https://api.owletly.com/', 'https://app.owletly.com')).toBe('https://api.owletly.com/mcp')
    expect(mcpUrl(undefined, '', 'https://app.owletly.com')).toBe('https://app.owletly.com/mcp')
    expect(mcpUrl({ endpoint: null }, '/api', 'https://app.owletly.com')).toBe('https://app.owletly.com/api/mcp')
    expect(mcpUrl({ endpoint_path: 'mcp' }, 'https://owletly.com/core/', 'https://app.owletly.com')).toBe('https://owletly.com/core/mcp')
    expect(mcpUrl({ endpoint: 'javascript:alert(1)' }, '', 'https://app.owletly.com')).toBe('https://app.owletly.com/mcp')
    expect(mcpUrl({ endpoint: 'ftp://files.example.com/mcp' }, 'https://api.owletly.com', 'https://app.owletly.com')).toBe('https://api.owletly.com/mcp')
    expect(mcpUrl({ endpoint: '/mcp' }, '', 'null')).toBe('http://localhost/mcp')
    expect(mcpUrl({ endpoint: '/mcp' }, 'data:text/plain,x', 'https://app.owletly.com')).toBe('https://app.owletly.com/mcp')
  })

  it('never holds a secret: snippets read it from the environment or show where to paste it', () => {
    const key = { name: 'Claude', prefix: 'owletly_sk_AbC123' }
    const url = 'https://api.owletly.com/mcp'
    expect(claudeCodeCommand(url)).toBe('claude mcp add --transport http Owletly https://api.owletly.com/mcp --header "Authorization: Bearer $OWLETLY_API_KEY"')
    expect(JSON.parse(claudeCodeJson(url))).toEqual({ mcpServers: { owletly: { type: 'http', url, headers: { Authorization: 'Bearer ${OWLETLY_API_KEY}' } } } })
    const desktop = JSON.parse(claudeDesktopJson(url, key))
    expect(desktop.mcpServers.owletly.args).toEqual(['-y', 'mcp-remote', url, '--header', 'Authorization:${OWLETLY_AUTH}'])
    expect(desktop.mcpServers.owletly.env.OWLETLY_AUTH).toBe('Bearer <the secret of “Claude”, starting owletly_sk_AbC123>')
    expect(genericSetup(url, key)).toContain('starting owletly_sk_AbC123')
    expect(envLine(key)).toMatch(/^export OWLETLY_API_KEY='<the secret of “Claude”/)
  })

  it('adds --allow-http only for a plain-http server that is not this computer', () => {
    expect(claudeDesktopJson('http://localhost:8080/mcp')).not.toContain('--allow-http')
    expect(claudeDesktopJson('http://192.168.1.10:8080/mcp')).toContain('--allow-http')
  })

  it('builds a tools/list check with the modern protocol headers', () => {
    const c = curlCheck('https://api.owletly.com/mcp', '2026-07-28')
    expect(c).toContain("-H 'MCP-Protocol-Version: 2026-07-28' -H 'Mcp-Method: tools/list'")
    expect(c).toContain('"io.modelcontextprotocol/protocolVersion":"2026-07-28"')
    expect(c).toContain('Bearer $OWLETLY_API_KEY')
  })

  it('summarises a tool with its first sentence, not cut at "e.g."', () => {
    expect(toolSummary({ description: 'Lists orders. Filter by status.' })).toBe('Lists orders.')
    expect(toolSummary({ description: 'Corrects stock (signed change, e.g. +3) in one warehouse. Reason required.' })).toBe('Corrects stock (signed change, e.g. +3) in one warehouse.')
    expect(toolSummary({ description: 'No full stop at all' })).toBe('No full stop at all')
  })

  it('splits read and write tools', () => {
    const t = (name: string, scope: 'mcp:read' | 'mcp:write') => ({ name, scope }) as never
    const s = splitTools([t('a', 'mcp:read'), t('b', 'mcp:write'), t('c', 'mcp:read')])
    expect(s.read.map((x: { name: string }) => x.name)).toEqual(['a', 'c'])
    expect(s.write.map((x: { name: string }) => x.name)).toEqual(['b'])
  })
})

const ev = (type: string, group: string): WebhookEventType => ({ type, group: group as WebhookEventType['group'], description: `${type} happened`, fields: ['order_id'] })

describe('webhook helpers', () => {
  it('groups the catalog in picker order and keeps unknown groups last', () => {
    const g = groupEvents([ev('stock.product.created', 'stock'), ev('sales.order.created', 'orders'), ev('x.y', 'future')])
    expect(g.map((x) => x.id)).toEqual(['orders', 'stock', 'future'])
  })

  it('knows a group checkbox state and searches type, text and group', () => {
    const types = [ev('sales.order.created', 'orders'), ev('sales.order.dispatched', 'orders')]
    expect(groupState(types, new Set())).toBe('none')
    expect(groupState(types, new Set(['sales.order.created']))).toBe('some')
    expect(groupState(types, new Set(types.map((t) => t.type)))).toBe('all')
    expect(matchEvent(types[1]!, 'DISPATCH')).toBe(true)
    expect(matchEvent(types[1]!, 'orders')).toBe(true)
    expect(matchEvent(types[1]!, 'payout')).toBe(false)
  })

  it('explains each endpoint state, auto-disable included', () => {
    const base = { status: 'active' as const, consecutive_failures: 0, disabled_reason: '' as const }
    expect(endpointState(base).label).toBe('Active')
    expect(endpointState({ ...base, consecutive_failures: 3, last_error: 'HTTP 500' })).toMatchObject({ pill: 'degraded', label: 'Failing (3 in a row)' })
    const auto = endpointState({ ...base, status: 'disabled', disabled_reason: 'failures' })
    expect(auto).toMatchObject({ pill: 'down', label: 'Stopped after failures', disabled: true })
    expect(auto.detail).toMatch(/switch the endpoint on again/)
    expect(endpointState({ ...base, status: 'disabled', disabled_reason: 'failures', notice: 'Server notice' }).detail).toBe('Server notice')
    expect(endpointState({ ...base, status: 'disabled', disabled_reason: 'owner' }).label).toBe('Off')
    expect(endpointState({ ...base, status: 'disabled', disabled_reason: 'ops' }).label).toBe('Stopped by Owletly')
  })

  it('accepts http and local receivers in test mode only', () => {
    expect(endpointUrlError('', 'live')).toMatch(/Enter/)
    expect(endpointUrlError('hooks.example.com', 'live')).toMatch(/full web address/)
    expect(endpointUrlError('ftp://x.example.com', 'live')).toMatch(/https/)
    expect(endpointUrlError('https://u:p@x.example.com', 'live')).toMatch(/password/)
    expect(endpointUrlError('http://127.0.0.1:5190/hook', 'live')).toMatch(/https addresses only/)
    expect(endpointUrlError('http://127.0.0.1:5190/hook', 'simulator')).toBeNull()
    expect(endpointUrlError('https://hooks.zapier.com/hooks/catch/1/a/', 'live')).toBeNull()
  })

  it('labels deliveries and responses', () => {
    expect(deliveryLabel({ status: 'pending', attempts: 0 }).label).toBe('Waiting')
    expect(deliveryLabel({ status: 'pending', attempts: 2 }).label).toBe('Retrying')
    expect(deliveryLabel({ status: 'failed', attempts: 12 }).tone).toBe('down')
    expect(responseText({ attempts: 0 })).toBe('Not sent yet')
    expect(responseText({ attempts: 1, response_status: 204, response_ms: 12 })).toBe('204 · 12 ms')
    expect(responseText({ attempts: 3 })).toBe('No answer')
    expect(splitUrl('https://hooks.example.com/a/b?x=1')).toEqual({ host: 'hooks.example.com', rest: '/a/b?x=1' })
  })
})

describe('open-platform problems in words', () => {
  const p = (status: number, code: string) => new ProblemError({ type: 'x', title: 't', status, code })
  it('explains a lost one-time secret and a key asking for more than it has', () => {
    expect(problemMessage(p(409, 'idempotent_secret_not_replayable'))).toMatch(/secret is never shown twice\. Revoke the new key/)
    expect(problemMessage(p(403, 'scope_exceeds_key'))).toMatch(/only with access it has itself/)
    expect(problemMessage(p(403, 'role_exceeds_key'))).toMatch(/only with a role it has itself/)
  })
})
