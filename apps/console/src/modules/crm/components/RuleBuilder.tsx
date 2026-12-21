import { useState, type ReactNode } from 'react'
import { Plus, X } from 'lucide-react'
import { crm, crmKeys, type Channel, type ContactKind, type Lifecycle, type SegmentRules } from '@owletly/sdk/modules/crm'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { IconButton, Input, Menu, Select, Switch, cn, formatMoney, type MenuEntry } from '@owletly/ui'
import { BD_DISTRICTS, minorToTaka, normTag, takaToMinor } from '../shared/format'
import { useWorkspaceToday } from '../../pulse/lib/range'
import { useWorkspaceZone, zonePlace } from '../../../lib/zone'
import { CHANNELS, LIFECYCLE, channelLabel } from '../shared/labels'
import { TagChip } from '../shared/ui'

type Key = 'tags_any' | 'tags_all' | 'tags_none' | 'lifecycle' | 'kinds' | 'districts' | 'source_channels' | 'last_order' | 'min_ltv_minor' | 'min_orders' | 'opt_in_only'

const CONDITIONS: { key: Key; label: string }[] = [
  { key: 'tags_any', label: 'Has any of these tags' },
  { key: 'tags_all', label: 'Has all of these tags' },
  { key: 'tags_none', label: 'Has none of these tags' },
  { key: 'lifecycle', label: 'Lifecycle is' },
  { key: 'districts', label: 'Lives in' },
  { key: 'source_channels', label: 'First came from' },
  { key: 'last_order', label: 'Last order' },
  { key: 'min_orders', label: 'Ordered at least' },
  { key: 'min_ltv_minor', label: 'Lifetime value at least' },
  { key: 'kinds', label: 'Is a' },
  { key: 'opt_in_only', label: 'Agreed to receive offers' },
]

type LastMode = 'after_days' | 'before_days' | 'after' | 'before'
const LAST_KEYS = { after_days: 'last_order_after_days', before_days: 'last_order_before_days', after: 'last_order_after', before: 'last_order_before' } as const

function lastMode(r: SegmentRules): LastMode | null {
  if (r.last_order_after_days !== undefined) return 'after_days'
  if (r.last_order_before_days !== undefined) return 'before_days'
  if (r.last_order_after !== undefined) return 'after'
  if (r.last_order_before !== undefined) return 'before'
  return null
}

function present(r: SegmentRules, k: Key): boolean {
  if (k === 'last_order') return lastMode(r) !== null
  return r[k] !== undefined
}

function clearLast(r: SegmentRules): SegmentRules {
  const n = { ...r }
  delete n.last_order_after_days
  delete n.last_order_before_days
  delete n.last_order_after
  delete n.last_order_before
  return n
}

/** Drop empty lists so an untouched condition never narrows the segment by accident. */
export function cleanRules(r: SegmentRules): SegmentRules {
  const out: SegmentRules = {}
  for (const [k, v] of Object.entries(r) as [keyof SegmentRules, unknown][]) {
    if (Array.isArray(v) && v.length === 0) continue
    if (v === undefined || v === null || v === '') continue
    if (k === 'opt_in_only' && v === false) continue
    ;(out as Record<string, unknown>)[k] = v
  }
  return out
}

/** Rules saved by API or seed may hold "dhaka"; show the district as it is spelled in the picker. */
function districtName(d: string): string {
  return BD_DISTRICTS.find((x) => x.toLowerCase() === d.trim().toLowerCase()) ?? d
}

