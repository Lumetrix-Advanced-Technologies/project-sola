import type { Role } from '@owletly/sdk'
import { SCOPE_PRESETS, type ApiKeyScope, type ScopedApiKey } from '@owletly/sdk/modules/developer'

/**
 * Access presets for a new key, in the owner's words (open-platform.md §2). The scopes come from the SDK's
 * SCOPE_PRESETS so the console and the docs never drift; `write` implies `read`, `mcp:write` implies `mcp:read`.
 */
export type PresetId = 'readonly' | 'rest' | 'zapier' | 'assistant_read' | 'assistant'

export interface AccessPreset {
  id: PresetId
  label: string
  /** One sentence: what a tool holding the key can do. */
  blurb: string
  /** Typical users of such a key. */
  examples: string
  scopes: ApiKeyScope[]
  /** The role a new key of this kind gets unless the owner picks another (least privilege first). */
  defaultRole: Role
}

export const PRESETS: AccessPreset[] = [
  {
    id: 'readonly',
    label: 'Read only',
    blurb: 'Your tool can look at orders, products, stock and contacts through the REST API. It cannot change anything.',
    examples: 'Reports, dashboards, spreadsheets',
    scopes: SCOPE_PRESETS.readonly,
    defaultRole: 'viewer',
  },
  {
    id: 'rest',
    label: 'Read and write',
    blurb: 'Your tool can read and change data through the REST API, within the role you choose below.',
    examples: 'Your website, a courier, your own code',
    scopes: SCOPE_PRESETS.rest,
    defaultRole: 'admin',
  },
  {
    id: 'zapier',
    label: 'Webhooks and automations',
    blurb: 'Read and write through the REST API, and subscribe to events with webhooks.',
    examples: 'Zapier, Make, n8n',
    scopes: SCOPE_PRESETS.zapier,
    defaultRole: 'admin',
  },
  {
    id: 'assistant_read',
    label: 'AI assistant: look only',
    blurb: 'An AI assistant can look up orders, stock, payouts and the inbox through MCP. It cannot change anything.',
    examples: 'Claude, ChatGPT, Cursor',
    scopes: SCOPE_PRESETS.assistant_read,
    defaultRole: 'viewer',
  },
  {
    id: 'assistant',
    label: 'AI assistant: look and act',
    blurb: 'An AI assistant can also adjust stock, create orders, reply to customers and publish products. Every action is recorded.',
    examples: 'Claude, ChatGPT, Cursor',
    scopes: SCOPE_PRESETS.assistant,
    defaultRole: 'admin',
  },
]

export const presetById = (id: PresetId): AccessPreset => PRESETS.find((p) => p.id === id) ?? PRESETS[0]!

/** The scopes a key effectively holds (write implies read; mcp:write implies mcp:read). */
export function effectiveScopes(scopes: readonly ApiKeyScope[]): Set<ApiKeyScope> {
  const s = new Set(scopes)
  if (s.has('write')) s.add('read')
  if (s.has('mcp:write')) s.add('mcp:read')
  return s
}

const sameSet = (a: Set<ApiKeyScope>, b: Set<ApiKeyScope>) => a.size === b.size && [...a].every((x) => b.has(x))

/** The preset a key's scopes match, or null for a hand-made combination (created through the API). */
export function presetOf(scopes: readonly ApiKeyScope[]): AccessPreset | null {
  const have = effectiveScopes(scopes)
  return PRESETS.find((p) => sameSet(effectiveScopes(p.scopes), have)) ?? null
}

export const SCOPE_LABEL: Record<ApiKeyScope, string> = {
  read: 'REST read',
  write: 'REST write',
  'webhooks:manage': 'Webhooks',
  'mcp:read': 'MCP look',
  'mcp:write': 'MCP act',
}

/** Short scope chips for a key, without the implied ones (REST write already says read). */
export function scopeChips(scopes: readonly ApiKeyScope[]): string[] {
  const s = effectiveScopes(scopes)
  const out: string[] = []
  if (s.has('write')) out.push(SCOPE_LABEL.write)
  else if (s.has('read')) out.push(SCOPE_LABEL.read)
  if (s.has('webhooks:manage')) out.push(SCOPE_LABEL['webhooks:manage'])
  if (s.has('mcp:write')) out.push(SCOPE_LABEL['mcp:write'])
  else if (s.has('mcp:read')) out.push(SCOPE_LABEL['mcp:read'])
  return out
}

/** The key works on the MCP server (/mcp). */
export const isMcpKey = (k: Pick<ScopedApiKey, 'scopes'>) => effectiveScopes(k.scopes).has('mcp:read')
/** The key may run MCP write tools. */
export const canActMcp = (k: Pick<ScopedApiKey, 'scopes'>) => effectiveScopes(k.scopes).has('mcp:write')
export const isActive = (k: Pick<ScopedApiKey, 'revoked_at'>) => !k.revoked_at

/**
 * Roles a key can carry, most powerful first, with what they let a tool do. The words follow the server's grants
 * (rbac.go Grants and Descriptions): every role except admin also reads everything, and owner-only permissions never
 * travel on a key (security.md §3.6), so an owner key can do what an admin key can and no more.
 */
export const ROLE_CHOICES: { value: Role; label: string; help: string }[] = [
  {
    value: 'owner',
    label: 'Owner',
    help: 'The same as Admin: owner-only actions (ownership, owner-only settings) never work through a key. Only owners can create owner keys.',
  },
  { value: 'admin', label: 'Admin', help: 'Everything except owner-only actions: orders, products and stock, channels, books, settings and webhooks.' },
  { value: 'sales', label: 'Sales', help: 'Customers, orders, the AI sales inbox, checkout and try-on links, and live selling. Read-only elsewhere.' },
  { value: 'warehouse', label: 'Warehouse', help: 'Products and stock, warehouses, purchasing and courier dispatch. Read-only elsewhere.' },
  { value: 'accountant', label: 'Accountant', help: 'The books: ledger, invoices, payments recorded in the books, taxes and reports. Read-only elsewhere.' },
  {
    value: 'marketer',
    label: 'Marketer',
    help: 'Ad attribution, profit dashboards, try-on and games. Read-only elsewhere: it cannot create checkout links or change products.',
  },
  { value: 'viewer', label: 'Viewer', help: 'Looks at everything, changes nothing.' },
]

export const roleLabel = (r: string) => ROLE_CHOICES.find((c) => c.value === r)?.label ?? r

/** Client-side check of a key name (the API allows 1-100 characters). */
export function keyNameError(name: string): string | null {
  const n = name.trim()
  if (!n) return 'Give the key a name, for example the tool that will use it.'
  if (n.length > 100) return 'Keep the name under 100 characters.'
  return null
}

/** "owletly_sk_VeoqAL…": the only part of a key anyone sees after it was created. */
export const keyHint = (prefix: string) => `${prefix}…`
