/**
 * @sola/ui — the owletly design system (the npm name stays @sola/ui, D-664).
 *
 *   import '@sola/ui/styles.css'            (once, from the app's CSS entry via @import)
 *   import { Button, Wordmark, OwlMark } from '@sola/ui'
 *   import { Markdown } from '@sola/ui/markdown'   (separate entry: pulls react-markdown, lazy mermaid)
 *
 * Everything here is tree-shakeable (sideEffects: css only), so the public checkout can import
 * Wordmark + formatters without shipping the console's components. Motion is CSS-only (no animation library).
 */

// Brand
export { Wordmark, SolaDot } from './brand/Wordmark'
export type { WordmarkProps, WordmarkSize, WordmarkProduct, SolaDotProps } from './brand/Wordmark'
export { OwlMark, OwlDot, OwlFigure, OWL_STATES } from './brand/OwlMark'
export type { OwlMarkProps, OwlDotProps, OwlFigureProps, OwlState, OwlSize } from './brand/OwlMark'
export { ProductIcon, ProductBadge, ProductMark } from './brand/ProductIcon'
export type { ProductIconProps, ProductBadgeProps, ProductMarkProps } from './brand/ProductIcon'
export {
  PRODUCTS,
  PRODUCT_ORDER,
  MODULE_PRODUCT,
  LEGACY_PRODUCT,
  productOf,
  isProductId,
  isFamilyProduct,
  resolveProduct,
  markColor,
} from './brand/products'
export type { ProductId, BrandProductId, ProductInfo, FamilyProductId, LegacyProductId } from './brand/products'

// Motion (kb/brand/motion.md)
export { OwlLoader } from './motion/OwlLoader'
export type { OwlLoaderProps } from './motion/OwlLoader'
export { OwlSpinner } from './motion/OwlSpinner'
export type { OwlSpinnerProps } from './motion/OwlSpinner'
export { SuccessBurst } from './motion/SuccessBurst'
export type { SuccessBurstProps } from './motion/SuccessBurst'
export { PageTransition, startViewTransition } from './motion/PageTransition'
export type { PageTransitionProps } from './motion/PageTransition'
export { usePrefersReducedMotion, prefersReducedMotion } from './motion/reducedMotion'

// Primitives
export { Button, IconButton, Spinner, buttonClass } from './components/Button'
export type { ButtonProps, ButtonVariant, ButtonSize, IconButtonProps } from './components/Button'
export { Field, Input, Textarea, Select, Checkbox, Switch, useFieldControl } from './components/form'
export type { FieldProps, InputProps, TextareaProps, SelectProps, SelectOption, CheckboxProps, SwitchProps, ControlSize } from './components/form'
export { Card, CardHeader, CardBody, CardFooter } from './components/Card'
export type { CardProps, CardHeaderProps } from './components/Card'
export { Badge, StatusPill, OrderStatusPill, ORDER_STATUS } from './components/Badge'
export type { BadgeProps, Tone, HealthStatus, StatusPillProps, OrderStatus, OrderStatusPillProps } from './components/Badge'
export { Tabs, TabList, TabPanel } from './components/Tabs'
export type { TabsProps, TabItem, TabListProps } from './components/Tabs'
export { Dialog, Drawer, ConfirmDialog, useModal } from './components/Dialog'
export type { DialogProps, DrawerProps, ConfirmDialogProps } from './components/Dialog'
export { ToastProvider, useToast } from './components/Toast'
export type { ToastInput, ToastTone } from './components/Toast'
export { Tooltip } from './components/Tooltip'
export type { TooltipProps } from './components/Tooltip'
export { Menu } from './components/Menu'
export type { MenuEntry, MenuProps, MenuTriggerProps } from './components/Menu'
export { Kbd, Avatar, Divider, VisuallyHidden, initials } from './components/misc'
export { Skeleton, SkeletonText } from './components/Skeleton'
export { EmptyState } from './components/EmptyState'
export type { EmptyStateProps } from './components/EmptyState'

// Data display
export { DataTable } from './components/DataTable'
export type { Column, DataTableProps, SortState } from './components/DataTable'
export { StatTile, Sparkline } from './components/StatTile'
export type { StatTileProps, StatDelta, SparklineProps } from './components/StatTile'
export { KeyValue } from './components/KeyValue'
export type { KeyValueItem } from './components/KeyValue'
export { JsonViewer, safeStringify } from './components/JsonViewer'
export type { JsonViewerProps } from './components/JsonViewer'
export { CodeBlock, CopyButton, copyText } from './components/CodeBlock'
export type { CodeBlockProps } from './components/CodeBlock'
export { Money } from './components/Money'
export type { MoneyProps } from './components/Money'
export { DateTime } from './components/DateTime'
export type { DateTimeProps } from './components/DateTime'

// Layout
export { PageHeader, PageContainer } from './components/PageHeader'
export type { PageHeaderProps } from './components/PageHeader'
export { AppShell, SidebarHeader, SidebarBrand, SidebarNav, SidebarFooter, SidebarSection, SidebarItem, useShell, useRail } from './components/AppShell'
export type { AppShellProps, SidebarBrandProps, SidebarSectionProps, SidebarItemProps } from './components/AppShell'
export { CommandPalette, useCommandShortcut, scoreCommand } from './components/CommandPalette'
export { AuthLayout } from './components/AuthLayout'
export type { AuthLayoutProps } from './components/AuthLayout'
export type { CommandItem, CommandPaletteProps } from './components/CommandPalette'

// Schema-driven forms (ops settings & action inputs)
export * from './schema-form'

// Utilities
export { cn } from './lib/cn'
export { safeStorage } from './lib/storage'
export { initTheme, setTheme, useTheme, useCurrentTheme } from './lib/theme'
export type { Theme } from './lib/theme'
export * from './lib/format'