/** Plain-language reading of the rules ("Customers in Dhaka with ৳20,000+ lifetime value"). */
export function describeRules(r: SegmentRules): string[] {
  const out: string[] = []
  if (r.lifecycle?.length) out.push(r.lifecycle.map((l) => LIFECYCLE[l]?.label ?? l).join(' or '))
  if (r.kinds?.length) out.push(r.kinds.map((k) => (k === 'company' ? 'companies' : 'people')).join(' or '))
  if (r.tags_any?.length) out.push(`tagged ${r.tags_any.join(' or ')}`)
  if (r.tags_all?.length) out.push(`tagged ${r.tags_all.join(' and ')}`)
  if (r.tags_none?.length) out.push(`not tagged ${r.tags_none.join(' or ')}`)
  if (r.districts?.length) out.push(`in ${r.districts.map(districtName).join(', ')}`)
  if (r.source_channels?.length) out.push(`from ${r.source_channels.map(channelLabel).join(' or ')}`)
  if (r.last_order_after_days) out.push(`ordered in the last ${r.last_order_after_days} days`)
  if (r.last_order_before_days) out.push(`no order for ${r.last_order_before_days}+ days`)
  if (r.last_order_after) out.push(`ordered since ${r.last_order_after}`)
  if (r.last_order_before) out.push(`last order before ${r.last_order_before}`)
  if (r.min_orders) out.push(`${r.min_orders}+ orders`)
  if (r.min_ltv_minor) out.push(`${formatMoney(r.min_ltv_minor, { fraction: 'auto' })}+ lifetime value`)
  if (r.opt_in_only) out.push('opted in to offers')
  return out
}

function Toggles<T extends string>({ options, value, onChange, label }: { options: { value: T; label: string }[]; value: T[] | undefined; onChange: (v: T[]) => void; label: string }) {
  const v = value ?? []
  return (
    <div role="group" aria-label={label} className="flex flex-wrap gap-1.5">
      {options.map((o) => {
        const on = v.includes(o.value)
        return (
          <button
            key={o.value}
            type="button"
            aria-pressed={on}
            onClick={() => onChange(on ? v.filter((x) => x !== o.value) : [...v, o.value])}
            className={cn(
              'inline-flex h-7 items-center rounded-md border px-2.5 text-xs outline-none transition-colors focus-visible:ring-2 focus-visible:ring-focus',
              on ? 'border-fg bg-inverse text-on-inverse' : 'border-line-strong bg-surface text-fg-muted hover:text-fg',
            )}
          >
            {o.label}
          </button>
        )
      })}
    </div>
  )
}

function TagPicker({ value, onChange, label }: { value: string[] | undefined; onChange: (v: string[]) => void; label: string }) {
  const tags = useOwletlyQuery(crmKeys.tags(), (c, { signal }) => crm.tags(c, { limit: 100 }, { signal }), { staleTime: 5 * 60_000 })
  const [text, setText] = useState('')
  const v = value ?? []
  const add = (t: string) => {
    const n = normTag(t)
    if (n && !v.includes(n)) onChange([...v, n])
    setText('')
  }
  const suggestions = (tags.data?.data ?? []).filter((t) => !v.includes(t.tag)).slice(0, 12)
  return (
    <div className="flex flex-col gap-2">
      {v.length ? (
        <div className="flex flex-wrap gap-1.5">
          {v.map((t) => (
            <TagChip key={t} tag={t} onRemove={() => onChange(v.filter((x) => x !== t))} />
          ))}
        </div>
      ) : null}
      <div className="flex flex-wrap items-center gap-1.5">
        <Input
          aria-label={`${label}: type a tag`}
          size="sm"
          value={text}
          onChange={(e) => setText(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === 'Enter' || e.key === ',') {
              e.preventDefault()
              add(text)
            }
          }}
          placeholder="Type a tag"
          className="w-36"
        />
        {suggestions.map((t) => (
          <button key={t.tag} type="button" onClick={() => add(t.tag)} aria-label={`Add tag ${t.tag} (${t.count} ${t.count === 1 ? 'contact' : 'contacts'})`} className="inline-flex h-7 items-center gap-1 rounded-md border border-dashed border-line-strong px-2 text-xs text-fg-muted outline-none hover:border-solid hover:text-fg focus-visible:ring-2 focus-visible:ring-focus">
            <Plus className="size-3" aria-hidden="true" />
            {t.tag}
            <span className="tabular-nums text-fg-faint">{t.count}</span>
          </button>
        ))}
      </div>
    </div>
  )
}

