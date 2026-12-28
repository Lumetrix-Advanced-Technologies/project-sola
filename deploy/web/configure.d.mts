/** Types of deploy/web/configure.mjs (plain Node, so any host can run it; kb/runbooks/web-hosting.md §3.3). */
export type ConfigKey = 'apiUrl' | 'consoleUrl' | 'siteUrl' | 'checkoutUrl'
export type ConfigValues = Partial<Record<ConfigKey, string>>
export const CONFIG_FILE: 'owletly-config.json'
export const CONFIG_KEYS: ConfigKey[]
export const PAGE_API_META: 'owletly-api-origin'
export function namesPageApi(html: string): boolean
export function pageApiOf(html: string): string | undefined
export function configUrl(value: unknown, opts?: { origin?: boolean }): string | undefined
export function renderConfig(values: ConfigValues): string
export function retargetSources(sources: string[], from: string, to: string): string[]
export function retargetPolicyText(text: string, from: string, to: string): string
export function retargetIndexHtml(html: string, from: string, to: string): string
export function updatePrecache(sw: string, file: string, content: string): string
export function configure(dist: string, given?: ConfigValues, opts?: { hosts?: string; check?: boolean }): { config: Record<ConfigKey, string>; changed: string[] }
export function parseArgs(argv: string[]): { help: true } | { dist: string; given: ConfigValues; hosts?: string; check: boolean; help?: undefined }
