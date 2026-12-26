import {
  createContext,
  type ComponentType,
  useContext,
  useId,
  type InputHTMLAttributes,
  type ReactNode,
  type Ref,
  type SelectHTMLAttributes,
  type TextareaHTMLAttributes,
} from 'react'
import { Check, ChevronDown, Minus } from 'lucide-react'
import { cn } from '../lib/cn'

// ───────────────────────────── Field ─────────────────────────────

interface FieldContextValue {
  id: string
  describedBy: string | undefined
  invalid: boolean
  required: boolean
  disabled: boolean
}

const FieldContext = createContext<FieldContextValue | null>(null)

export interface FieldProps {
  label?: ReactNode
  /** Help text under the control. */
  help?: ReactNode
  /** Error message; marks the control aria-invalid. */
  error?: ReactNode
  required?: boolean
  disabled?: boolean
  /** Optional explicit id for the control. */
  id?: string
  /** Render label and control side by side (settings rows). */
  inline?: boolean
  /** Extra content right of the label (e.g. "Reset" link). */
  labelAside?: ReactNode
  className?: string
  children: ReactNode
}

/** Label + control + help/error, wiring ids and aria-* to the child control through context. */
export function Field({ label, help, error, required = false, disabled = false, id, inline, labelAside, className, children }: FieldProps) {
  const autoId = useId()
  const controlId = id ?? `f${autoId}`
  const helpId = help ? `${controlId}-help` : undefined
  const errorId = error ? `${controlId}-error` : undefined
  const describedBy = [errorId, helpId].filter(Boolean).join(' ') || undefined
  return (
    <FieldContext.Provider value={{ id: controlId, describedBy, invalid: Boolean(error), required, disabled }}>
      <div className={cn(inline ? 'flex items-start justify-between gap-6' : 'flex flex-col gap-1.5', className)}>
        {label || labelAside ? (
          <div className={cn('flex items-baseline justify-between gap-3', inline && 'min-w-0 flex-1 flex-col items-start gap-0.5')}>
            {label ? (
              <label htmlFor={controlId} className={cn('text-sm font-medium text-fg', disabled && 'opacity-60')}>
                {label}
                {required ? <RequiredMark /> : null}
              </label>
            ) : null}
            {inline && help ? (
              <p id={helpId} className="text-xs text-fg-subtle">
                {help}
              </p>
            ) : null}
            {labelAside ? <div className="text-xs text-fg-subtle">{labelAside}</div> : null}
          </div>
        ) : null}
        <div className={cn(inline && 'shrink-0')}>{children}</div>
        {error ? (
          <p id={errorId} className="flex items-center gap-1 text-xs font-medium text-down" role="alert">
            {error}
          </p>
        ) : null}
        {!inline && help ? (
          <p id={helpId} className="text-xs text-fg-subtle">
            {help}
          </p>
        ) : null}
      </div>
    </FieldContext.Provider>
  )
}

export function useFieldControl<T extends { id?: string; 'aria-describedby'?: string; 'aria-invalid'?: unknown; required?: boolean; disabled?: boolean }>(
  props: T,
): T {
  const ctx = useContext(FieldContext)
  if (!ctx) return props
  return {
    ...props,
    id: props.id ?? ctx.id,
    'aria-describedby': [props['aria-describedby'], ctx.describedBy].filter(Boolean).join(' ') || undefined,
    'aria-invalid': props['aria-invalid'] ?? (ctx.invalid || undefined),
    required: props.required ?? (ctx.required || undefined),
    disabled: props.disabled ?? (ctx.disabled || undefined),
  }
}

/** A Field's own props, for a control and its field in one element (`TextField`, …): the field's classes are `fieldClassName`. */
export type FieldOwnProps = Omit<FieldProps, 'children' | 'className' | 'disabled'> & { fieldClassName?: string }

/**
 * One control in its Field (compaction R3): `<TextField label="Name" error={…} value={…} onChange={…} />`. The field
 * takes its own props (`required` and `id` reach the control through it, as they always did); everything else goes to
 * the control, `className` and `disabled` too (the label of a disabled control stays as it is, as the console has
 * always drawn it; a whole field greyed out is still `<Field disabled>`).
 */
export function fieldOf<P extends object>(Control: ComponentType<P>) {
  return function ControlField({ label, help, error, required, id, inline, labelAside, fieldClassName, ...control }: FieldOwnProps & P) {
    return (
      <Field label={label} help={help} error={error} required={required} id={id} inline={inline} labelAside={labelAside} className={fieldClassName}>
        <Control {...(control as P)} />
      </Field>
    )
  }
}

