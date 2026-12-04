import { MODULE_PRODUCT, PRODUCTS, isFamilyProduct, type ProductInfo } from '@owletly/ui'

/**
 * The owletly family as ops groups modules (D-662): the parent first (identity, payments, billing and ops itself),
 * then the five products in family order. Module ids are internal and unchanged (D-664); only the grouping is brand.
 */
export type FamilyGroupId = 'platform' | 'erp' | 'keeper' | 'live' | 'edu' | 'xr'

export const FAMILY_ORDER: readonly FamilyGroupId[] = ['platform', 'erp', 'keeper', 'live', 'edu', 'xr']

export interface FamilyGroup<T> {
  id: FamilyGroupId
  product: ProductInfo
  items: T[]
}

/**
 * Which family group a module belongs to: the brand map first (MODULE_PRODUCT), then the manifest's own `product`
 * ("erp", "keeper", …; "owletly" for the parent), else the parent. ops sits with the parent.
 */
export function familyOf(moduleId: string, manifestProduct?: string): FamilyGroupId {
  const mapped = MODULE_PRODUCT[moduleId]
  if (mapped) return mapped === 'ops' ? 'platform' : mapped
  if (manifestProduct && isFamilyProduct(manifestProduct)) return manifestProduct
  return 'platform'
}

/** Group items by family, in family order, keeping each group's items in their incoming order; empty groups are left out. */
export function groupByFamily<T>(items: readonly T[], key: (item: T) => { id: string; product?: string }): FamilyGroup<T>[] {
  const buckets = new Map<FamilyGroupId, T[]>()
  for (const item of items) {
    const k = key(item)
    const g = familyOf(k.id, k.product)
    const list = buckets.get(g)
    if (list) list.push(item)
    else buckets.set(g, [item])
  }
  return FAMILY_ORDER.filter((id) => buckets.has(id)).map((id) => ({ id, product: PRODUCTS[id], items: buckets.get(id) ?? [] }))
}

/**
 * The feature name of a module inside its product: "owlERP · Books" → "Books", "owletly ops" → "owletly ops".
 * Manifests name modules "<product> · <feature>"; anything else is shown as it is.
 */
export function featureName(name: string): string {
  const i = name.indexOf(' · ')
  return i >= 0 ? name.slice(i + 3).trim() || name : name
}
