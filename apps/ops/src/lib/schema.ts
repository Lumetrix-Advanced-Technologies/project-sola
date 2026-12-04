import type { JSONSchema } from '@owletly/ui'

/**
 * owletly-core treats a settings property as secret when it has `writeOnly: true`, `format: "password"`,
 * `x-secret` or `x-sensitive` (kb/architecture/modules/ops.md §3). @owletly/ui SchemaForm masks only
 * `x-secret` / `x-widget: password` and *hides* `writeOnly` fields that lack `x-secret`, so module
 * credentials would disappear from the form. Normalise every secret to `x-secret: true` (masked input,
 * masked diff) before rendering. Returns a new schema; the input is not mutated.
 */
export function markSecrets(schema: JSONSchema): JSONSchema {
  return walk(schema)
}

function isSecret(s: Record<string, unknown>): boolean {
  return s.writeOnly === true || s.format === 'password' || s['x-secret'] === true || s['x-sensitive'] === true
}

function walk(s: JSONSchema): JSONSchema {
  if (!s || typeof s !== 'object') return s
  const out: JSONSchema = { ...s }
  const raw = s as Record<string, unknown>
  if (isSecret(raw)) (out as Record<string, unknown>)['x-secret'] = true
  if (s.properties) {
    out.properties = Object.fromEntries(Object.entries(s.properties).map(([k, v]) => [k, walk(v)]))
  }
  if (s.items && typeof s.items === 'object' && !Array.isArray(s.items)) out.items = walk(s.items)
  const ap = raw.additionalProperties
  if (ap && typeof ap === 'object') (out as Record<string, unknown>).additionalProperties = walk(ap as JSONSchema)
  return out
}

/** Number of top-level settings a schema declares. */
export function settingCount(schema: unknown): number {
  const p = (schema as { properties?: Record<string, unknown> } | null)?.properties
  return p ? Object.keys(p).length : 0
}

/** True when an action input schema has at least one field to fill. */
export function hasInputFields(schema: unknown): boolean {
  return settingCount(schema) > 0
}
