import { describe, expect, it } from 'vitest'
import { screen, within } from '@testing-library/react'
import type { Conversation, Message } from '@owletly/sdk/modules/closer'
import { fakeApi, me, renderAt } from '../../payments/test/harness'
import { billedTypeHint, billedTypeLabel, billingFlags, flagLabel } from '../lib/labels'
import { ConversationList } from './ConversationList'
import { Thread } from './Thread'

// The founders' fix of 2026-12-12: a customer conversation (one customer, up to 24 hours or 20 replies) is charged as an
// auto-reply (rules and templates, no AI model) or an AI chat (an AI model replied), the highest type used, never both;
// the seller's inbox labels each conversation "Auto-reply" or "AI chat" so the seller sees what they paid for.

const AGENT = { roles: ['agent'], permissions: ['closer.read', 'closer.conversation.manage'] }

function convo(over: Partial<Conversation>): Conversation {
  return {
    id: 'c1',
    contact_id: null,
    channel: 'messenger',
    account_id: 'page-1',
    external_thread_id: 't1',
    sandbox: false,
    customer_name: 'Rasel Ahmed',
    status: 'open',
    assignee_user_id: null,
    autopilot: true,
    stage: 'browsing',
    context: { ai_turns: 0 },
    ad_referral: null,
    source: 'organic',
    language: 'bn',
    handoff_reason: null,
    handed_off_at: null,
    outcome: null,
    order_id: null,
    last_message_at: '2026-12-12T03:00:00Z',
    last_inbound_at: '2026-12-12T03:00:00Z',
    last_outbound_at: '2026-12-12T03:00:00Z',
    unread_count: 0,
    closed_at: null,
    version: 1,
    created_at: '2026-12-12T02:00:00Z',
    updated_at: '2026-12-12T03:00:00Z',
    window_open: true,
    last_message: { direction: 'out', sender: 'ai', type: 'text', body: 'Ji, ache.', created_at: '2026-12-12T03:00:00Z' },
    ...over,
  } as Conversation
}

const msg = (over: Partial<Message>): Message =>
  ({
    id: 'm1',
    conversation_id: 'c1',
    channel: 'messenger',
    direction: 'out',
    sender: 'ai',
    type: 'text',
    body: 'Hello',
    attachments: [],
    status: 'sent',
    flags: [],
    created_at: '2026-12-12T03:00:00Z',
    ...over,
  }) as unknown as Message

describe('the conversation’s billed type, in words', () => {
  it('labels a conversation “Auto-reply” or “AI chat”, and nothing when it was never metered', () => {
    expect(billedTypeLabel({ billed_type: 'auto_reply' })).toBe('Auto-reply')
    expect(billedTypeLabel({ billed_type: 'ai_chat' })).toBe('AI chat')
    expect(billedTypeLabel({})).toBeUndefined()
    expect(billedTypeHint('auto_reply')).toMatch(/only rules and templates answered this customer conversation \(one customer, up to 24 hours or 20 replies\), no AI model/)
    expect(billedTypeHint('ai_chat')).toMatch(/^Charged as an AI chat: the AI wrote at least one reply/)
  })

  it('reads the billing flags of the agent’s replies only; never quotes a price', () => {
    expect(billingFlags({ direction: 'out', flags: ['ai_chat_upgrade', 'transcribed'] })).toEqual(['ai_chat_upgrade'])
    expect(billingFlags({ direction: 'in', flags: ['ai_chat'] })).toEqual([])
    expect(flagLabel('auto_reply')).toBe('Auto-reply conversation')
    expect(flagLabel('ai_chat')).toBe('AI chat conversation')
    expect(flagLabel('ai_chat_upgrade')).toBe('Upgraded to AI chat')
    expect(flagLabel('tokens_exhausted')).toBe('Holding reply: no tokens left')
    for (const t of [billedTypeHint('auto_reply'), billedTypeHint('ai_chat')]) expect(t).not.toMatch(/৳|Tk|token|per reply/i)
  })
})

describe('the seller’s inbox', () => {
  it('labels each conversation row with what it was charged as', async () => {
    const rows = [
      convo({ id: 'c1', customer_name: 'Rasel Ahmed', billed_type: 'ai_chat' }),
      convo({ id: 'c2', customer_name: 'Nusrat Jahan', billed_type: 'auto_reply' }),
      convo({ id: 'c3', customer_name: 'Tanvir Hossain' }),
    ]
    const { client } = fakeApi([
      ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...AGENT, pack: 'BD' }) } : undefined),
      ({ path }) => (path === '/v1/closer/conversations' ? { body: { data: rows, next_cursor: null } } : undefined),
      ({ path }) => (path === '/v1/closer/overview' ? { body: { counts: {}, agent: {} } } : undefined),
    ])
    renderAt(<ConversationList view="open" channel="" q="" onChange={() => {}} teamName={() => undefined} myId="u1" />, { path: '/closer', client, roles: AGENT.roles })
    const list = await screen.findByRole('list', { name: '3 conversations' })
    const row = (name: string) => within(list).getByText(name).closest('li')!
    expect(within(row('Rasel Ahmed')).getByText('AI chat')).toBeInTheDocument()
    expect(within(row('Rasel Ahmed')).getByText('AI chat').closest('[title]')).toHaveAttribute('title', expect.stringMatching(/^Charged as an AI chat/))
    expect(within(row('Nusrat Jahan')).getByText('Auto-reply')).toBeInTheDocument()
    expect(within(row('Tanvir Hossain')).queryByText(/Auto-reply|AI chat/)).toBeNull()
  })

  it('shows the label in the open conversation and marks the replies that opened, upgraded or held it', async () => {
    const c = convo({ id: 'c9', billed_type: 'ai_chat' })
    const messages = [
      msg({ id: 'm4', body: 'Ami apnake janabo.', flags: ['tokens_exhausted'], created_at: '2026-12-12T03:20:00Z' }),
      msg({ id: 'm3', body: 'Lal ta 1,290 taka.', flags: ['ai_chat_upgrade'], created_at: '2026-12-12T03:10:00Z' }),
      msg({ id: 'm2', direction: 'in', sender: 'customer', body: 'Dam koto?', created_at: '2026-12-12T03:05:00Z' }),
      msg({ id: 'm1', body: 'Assalamu alaikum!', sender: 'ai', flags: ['auto_reply'], created_at: '2026-12-12T03:00:00Z' }),
    ]
    const { client } = fakeApi([
      ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...AGENT, pack: 'BD' }) } : undefined),
      ({ path }) => (path === '/v1/closer/conversations/c9/messages' ? { body: { data: messages, next_cursor: null } } : undefined),
      ({ path }) => (path === '/v1/closer/quick-replies' ? { body: { data: [] } } : undefined),
    ])
    const perms = { loading: false, can: () => true, userId: 'u1', roles: [] }
    renderAt(<Thread conversation={c} perms={perms} teamName={() => undefined} />, { path: '/closer/c/c9', client, roles: AGENT.roles })
    const header = screen.getByRole('banner')
    expect(within(header).getByText('AI chat')).toBeInTheDocument()
    expect(await screen.findByText('Auto-reply conversation')).toHaveAttribute('title', expect.stringMatching(/charged as an auto-reply/))
    expect(screen.getByText('Upgraded to AI chat')).toHaveAttribute('title', expect.stringMatching(/only the difference is charged/))
    expect(screen.getByText('Holding reply: no tokens left')).toHaveAttribute('title', expect.stringMatching(/Nothing was charged/))
  })
})