/** The asterisk after a required field's label (hidden from screen readers: the control itself says required). */
export function RequiredMark() {
  return (
    <span className="ml-0.5 text-fg-subtle" aria-hidden="true">
      *
    </span>
  )
}

/** A fieldset's error under it, for its aria-describedby. */
export function FieldsetError({ id, children }: { id: string; children: ReactNode }) {
  return children ? (
    <p id={`${id}-error`} role="alert" className="text-xs font-medium text-down">
      {children}
    </p>
  ) : null
}

// ───────────────────────────── Input ─────────────────────────────

// Focus cue: the border turns the focus colour (≥ 4.6:1), the soft ring only frames it. An invalid field keeps its red
// border, so its cue is a solid red ring round it, never a faint ring alone (BUG-0271).
const CONTROL =
  'w-full min-w-0 rounded-md border border-line-strong bg-surface text-fg shadow-xs outline-none ' +
  'placeholder:text-fg-faint transition-[border-color,box-shadow] duration-150 ease-standard ' +
  'hover:border-fg-faint/70 focus-visible:border-focus focus-visible:ring-3 focus-visible:ring-focus/20 ' +
  'aria-invalid:border-down aria-invalid:focus-visible:ring-2 aria-invalid:focus-visible:ring-down ' +
  'disabled:cursor-not-allowed disabled:bg-surface-2 disabled:opacity-70 read-only:bg-surface-2/60'

// A width utility of the caller's (`w-16`, `sm:w-40`, `w-[7ch]`, `w-auto!`). cn never resolves conflicts, so a control
// given one drops its own `w-full`: which of two widths wins would otherwise depend on the order of the generated CSS
// (BUG-1332: `<Input className="w-16" />` stayed full width).
const WIDTH = /(?:^|\s)!?(?:[a-z0-9-]+:)*!?w-\S+/

/** The control's classes for a caller's className: without `w-full` when the caller sets a width. */
function controlClass(className?: string): string {
  return className && WIDTH.test(className) ? CONTROL.replace('w-full ', '') : CONTROL
}

export type ControlSize = 'sm' | 'md' | 'lg'
const INPUT_SIZE: Record<ControlSize, string> = {
  sm: 'h-7 px-2 text-xs',
  md: 'h-8.5 px-3 text-sm',
  lg: 'h-12 px-4 text-md rounded-lg',
}

export interface InputProps extends Omit<InputHTMLAttributes<HTMLInputElement>, 'size'> {
  size?: ControlSize
  /** Adornment inside the left edge (icon or prefix text like "+880"). */
  leading?: ReactNode
  /** Adornment inside the right edge (unit, button). */
  trailing?: ReactNode
  ref?: Ref<HTMLInputElement>
}

export function Input({ size = 'md', leading, trailing, className, ...props }: InputProps) {
  const p = useFieldControl(props)
  if (!leading && !trailing) return <input className={cn(controlClass(className), INPUT_SIZE[size], className)} {...p} />
  return (
    <div className={cn('relative flex items-center', className)}>
      {leading ? (
        <span className="pointer-events-none absolute left-3 flex items-center text-sm text-fg-subtle [&_svg]:size-4">{leading}</span>
      ) : null}
      <input
        className={cn(CONTROL, INPUT_SIZE[size], leading ? (size === 'lg' ? 'pl-14' : 'pl-9') : '', trailing ? 'pr-12' : '')}
        {...p}
      />
      {trailing ? <span className="absolute right-2 flex items-center text-xs text-fg-subtle">{trailing}</span> : null}
    </div>
  )
}

export interface TextareaProps extends TextareaHTMLAttributes<HTMLTextAreaElement> {
  ref?: Ref<HTMLTextAreaElement>
}

export function Textarea({ className, rows = 4, ...props }: TextareaProps) {
  const p = useFieldControl(props)
  return <textarea rows={rows} className={cn(controlClass(className), 'min-h-20 px-3 py-2 text-sm leading-relaxed', className)} {...p} />
}

export interface SelectOption {
  value: string
  label: string
  disabled?: boolean
}

export interface SelectProps extends Omit<SelectHTMLAttributes<HTMLSelectElement>, 'size'> {
  size?: ControlSize
  options?: SelectOption[]
  /** Adds an empty first option. */
  placeholder?: string
  ref?: Ref<HTMLSelectElement>
}

/** Native select (accessible, mobile-friendly) styled to match inputs. */
export function Select({ size = 'md', options, placeholder, className, children, ...props }: SelectProps) {
  const p = useFieldControl(props)
  return (
    <div className={cn('relative', className)}>
      <select className={cn(CONTROL, INPUT_SIZE[size], 'cursor-pointer appearance-none pr-9')} {...p}>
        {placeholder !== undefined ? <option value="">{placeholder}</option> : null}
        {options?.map((o) => (
          <option key={o.value} value={o.value} disabled={o.disabled}>
            {o.label}
          </option>
        ))}
        {children}
      </select>
      <ChevronDown className="pointer-events-none absolute right-3 top-1/2 size-4 -translate-y-1/2 text-fg-subtle" aria-hidden="true" />
    </div>
  )
}

