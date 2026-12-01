import { cn } from '../lib/cn'
import { displayValue, labelForPointer, schemaAt, type Change, type JSONSchema } from './schema'

export interface DiffPreviewProps {
  schema: JSONSchema
  changes: readonly Change[]
  className?: string
  /** Shown when there are no changes. */
  emptyText?: string
}

/** Before → after for every changed field, labelled with schema titles. Secrets stay masked. */
export function DiffPreview({ schema, changes, className, emptyText = 'No changes yet.' }: DiffPreviewProps) {
  if (changes.length === 0) return <p className={cn('text-sm text-fg-subtle', className)}>{emptyText}</p>
  return (
    <div className={cn('overflow-hidden rounded-lg border border-line', className)}>
      <table className="w-full border-collapse text-sm">
        <caption className="sr-only">Changed values</caption>
        <thead>
          <tr className="border-b border-line bg-surface-2/60 text-left text-xs text-fg-subtle">
            <th scope="col" className="h-8 px-3 font-medium">
              Setting
            </th>
            <th scope="col" className="h-8 px-3 font-medium">
              Before
            </th>
            <th scope="col" className="h-8 px-3 font-medium">
              After
            </th>
          </tr>
        </thead>
        <tbody>
          {changes.map((c) => {
            const s = schemaAt(schema, c.path)
            return (
              <tr key={c.path} className="border-b border-line align-top last:border-0">
                <th scope="row" className="px-3 py-2 text-left font-medium text-fg">
                  {labelForPointer(schema, c.path)}
                </th>
                <td className="px-3 py-2">
                  <span className={cn('break-words', c.kind === 'added' ? 'text-fg-faint' : 'text-fg-muted line-through decoration-fg-faint')}>
                    {displayValue(c.before, s)}
                  </span>
                </td>
                <td className="px-3 py-2">
                  <span className={cn('break-words font-medium', c.kind === 'removed' ? 'text-fg-faint' : 'text-fg')}>{displayValue(c.after, s)}</span>
                </td>
              </tr>
            )
          })}
        </tbody>
      </table>
    </div>
  )
}
