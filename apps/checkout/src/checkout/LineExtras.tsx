import { Button, Field, Select } from '@owletly/ui'
import type { PublicLine } from '@owletly/sdk/modules/checkout'

/** Rare line states, loaded only when a cart needs them: a removed line, and a template line's option picker. */

export function RemovedLine({ name, label, action, onRestore }: { name: string; label: string; action: string; onRestore: () => void }) {
  return (
    <li className="flex items-center justify-between gap-3 py-3.5">
      <span className="min-w-0 text-sm text-fg-subtle">
        <span className="line-through">{name}</span>
        <span className="sr-only">: {label}</span>
      </span>
      <Button variant="ghost" size="lg" onClick={onRestore}>
        {action}
      </Button>
    </li>
  )
}

export function VariantPick({
  line,
  value,
  error,
  placeholder,
  unavailable,
  onChange,
}: {
  line: PublicLine
  value: string
  error?: string
  placeholder: string
  unavailable: string
  onChange: (v: string) => void
}) {
  return (
    <div className="mt-2.5">
      <Field error={error} label={<span className="sr-only">{placeholder}</span>}>
        <Select size="lg" name={`variant-${line.product_id}`} value={value} onChange={(e) => onChange(e.target.value)} placeholder={placeholder}>
          {(line.variants ?? []).map((v) => (
            <option key={v.product_id} value={v.product_id} disabled={!v.available}>
              {v.name}
              {v.available ? '' : ` (${unavailable})`}
            </option>
          ))}
        </Select>
      </Field>
    </div>
  )
}
