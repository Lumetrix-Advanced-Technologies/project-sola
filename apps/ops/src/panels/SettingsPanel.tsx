import { useState, type ReactNode } from 'react'
import { ProblemError, type FieldError } from '@owletly/sdk'
import type { JsonSchema } from '@owletly/sdk/modules/ops'
import { Card, CardBody, CardHeader, ConfirmDialog, DiffPreview, Field, SchemaForm, Textarea, type Change, type JSONSchema } from '@owletly/ui'

export interface SaveSettingsInput {
  /** The full override document for this layer. */
  values: Record<string, unknown>
  changes: Change[]
  reason: string
}

export interface SettingsPanelProps {
  /** The module's settings JSON Schema (manifest.settings.schema). */
  schema: JsonSchema
  /** Current values for this layer (e.g. SettingsView.effective). Schema defaults fill the gaps. */
  value: Record<string, unknown> | null | undefined
  /** Which layer is being edited: "All tenants", "Dhaka Threads". */
  scopeLabel: ReactNode
  /** Persist (PUT /ops/v1/modules/{id}/settings). Throw a ProblemError to show server errors on fields. */
  onSave: (input: SaveSettingsInput) => Promise<void>
  /** Bump after a successful save + refetch to reload the form from the new value. */
  version?: string | number
  readOnly?: boolean
  title?: ReactNode
  description?: ReactNode
}

/**
 * Module settings editor: SchemaForm → review the diff and give a reason → save. Validation errors from
 * the API (RFC 9457 `errors[]`) land on their fields; anything else is shown in the confirm step.
 */
export function SettingsPanel({
  schema,
  value,
  scopeLabel,
  onSave,
  version = 0,
  readOnly = false,
  title = 'Settings',
  description,
}: SettingsPanelProps) {
  const [pending, setPending] = useState<{ values: Record<string, unknown>; changes: Change[] } | null>(null)
  const [reason, setReason] = useState('')
  const [serverErrors, setServerErrors] = useState<readonly FieldError[]>([])

  return (
    <Card>
      <CardHeader
        title={title}
        description={description ?? <>Editing <span className="font-medium text-fg">{scopeLabel}</span>. Saved changes are validated, audited and live within seconds.</>}
      />
      <CardBody>
        <SchemaForm
          key={String(version)}
          schema={schema as JSONSchema}
          initialValue={value ?? undefined}
          serverErrors={serverErrors}
          readOnly={readOnly}
          submitLabel="Review changes"
          onSubmit={({ value: v, changes }) => {
            setReason('')
            setPending({ values: (v ?? {}) as Record<string, unknown>, changes })
          }}
        />
      </CardBody>
      <ConfirmDialog
        open={pending !== null}
        onClose={() => setPending(null)}
        size="lg"
        title="Save settings?"
        description={<>These values apply to {scopeLabel} as soon as you save.</>}
        confirmLabel="Save settings"
        onConfirm={async () => {
          if (!pending) return
          try {
            await onSave({ ...pending, reason: reason.trim() })
            setServerErrors([])
            setPending(null)
          } catch (e) {
            if (e instanceof ProblemError && e.errors.length) {
              // Field-level problems belong on the fields: close the dialog and show them there.
              setServerErrors(e.errors)
              setPending(null)
              return
            }
            throw e
          }
        }}
      >
        {pending ? (
          <div className="flex flex-col gap-4">
            <DiffPreview schema={schema as JSONSchema} changes={pending.changes} />
            <Field label="Reason" help="Recorded in the audit log next to this change.">
              <Textarea rows={2} value={reason} onChange={(e) => setReason(e.target.value)} placeholder="Raise COD limit for Eid rush" />
            </Field>
          </div>
        ) : null}
      </ConfirmDialog>
    </Card>
  )
}
