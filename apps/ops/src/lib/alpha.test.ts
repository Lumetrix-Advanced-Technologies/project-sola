import { describe, expect, it, vi } from 'vitest'
import type { OwletlyClient } from '@owletly/sdk'
import { ALPHA_ACTIONS, emailedInvitationOf, oneTimePasswordOf, parseEmails, runAlpha, slugFromName } from './alpha'

describe('the alpha actions in ops', () => {
  it('name the manifest actions of owletly-core (ops and identity) and which are dangerous', () => {
    expect(ALPHA_ACTIONS.createTesterWorkspace).toEqual({ module: 'ops', key: 'ops.create_tester_workspace', dangerous: false })
    expect(ALPHA_ACTIONS.addWorkspaceMember.key).toBe('ops.add_workspace_member')
    expect(ALPHA_ACTIONS.allowlistRemove).toEqual({ module: 'identity', key: 'identity.access_allowlist_remove', dangerous: true })
    expect(ALPHA_ACTIONS.resetTwoStep.dangerous).toBe(true)
  })

  it('run through the audited action endpoint, confirming only a dangerous one', async () => {
    const post = vi.fn(async (_path: string, _body: unknown) => ({ result: { removed: 1 } }))
    const c = { post } as unknown as OwletlyClient
    await expect(runAlpha(c, 'allowlistRemove', { emails: ['a@b.example'] }, { reason: 'left the alpha' })).resolves.toEqual({ removed: 1 })
    expect(post.mock.calls[0]![0]).toBe('/ops/v1/modules/identity/actions/identity.access_allowlist_remove')
    expect(post.mock.calls[0]![1]).toEqual({ input: { emails: ['a@b.example'] }, tenant_id: null, confirm: true, reason: 'left the alpha' })
    await runAlpha(c, 'addWorkspaceMember', { email: 'x@y.example', name: 'X' }, { tenantId: 't1' })
    expect(post.mock.calls[1]![0]).toBe('/ops/v1/modules/ops/actions/ops.add_workspace_member')
    expect(post.mock.calls[1]![1]).toEqual({ input: { email: 'x@y.example', name: 'X' }, tenant_id: 't1', confirm: undefined, reason: undefined })
  })

  it('make a workspace slug from its name', () => {
    expect(slugFromName('Rangpur Crafts')).toBe('rangpur-crafts')
    expect(slugFromName('  Team: Shamim  ')).toBe('team-shamim')
    expect(slugFromName('Café Ñandú & Co.')).toBe('cafe-nandu-co')
    expect(slugFromName('a'.repeat(80))).toHaveLength(63)
  })

  it('read emails one per line or comma-separated, once each', () => {
    expect(parseEmails('Mina@Shop.example, rafi@shop.example\nmina@shop.example nope')).toEqual({ valid: ['mina@shop.example', 'rafi@shop.example'], invalid: ['nope'] })
    expect(parseEmails('  ')).toEqual({ valid: [], invalid: [] })
  })

  it('find the one-time password a result carries', () => {
    expect(oneTimePasswordOf({ temporary_password: 'pw' })).toBe('pw')
    expect(oneTimePasswordOf({})).toBeNull()
    expect(oneTimePasswordOf(null)).toBeNull()
  })

  it('say where the one-time password went when owletly-core emailed it (invitation_sent, no password shown)', () => {
    expect(emailedInvitationOf({ email: 'mina@shop.test', invitation_sent: true })).toBe('mina@shop.test')
    expect(emailedInvitationOf({ email: 'mina@shop.test', temporary_password: 'pw' })).toBeNull()
    expect(emailedInvitationOf({ email: 'mina@shop.test' })).toBeNull()
    expect(emailedInvitationOf(null)).toBeNull()
  })
})
