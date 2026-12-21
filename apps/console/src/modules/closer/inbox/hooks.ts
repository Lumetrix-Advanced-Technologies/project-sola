import { useInfiniteQuery, useQueryClient, type InfiniteData } from '@tanstack/react-query'
import type { Page, ProblemError, OwletlyClient } from '@owletly/sdk'
import { closer, closerKeys, type Conversation, type ConversationListParams, type Message } from '@owletly/sdk/modules/closer'
import { useOwletlyClient, useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'

const LIST_POLL_MS = 15_000
const THREAD_POLL_MS = 8_000

/** Keep polling a thread unless the server said it does not exist (deleted, other workspace, mistyped link). */
const pollUnlessGone = (q: { state: { error: unknown } }) => ((q.state.error as ProblemError | null)?.status === 404 ? false : THREAD_POLL_MS)

export function useOverview() {
  return useOwletlyQuery(closerKeys.overview(), (c, { signal }) => closer.overview(c, { signal }), { refetchInterval: 30_000 })
}

export function useConversations(params: ConversationListParams) {
  const client = useOwletlyClient()
  return useInfiniteQuery<Page<Conversation>, ProblemError, InfiniteData<Page<Conversation>>, ReturnType<typeof closerKeys.conversations>, string | null>({
    queryKey: closerKeys.conversations(params),
    queryFn: ({ pageParam, signal }) => closer.listConversations(client, { ...params, limit: 40, cursor: pageParam }, { signal }),
    initialPageParam: null,
    getNextPageParam: (last) => last.next_cursor,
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
  const client = useOwletlyClient()
  return useInfiniteQuery<Page<Message>, ProblemError, InfiniteData<Page<Message>>, ReturnType<typeof closerKeys.messages>, string | null>({
    queryKey: closerKeys.messages(id ?? ''),
    queryFn: ({ pageParam, signal }) => closer.listMessages(client, id!, { limit: 50, cursor: pageParam }, { signal }),
    initialPageParam: null,
    getNextPageParam: (last) => last.next_cursor,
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
