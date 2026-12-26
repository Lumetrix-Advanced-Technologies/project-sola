import { useQueryClient } from '@tanstack/react-query'
import type { ProblemError, OwletlyClient } from '@owletly/sdk'
import { closer, closerKeys, type Conversation, type ConversationListParams } from '@owletly/sdk/modules/closer'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { usePagedQuery } from '@owletly/ui/query'

const LIST_POLL_MS = 15_000
const THREAD_POLL_MS = 8_000

/** Keep polling a thread unless the server said it does not exist (deleted, other workspace, mistyped link). */
const pollUnlessGone = (q: { state: { error: unknown } }) => ((q.state.error as ProblemError | null)?.status === 404 ? false : THREAD_POLL_MS)

export function useOverview() {
  return useOwletlyQuery(closerKeys.overview(), (c, { signal }) => closer.overview(c, { signal }), { refetchInterval: 30_000 })
}

export function useConversations(params: ConversationListParams) {
  return usePagedQuery(closerKeys.conversations(params), (c, cursor, signal) => closer.listConversations(c, { ...params, limit: 40, cursor }, { signal }), {
    refetchInterval: LIST_POLL_MS,
  })
}

export function useConversation(id: string | undefined) {
  return useOwletlyQuery(closerKeys.conversation(id ?? ''), (c, { signal }) => closer.getConversation(c, id!, { signal }), {
    enabled: Boolean(id),
    refetchInterval: pollUnlessGone,
  })
}

export function useMessages(id: string | undefined) {
  return usePagedQuery(closerKeys.messages(id ?? ''), (c, cursor, signal) => closer.listMessages(c, id!, { limit: 50, cursor }, { signal }), {
    enabled: Boolean(id),
    refetchInterval: pollUnlessGone,
  })
}

export function useQuickReplies() {
  return useOwletlyQuery(closerKeys.quickReplies(), (c, { signal }) => closer.listQuickReplies(c, undefined, { signal }), { staleTime: 5 * 60_000 })
}

/**
 * Inbox mutations that return the updated conversation: write it into the cache at once (the thread header
 * and rail update without a round trip), then refresh the list and counters in the background.
 */
export function useConversationAction<V>(fn: (client: OwletlyClient, variables: V) => Promise<Conversation>, opts?: { onSuccess?: (c: Conversation) => void }) {
  const qc = useQueryClient()
  return useOwletlyMutation<Conversation, V>(fn, {
    onSuccess: (conv) => {
      qc.setQueryData(closerKeys.conversation(conv.id), (old: Conversation | undefined) => ({ ...old, ...conv, last_message: old?.last_message ?? conv.last_message }))
      void qc.invalidateQueries({ queryKey: ['closer', 'conversations'] })
      void qc.invalidateQueries({ queryKey: closerKeys.overview() })
      void qc.invalidateQueries({ queryKey: closerKeys.messages(conv.id) })
      opts?.onSuccess?.(conv)
    },
  })
}
