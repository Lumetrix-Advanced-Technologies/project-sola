import { useQueryClient } from '@tanstack/react-query'
import { books, booksKeys, type AccountView } from '@owletly/sdk/modules/books'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { useCursorList as useGrowingList } from '@owletly/ui/query'

/** Company, fiscal year and lock dates (rarely changes). */
export function useCompany() {
  return useOwletlyQuery(booksKeys.company(), (c, { signal }) => books.getCompany(c, { signal }), { staleTime: 5 * 60_000 })
}

/** The whole chart (active accounts), with current balances. Shared by pickers, the tree and the overview. */
export function useAccounts(opts?: { archived?: boolean }) {
  const params = opts?.archived ? { archived: true } : undefined
  return useOwletlyQuery(booksKeys.accounts(params), (c, { signal }) => books.listAccounts(c, params, { signal }).then((r) => r.data), {
    staleTime: 60_000,
  })
}

/** code → account lookup over the active chart. */
export function useAccountIndex(): {
  byId: Map<string, AccountView>
  byCode: Map<string, AccountView>
  isPending: boolean
} {
  const q = useAccounts()
  const byId = new Map<string, AccountView>()
  const byCode = new Map<string, AccountView>()
  for (const a of q.data ?? []) {
    byId.set(a.id, a)
    byCode.set(a.code, a)
  }
  return { byId, byCode, isPending: q.isPending }
}

export function useJournals() {
  return useOwletlyQuery(booksKeys.journals(), (c, { signal }) => books.listJournals(c, { signal }).then((r) => r.data), { staleTime: 10 * 60_000 })
}

export function useTaxes() {
  return useOwletlyQuery(booksKeys.taxes(), (c, { signal }) => books.listTaxes(c, { archived: true }, { signal }).then((r) => r.data), {
    staleTime: 5 * 60_000,
  })
}

/** After any books write: everything under ["books"] is stale (balances, reports, lists all move together). */
export function useBooksWritten() {
  const qc = useQueryClient()
  return () => void qc.invalidateQueries({ queryKey: booksKeys.all })
}

/** The kit's growing list ("Load more") with the 30 s freshness of the books lists. */
export const useCursorList: typeof useGrowingList = (key, fetchPage, options) => useGrowingList(key, fetchPage, { staleTime: 30_000, ...options })

/** The workspace's country-locked tax regime, registration and code states (GET /v1/books/tax-regime). */
const taxRegimeKey = [...booksKeys.all, 'tax-regime'] as const
export function useTaxRegime() {
  return useOwletlyQuery(taxRegimeKey, (c, { signal }) => books.getTaxRegime(c, { signal }), { staleTime: 5 * 60_000 })
}
