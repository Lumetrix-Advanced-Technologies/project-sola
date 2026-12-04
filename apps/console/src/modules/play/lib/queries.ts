import { useInfiniteQuery, useQueryClient, type InfiniteData } from '@tanstack/react-query'
import type { Page, ProblemError } from '@owletly/sdk'
import {
  play,
  playKeys,
  type Campaign,
  type ListCampaignsParams,
  type ListPlaysParams,
  type ListVouchersParams,
  type Play,
  type Voucher,
} from '@owletly/sdk/modules/play'
import { useOwletlyClient, useOwletlyQuery } from '@owletly/sdk/react'

export function useCampaigns(params: ListCampaignsParams) {
  const client = useOwletlyClient()
  return useInfiniteQuery<Page<Campaign>, ProblemError, InfiniteData<Page<Campaign>>, ReturnType<typeof playKeys.campaigns>, string | null>({
    queryKey: playKeys.campaigns(params),
    queryFn: ({ pageParam, signal }) => play.listCampaigns(client, { limit: 50, ...params, cursor: pageParam }, { signal }),
    initialPageParam: null,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    staleTime: 15_000,
  })
}

export function useCampaign(id: string | undefined) {
  return useOwletlyQuery(playKeys.campaign(id ?? ''), (c, { signal }) => play.getCampaign(c, id!, { signal }), { enabled: Boolean(id) })
}

export function useCampaignStats(id: string | undefined, enabled = true) {
  return useOwletlyQuery(playKeys.stats(id ?? ''), (c, { signal }) => play.campaignStats(c, id!, { signal }), {
    enabled: Boolean(id) && enabled,
    staleTime: 15_000,
  })
}

export function useOverview() {
  return useOwletlyQuery(playKeys.overview(), (c, { signal }) => play.overview(c, { signal }), { staleTime: 30_000 })
}

export function useMeta() {
  return useOwletlyQuery(playKeys.meta(), (c, { signal }) => play.meta(c, { signal }), { staleTime: 5 * 60_000 })
}

export function usePlays(params: ListPlaysParams) {
  const client = useOwletlyClient()
  return useInfiniteQuery<Page<Play>, ProblemError, InfiniteData<Page<Play>>, ReturnType<typeof playKeys.plays>, string | null>({
    queryKey: playKeys.plays(params),
    queryFn: ({ pageParam, signal }) => play.listPlays(client, { limit: 50, ...params, cursor: pageParam }, { signal }),
    initialPageParam: null,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    staleTime: 15_000,
  })
}

export function useVouchers(params: ListVouchersParams, enabled = true) {
  const client = useOwletlyClient()
  return useInfiniteQuery<Page<Voucher>, ProblemError, InfiniteData<Page<Voucher>>, ReturnType<typeof playKeys.vouchers>, string | null>({
    queryKey: playKeys.vouchers(params),
    queryFn: ({ pageParam, signal }) => play.listVouchers(client, { limit: 50, ...params, cursor: pageParam }, { signal }),
    initialPageParam: null,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    staleTime: 15_000,
    enabled,
  })
}

/** Campaign names by id for list pages (plays and vouchers carry only the id). */
export function useCampaignNames() {
  const all = useCampaigns({})
  const map = new Map<string, Campaign>()
  for (const p of all.data?.pages ?? []) for (const c of p.data) map.set(c.id, c)
  return { map, query: all }
}

/** Refresh everything play shows after a change. */
export function useInvalidatePlay() {
  const qc = useQueryClient()
  return (campaignId?: string) => {
    void qc.invalidateQueries({ queryKey: ['play', 'campaigns'] })
    void qc.invalidateQueries({ queryKey: playKeys.overview() })
    void qc.invalidateQueries({ queryKey: ['play', 'vouchers'] })
    void qc.invalidateQueries({ queryKey: ['play', 'plays'] })
    if (campaignId) {
      void qc.invalidateQueries({ queryKey: playKeys.campaign(campaignId) })
    }
  }
}
