import { useMe } from './me'

/**
 * The currency a screen types and shows money in (BUG-1024): the record's own currency when it has one (a product, a
 * price event, a purchase order, an order or a return), else the workspace's operating currency (/me tenant.currency,
 * from its country pack: AUD for an Australian workspace), the one the server gives a new record (BUG-0490). BDT only
 * until /me has answered (the console shell already fetches it, so this is a cache hit).
 */
export function useMoneyCurrency(record?: string | null): string {
  const me = useMe()
  return (record || me.data?.tenant?.currency || 'BDT').toUpperCase()
}
