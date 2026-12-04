import type { AccountType, AccountView } from '@owletly/sdk/modules/books'
import { ACCOUNT_TYPES } from './labels'

export interface AccountNode {
  account: AccountView
  children: AccountNode[]
  depth: number
  /** Own balance plus every descendant's (natural sign). */
  total: number
}

export interface AccountGroup {
  type: AccountType
  nodes: AccountNode[]
  total: number
  count: number
}

const byCode = (a: AccountNode, b: AccountNode) => a.account.code.localeCompare(b.account.code, undefined, { numeric: true })

/**
 * Chart of accounts as a tree per type. A child whose parent is missing from the list (filtered out,
 * archived, or of another type) becomes a root, so nothing disappears. Parent cycles (which the server
 * forbids) are broken defensively.
 */
export function buildAccountTree(accounts: readonly AccountView[]): AccountGroup[] {
  const nodes = new Map<string, AccountNode>()
  for (const a of accounts) nodes.set(a.id, { account: a, children: [], depth: 0, total: 0 })
  const roots: AccountNode[] = []
  for (const n of nodes.values()) {
    const pid = n.account.parent_id
    const parent = pid ? nodes.get(pid) : undefined
    if (parent && parent.account.type === n.account.type && !isAncestor(n, parent, nodes)) parent.children.push(n)
    else roots.push(n)
  }
  const walk = (n: AccountNode, depth: number): number => {
    n.depth = depth
    n.children.sort(byCode)
    n.total = n.account.balance_minor + n.children.reduce((s, c) => s + walk(c, depth + 1), 0)
    return n.total
  }
  return ACCOUNT_TYPES.map((type) => {
    const rs = roots.filter((r) => r.account.type === type).sort(byCode)
    const total = rs.reduce((s, r) => s + walk(r, 0), 0)
    return {
      type,
      nodes: rs,
      total,
      count: accounts.filter((a) => a.type === type).length,
    }
  })
}

function isAncestor(candidate: AccountNode, of: AccountNode, nodes: Map<string, AccountNode>): boolean {
  let cur: AccountNode | undefined = of
  const seen = new Set<string>()
  while (cur) {
    if (cur === candidate) return true
    if (seen.has(cur.account.id)) return true
    seen.add(cur.account.id)
    cur = cur.account.parent_id ? nodes.get(cur.account.parent_id) : undefined
  }
  return false
}

/** Depth-first rows for rendering, skipping the children of collapsed nodes. */
export function flattenTree(nodes: readonly AccountNode[], collapsed: ReadonlySet<string>): AccountNode[] {
  const out: AccountNode[] = []
  const visit = (n: AccountNode) => {
    out.push(n)
    if (!collapsed.has(n.account.id)) n.children.forEach(visit)
  }
  nodes.forEach(visit)
  return out
}

/** Every id with children (for "expand all / collapse all"). */
export function parentIds(groups: readonly AccountGroup[]): string[] {
  const out: string[] = []
  const visit = (n: AccountNode) => {
    if (n.children.length) out.push(n.account.id)
    n.children.forEach(visit)
  }
  groups.forEach((g) => g.nodes.forEach(visit))
  return out
}
