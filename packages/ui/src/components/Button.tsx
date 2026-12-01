import type { ButtonHTMLAttributes, ReactNode, Ref } from 'react'
import { cn } from '../lib/cn'

export type ButtonVariant = 'primary' | 'accent' | 'secondary' | 'ghost' | 'danger' | 'link'
export type ButtonSize = 'sm' | 'md' | 'lg' | 'xl'

const VARIANT: Record<ButtonVariant, string> = {
  // Ink on cream (cream on ink in dark): the calm default for primary actions.
  primary: 'bg-inverse text-on-inverse shadow-xs hover:bg-inverse/88 active:bg-inverse/80',
  // The brand dot as a button: reserved for the single most important action on a screen.
  // Ink text on orange keeps WCAG AA (6.9:1); white on #F26B0F would only reach 3:1.
  accent: 'bg-accent text-ink shadow-xs hover:brightness-[1.06] active:brightness-95',
  secondary: 'border border-line-strong bg-surface text-fg shadow-xs hover:bg-surface-2 hover:border-fg-faint/60',
  ghost: 'text-fg-muted hover:bg-surface-2 hover:text-fg',
  danger: 'bg-down text-white shadow-xs hover:bg-down/90 dark:text-ink',
  link: 'h-auto! px-0! text-fg underline decoration-line-strong underline-offset-4 hover:decoration-fg',
}

const SIZE: Record<ButtonSize, string> = {
  sm: 'h-7 gap-1.5 rounded-md px-2.5 text-xs [&_svg]:size-3.5',
  md: 'h-8.5 gap-2 rounded-md px-3.5 text-sm [&_svg]:size-4',
  lg: 'h-10 gap-2 rounded-lg px-4 text-base [&_svg]:size-4',
  xl: 'h-13 gap-2.5 rounded-xl px-6 text-md font-semibold [&_svg]:size-5',
}

export interface ButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: ButtonVariant
  size?: ButtonSize
  loading?: boolean
  /** Icon before the label (replaced by a spinner while loading). */
  icon?: ReactNode
  /** Icon after the label. */
  iconEnd?: ReactNode
  fullWidth?: boolean
  ref?: Ref<HTMLButtonElement>
}

const BASE =
  'inline-flex shrink-0 select-none items-center justify-center whitespace-nowrap font-medium ' +
  'transition-[background-color,border-color,color,box-shadow,filter] duration-150 ease-standard ' +
  'disabled:pointer-events-none disabled:opacity-50'

/**
 * Button styling for elements that are not <button> — typically a router <Link> that should look like
 * a button (navigation stays a link for middle-click, copy-link and screen readers).
 */
export function buttonClass({
  variant = 'secondary',
  size = 'md',
  fullWidth,
  className,
}: { variant?: ButtonVariant; size?: ButtonSize; fullWidth?: boolean; className?: string } = {}): string {
  return cn(BASE, VARIANT[variant], SIZE[size], fullWidth && 'w-full', '[&_svg]:shrink-0', className)
}

export function Button({
  variant = 'secondary',
  size = 'md',
  loading = false,
  icon,
  iconEnd,
  fullWidth,
  className,
  children,
  disabled,
  type = 'button',
  ...rest
}: ButtonProps) {
  return (
    <button
      type={type}
      disabled={disabled || loading}
      aria-busy={loading || undefined}
      className={cn(BASE, VARIANT[variant], SIZE[size], fullWidth && 'w-full', className)}
      {...rest}
    >
      {loading ? <Spinner /> : icon}
      {children}
      {iconEnd}
    </button>
  )
}

export interface IconButtonProps extends Omit<ButtonProps, 'icon' | 'iconEnd' | 'children'> {
  /** Required accessible name. */
  'aria-label': string
  children: ReactNode
}

const ICON_SIZE: Record<ButtonSize, string> = {
  sm: 'size-7 [&_svg]:size-3.5',
  md: 'size-8.5 [&_svg]:size-4',
  lg: 'size-10 [&_svg]:size-5',
  xl: 'size-13 [&_svg]:size-6',
}

export function IconButton({ variant = 'ghost', size = 'md', className, children, loading, ...rest }: IconButtonProps) {
  return (
    <Button variant={variant} size={size} loading={loading} className={cn('px-0!', ICON_SIZE[size], className)} {...rest}>
      {loading ? null : children}
    </Button>
  )
}

export function Spinner({ className, label }: { className?: string; label?: string }) {
  return (
    <svg
      viewBox="0 0 16 16"
      fill="none"
      className={cn('animate-spin', className)}
      role={label ? 'img' : undefined}
      aria-label={label}
      aria-hidden={label ? undefined : true}
    >
      <circle cx="8" cy="8" r="6.5" stroke="currentColor" strokeOpacity="0.22" strokeWidth="2" />
      <path d="M14.5 8A6.5 6.5 0 0 0 8 1.5" stroke="currentColor" strokeWidth="2" strokeLinecap="round" />
    </svg>
  )
}
