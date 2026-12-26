import { useEffect, useEffectEvent, useId, useRef, useState, type ReactNode } from 'react'
import { TriangleAlert, X } from 'lucide-react'
import { cn } from '../lib/cn'
import { Button, IconButton, type ButtonVariant } from './Button'
import { Field, Input } from './form'

/** A native close this soon after a cancel event is that cancel's own close (the browser ignored preventDefault). */
const CANCEL_CLOSE_MS = 1000

/**
 * Modal built on the native <dialog> element: top layer, focus trapping, Esc and inert background
 * come from the platform. Mounted only while open.
 *
 * React owns open/closed. Esc asks `onClose` (the cancel event is prevented), but a browser may close the
 * dialog anyway: Chrome's CloseWatcher makes a second Esc without a click in between non-cancelable, and a
 * `<form method="dialog">` closes it too. The dialog would then sit closed but mounted, and since `open` never
 * changed nothing would show it again (BUG: a one-time secret lost to Esc twice). So a native close asks
 * `onClose` (unless the cancel just did) and, while React still renders the dialog, shows it again.
 */
export function useModal(open: boolean, onClose: () => void) {
  const ref = useRef<HTMLDialogElement>(null)
  const requestClose = useEffectEvent(() => onClose())
  useEffect(() => {
    const d = ref.current
    if (!open || !d) return
    let live = true
    let lastCancel = Number.NEGATIVE_INFINITY
    const show = () => {
      if (!live || !d.isConnected) return
      if (typeof d.showModal === 'function') {
        if (!d.open) d.showModal()
      } else {
        d.setAttribute('open', '') // jsdom / very old browsers
      }
    }
    show()
    const onCancel = (e: Event) => {
      e.preventDefault()
      lastCancel = e.timeStamp
      requestClose()
    }
    const onNativeClose = (e: Event) => {
      // `close` is fired from a queued task: one can arrive after the dialog was shown again (React's strict mode runs
      // this effect twice, and the first run's cleanup closes it). A dialog that is open was not closed.
      if (!live || d.open) return
      if (e.timeStamp - lastCancel < CANCEL_CLOSE_MS) {
        // The cancel already asked, and the owner kept it open (otherwise this effect was cleaned up already).
        show()
        return
      }
      requestClose()
      // Let React apply the answer first: closing unmounts the dialog and ends this effect.
      setTimeout(show, 0)
    }
    d.addEventListener('cancel', onCancel)
    d.addEventListener('close', onNativeClose)
    return () => {
      live = false
      d.removeEventListener('cancel', onCancel)
      d.removeEventListener('close', onNativeClose)
      if (typeof d.close === 'function' && d.open) d.close()
    }
  }, [open])
  return ref
}

const DIALOG_SIZE = { sm: 'w-[min(420px,calc(100vw-32px))]', md: 'w-[min(560px,calc(100vw-32px))]', lg: 'w-[min(720px,calc(100vw-32px))]', xl: 'w-[min(960px,calc(100vw-32px))]' }

export interface DialogProps {
  open: boolean
  onClose: () => void
  title: ReactNode
  description?: ReactNode
  children?: ReactNode
  footer?: ReactNode
  size?: keyof typeof DIALOG_SIZE
  /** Close when the backdrop is clicked. Default true. */
  dismissible?: boolean
  /**
   * While set, only the footer's own buttons close the dialog: Esc, the backdrop and the header X do nothing but
   * show this reason (the X looks disabled and carries it as its tooltip). For a step the owner must finish first,
   * such as copying a secret that is shown only once: "Tick the box to close: …".
   */
  lockedReason?: string
  className?: string
}

