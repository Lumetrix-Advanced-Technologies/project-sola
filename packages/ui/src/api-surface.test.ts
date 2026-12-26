// @vitest-environment node
import { expect, it } from 'vitest'
import { apiSurface, readSurface, surfaceDiff } from '../../sdk/scripts/api-surface'

// The public declaration surface is the compaction's proof that no public UI type changes (kb/architecture/compaction.md,
// D-1695). Regenerate api-surface.txt (node packages/sdk/scripts/update-api-surface.ts packages/ui) only when the surface
// is meant to change, or when the tool itself was wrong, and say so.
it('the public declaration surface matches api-surface.txt', () => {
  const dir = decodeURIComponent(new URL('..', import.meta.url).pathname)
  expect(surfaceDiff(readSurface(dir), apiSurface(dir))).toBe('')
}, 120_000)
