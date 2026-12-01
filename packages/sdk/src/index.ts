/**
 * @sola/sdk — typed client for sola-core (contract §10).
 *
 *   import { createClient, createAuthStore, identity } from '@sola/sdk'
 *   import { SolaProvider, useSolaQuery } from '@sola/sdk/react'
 *   import { ops } from '@sola/sdk/modules/ops'
 */
export { createClient, paginate, buildQuery, newIdempotencyKey } from './client'
export type { SolaClient, ClientOptions, RequestOptions, Query, QueryValue, PageParams } from './client'
export { ProblemError, toProblem, describeError } from './problem'
export type { Problem, FieldError } from './problem'
export { createAuthStore, decodeJwt, hasRole } from './auth'
export type { AuthStore, AuthStoreOptions, Claims, Session } from './auth'
export { toMinor, fromMinor } from './types'
export type { Page, List, ID, Timestamp, Currency, MoneyValue, ModuleId, OrderStatus, Role } from './types'
export { identity, identityKeys } from './modules/identity'
export type * from './modules/identity'
