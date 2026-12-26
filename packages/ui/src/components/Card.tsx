import type { HTMLAttributes, ReactNode } from 'react'
import { cn } from '../lib/cn'

export interface CardProps extends HTMLAttributes<HTMLDivElement> {
  /** Raised cards get a soft shadow; flat cards rely on the hairline. */
  raised?: boolean
  /** Make the whole card interactive (hover state). */
  interactive?: boolean
}

export function Card({ raised, interactive, className, ...rest }: CardProps) {
  return (
    <div
      className={cn(
        'rounded-lg border border-line bg-surface',
        raised && 'shadow-sm',
        // owl-card (motion.css): lifts 1 px on hover (fine pointers only), dips to 0.995 on press
        interactive && 'owl-card cursor-pointer hover:border-line-strong hover:shadow-md',
        className,
      )}
      {...rest}
    />
  )
}

export interface CardHeaderProps extends Omit<HTMLAttributes<HTMLDivElement>, 'title'> {
  title?: ReactNode
  description?: ReactNode
  actions?: ReactNode
}

export function CardHeader({ title, description, actions, className, children, ...rest }: CardHeaderProps) {
  return (
    <div className={cn('flex items-start justify-between gap-4 px-5 pb-3 pt-4', className)} {...rest}>
      <div className="min-w-0">
        {title ? <h3 className="font-display text-[15px] font-medium leading-6 text-fg">{title}</h3> : null}
        {description ? <p className="mt-0.5 text-sm text-fg-muted">{description}</p> : null}
        {children}
      </div>
      {actions ? <div className="flex shrink-0 items-center gap-2">{actions}</div> : null}
    </div>
  )
}

export function CardBody({ className, ...rest }: HTMLAttributes<HTMLDivElement>) {
  return <div className={cn('px-5 pb-5', className)} {...rest} />
}

export function CardFooter({ className, ...rest }: HTMLAttributes<HTMLDivElement>) {
  return <div className={cn('flex items-center justify-end gap-2 border-t border-line px-5 py-3', className)} {...rest} />
}

export interface SectionCardProps extends Omit<CardProps, 'title'> {
  title?: ReactNode
  description?: ReactNode
  actions?: ReactNode
  headerClassName?: string
  bodyClassName?: string
}

/** A card with its header (when it has a title, description or actions) and its body: most cards (compaction R3). */
export function SectionCard({ title, description, actions, headerClassName, bodyClassName, children, ...card }: SectionCardProps) {
  const header = title !== undefined || description !== undefined || actions !== undefined
  return (
    <Card {...card}>
      {header ? <CardHeader title={title} description={description} actions={actions} className={headerClassName} /> : null}
      <CardBody className={bodyClassName}>{children}</CardBody>
    </Card>
  )
}
