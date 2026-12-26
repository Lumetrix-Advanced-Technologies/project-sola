import type { ReactNode } from 'react'
import { Archive, ArchiveRestore, MapPin, Pencil, Plus, Star } from 'lucide-react'
import type { Address } from '@owletly/sdk/modules/stock'
import { Badge, Button, Card, CardHeader, Skeleton, type MenuEntry } from '@owletly/ui'
import { Gate, MoreMenu } from './bits'

/** What the branch and warehouse pages share: a place with a code, an address, a default and an archive. */
interface Place {
  code: string
  name: string
  address: Address
  is_default: boolean
  archived_at: string | null
}

function addressLine(a: Address | undefined): string {
  if (!a) return ''
  return [a.line1, a.area, a.district, a.post_code].filter(Boolean).join(', ')
}

/** The default first, then the live ones, then by code. */
export const placeOrder = (a: Place, b: Place) =>
  Number(b.is_default) - Number(a.is_default) || Number(Boolean(a.archived_at)) - Number(Boolean(b.archived_at)) || a.code.localeCompare(b.code)

/** A place card's header: code and name, the address, and the menu (edit, the card's own entries, archive or restore). */
export function PlaceCardHeader({ place, canEdit, onEdit, onArchive, onRestore, more = [] }: { place: Place; canEdit: boolean; onEdit: () => void; onArchive: () => void; onRestore: () => void; more?: MenuEntry[] }) {
  const address = addressLine(place.address)
  return (
    <CardHeader
      title={
        <span className="flex flex-wrap items-center gap-2">
          <span className="font-mono text-sm text-fg-muted">{place.code}</span>
          {place.name}
        </span>
      }
      description={
        address ? (
          <span className="flex items-start gap-1">
            <MapPin className="mt-0.5 size-3.5 shrink-0" aria-hidden="true" />
            {address}
          </span>
        ) : (
          'No address yet'
        )
      }
      actions={
        canEdit ? (
          <MoreMenu
            label={`Actions for ${place.name}`}
            width={200}
            items={[
              { id: 'edit', label: 'Edit details', icon: <Pencil />, onSelect: onEdit },
              ...more,
              { type: 'separator', id: 's' },
              place.archived_at
                ? { id: 'restore', label: 'Restore', icon: <ArchiveRestore />, onSelect: onRestore }
                : { id: 'archive', label: 'Archive', icon: <Archive />, danger: true, onSelect: onArchive, disabled: place.is_default },
            ]}
          />
        ) : null
      }
    />
  )
}

/** The default and archived badges, then the card's own. */
export function PlaceBadges({ place, children }: { place: Place; children?: ReactNode }) {
  return (
    <div className="flex flex-wrap items-center gap-2">
      {place.is_default ? (
        <Badge tone="product" icon={<Star aria-hidden="true" />}>
          Default
        </Badge>
      ) : null}
      {place.archived_at ? <Badge icon={<Archive aria-hidden="true" />}>Archived</Badge> : null}
      {children}
    </div>
  )
}

/** Two card outlines while the places load. */
export function PlaceSkeletons() {
  return (
    <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
      {[0, 1].map((i) => (
        <Card key={i} className="p-5">
          <Skeleton className="mb-3 h-5 w-48" />
          <Skeleton className="mb-5 h-4 w-64" />
          <Skeleton className="h-24 w-full" />
        </Card>
      ))}
    </div>
  )
}

/** The page's actions: show the archived places too, and create one. */
export function PlaceActions({ showArchived, onToggle, canEdit, loading, onNew, newLabel }: { showArchived: boolean; onToggle: () => void; canEdit: boolean; loading: boolean; onNew: () => void; newLabel: string }) {
  return (
    <>
      <Button size="sm" variant={showArchived ? 'secondary' : 'ghost'} aria-pressed={showArchived} icon={<Archive />} onClick={onToggle}>
        Archived
      </Button>
      <Gate allowed={canEdit} loading={loading}>
        <Button variant="primary" icon={<Plus />} onClick={onNew}>
          {newLabel}
        </Button>
      </Gate>
    </>
  )
}
