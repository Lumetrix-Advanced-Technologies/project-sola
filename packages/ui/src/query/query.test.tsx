import { describe, expect, it, vi } from 'vitest'
import { act, renderHook, waitFor } from '@testing-library/react'
import type { ReactNode } from 'react'
import type { QueryClient } from '@tanstack/react-query'
import { createClient, type Page } from '@owletly/sdk'
import { OwletlyProvider, createOwletlyQueryClient } from '@owletly/sdk/react'
import { pagingProps, useCursorList, useInvalidate, usePagedQuery, usePagedRows } from './query'

const PAGES: Record<string, Page<number>> = {
  first: { data: [1, 2], next_cursor: 'b' },
  b: { data: [3], next_cursor: 'c' },
  c: { data: [4], next_cursor: null },
}
const fetchPage = vi.fn(async (_c: unknown, cursor: string | null) => PAGES[cursor ?? 'first']!)

function wrapper(qc: QueryClient = createOwletlyQueryClient()) {
  const client = createClient({ fetch: () => Promise.reject(new Error('no network in tests')) })
  return ({ children }: { children: ReactNode }) => (
    <OwletlyProvider client={client} queryClient={qc}>
      {children}
    </OwletlyProvider>
  )
}

describe('the query kit', () => {
  it('pages through a cursor list until the last page has no cursor', async () => {
    // spread, as a component reads it: a property first read after a change would not re-render (tracked results)
    const { result } = renderHook(() => ({ ...usePagedQuery(['n'], fetchPage) }), { wrapper: wrapper() })
    await waitFor(() => expect(result.current.isSuccess).toBe(true))
    expect(fetchPage).toHaveBeenLastCalledWith(expect.anything(), null, expect.any(AbortSignal))
    await act(() => result.current.fetchNextPage())
    await waitFor(() => expect(result.current.data?.pages).toHaveLength(2))
    await act(() => result.current.fetchNextPage())
    await waitFor(() => expect(result.current.data?.pages.flatMap((p) => p.data)).toEqual([1, 2, 3, 4]))
    expect(result.current.hasNextPage).toBe(false)
  })

  it('flattens the loaded rows in order', async () => {
    const { result } = renderHook(() => usePagedRows(['rows'], fetchPage), { wrapper: wrapper() })
    expect(result.current.rows).toBeUndefined()
    await waitFor(() => expect(result.current.rows).toEqual([1, 2]))
    const paging = pagingProps(result.current)
    expect(paging).toMatchObject({ hasMore: true, loadingMore: false })
    act(() => paging.onLoadMore())
    await waitFor(() => expect(result.current.rows).toEqual([1, 2, 3]))
  })

  it('keeps a growing list under its key plus "pages", with load more, and is not pending while disabled', async () => {
    const qc = createOwletlyQueryClient()
    const { result, rerender } = renderHook(({ enabled }) => useCursorList(['list'], fetchPage, { enabled }), { wrapper: wrapper(qc), initialProps: { enabled: false } })
    expect(result.current.isPending).toBe(false)
    rerender({ enabled: true })
    await waitFor(() => expect(result.current.rows).toEqual([1, 2]))
    expect(result.current.hasMore).toBe(true)
    expect(pagingProps(result.current)).toEqual({ hasMore: true, loadingMore: false, onLoadMore: result.current.loadMore })
    act(() => result.current.loadMore())
    await waitFor(() => expect(result.current.rows).toEqual([1, 2, 3]))
    expect(qc.getQueryCache().find({ queryKey: ['list', 'pages'] })).toBeDefined()
    // no stale time given: stale at once, whatever the client's default
    expect(qc.getQueryCache().find({ queryKey: ['list', 'pages'] })?.isStale()).toBe(true)
  })

  it('invalidates every query under a key', async () => {
    const qc = createOwletlyQueryClient()
    qc.setQueryData(['area', 'a'], 1)
    qc.setQueryData(['other'], 2)
    const { result } = renderHook(() => useInvalidate(['area']), { wrapper: wrapper(qc) })
    await act(() => result.current())
    expect(qc.getQueryState(['area', 'a'])?.isInvalidated).toBe(true)
    expect(qc.getQueryState(['other'])?.isInvalidated).toBe(false)
  })
})