export function Dialog({ open, onClose, title, description, children, footer, size = 'md', dismissible = true, lockedReason, className }: DialogProps) {
  const [nudged, setNudged] = useState(false)
  const tryClose = () => {
    if (lockedReason) setNudged(true)
    else onClose()
  }
  const ref = useModal(open, tryClose)
  const titleId = useId()
  const descId = useId()
  if (!open) return null
  const locked = Boolean(lockedReason)
  return (
    <dialog
      ref={ref}
      aria-labelledby={titleId}
      aria-describedby={description ? descId : undefined}
      onMouseDown={(e) => {
        if (dismissible && e.target === e.currentTarget) tryClose()
      }}
      className={cn(
        'owletly-dialog m-auto max-h-[calc(100dvh-48px)] max-w-none overflow-hidden rounded-xl border border-line bg-surface p-0 text-fg shadow-dialog',
        DIALOG_SIZE[size],
        className,
      )}
    >
      <div className="flex max-h-[calc(100dvh-48px)] flex-col">
        <div className="flex items-start justify-between gap-4 px-6 pb-2 pt-5">
          <div className="min-w-0">
            <h2 id={titleId} className="font-display text-lg font-semibold text-fg">
              {title}
            </h2>
            {description ? (
              <p id={descId} className="mt-1 text-sm text-fg-muted">
                {description}
              </p>
            ) : null}
            {locked && nudged ? (
              <p role="alert" className="mt-2 text-sm font-medium text-degraded">
                {lockedReason}
              </p>
            ) : null}
          </div>
          <IconButton
            aria-label="Close"
            aria-disabled={locked || undefined}
            title={lockedReason}
            size="sm"
            onClick={tryClose}
            className={cn('-mr-2 -mt-1', locked && 'cursor-not-allowed opacity-40 hover:bg-transparent')}
          >
            <X />
          </IconButton>
        </div>
        {children ? <div className="owletly-scroll min-h-0 flex-1 overflow-y-auto px-6 py-3">{children}</div> : null}
        {footer ? <div className="flex flex-wrap items-center justify-end gap-2 border-t border-line bg-surface-2/50 px-6 py-3.5">{footer}</div> : null}
      </div>
    </dialog>
  )
}

export interface DrawerProps extends Omit<DialogProps, 'size'> {
  side?: 'right' | 'left'
  width?: number
}

/** Side sheet for detail views and mobile navigation. */
export function Drawer({ open, onClose, title, description, children, footer, side = 'right', width = 480, dismissible = true, className }: DrawerProps) {
  const ref = useModal(open, onClose)
  const titleId = useId()
  if (!open) return null
  return (
    <dialog
      ref={ref}
      aria-labelledby={titleId}
      onMouseDown={(e) => {
        if (dismissible && e.target === e.currentTarget) onClose()
      }}
      style={{ width: `min(${width}px, 100vw)` }}
      className={cn(
        'm-0 h-dvh max-h-none max-w-none border-line bg-surface p-0 text-fg shadow-dialog',
        side === 'right' ? 'owletly-drawer-right ml-auto border-l' : 'owletly-drawer-left mr-auto border-r',
        className,
      )}
    >
      <div className="flex h-full flex-col">
        <div className="flex items-start justify-between gap-4 border-b border-line px-5 py-4">
          <div className="min-w-0">
            <h2 id={titleId} className="font-display text-md font-semibold text-fg">
              {title}
            </h2>
            {description ? <p className="mt-0.5 text-sm text-fg-muted">{description}</p> : null}
          </div>
          <IconButton aria-label="Close" size="sm" onClick={onClose} className="-mr-1.5">
            <X />
          </IconButton>
        </div>
        <div className="owletly-scroll min-h-0 flex-1 overflow-y-auto">{children}</div>
        {footer ? <div className="flex items-center justify-end gap-2 border-t border-line px-5 py-3">{footer}</div> : null}
      </div>
    </dialog>
  )
}

export interface FormDialogProps extends Omit<DialogProps, 'footer' | 'open'> {
  /** Default true: most form dialogs are mounted only while open. */
  open?: boolean
  /** The submit button's label. It submits the form, as Enter in one of its fields does. */
  submitLabel: ReactNode
  /** Runs on submit (the form's default is already prevented). */
  onSubmit: () => void
  /** The submit button's spinner; Cancel is disabled meanwhile (unless `lockCancel={false}`). */
  pending?: boolean
  /** The submit button disabled (Enter does nothing either). */
  submitDisabled?: boolean
  tone?: ButtonVariant
  submitIcon?: ReactNode
  cancelLabel?: ReactNode
  cancelTone?: ButtonVariant
  /** Cancel's own action when it is not `onClose` (a dialog that steps back first). */
  onCancel?: () => void
  lockCancel?: boolean
  /**
   * false: the body is a plain element and only the button submits, never Enter (a dialog whose fields are not a
   * form, a picker list, or a body with forms of its own). "detached": the body is a form but the button is not its
   * submit button, so Enter submits only where the browser lets a form without one (a single field).
   */
  form?: boolean | 'detached'
  noValidate?: boolean
  autoComplete?: string
  /** The form's (or the body's) classes. Default "flex flex-col gap-4". */
  bodyClassName?: string
}

