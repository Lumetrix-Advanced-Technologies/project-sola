/**
 * Custom IML function: verifies X-Owletly-Signature (t=<unix>,v1=<hex HMAC-SHA256(secret, "<t>.<raw body>")>, two v1
 * values for 24 hours after a rotation) within five minutes. kb/architecture/open-platform.md §3.2.
 * Make runs custom functions in its sandbox with `iml.createHmac`-style helpers unavailable, so this uses Node's crypto
 * where Make provides it; the node:test suite runs it directly.
 */
function verifyOwletlySignature(secret, header, rawBody, nowSeconds) {
  const crypto = require('crypto')
  if (!secret || !header) return false
  const now = nowSeconds || Math.floor(Date.now() / 1000)
  let t = 0
  const sigs = []
  String(header).split(',').forEach(function (part) {
    const kv = part.trim().split('=')
    if (kv[0] === 't') t = Number(kv[1])
    if (kv[0] === 'v1' && kv[1]) sigs.push(kv[1])
  })
  if (!t || Math.abs(now - t) > 300) return false
  const want = crypto.createHmac('sha256', secret).update(t + '.' + rawBody).digest('hex')
  return sigs.some(function (s) {
    return s.length === want.length && crypto.timingSafeEqual(Buffer.from(s), Buffer.from(want))
  })
}
module.exports = verifyOwletlySignature
