// @vitest-environment node
import { expect, it } from 'vitest'
import ts from 'typescript'
import { apiRequests, blockDiff, requestsFile } from '../scripts/api-requests'

// What the SDK's functions send (kb/architecture/compaction.md, D-1695): every client call each exported function makes,
// with its arguments. Regenerate api-requests.txt (OWLETLY_UPDATE_API_REQUESTS=1 npm test -w @owletly/sdk -- api-requests)
// only when the tool itself was wrong, and say so.
it('the requests the SDK sends match api-requests.txt', async () => {
  const dir = decodeURIComponent(new URL('..', import.meta.url).pathname)
  const got = await apiRequests(dir, (source) => import(/* @vite-ignore */ `${dir}/${source}`))
  if (process.env.OWLETLY_UPDATE_API_REQUESTS === '1') {
    ts.sys.writeFile(requestsFile(dir), got)
    return
  }
  expect(blockDiff(ts.sys.readFile(requestsFile(dir)) ?? '', got)).toBe('')
}, 120_000)
