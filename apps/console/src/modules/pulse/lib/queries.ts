import { keepPreviousData } from '@tanstack/react-query'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { pulse, pulseKeys, type OrderListParams, type OverviewParams, type RangeParams } from '@owletly/sdk/modules/pulse'
import type { DayRange } from './range'

/**
 * pulse reads. Every report keeps the previous range on screen while the next one loads (no skeleton flash on a
 * range change); `isPending` is only true on the very first load.
 */
const p = (r: DayRange): RangeParams => ({ from: r.from, to: r.to })

/** The overview of the range; `branchId` narrows it to one branch's orders (public beta, track B1). */
export function useOverview(r: DayRange, branchId?: string) {
  const params: OverviewParams = { ...p(r), ...(branchId ? { branch_id: branchId } : {}) }
  return useOwletlyQuery(pulseKeys.overview(params), (c, { signal }) => pulse.overview(c, params, { signal }), { placeholderData: keepPreviousData })
}

export function useCampaigns(r: DayRange) {
  return useOwletlyQuery(pulseKeys.campaigns(p(r)), (c, { signal }) => pulse.campaigns(c, p(r), { signal }), { placeholderData: keepPreviousData })
}

export function useCampaign(id: string | undefined, r: DayRange) {
  return useOwletlyQuery(pulseKeys.campaign(id ?? '', p(r)), (c, { signal }) => pulse.campaign(c, id!, p(r), { signal }), {
    enabled: Boolean(id),
    placeholderData: keepPreviousData,
  })
}

export function useFunnel(r: DayRange) {
  return useOwletlyQuery(pulseKeys.funnel(p(r)), (c, { signal }) => pulse.funnel(c, p(r), { signal }), { placeholderData: keepPreviousData })
}

export function useChannels(r: DayRange) {
  return useOwletlyQuery(pulseKeys.channels(p(r)), (c, { signal }) => pulse.channels(c, p(r), { signal }), { placeholderData: keepPreviousData })
}

export function useAlerts() {
  return useOwletlyQuery(pulseKeys.alerts(), (c, { signal }) => pulse.alerts(c, { limit: 20 }, { signal }))
}

export function useAdAccounts() {
  return useOwletlyQuery(pulseKeys.adAccounts(), (c, { signal }) => pulse.adAccounts(c, { signal }))
}

export function useOrderEconomics(id: string | undefined) {
  return useOwletlyQuery(pulseKeys.orderEconomics(id ?? ''), (c, { signal }) => pulse.orderEconomics(c, id!, { signal }), { enabled: Boolean(id) })
}

export type { OrderListParams }
