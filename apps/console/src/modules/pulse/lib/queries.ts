import { keepPreviousData } from '@tanstack/react-query'
import { useSolaQuery } from '@sola/sdk/react'
import { pulse, pulseKeys, type OrderListParams, type RangeParams } from '@sola/sdk/modules/pulse'
import type { DayRange } from './range'

/**
 * pulse reads. Every report keeps the previous range on screen while the next one loads (no skeleton flash on a
 * range change); `isPending` is only true on the very first load.
 */
const p = (r: DayRange): RangeParams => ({ from: r.from, to: r.to })

export function useOverview(r: DayRange) {
  return useSolaQuery(pulseKeys.overview(p(r)), (c, { signal }) => pulse.overview(c, p(r), { signal }), { placeholderData: keepPreviousData })
}

export function useCampaigns(r: DayRange) {
  return useSolaQuery(pulseKeys.campaigns(p(r)), (c, { signal }) => pulse.campaigns(c, p(r), { signal }), { placeholderData: keepPreviousData })
}

export function useCampaign(id: string | undefined, r: DayRange) {
  return useSolaQuery(pulseKeys.campaign(id ?? '', p(r)), (c, { signal }) => pulse.campaign(c, id!, p(r), { signal }), {
    enabled: Boolean(id),
    placeholderData: keepPreviousData,
  })
}

export function useFunnel(r: DayRange) {
  return useSolaQuery(pulseKeys.funnel(p(r)), (c, { signal }) => pulse.funnel(c, p(r), { signal }), { placeholderData: keepPreviousData })
}

export function useChannels(r: DayRange) {
  return useSolaQuery(pulseKeys.channels(p(r)), (c, { signal }) => pulse.channels(c, p(r), { signal }), { placeholderData: keepPreviousData })
}

export function useAlerts() {
  return useSolaQuery(pulseKeys.alerts(), (c, { signal }) => pulse.alerts(c, { limit: 20 }, { signal }))
}

export function useAdAccounts() {
  return useSolaQuery(pulseKeys.adAccounts(), (c, { signal }) => pulse.adAccounts(c, { signal }))
}

export function useOrderEconomics(id: string | undefined) {
  return useSolaQuery(pulseKeys.orderEconomics(id ?? ''), (c, { signal }) => pulse.orderEconomics(c, id!, { signal }), { enabled: Boolean(id) })
}

export type { OrderListParams }
