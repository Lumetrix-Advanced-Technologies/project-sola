// @vitest-environment node
import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
import { hasPermission, matchPermission } from './me'

// The server's own files: the cases its rbac.Match is tested with, the role → permission map identity stamps on
// callers and every declared permission (the API-shape snapshot, kb/architecture/compaction.md §3.1).
const core = new URL('../../../../services/core/internal/', import.meta.url)
const read = (path: string) => readFileSync(new URL(path, core), 'utf8')
const cases = (JSON.parse(read('platform/rbac/testdata/match.json')) as { cases: [string, string, boolean][] }).cases
const roles: Record<string, string[]> = Object.fromEntries(
  read('modules/all/testdata/apishape/roles.txt')
    .split('\n')
    .filter((l) => l && !l.startsWith('#'))
    .map((l) => {
      const [role, perms = ''] = l.split(': ')
      return [role, perms.split(' ')]
    }),
)
const manifests = JSON.parse(read('modules/all/testdata/apishape/manifests.json')) as Record<string, { permissions?: { key: string }[] }>
const declared = Object.values(manifests).flatMap((m) => (Array.isArray(m.permissions) ? m.permissions.map((p) => p.key) : []))

describe('matchPermission follows rbac.Match (BUG-1545)', () => {
  it('has the shared cases', () => expect(cases.length).toBeGreaterThan(30))

  it.each(cases)('%j matches %j: %s', (pattern, key, want) => {
    expect(matchPermission(pattern, key)).toBe(want)
    expect(hasPermission([pattern], key)).toBe(want)
  })
})

describe('hasPermission', () => {
  it('grants what any held pattern grants, and nothing without permissions', () => {
    expect(hasPermission(['crm.read', 'books.*'], 'books.period.lock')).toBe(true)
    expect(hasPermission(['crm.read', 'books.*'], 'sales.read')).toBe(false)
    expect(hasPermission([], 'shield.read')).toBe(false)
    expect(hasPermission(undefined, 'stock.read')).toBe(false)
  })

  // Every screen grants `*.read` alike now: sales, crm, closer and books used to leave it out, and every screen left
  // out a key of three parts (books.reports.read)
  it.each(['crm.read', 'sales.read', 'closer.read', 'books.read', 'books.reports.read', 'stock.read', 'shield.read', 'connect.webhook.read'])(
    '*.read grants %s on every screen',
    (key) => expect(hasPermission(['*.read'], key)).toBe(true),
  )

  it('reads the whole role map and every declared permission', () => {
    expect(Object.keys(roles).sort()).toEqual(['accountant', 'admin', 'branch_manager', 'cashier', 'marketer', 'owner', 'sales', 'viewer', 'warehouse'])
    expect(new Set(declared).size).toBe(Number(/# (\d+) declared permissions/.exec(read('modules/all/testdata/apishape/roles.txt'))?.[1]))
  })

  // What /me answers for each role is the server's resolved set (owner: `*`); the console grants exactly that set
  it.each(Object.entries(roles))('role %s: every declared permission as the server grants it', (role, perms) => {
    for (const key of declared) {
      expect(hasPermission(perms, key), `${role} / ${key}`).toBe(role === 'owner' || perms.includes(key))
    }
  })
})
