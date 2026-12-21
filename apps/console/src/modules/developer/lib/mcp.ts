import type { McpTool } from '@owletly/sdk/modules/developer'

/**
 * Copy-paste setups for the MCP server (open-platform.md §4.3). Nothing here ever holds a key's secret: the snippets
 * read it from an environment variable or show where to paste it, and name the key by its prefix only.
 */

/** The environment variable every snippet reads the secret from. */
export const KEY_ENV = 'OWLETLY_API_KEY'

const isHttp = (u: URL) => u.protocol === 'http:' || u.protocol === 'https:'

/**
 * The MCP server's absolute address, for copy-paste into an assistant's settings. Since 2026-12-05 the API announces
 * it as an absolute URL (`endpoint`, from OWLETLY_PUBLIC_API_URL) plus the path on owletly-core (`endpoint_path`), so
 * the console uses `endpoint` as it is. Only when it is missing or not http(s) (an older server) is the path joined to
 * the API base the way the SDK joins request paths; a relative API base means this page's origin.
 */
export function mcpUrl(tools: { endpoint?: string | null; endpoint_path?: string } | undefined, apiBase: string, origin: string): string {
  const e = (tools?.endpoint ?? '').trim()
  try {
    const u = new URL(e)
    if (isHttp(u) && u.host) return u.href
  } catch {
    // not absolute: fall back below
  }
  let base: URL
  try {
    const page = new URL(origin)
    base = new URL((apiBase ?? '').trim() || '/', isHttp(page) ? page : 'http://localhost')
    if (!isHttp(base)) base = isHttp(page) ? page : new URL('http://localhost')
  } catch {
    base = new URL('http://localhost')
  }
  const raw = (tools?.endpoint_path ?? '').trim() || (e.startsWith('/') ? e : '/mcp')
  const path = raw.startsWith('/') ? raw : `/${raw}`
  return `${base.origin}${base.pathname.replace(/\/+$/, '')}${path}`
}

const isLoopback = (url: string) => {
  try {
    const h = new URL(url).hostname
    return h === 'localhost' || h === '127.0.0.1' || h === '[::1]' || h.endsWith('.localhost')
  } catch {
    return false
  }
}

/** Where the owner pastes the secret of the key they picked (never the secret itself). */
export function secretPlaceholder(key?: { name: string; prefix: string }): string {
  return key ? `<the secret of “${key.name}”, starting ${key.prefix}>` : '<your key’s secret, starting owletly_sk_>'
}

/** Claude Code: one command (https://code.claude.com/docs/en/mcp). The secret comes from $OWLETLY_API_KEY. */
export function claudeCodeCommand(url: string): string {
  return `claude mcp add --transport http Owletly ${url} --header "Authorization: Bearer $${KEY_ENV}"`
}

/** Claude Code project file `.mcp.json` (same shape as the SDK's mcpConfig). */
export function claudeCodeJson(url: string): string {
  return JSON.stringify({ mcpServers: { owletly: { type: 'http', url, headers: { Authorization: `Bearer \${${KEY_ENV}}` } } } }, null, 2)
}

/**
 * Claude Desktop and other clients that start local (stdio) servers, through the mcp-remote bridge. mcp-remote refuses
 * plain http except on this computer, so a non-loopback http address (a test server) gets --allow-http.
 */
export function claudeDesktopJson(url: string, key?: { name: string; prefix: string }): string {
  const args = ['-y', 'mcp-remote', url, '--header', 'Authorization:${OWLETLY_AUTH}']
  if (url.startsWith('http://') && !isLoopback(url)) args.push('--allow-http')
  return JSON.stringify({ mcpServers: { owletly: { command: 'npx', args, env: { OWLETLY_AUTH: `Bearer ${secretPlaceholder(key)}` } } } }, null, 2)
}

/** Any client that speaks Streamable HTTP with a custom header (Cursor, the official SDKs, …). */
export function genericSetup(url: string, key?: { name: string; prefix: string }): string {
  return [`Server URL:  ${url}`, 'Transport:   Streamable HTTP (POST, JSON answers)', `Header:      Authorization: Bearer ${secretPlaceholder(key)}`].join('\n')
}

/** A connection check the owner runs: lists the tools their key may use (modern protocol revision). */
export function curlCheck(url: string, version = '2026-07-28'): string {
  const meta = `"_meta":{"io.modelcontextprotocol/protocolVersion":"${version}","io.modelcontextprotocol/clientCapabilities":{}}`
  return [
    `curl -s ${url} \\`,
    `  -H "Authorization: Bearer $${KEY_ENV}" \\`,
    `  -H 'Content-Type: application/json' \\`,
    `  -H 'MCP-Protocol-Version: ${version}' -H 'Mcp-Method: tools/list' \\`,
    `  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{${meta}}}'`,
  ].join('\n')
}

/** `export OWLETLY_API_KEY=…` for the shell, with the placeholder. */
export function envLine(key?: { name: string; prefix: string }): string {
  return `export ${KEY_ENV}='${secretPlaceholder(key)}'`
}

/** The first sentence of a tool's description (the list stays scannable; the full text is in the tooltip). */
export function toolSummary(t: Pick<McpTool, 'description'>): string {
  const d = t.description.trim()
  // a sentence ends at ". " / "! " / "? " / "; " that is not part of "e.g." or "i.e."
  const re = /[.!?;](\s|$)/g
  let m: RegExpExecArray | null
  while ((m = re.exec(d))) {
    const before = d.slice(Math.max(0, m.index - 3), m.index + 1).toLowerCase()
    if (before.endsWith('e.g.') || before.endsWith('i.e.') || /\be\.g$|\bi\.e$/.test(before)) continue
    const s = d.slice(0, m.index + 1).replace(/;$/, '.')
    return s.length > 180 ? `${s.slice(0, 177).trimEnd()}…` : s
  }
  return d.length > 180 ? `${d.slice(0, 177).trimEnd()}…` : d
}

/** Read tools first, then write tools; the API's order inside each group. */
export function splitTools(tools: readonly McpTool[]): { read: McpTool[]; write: McpTool[] } {
  return { read: tools.filter((t) => t.scope === 'mcp:read'), write: tools.filter((t) => t.scope === 'mcp:write') }
}
