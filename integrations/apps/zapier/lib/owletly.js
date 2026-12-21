'use strict'
// Shared helpers of the Owletly Zapier integration: the API origin, authentication headers, error mapping and the
// webhook signature check (X-Owletly-Signature: t=<unix>,v1=<hex HMAC-SHA256(secret, "<t>.<raw body>")>; two v1
// values for 24 hours after a secret rotation). kb/architecture/open-platform.md §3.2 and §6.
const crypto = require('node:crypto')

const DEFAULT_API = 'https://api.owletly.com'

/** The API origin: Owletly's production API, or (for the staging set) the origin the user gave. */
function apiBase(bundle) {
  const raw = (bundle.authData && bundle.authData.api_url) || DEFAULT_API
  const u = new URL(raw)
  if (u.protocol !== 'https:') throw new Error('The Owletly API address must use https')
  return u.origin
}

/** beforeRequest middleware: the key as a bearer token, JSON, and the API origin for relative URLs. */
function addAuth(request, z, bundle) {
  if (request.url && request.url.startsWith('/')) request.url = apiBase(bundle) + request.url
  request.headers = request.headers || {}
  if (bundle.authData && bundle.authData.api_key) request.headers.Authorization = 'Bearer ' + bundle.authData.api_key
  request.headers.Accept = 'application/json'
  return request
}

/** afterResponse middleware: Owletly's problem+json answers become readable Zapier errors. */
function handleErrors(response, z) {
  if (response.status < 400) return response
  let problem = {}
  try {
    problem = typeof response.json === 'object' && response.json ? response.json : JSON.parse(response.content || '{}')
  } catch {
    problem = {}
  }
  const msg = problem.detail || problem.title || 'Owletly answered ' + response.status
  if (response.status === 401) throw new z.errors.Error('The Owletly API key is invalid or was revoked: ' + msg, 'AuthenticationError', 401)
  if (response.status === 429) throw new z.errors.ThrottledError(msg, Number(response.headers && response.headers.get && response.headers.get('retry-after')) || 60)
  throw new z.errors.Error(msg, problem.code || 'OwletlyError', response.status)
}

/** Verifies a delivery against the endpoint secret (constant time; tolerance in seconds). */
function verifySignature(secret, header, rawBody, nowSeconds, toleranceSeconds = 300) {
  if (!secret || !header) return false
  let t = 0
  const sigs = []
  for (const part of String(header).split(',')) {
    const [k, v] = part.trim().split('=')
    if (k === 't') t = Number(v)
    if (k === 'v1' && v) sigs.push(v)
  }
  if (!t || Math.abs(nowSeconds - t) > toleranceSeconds) return false
  const want = crypto.createHmac('sha256', secret).update(t + '.' + rawBody).digest('hex')
  return sigs.some((s) => s.length === want.length && crypto.timingSafeEqual(Buffer.from(s), Buffer.from(want)))
}

/** A fresh idempotency key unless the user mapped one (a Zap retry then never doubles an order). */
function idempotencyKey(bundle) {
  return (bundle.inputData && bundle.inputData.idempotency_key) || 'zapier-' + crypto.randomUUID()
}

module.exports = { DEFAULT_API, apiBase, addAuth, handleErrors, verifySignature, idempotencyKey }
