/**
 * @owletly/sdk — typed client for owletly-core (contract §10).
 *
 *   import { createClient, createAuthStore, identity } from '@owletly/sdk'
 *   import { OwletlyProvider, useOwletlyQuery } from '@owletly/sdk/react'
 *   import { ops } from '@owletly/sdk/modules/ops'
 */
export { createClient, paginate, buildQuery, newIdempotencyKey, isCrossOrigin, bindingCredentials } from './client'
export type { OwletlyClient, ClientOptions, RequestOptions, Query, QueryValue, PageParams } from './client'
export { ProblemError, toProblem, describeError } from './problem'
export type { Problem, FieldError } from './problem'
export { createAuthStore, decodeJwt, hasRole } from './auth'
export type { AuthStore, AuthStoreOptions, Claims, Session } from './auth'
export { toMinor, fromMinor } from './types'
export type { Page, List, ID, Timestamp, Currency, MoneyValue, ModuleId, OrderStatus, Role } from './types'
export { branchScopeOf, identity, identityKeys, needsEmailVerification, needsSecondStep, signupWaitlisted, suspendedSignIn } from './modules/identity'
export type * from './modules/identity'
export { developer, developerKeys, verifyWebhookSignature, mcpConfig, SCOPE_PRESETS } from './modules/developer'