/**
 * The create, edit and confirm dialog (compaction R3): the body in a form, Cancel and the submit button in the footer.
 * The button is the form's own submit button (`form={id}`), so Enter in a field submits exactly when the button would.
 */
export function FormDialog({
  open = true,
  submitLabel,
  onSubmit,
  pending = false,
  submitDisabled,
  tone = 'primary',
  submitIcon,
  cancelLabel = 'Cancel',
  cancelTone = 'ghost',
  onCancel,
  lockCancel = true,
  form = true,
  noValidate,
  autoComplete,
  bodyClassName = 'flex flex-col gap-4',
  onClose,
  children,
  ...dialog
}: FormDialogProps) {
  const formId = useId()
  const submit = form === true ? { type: 'submit' as const, form: formId } : { onClick: () => onSubmit() }
  return (
    <Dialog
      open={open}
      onClose={onClose}
      {...dialog}
      footer={
        <>
          <Button variant={cancelTone} onClick={onCancel ?? onClose} disabled={lockCancel && pending}>
            {cancelLabel}
          </Button>
          <Button variant={tone} {...submit} loading={pending} disabled={submitDisabled} icon={submitIcon}>
            {submitLabel}
          </Button>
        </>
      }
    >
      {form ? (
        <form
          id={formId}
          noValidate={noValidate}
          autoComplete={autoComplete}
          className={bodyClassName}
          onSubmit={(e) => {
            e.preventDefault()
            onSubmit()
          }}
        >
          {children}
        </form>
      ) : (
        <div className={bodyClassName}>{children}</div>
      )}
    </Dialog>
  )
}

export interface ConfirmDialogProps {
  open: boolean
  onClose: () => void
  title: ReactNode
  description?: ReactNode
  /** Extra body content (e.g. a diff preview). */
  children?: ReactNode
  confirmLabel?: string
  cancelLabel?: string
  tone?: 'default' | 'danger'
  /**
   * Typed confirmation for dangerous actions: the confirm button stays disabled until the
   * user types this exact text (e.g. the module id or tenant slug).
   */
  requireText?: string
  /** Default "sm"; use "md"/"lg" when the body carries a diff or a table. */
  size?: DialogProps['size']
  onConfirm: () => void | Promise<void>
}

/**
 * Confirmation step for consequential actions. With `requireText` it becomes a typed confirmation
 * (GitHub-style) for dangerous operations. Rejections from onConfirm are shown inline and keep it open.
 */
export function ConfirmDialog(props: ConfirmDialogProps) {
  // Mounted only while open so the typed text, pending and error state reset each time.
  return props.open ? <ConfirmDialogBody {...props} /> : null
}

function ConfirmDialogBody({
  onClose,
  title,
  description,
  children,
  confirmLabel = 'Confirm',
  cancelLabel = 'Cancel',
  tone = 'default',
  requireText,
  size = 'sm',
  onConfirm,
}: ConfirmDialogProps) {
  const [typed, setTyped] = useState('')
  const [pending, setPending] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const matches = !requireText || typed === requireText
  async function confirm() {
    if (!matches || pending) return
    setPending(true)
    setError(null)
    try {
      await onConfirm()
      onClose()
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setPending(false)
    }
  }
  return (
    <FormDialog
      onClose={() => !pending && onClose()}
      onCancel={onClose}
      title={
        <span className="flex items-center gap-2">
          {tone === 'danger' ? <TriangleAlert className="size-5 text-down" aria-hidden="true" /> : null}
          {title}
        </span>
      }
      description={description}
      size={size}
      cancelLabel={cancelLabel}
      tone={tone === 'danger' ? 'danger' : 'primary'}
      submitLabel={confirmLabel}
      pending={pending}
      submitDisabled={!matches}
      onSubmit={() => void confirm()}
      form="detached"
      bodyClassName="flex flex-col gap-4 pb-2"
    >
      {children}
      {requireText ? (
        <Field
          label={
            <>
              Type <code className="rounded-xs bg-fg/6 px-1 py-0.5 font-mono text-xs">{requireText}</code> to confirm
            </>
          }
        >
          <Input value={typed} onChange={(e) => setTyped(e.target.value)} autoFocus autoComplete="off" spellCheck={false} />
        </Field>
      ) : null}
      {error ? (
        <p role="alert" className="rounded-md bg-down/10 px-3 py-2 text-sm text-down">
          {error}
        </p>
      ) : null}
    </FormDialog>
  )
}
