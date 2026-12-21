// The pricing page's snapshot of billing's public catalogue (GET /public/v1/billing/catalog?currency=BDT|USD|AUD).
// owletly.com/pricing is built from apps/site/src/pricing/catalog.snapshot.json, and ops → Pricing compares its catalogue
// with the same file (kb/runbooks/web-hosting.md §1, "pricing snapshot refresh").
//
//   OWLETLY_PRICING_API=https://api.owletly.com npm run pricing:snapshot -w @owletly/site   refresh the snapshot
//   OWLETLY_PRICING_API=https://api.owletly.com npm run pricing:check -w @owletly/site      exit 1 while it differs
//
// The answer is parsed with the page's own rules (catalog.ts parsePricing) BEFORE anything is written, so a broken or
// partial answer never replaces a good snapshot. Node 24 runs the TypeScript module directly (type stripping).
// OWLETLY_PRICING_API defaults to a local owletly-core (http://localhost:8080). The origin is printed here, never stored:
// the snapshot's `source` is the endpoint's path, since ops and the demo bundle the file (N-07).
import { writeFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { SNAPSHOT_PATH, fetchPricing, pricingDiff, readSnapshot } from '../src/pricing/catalog.ts'

const api = (process.env.OWLETLY_PRICING_API || 'http://localhost:8080').replace(/\/+$/, '')
const check = process.argv.includes('--check')

const live = await fetchPricing(api)
if (check) {
  const committed = readSnapshot()
  const diff = pricingDiff(committed, live)
  if (diff.length === 0) {
    console.log(`pricing check: the snapshot (${committed.fetched_at}) matches ${api}`)
  } else {
    console.error(`pricing check: owletly.com/pricing would show ${diff.length} thing(s) differently from ${api}:`)
    for (const line of diff) console.error(`  - ${line}`)
    console.error('Refresh it: OWLETLY_PRICING_API=<api> npm run pricing:snapshot -w @owletly/site, then commit and release the site.')
    process.exitCode = 1
  }
} else {
  writeFileSync(SNAPSHOT_PATH, `${JSON.stringify(live, null, 2)}\n`)
  const statuses = live.catalogs.map((c) => `${c.currency} ${c.pricing_status}`).join(', ')
  console.log(`pricing snapshot: ${live.catalogs.length} currencies (${statuses}) from ${api} → ${fileURLToPath(SNAPSHOT_PATH)}`)
}
