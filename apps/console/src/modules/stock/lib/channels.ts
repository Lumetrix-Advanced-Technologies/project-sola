import type { Connection, Link } from '@owletly/sdk/modules/connect'
import type { DraftStatus, ListingDraft, ListingLimits } from '@owletly/sdk/modules/developer'
import type { Tone } from '@owletly/ui'

/**
 * The product page's Channels tab: where a product is listed and the AI listing writer (kb/architecture/open-platform.md
 * §5, modules/connect.md §2). Pure helpers, so the rules are tested without a browser.
 */

/** Platforms whose listing copy owletly writes (connect's channel limits; AliExpress is sourcing, it has no listings). */
export const LISTING_PLATFORMS: ReadonlySet<string> = new Set(['shopify', 'woocommerce', 'daraz', 'amazon', 'meta_catalog', 'google_merchant', 'whop'])

/** A connection the product could be published to now, or the reason it cannot (in the owner's words). */
export function publishBlock(c: Pick<Connection, 'status' | 'capabilities' | 'settings' | 'ops_killed'>): string | null {
  if (c.status === 'disconnected') return 'Disconnected.'
  if (!c.capabilities.includes('catalog.write')) return 'This channel cannot take products from Owletly.'
  if (c.ops_killed) return 'Switched off by the Owletly team for now.'
  if (c.status === 'paused') return 'The channel is paused. Resume it to publish.'
  if (c.settings.catalog_source === 'channel') return 'This channel leads its own catalog. Switch it to Owletly in its settings to publish from here.'
  if (!c.settings.sync.catalog) return 'Catalog sync is off for this channel.'
  return null
}

/** The AI listing writer can write copy for this connection. */
export const writable = (c: Pick<Connection, 'status' | 'platform' | 'capabilities'>) =>
  c.status !== 'disconnected' && LISTING_PLATFORMS.has(c.platform) && c.capabilities.includes('catalog.write')

/** The product a channel listing points at: a variant or a standalone product (never a template). */
export function linksOf(links: readonly Link[], productIds: ReadonlySet<string>): Link[] {
  return links.filter((l) => l.product_id && productIds.has(l.product_id) && l.status !== 'ignored')
}

export const LINK_STATUS: Record<Link['status'], { label: string; tone: Tone }> = {
  linked: { label: 'Listed', tone: 'ok' },
  proposed: { label: 'Suggested match', tone: 'degraded' },
  unmatched: { label: 'Not linked', tone: 'neutral' },
  ignored: { label: 'Ignored', tone: 'neutral' },
}

/** "available − 2, at most 10" for one listing (the stock owletly pushes there). */
export function stockLine(l: Pick<Link, 'buffer_qty' | 'max_qty' | 'paused' | 'channel_held' | 'last_pushed_qty'>, defaultBuffer: number): string {
  if (l.channel_held) return 'The channel holds this stock; Owletly never pushes it.'
  if (l.paused) return 'Paused: the channel shows 0.'
  const buf = Number(l.buffer_qty ?? defaultBuffer) || 0
  const rule = buf > 0 ? `Available − ${buf}` : 'Available stock'
  const cap = l.max_qty ? `, at most ${l.max_qty}` : ''
  const shown = l.last_pushed_qty !== undefined ? ` · now showing ${l.last_pushed_qty}` : ''
  return `${rule}${cap}${shown}`
}

// ── listing drafts ─────────────────────────────────────────────────────────────────────────────

export const DRAFT_STATUS: Record<DraftStatus, { label: string; tone: Tone }> = {
  draft: { label: 'To review', tone: 'degraded' },
  approved: { label: 'Approved', tone: 'info' },
  published: { label: 'Live', tone: 'ok' },
  rejected: { label: 'Rejected', tone: 'neutral' },
  superseded: { label: 'Replaced', tone: 'neutral' },
}

export const LANGUAGE_LABEL: Record<'en' | 'bn', string> = { en: 'English', bn: 'Bangla' }

/**
 * The drafts worth showing: the newest per (product, connection, language), rejected and replaced ones only on
 * request.
 */
export function currentDrafts(drafts: readonly ListingDraft[], showAll = false): ListingDraft[] {
  const sorted = [...drafts].sort((a, b) => b.created_at.localeCompare(a.created_at))
  if (showAll) return sorted
  const seen = new Set<string>()
  const out: ListingDraft[] = []
  for (const d of sorted) {
    if (d.status === 'superseded' || d.status === 'rejected') continue
    const k = `${d.product_id}:${d.connection_id}:${d.language}`
    if (seen.has(k)) continue
    seen.add(k)
    out.push(d)
  }
  return out
}

/** The writer takes at most this many products per request (connect setting listing_ai.max_products, default 10). */
export const MAX_WRITER_PRODUCTS = 10

/** Where a product's listing copy stands on one channel, for a badge (null: no current draft). */
export interface DraftSummary {
  label: string
  tone: Tone
  /** An approved draft waiting to be published (its id). */
  approvedId?: string
}

/**
 * One product's current drafts on one channel, summed up by what the owner can do next: an approved draft waiting to
 * be published first, then live copy, then drafts to review.
 */