/**
 * Segment rules as sentences: every condition narrows the list (AND); inside one condition, any listed
 * value matches (except "all of these tags"). Conditions are added from a menu and removed with ×.
 */
export function RuleBuilder({ rules, onChange, disabled }: { rules: SegmentRules; onChange: (r: SegmentRules) => void; disabled?: boolean }) {
  // a date rule starts at the workspace's today, the day the server reads its dates in (BUG-1043)
  const today = useWorkspaceToday()
  const place = zonePlace(useWorkspaceZone())
  const set = (patch: Partial<SegmentRules>) => onChange({ ...rules, ...patch })
  const remove = (k: Key) => {
    if (k === 'last_order') return onChange(clearLast(rules))
    const n = { ...rules }
    delete n[k]
    onChange(n)
  }
  const add = (k: Key) => {
    if (k === 'last_order') return onChange({ ...clearLast(rules), last_order_after_days: 30 })
    const init: Partial<SegmentRules> = {
      tags_any: [],
      tags_all: [],
      tags_none: [],
      lifecycle: ['customer'],
      kinds: ['person'],
      districts: [],
      source_channels: [],
      min_orders: 2,
      min_ltv_minor: 1_000_000,
      opt_in_only: true,
    }
    onChange({ ...rules, [k]: init[k as keyof typeof init] })
  }
  const activeKeys = CONDITIONS.filter((c) => present(rules, c.key))
  const menu: MenuEntry[] = CONDITIONS.filter((c) => !present(rules, c.key)).map((c) => ({ id: c.key, label: c.label, onSelect: () => add(c.key) }))
  const mode = lastMode(rules)

  const body = (k: Key): ReactNode => {
    switch (k) {
      case 'tags_any':
      case 'tags_all':
      case 'tags_none':
        return <TagPicker value={rules[k]} onChange={(v) => set({ [k]: v })} label={CONDITIONS.find((c) => c.key === k)!.label} />
      case 'lifecycle':
        return <Toggles label="Lifecycle" options={Object.entries(LIFECYCLE).map(([v, l]) => ({ value: v as Lifecycle, label: l.label }))} value={rules.lifecycle} onChange={(v) => set({ lifecycle: v })} />
      case 'kinds':
        return (
          <Toggles<ContactKind>
            label="Kind"
            options={[
              { value: 'person', label: 'Person' },
              { value: 'company', label: 'Company' },
            ]}
            value={rules.kinds}
            onChange={(v) => set({ kinds: v })}
          />
        )
      case 'source_channels':
        return <Toggles<Channel> label="Channel" options={CHANNELS.map((c) => ({ value: c as Channel, label: channelLabel(c) }))} value={rules.source_channels} onChange={(v) => set({ source_channels: v })} />
      case 'districts': {
        const v = rules.districts ?? []
        return (
          <div className="flex flex-col gap-2">
            {v.length ? (
              <div className="flex flex-wrap gap-1.5">
                {v.map((d) => (
                  <TagChip key={d} tag={districtName(d)} onRemove={() => set({ districts: v.filter((x) => x !== d) })} />
                ))}
              </div>
            ) : null}
            <Select
              aria-label="Add a district"
              size="sm"
              value=""
              onChange={(e) => e.target.value && set({ districts: [...v, e.target.value] })}
              className="w-48"
              placeholder="Add a district"
              options={BD_DISTRICTS.filter((d) => !v.some((x) => x.toLowerCase() === d.toLowerCase())).map((d) => ({ value: d, label: d }))}
            />
          </div>
        )
      }
      case 'last_order': {
        const m = mode ?? 'after_days'
        const val = rules[LAST_KEYS[m]]
        return (
          <div className="flex flex-wrap items-center gap-2 text-sm text-fg-muted">
            <Select
              aria-label="Last order rule"
              size="sm"
              value={m}
              onChange={(e) => {
                const nm = e.target.value as LastMode
                const days = nm === 'after_days' || nm === 'before_days'
                onChange({ ...clearLast(rules), [LAST_KEYS[nm]]: days ? (typeof val === 'number' ? val : 90) : today })
              }}
              className="w-52"
              options={[
                { value: 'after_days', label: 'within the last … days' },
                { value: 'before_days', label: 'more than … days ago' },
                { value: 'after', label: 'on or after a date' },
                { value: 'before', label: 'before a date' },
              ]}
            />
            {m === 'after_days' || m === 'before_days' ? (
              <>
                <Input
                  aria-label="Days"
                  size="sm"
                  type="number"
                  min={1}
                  max={3650}
                  value={typeof val === 'number' ? val : ''}
                  onChange={(e) => onChange({ ...clearLast(rules), [LAST_KEYS[m]]: Math.max(1, Math.min(3650, Math.floor(Number(e.target.value) || 1))) })}
                  className="w-20 tabular-nums"
                />
                <span>days</span>
              </>
            ) : (
              <Input aria-label={`Date (${place})`} size="sm" type="date" value={typeof val === 'string' ? val : ''} onChange={(e) => onChange({ ...clearLast(rules), [LAST_KEYS[m]]: e.target.value })} className="w-40" />
            )}
          </div>
        )
      }
      case 'min_orders':
        return (
          <div className="flex items-center gap-2 text-sm text-fg-muted">
            <Input aria-label="Minimum orders" size="sm" type="number" min={1} value={rules.min_orders ?? ''} onChange={(e) => set({ min_orders: Math.max(1, Math.floor(Number(e.target.value) || 1)) })} className="w-20 tabular-nums" />
            <span>orders (cancelled ones count)</span>
          </div>
        )
      case 'min_ltv_minor':
        return (
          <div className="flex items-center gap-2 text-sm text-fg-muted">
            <span>৳</span>
            <Input
              aria-label="Minimum lifetime value in taka"
              size="sm"
              inputMode="decimal"
              defaultValue={minorToTaka(rules.min_ltv_minor)}
              onChange={(e) => {
                const m = takaToMinor(e.target.value)
                if (m !== null) set({ min_ltv_minor: m })
              }}
              className="w-28 tabular-nums"
            />
            <span>delivered</span>
          </div>
        )
      case 'opt_in_only':
        return <Switch checked={Boolean(rules.opt_in_only)} onCheckedChange={(v) => set({ opt_in_only: v })} aria-label="Only contacts who agreed to receive offers" size="sm" />
    }
  }

  return (
    <fieldset disabled={disabled} className="flex flex-col gap-2">
      <legend className="sr-only">Rules</legend>
      {activeKeys.length === 0 ? <p className="rounded-md border border-dashed border-line-strong px-4 py-5 text-center text-sm text-fg-subtle">No conditions: every active contact matches. Add one to narrow the list.</p> : null}
      {activeKeys.map((c, i) => (
        <div key={c.key} className="flex items-start gap-3 rounded-md border border-line bg-surface px-3 py-2.5">
          <span className="mt-1 w-10 shrink-0 text-xs text-fg-subtle">{i === 0 ? 'Where' : 'and'}</span>
          <div className="flex min-w-0 flex-1 flex-col gap-2 sm:flex-row sm:items-start">
            <span className="mt-1 shrink-0 text-sm font-medium text-fg sm:w-48">{c.label}</span>
            <div className="min-w-0 flex-1">{body(c.key)}</div>
          </div>
          <IconButton size="sm" aria-label={`Remove “${c.label}”`} onClick={() => remove(c.key)}>
            <X />
          </IconButton>
        </div>
      ))}
      {menu.length ? (
        <Menu
          items={menu}
          width={260}
          trigger={(p) => (
            <button {...p} type="button" className="inline-flex h-8 items-center gap-1.5 self-start rounded-md px-2 text-sm text-fg-muted outline-none hover:bg-surface-2 hover:text-fg focus-visible:ring-2 focus-visible:ring-focus">
              <Plus className="size-4" aria-hidden="true" />
              Add condition
            </button>
          )}
        />
      ) : null}
    </fieldset>
  )
}
