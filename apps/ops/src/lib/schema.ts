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

/** The settings view's `global_only_paths` (dotted), read defensively: older servers do not send it. */
export function globalOnlyPaths(view: unknown): string[] {
  const p = view && typeof view === 'object' ? (view as { global_only_paths?: unknown }).global_only_paths : null
  return Array.isArray(p) ? p.filter((x): x is string => typeof x === 'string' && x !== '') : []
}

/**
 * Settings the server keeps on the global layer only (SettingsView.global_only_paths, dotted; schema `x-global-only`):
 * a workspace value is refused with 422 `global_only`. On a workspace layer those fields are shown read-only with the
 * reason, so the form never offers a change the server refuses; on the global layer they stay editable. Returns a new
 * schema; the input is not mutated. Unknown paths are ignored.
 */
export function markGlobalOnly(schema: JSONSchema, paths: readonly string[], tenantScope: boolean): JSONSchema {
  if (!tenantScope || paths.length === 0) return schema
  let out = schema
  for (const path of paths) out = markPath(out, path.split('.').filter(Boolean))
  return out
}

function markPath(s: JSONSchema, parts: string[]): JSONSchema {
  if (parts.length === 0) {
    const note = 'Read-only for a workspace: platform-wide, change it with every workspace selected.'
    const description = s.description ? `${s.description} ${note}` : note
    return { ...s, readOnly: true, description }
  }
  const [head, ...rest] = parts as [string, ...string[]]
  const child = s.properties?.[head]
  if (!child) return s
  return { ...s, properties: { ...s.properties, [head]: markPath(child, rest) } }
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