export function draftSummary(drafts: readonly ListingDraft[]): DraftSummary | null {
  const cur = currentDrafts(drafts)
  const approved = cur.find((d) => d.status === 'approved')
  if (approved) return { label: 'AI copy approved', tone: 'info', approvedId: approved.id }
  if (cur.some((d) => d.status === 'published')) return { label: 'AI copy live', tone: 'ok' }
  if (cur.some((d) => d.status === 'draft')) return { label: 'AI draft to review', tone: 'degraded' }
  return null
}

/** Current drafts grouped by product (each product's drafts newest first). */
export function draftsByProduct(drafts: readonly ListingDraft[]): Map<string, ListingDraft[]> {
  const m = new Map<string, ListingDraft[]>()
  for (const d of currentDrafts(drafts)) m.set(d.product_id, [...(m.get(d.product_id) ?? []), d])
  return m
}

/**
 * The approved draft to publish per product on one connection: `POST /listing-drafts/{id}/publish` applies exactly
 * that copy (a plain publish picks a draft only when it is the platform's single approved one, D-836).
 */
export function approvedDrafts(drafts: readonly ListingDraft[], connectionId: string, productIds: readonly string[]): Map<string, ListingDraft> {
  const want = new Set(productIds)
  const m = new Map<string, ListingDraft>()
  for (const d of [...drafts].sort((a, b) => (b.approved_at ?? b.updated_at).localeCompare(a.approved_at ?? a.updated_at)))
    if (d.status === 'approved' && d.connection_id === connectionId && want.has(d.product_id) && !m.has(d.product_id)) m.set(d.product_id, d)
  return m
}

/** Who wrote the draft, honestly: an AI model or owletly's template writer (which only arranges the facts). */
export function providerLabel(provider: string, model?: string): string {
  if (provider === 'anthropic' || provider === 'llm') return model ? `AI model (${model})` : 'AI model'
  if (provider === 'core-template') return 'Owletly template writer (no AI, offline copy)'
  if (provider === 'template') return 'Owletly template writer (no AI)'
  return provider
}

/** Why an AI draft was replaced by the template writer's, in words. */
export function fallbackText(reason: string | undefined): string | null {
  if (!reason) return null
  if (reason === 'guardrail') return 'The AI draft mentioned something that is not in your product’s facts, so the template writer’s draft is shown instead.'
  if (reason.startsWith('llm_')) return 'The AI model did not answer, so the template writer arranged your product’s facts instead.'
  if (reason === 'brain_unavailable' || reason === 'brain_not_configured' || reason === 'brain_client_without_listing_writer')
    return 'Owletly’s AI service was not reachable, so the template writer arranged your product’s facts.'
  return null
}

const WARNING_TEXT: Record<string, string> = {
  title_shortened: 'The title was shortened to fit the channel.',
  no_description: 'Your product has no description: add one in Details for a richer listing.',
  bn_translation_unavailable: 'Bangla: without an AI translator the facts stay in their original language. Edit the text before approving.',
  ai_draft_rejected: 'The AI draft broke the facts-only rule, so this one is written from the product facts.',
  over_limit: 'Part of the draft was over the channel’s limits. Shorten it before approving.',
}

/** "code: message" warnings from the writer, in the owner's words. */
export function warningText(w: string): string {
  const i = w.indexOf(':')
  const code = i > 0 ? w.slice(0, i).trim() : w.trim()
  return WARNING_TEXT[code] ?? (i > 0 ? w.slice(i + 1).trim() : w)
}

const esc = (s: string) => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&#34;').replace(/'/g, '&#39;')

/** Characters, as the server counts them (code points, not UTF-16 units: Bangla and emoji count once). */
export const charCount = (s: string) => [...s].length

/**
 * The description as the channel receives it (mirrors connect's renderDescription): on HTML channels each line becomes
 * a paragraph and the bullets a list (Daraz's bullets go to its short description instead); elsewhere plain text with
 * "• " lines. Its length is what the channel's description limit applies to.
 */
export function renderedDescription(platform: string, html: boolean, description: string, bullets: readonly string[]): string {
  const desc = description.trim()
  if (html) {
    let out = ''
    for (const p of desc.split('\n')) {
      const t = p.trim()
      if (t) out += `<p>${esc(t)}</p>`
    }
    if (platform !== 'daraz' && bullets.length) out += `<ul>${bullets.map((b) => `<li>${esc(b)}</li>`).join('')}</ul>`
    return out
  }
  if (!bullets.length) return desc
  const lines = bullets.map((b) => `• ${b}`).join('\n')
  return desc ? `${desc}\n\n${lines}` : lines
}

const tooLong = (n: number) => `${n} ${n === 1 ? 'character' : 'characters'} too long.`

export interface DraftCheck {
  title: number
  titleError?: string
  bulletErrors: (string | undefined)[]
  bulletsError?: string
  description: number
  descriptionError?: string
  ok: boolean
}

