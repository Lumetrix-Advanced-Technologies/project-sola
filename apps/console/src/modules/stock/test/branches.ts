import type { Branch, Warehouse } from '@owletly/sdk/modules/stock'
import { fakeApi, me, type Handler } from '../../connect/test/harness'

/** Branch fixtures (public beta, track B1) shared by the stock, sales, pulse and books page tests. */
const OWNER = { roles: ['owner'], permissions: ['*'] }

export const MAIN: Branch = {
  id: 'b-main',
  code: 'MAIN',
  name: 'Dhaka Mirpur',
  address: { line1: 'House 14, Road 2', area: 'Mirpur 10', district: 'Dhaka', post_code: '1216', country: 'BD' },
  trade_licence: 'TRAD/DNCC/045812/2026',
  bin: '004512789-0101',
  phone: '+8801711000001',
  opening_hours: { sat: '10:00-21:00', sun: '10:00-21:00', fri: 'closed' },
  timezone: 'Asia/Dhaka',
  is_default: true,
  default_warehouse_id: 'w-main',
  created_at: '2026-12-01T00:00:00Z',
  updated_at: '2026-12-01T00:00:00Z',
  archived_at: null,
}

export const CTG: Branch = {
  ...MAIN,
  id: 'b-ctg',
  code: 'CTG',
  name: 'Chattogram Agrabad',
  address: { line1: 'Plot 7, Sheikh Mujib Road', area: 'Agrabad', district: 'Chattogram', post_code: '4100', country: 'BD' },
  trade_licence: 'TRAD/CCC/118204/2026',
  bin: '',
  phone: '+8801811000002',
  opening_hours: { sat: '10:00-20:00', sun: '10:00-20:00' },
  is_default: false,
  default_warehouse_id: 'w-ctg',
}

const warehouses: Warehouse[] = [
  { id: 'w-main', branch_id: 'b-main', code: 'MAIN', name: 'Main warehouse', address: {} as Warehouse['address'], is_default: true, created_at: '', updated_at: '', archived_at: null },
  { id: 'w-ctg', branch_id: 'b-ctg', code: 'CTG', name: 'Chattogram Hub', address: {} as Warehouse['address'], is_default: false, created_at: '', updated_at: '', archived_at: null },
]

/** A Bangladeshi workspace with `branches`; extra handlers answer the page's other reads. */
export function stockApi(branches: Branch[], extra: Handler[] = []) {
  return fakeApi([
    ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...OWNER, pack: 'BD' }) } : undefined),
    ({ path, method }) => (path === '/v1/stock/branches' && method === 'GET' ? { body: { data: branches } } : undefined),
    ({ path }) => (path === '/v1/stock/warehouses' ? { body: { data: warehouses } } : undefined),
    ({ path }) => (path === '/v1/stock/locations' || path === '/v1/stock/products' || path === '/v1/stock/moves' ? { body: { data: [], next_cursor: null } } : undefined),
    ...extra,
  ])
}
