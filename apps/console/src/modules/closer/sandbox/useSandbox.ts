import { useCallback, useEffect, useMemo, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { ProblemError } from '@owletly/sdk'
import { closer, closerKeys, type CloserChannel, type Message, type SandboxInput, type TurnResult } from '@owletly/sdk/modules/closer'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { safeStorage } from '@owletly/ui'
import { newSandboxUserId } from '../lib/text'
import { useConversation, useMessages } from '../inbox/hooks'

/** One simulated customer per channel, remembered per browser so a reload continues the chat. */
export interface SandboxSession {
  externalUserId: string
  name: string
  conversationId?: string
  /** Messages before this instant belong to an earlier run (after "Start over"). */
  since?: string
}

const KEY = 'owletly.closer.sandbox.v1'

const NAMES = ['Rumana Akter', 'Tanvir Hasan', 'Sadia Islam', 'Arif Chowdhury', 'Farhana Yasmin', 'Mahin Rahman']

function freshSession(): SandboxSession {
  return { externalUserId: newSandboxUserId(), name: NAMES[Math.floor(Math.random() * NAMES.length)]! }
}

const CHANNELS: CloserChannel[] = ['messenger', 'instagram', 'whatsapp']

/** Stored sessions, with a fresh simulated customer for any channel that has none yet. */
function load(): Record<CloserChannel, SandboxSession> {
  let stored: Partial<Record<CloserChannel, SandboxSession>> = {}
  try {
    const raw = safeStorage.get(KEY)
    if (raw) stored = JSON.parse(raw) as Partial<Record<CloserChannel, SandboxSession>>
  } catch {
    /* unreadable storage: start fresh */
  }
  const out = {} as Record<CloserChannel, SandboxSession>
  for (const ch of CHANNELS) out[ch] = stored[ch]?.externalUserId ? stored[ch] : freshSession()
  return out
}

export interface PendingTurn {
  text: string
  at: string
}

export function useSandbox(channel: CloserChannel) {
  const qc = useQueryClient()
  // Every channel has its simulated customer from the first render (the lazy initialiser runs once).
  const [sessions, setSessions] = useState(load)
  const session: SandboxSession | null = sessions[channel] ?? null
  const [pending, setPending] = useState<PendingTurn | null>(null)
  const [last, setLast] = useState<TurnResult | null>(null)

  useEffect(() => {
    safeStorage.set(KEY, JSON.stringify(sessions))
  }, [sessions])

  // The last turn belongs to the channel it was sent on (state adjusted while rendering, not in an effect).
  const [lastFor, setLastFor] = useState(channel)
  if (channel !== lastFor) {
    setLastFor(channel)
    setLast(null)
  }

  const update = useCallback((patch: Partial<SandboxSession>) => {
    setSessions((s) => ({ ...s, [channel]: { ...(s[channel] ?? freshSession()), ...patch } }))
  }, [channel])

  const conversation = useConversation(session?.conversationId)
  const messagesQ = useMessages(session?.conversationId)

  // A stored conversation that no longer exists (database reset): start a new customer, once per error.
  const [handledError, setHandledError] = useState<unknown>(null)
  const gone = conversation.error instanceof ProblemError && conversation.error.status === 404
  if (gone && conversation.error !== handledError) {
    setHandledError(conversation.error)
    setSessions((s) => ({ ...s, [channel]: freshSession() }))
  }

  const sinceIso = session?.since
  const messages = useMemo<Message[]>(() => {
    const all = messagesQ.data?.pages.flatMap((p) => p.data) ?? []
    const since = sinceIso ? new Date(sinceIso).getTime() : 0
    const seen = new Set<string>()
    const out: Message[] = []
    for (const m of all) {
      if (seen.has(m.id) || new Date(m.created_at).getTime() < since) continue
      seen.add(m.id)
      out.push(m)
    }
    return out.reverse()
  }, [messagesQ.data, sinceIso])

  const send = useOwletlyMutation(
    (c, input: Omit<SandboxInput, 'channel' | 'external_user_id'>) => {
      if (!session) throw new Error('The sandbox is still starting. Try again in a moment.')
      return closer.trySandbox(c, { channel, external_user_id: session.externalUserId, name: session.name, ...input })
    },
    {
      onMutate: (input) => setPending({ text: input.text || (input.attachments?.length ? 'Photo' : ''), at: new Date().toISOString() }),
      onSuccess: (res) => {
        setLast(res)
        if (res.conversation.id !== session?.conversationId) update({ conversationId: res.conversation.id })
        qc.setQueryData(closerKeys.conversation(res.conversation.id), res.conversation)
        return qc.invalidateQueries({ queryKey: closerKeys.messages(res.conversation.id) })
      },
      onSettled: () => setPending(null),
    },
  )

  const reset = useOwletlyMutation(
    async (c) => {
      if (!session) return null
      try {
        return await closer.resetSandbox(c, { channel, external_user_id: session.externalUserId })
      } catch (e) {
        // Nothing to reset yet (no message sent): fine.
        if (e instanceof ProblemError && e.status === 404) return null
        throw e
      }
    },
    {
      onSuccess: (conv) => {
        setLast(null)
        // The server's clock decides what counts as "before the reset" (a fast laptop clock would hide replies).
        if (conv) {
          update({ since: conv.updated_at })
          qc.setQueryData(closerKeys.conversation(conv.id), conv)
        }
      },
    },
  )

  const resumeAi = useOwletlyMutation((c) => closer.setAutopilot(c, session!.conversationId!, true), {
    onSuccess: (conv) => {
      qc.setQueryData(closerKeys.conversation(conv.id), conv)
      void qc.invalidateQueries({ queryKey: closerKeys.messages(conv.id) })
    },
  })

  /** A brand-new simulated customer (new conversation, new contact). */
  const newCustomer = useCallback(() => {
    setLast(null)
    setSessions((s) => ({ ...s, [channel]: freshSession() }))
  }, [channel])

  const started = messages.length > 0 || Boolean(pending)
  return {
    session,
    update,
    conversation: session?.conversationId ? conversation.data : undefined,
    messages,
    messagesLoading: Boolean(session?.conversationId) && messagesQ.isPending,
    pending,
    last,
    send,
    reset,
    resumeAi,
    newCustomer,
    started,
  }
}