/** Live limits for the editor, the same rules the API enforces (400 over the channel's limits). */
export function checkDraft(platform: string, limits: ListingLimits, d: { title: string; bullets: readonly string[]; description: string }): DraftCheck {
  const bullets = d.bullets.map((b) => b.trim())
  const title = charCount(d.title.trim())
  const description = charCount(renderedDescription(platform, limits.html, d.description, bullets))
  const out: DraftCheck = { title, bulletErrors: [], description, ok: true }
  if (title === 0) out.titleError = 'A title is needed.'
  else if (title > limits.title) out.titleError = tooLong(title - limits.title)
  if (bullets.length > limits.bullets) out.bulletsError = `At most ${limits.bullets} bullet points here.`
  out.bulletErrors = bullets.map((b) => (b === '' ? 'Empty: write something or remove it.' : charCount(b) > limits.bullet ? tooLong(charCount(b) - limits.bullet) : undefined))
  if (description > limits.description) out.descriptionError = `With the bullet points this is ${description} characters; the channel takes ${limits.description}.`
  out.ok = !out.titleError && !out.bulletsError && !out.descriptionError && out.bulletErrors.every((e) => !e)
  return out
}

// ── draft attributes (PATCH /listing-drafts/{id} {attributes}) ────────────────────────────────────

/** The API's rules for a draft's channel attributes (listing_ai.go cleanDraftAttributes). */
export const MAX_DRAFT_ATTRIBUTES = 30
export const MAX_ATTRIBUTE_VALUE = 500
const ATTR_NAME = /^[A-Za-z][A-Za-z0-9_ .-]{0,60}$/

export interface AttrRow {
  key: string
  value: string
}

export const attrRows = (m: Record<string, string>): AttrRow[] => Object.entries(m).map(([key, value]) => ({ key, value }))

/** The map the API keeps: trimmed names and values; a row without a value (or without a name) is dropped. */
export function attrsFromRows(rows: readonly AttrRow[]): Record<string, string> {
  const out: Record<string, string> = {}
  for (const r of rows) {
    const k = r.key.trim()
    const v = r.value.trim()
    if (k && v) out[k] = v
  }
  return out
}

export interface AttrCheck {
  /** Per row: what is wrong with its name or value. */
  rows: (string | undefined)[]
  /** The list as a whole (too many). */
  list?: string
  ok: boolean
}

/** Live checks for the attribute editor, the API's own rules (400 otherwise). */
export function checkAttrs(rows: readonly AttrRow[]): AttrCheck {
  const seen = new Map<string, number>()
  const out: AttrCheck = { rows: [], ok: true }
  rows.forEach((r, i) => {
    const k = r.key.trim()
    const v = r.value.trim()
    let e: string | undefined
    if (!k && v) e = 'Give it a name.'
    else if (k && !ATTR_NAME.test(k)) e = 'Names start with a letter and use letters, digits, spaces, “.”, “_” or “-” (at most 61).'
    else if (k && seen.has(k.toLowerCase())) e = 'This name is already used above.'
    else if (charCount(v) > MAX_ATTRIBUTE_VALUE) e = `At most ${MAX_ATTRIBUTE_VALUE} characters (this is ${charCount(v)}).`
    if (k) seen.set(k.toLowerCase(), i)
    out.rows.push(e)
  })
  const n = Object.keys(attrsFromRows(rows)).length
  if (n > MAX_DRAFT_ATTRIBUTES) out.list = `At most ${MAX_DRAFT_ATTRIBUTES} attributes (${n} now).`
  out.ok = !out.list && out.rows.every((e) => !e)
  return out
}

const sameAttrs = (a: Record<string, string>, b: Record<string, string>) => {
  const ka = Object.keys(a)
  return ka.length === Object.keys(b).length && ka.every((k) => a[k] === b[k])
}

export interface DraftEdit {
  title: string
  bullets: readonly string[]
  description: string
  category_hint: string
  /** The attribute editor's rows (absent: attributes were not edited). */
  attributes?: readonly AttrRow[]
}

export type DraftPatchBody = { title?: string; bullets?: string[]; description?: string; category_hint?: string; attributes?: Record<string, string> }

/** What changed between the saved draft and the editor (absent = unchanged), for PATCH. Attributes go whole (the API replaces them). */
export function draftDiff(saved: Pick<ListingDraft, 'title' | 'bullets' | 'description' | 'category_hint'> & Partial<Pick<ListingDraft, 'attributes'>>, edit: DraftEdit): DraftPatchBody {
  const p: DraftPatchBody = {}
  if (edit.title.trim() !== saved.title) p.title = edit.title.trim()
  const b = edit.bullets.map((x) => x.trim())
  if (b.length !== saved.bullets.length || b.some((x, i) => x !== saved.bullets[i])) p.bullets = b
  if (edit.description.trim() !== saved.description) p.description = edit.description.trim()
  if (edit.category_hint.trim() !== saved.category_hint) p.category_hint = edit.category_hint.trim()
  if (edit.attributes) {
    const a = attrsFromRows(edit.attributes)
    if (!sameAttrs(a, saved.attributes ?? {})) p.attributes = a
  }
  return p
}
