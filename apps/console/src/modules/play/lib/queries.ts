import { useQueryClient } from '@tanstack/react-query'
import { play, playKeys, type Campaign, type ListCampaignsParams, type ListPlaysParams, type ListVouchersParams } from '@owletly/sdk/modules/play'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { usePagedQuery } from '@owletly/ui/query'

export function useCampaigns(params: ListCampaignsParams) {
  return usePagedQuery(playKeys.campaigns(params), (c, cursor, signal) => play.listCampaigns(c, { limit: 50, ...params, cursor }, { signal }), { staleTime: 15_000 })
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
  return usePagedQuery(playKeys.plays(params), (c, cursor, signal) => play.listPlays(c, { limit: 50, ...params, cursor }, { signal }), { staleTime: 15_000 })
}

export function useVouchers(params: ListVouchersParams, enabled = true) {
  return usePagedQuery(playKeys.vouchers(params), (c, cursor, signal) => play.listVouchers(c, { limit: 50, ...params, cursor }, { signal }), { staleTime: 15_000, enabled })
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
