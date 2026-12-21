import type { Tone } from '@owletly/ui'

/** Every channel a contact or order can come from (crm Channel ≡ sales SalesChannel). */
export type AnyChannel = 'messenger' | 'instagram' | 'whatsapp' | 'live_stream' | 'web' | 'pos' | 'manual'

export const CHANNEL_LABEL: Record<AnyChannel, string> = {
  messenger: 'Messenger',
  instagram: 'Instagram',
  whatsapp: 'WhatsApp',
  live_stream: 'Live',
  web: 'Checkout link',
  pos: 'Shop counter',
  manual: 'Manual',
}

export const CHANNELS = Object.keys(CHANNEL_LABEL) as AnyChannel[]

export function channelLabel(c: string | null | undefined): string {
  if (!c) return 'Unknown'
  return CHANNEL_LABEL[c as AnyChannel] ?? c.replace(/_/g, ' ')
}

/** Where a contact's order came from: imported history, or taken in Owletly (BUG-0651: the name as D-1081 writes it). */
export function orderSourceLabel(source: 'sales' | 'import'): string {
  return source === 'import' ? 'Imported' : 'Owletly'
}

export type LifecycleId = 'lead' | 'customer' | 'vendor' | 'blocked'

export const LIFECYCLE: Record<LifecycleId, { label: string; tone: Tone; hint: string }> = {
  lead: { label: 'Lead', tone: 'neutral', hint: 'Has not received an order yet' },
  customer: { label: 'Customer', tone: 'ok', hint: 'At least one delivered order' },
  vendor: { label: 'Vendor', tone: 'info', hint: 'Supplier or partner' },
  blocked: { label: 'Blocked', tone: 'down', hint: 'No new orders are accepted' },
}

/**
 * Order risk decisions in merchant words (brand guidelines §8.5: decisions are words plus reason codes,
 * never colour alone, never "fraud").
 */
export const RISK_DECISION: Record<string, { label: string; tone: Tone }> = {
  auto_approve: { label: 'Auto-approve', tone: 'ok' },
  voice_confirm: { label: 'Voice confirm', tone: 'info' },
  advance_fee: { label: 'Advance fee', tone: 'degraded' },
  cancel: { label: 'Cancel', tone: 'down' },
}

export function riskDecisionLabel(d: string | null | undefined): string {
  if (!d) return 'Not assessed'
  return RISK_DECISION[d]?.label ?? d.replace(/_/g, ' ')
}

/** Score band for the risk meter: 0–39 low, 40–69 medium, 70+ high (matches crm's `risk_tag_min_score` default). */
export function riskBand(score: number): { label: string; tone: Tone } {
  if (score >= 70) return { label: 'High', tone: 'down' }
  if (score >= 40) return { label: 'Medium', tone: 'degraded' }
  return { label: 'Low', tone: 'ok' }
}
