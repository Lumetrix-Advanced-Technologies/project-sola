/**
 * Rewrites api-surface.txt of each package directory given (default: this package):
 *
 *   node packages/sdk/scripts/update-api-surface.ts packages/sdk packages/ui
 *
 * The snapshot is the compaction's proof that no public type changed (kb/architecture/compaction.md): regenerate it
 * only when the public surface is meant to change, or when this tool itself was wrong, and say so.
 */
import ts from 'typescript'
import { surfaceFile, writeSurface } from './api-surface.ts'

const dirs = ts.sys.args.length > 0 ? ts.sys.args : ['.']
for (const dir of dirs) {
  writeSurface(dir)
  console.log(`wrote ${surfaceFile(dir)}`)
}
