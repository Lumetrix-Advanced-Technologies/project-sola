import type { SandboxInput } from '@owletly/sdk/modules/closer'
import { stock, stockKeys, type Product } from '@owletly/sdk/modules/stock'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { DHAKA_TZ } from '@owletly/ui'

export interface Prompt {
  id: string
  text: string
  /** What it shows off, in the merchant's words. */
  hint: string
  lang: 'bn' | 'en' | 'banglish'
  input: Omit<SandboxInput, 'channel' | 'external_user_id'>
}

export interface SaleScript {
  product: Pick<Product, 'id' | 'name' | 'codes'>
  /** The customer's three messages: what they want, who they are, where to send it. */
  steps: (customerName: string) => string[]
}

function dhakaMonth(now = new Date()): number {
  return Number(new Intl.DateTimeFormat('en-GB', { month: 'numeric', timeZone: DHAKA_TZ }).format(now))
}

function dhakaToday(now = new Date()): string {
  return new Intl.DateTimeFormat('en-CA', { timeZone: DHAKA_TZ }).format(now)
}

const code = (p: Pick<Product, 'codes'>) => p.codes[0]

/**
 * Example messages built from this workspace's own catalog (codes, Bengali names, live price events), so a
 * merchant sees their real products quoted: one at an event price, one in season, one out of season.
 */
export function useCatalogPrompts() {
  const products = useOwletlyQuery(stockKeys.products({ limit: 100 }), (c, { signal }) => stock.listProducts(c, { limit: 100 }, { signal }), { staleTime: 5 * 60_000 })
  const today = dhakaToday()
  const events = useOwletlyQuery(
    stockKeys.priceEvents({ active_at: today }),
    (c, { signal }) => stock.listPriceEvents(c, { active_at: today }, { signal }),
    { staleTime: 5 * 60_000 },
  )
  const list = (products.data?.data ?? []).filter((p) => !p.archived_at && !p.parent_id && p.codes.length)
  const month = dhakaMonth()
  const inSeason = list.filter((p) => p.is_seasonal && p.active_months.includes(month))
  const offSeason = list.filter((p) => p.is_seasonal && p.active_months.length && !p.active_months.includes(month) && p.off_season_behavior !== 'hide')
  const eventIds = new Set((events.data?.data ?? []).filter((e) => e.scope === 'product' && e.product_id).map((e) => e.product_id!))
  const onEvent = list.find((p) => eventIds.has(p.id))
  const saleProduct = inSeason.find((p) => p.variant_count > 0) ?? list.find((p) => p.variant_count > 0)

  const variants = useOwletlyQuery(
    stockKeys.variants(saleProduct?.id ?? ''),
    (c, { signal }) => stock.listVariants(c, saleProduct!.id, undefined, { signal }),
    { enabled: Boolean(saleProduct), staleTime: 5 * 60_000 },
  )

  const prompts: Prompt[] = []
  if (onEvent && code(onEvent)) {
    prompts.push({ id: 'event', text: `${code(onEvent)} er dam koto?`, hint: 'Event price', lang: 'banglish', input: { text: `${code(onEvent)} er dam koto?` } })
  }
  const bnPick = inSeason.find((p) => p.name_bn) ?? list.find((p) => p.name_bn)
  if (bnPick) {
    prompts.push({ id: 'season-bn', text: `${bnPick.name_bn} এর দাম কত?`, hint: 'In-season price', lang: 'bn', input: { text: `${bnPick.name_bn} এর দাম কত?` } })
  }
  // Prefer a product sold at an off-season price over a pre-order one: it shows the price rule most clearly.
  const off = offSeason.find((p) => p.off_season_behavior === 'off_season_price') ?? offSeason[0]
  if (off && code(off)) {
    const plain = off.name.replace(/\s*\([^)]*\)/g, '').trim()
    const text = `Do you have the ${plain} (${code(off)})?`
    prompts.push({ id: 'off', text, hint: off.off_season_behavior === 'pre_order' ? 'Pre-order' : 'Off-season price', lang: 'en', input: { text } })
  }
  prompts.push({ id: 'delivery', text: 'Dhakar baire delivery charge koto?', hint: 'Delivery', lang: 'banglish', input: { text: 'Dhakar baire delivery charge koto?' } })
  prompts.push({
    id: 'photo',
    text: 'Send a photo, no caption',
    hint: 'Photo enquiry',
    lang: 'en',
    // No URL: the agent only needs to know a photo arrived (and a made-up URL would just fail to load in the thread).
    input: { text: '', attachments: [{ type: 'image' }] },
  })
  prompts.push({ id: 'human', text: 'আমি মানুষের সাথে কথা বলতে চাই', hint: 'Hand-off', lang: 'bn', input: { text: 'আমি মানুষের সাথে কথা বলতে চাই' } })

  let script: SaleScript | null = null
  if (saleProduct && code(saleProduct)) {
    const v = variants.data?.data.find((x) => !x.archived_at)
    const size = v?.attributes.size
    const color = v?.attributes.color
    const first = [code(saleProduct), saleProduct.name.split(' ').slice(-1)[0]?.toLowerCase(), size && `${size} size`, color?.toLowerCase(), '1 ta nibo'].filter(Boolean).join(' ')
    script = {
      product: saleProduct,
      steps: (name) => [first, `Amar naam ${name}, 01712345678`, 'House 12, Road 5, Mirpur 10, Dhaka'],
    }
  }
  return { prompts, script, loading: products.isPending, error: products.error }
}