// ───────────────────────────── Checkbox ─────────────────────────────

export interface CheckboxProps extends Omit<InputHTMLAttributes<HTMLInputElement>, 'type' | 'size'> {
  label?: ReactNode
  description?: ReactNode
  indeterminate?: boolean
  ref?: Ref<HTMLInputElement>
}

export function Checkbox({ label, description, indeterminate, className, ref, ...props }: CheckboxProps) {
  const p = useFieldControl(props)
  const box = (
    <span className="relative mt-0.5 inline-flex size-4 shrink-0">
      <input
        type="checkbox"
        ref={(el) => {
          if (el) el.indeterminate = Boolean(indeterminate)
          if (typeof ref === 'function') ref(el)
          else if (ref) ref.current = el
        }}
        className={cn(
          // owl-checkbox (motion.css): the box dips to 0.9 on press; the tick pops in with a small spring
          'owl-checkbox peer size-4 cursor-pointer appearance-none rounded-xs border border-line-strong bg-surface shadow-xs outline-none',
          'checked:border-inverse checked:bg-inverse indeterminate:border-inverse indeterminate:bg-inverse',
          'focus-visible:ring-2 focus-visible:ring-focus focus-visible:ring-offset-1 focus-visible:ring-offset-surface disabled:cursor-not-allowed disabled:opacity-50',
        )}
        {...p}
      />
      <Check className="owl-check pointer-events-none absolute inset-0 m-auto size-3 text-on-inverse" strokeWidth={3} aria-hidden="true" />
      {indeterminate ? (
        <Minus className="pointer-events-none absolute inset-0 m-auto size-3 text-on-inverse" strokeWidth={3} aria-hidden="true" />
      ) : null}
    </span>
  )
  if (!label) return <span className={className}>{box}</span>
  return (
    <label className={cn('flex cursor-pointer items-start gap-2.5 text-sm', p.disabled && 'cursor-not-allowed opacity-60', className)}>
      {box}
      <span className="flex flex-col gap-0.5">
        <span className="text-fg">{label}</span>
        {description ? <span className="text-xs text-fg-subtle">{description}</span> : null}
      </span>
    </label>
  )
}

// ───────────────────────────── Switch ─────────────────────────────

export interface SwitchProps {
  checked: boolean
  onCheckedChange: (checked: boolean) => void
  disabled?: boolean
  id?: string
  size?: 'sm' | 'md'
  'aria-label'?: string
  'aria-describedby'?: string
  /** Colour when on. Default accent; pass "product" to use the section's product colour. */
  tone?: 'accent' | 'product' | 'ok'
  className?: string
}

export function Switch({ checked, onCheckedChange, size = 'md', tone = 'accent', className, ...props }: SwitchProps) {
  const p = useFieldControl({ ...props, 'aria-invalid': undefined })
  const on = { accent: 'bg-accent-fill', product: 'bg-product', ok: 'bg-ok' }[tone]
  return (
    <button
      type="button"
      role="switch"
      aria-checked={checked}
      id={p.id}
      aria-label={p['aria-label']}
      aria-describedby={p['aria-describedby']}
      disabled={p.disabled}
      onClick={() => onCheckedChange(!checked)}
      className={cn(
        // owl-switch (motion.css): the thumb springs across (280 ms, spring-soft) and squishes while pressed
        'owl-switch relative inline-flex shrink-0 cursor-pointer items-center rounded-full outline-none transition-colors duration-200 ease-standard',
        'focus-visible:ring-2 focus-visible:ring-focus focus-visible:ring-offset-2 focus-visible:ring-offset-surface disabled:cursor-not-allowed disabled:opacity-50',
        size === 'md' ? 'h-5 w-9' : 'h-4 w-7',
        checked ? on : 'bg-line-strong',
        className,
      )}
    >
      <span
        aria-hidden="true"
        className={cn(
          'owl-switch-thumb pointer-events-none block rounded-full bg-white shadow-sm',
          size === 'md' ? 'size-4' : 'size-3',
          checked ? (size === 'md' ? 'translate-x-[18px]' : 'translate-x-[14px]') : 'translate-x-0.5',
        )}
      />
    </button>
  )
}

export const TextField = fieldOf(Input)
export const TextareaField = fieldOf(Textarea)
export const SelectField = fieldOf(Select)
