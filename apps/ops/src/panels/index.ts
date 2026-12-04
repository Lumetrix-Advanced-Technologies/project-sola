/**
 * Reusable control-plane panels. Presentational: data in, async callbacks out — pages wire them to
 * `ops.*` from @owletly/sdk with useOwletlyQuery/useOwletlyMutation, so the same panels serve the global layer
 * and a single tenant's layer.
 */
export { ModuleCard } from './ModuleCard'
export type { ModuleCardProps } from './ModuleCard'
export { SettingsPanel } from './SettingsPanel'
export type { SettingsPanelProps, SaveSettingsInput } from './SettingsPanel'
export { FlagsPanel } from './FlagsPanel'
export type { FlagsPanelProps } from './FlagsPanel'
export { ActionsPanel } from './ActionsPanel'
export type { ActionsPanelProps } from './ActionsPanel'
export { KillSwitchPanel } from './KillSwitchPanel'
export type { KillSwitchPanelProps } from './KillSwitchPanel'
export { HealthPanel } from './HealthPanel'
export type { HealthPanelProps } from './HealthPanel'
