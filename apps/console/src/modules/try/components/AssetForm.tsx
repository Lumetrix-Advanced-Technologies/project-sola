import { useState, type FormEvent } from 'react'
import { ProblemError } from '@owletly/sdk'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { tryOn, type AssetKind, type AssetMetadata, type TryAsset, type TryMeta, type Vec3 } from '@owletly/sdk/modules/try'
import { Button, Drawer, Field, Input, Select, Textarea, cn, useToast } from '@owletly/ui'
import { ProblemNotice, fieldError } from '../../pulse/lib/problem'
import { KIND, KIND_ORDER, anchorLabel, extensionFits, isOverlay, urlProblem } from '../lib/labels'
import { useInvalidateTry } from '../lib/queries'

interface Draft {
  kind: AssetKind
  name: string
  url: string
  poster_url: string
  anchor: string
  scale: string
  ar_scale: '' | 'auto' | 'fixed'
  frames: string
  offset: { x: string; y: string; z: string }
  rotation: { x: string; y: string; z: string }
  credit: string
  license: string
  source: string
  note: string
}

const vecDraft = (v: Vec3 | undefined) => ({ x: v ? String(v.x) : '', y: v ? String(v.y) : '', z: v ? String(v.z) : '' })

function toDraft(a: TryAsset | null, kind: AssetKind, meta: TryMeta | undefined): Draft {
  const m = a?.metadata ?? {}
  const anchors = meta?.anchors[a?.kind ?? kind] ?? []
  return {
    kind: a?.kind ?? kind,
    name: a?.name ?? '',
    url: a?.url ?? '',
    poster_url: a?.poster_url ?? '',
    anchor: m.anchor ?? anchors[0] ?? '',
    scale: m.scale !== undefined ? String(m.scale) : '',
    ar_scale: m.ar_scale ?? '',
    frames: m.frames !== undefined ? String(m.frames) : '',
    offset: vecDraft(m.offset),
    rotation: vecDraft(m.rotation),
    credit: m.credit ?? '',
    license: m.license ?? '',
    source: m.source ?? '',
    note: m.note ?? '',
  }
}

/** Numbers the server range-checks; the client only blocks what is clearly not a number or out of range. */
function num(v: string, lo: number, hi: number, label: string): [number | undefined, string | undefined] {
  if (v.trim() === '') return [undefined, undefined]
  const n = Number(v)
  if (!Number.isFinite(n)) return [undefined, `${label} must be a number.`]
  if (n < lo || n > hi) return [undefined, `${label} must be between ${lo} and ${hi}.`]
  return [n, undefined]
}

function vec(v: Draft['offset'], lo: number, hi: number, label: string): [Vec3 | undefined, string | undefined] {
  if (!v.x.trim() && !v.y.trim() && !v.z.trim()) return [undefined, undefined]
  const out: Record<'x' | 'y' | 'z', number> = { x: 0, y: 0, z: 0 }
  for (const k of ['x', 'y', 'z'] as const) {
    const [n, err] = num(v[k] || '0', lo, hi, `${label} ${k}`)
    if (err) return [undefined, err]
    out[k] = n ?? 0
  }
  return [out, undefined]
}

/** Only the keys the kind accepts (the server rejects the rest with `not_allowed`). */
function buildMetadata(d: Draft, anchors: string[]): { metadata: AssetMetadata; errors: Record<string, string> } {
  const errors: Record<string, string> = {}
  const m: AssetMetadata = {}
  if (anchors.length && d.anchor) m.anchor = d.anchor
  const [scale, se] = num(d.scale, 0.01, 100, 'Scale')
  if (se) errors.scale = se
  else if (scale !== undefined) m.scale = scale
  if (d.kind === 'image360') {
    const [frames, fe] = num(d.frames, 2, 360, 'Frames')
    if (fe) errors.frames = fe
    else if (frames !== undefined) {
      if (!Number.isInteger(frames)) errors.frames = 'Frames must be a whole number.'
      else m.frames = frames
    }
  }
  if ((d.kind === 'glb' || d.kind === 'usdz') && d.ar_scale) m.ar_scale = d.ar_scale
  const [offset, oe] = vec(d.offset, -10, 10, 'Offset')
  if (oe) errors.offset = oe
  else if (offset) m.offset = offset
  const [rotation, re] = vec(d.rotation, -360, 360, 'Rotation')
  if (re) errors.rotation = re
  else if (rotation) m.rotation = rotation
  for (const k of ['credit', 'license', 'source', 'note'] as const) {
    const v = d[k].trim()
    if (v.length > 200) errors[k] = 'At most 200 characters.'
    else if (v) m[k] = v
  }
  return { metadata: m, errors }
}

/**
 * Add or edit one asset. The kind is fixed for life (replace the asset to change it). Saving a new address sends the
 * asset back through the URL check, so it shows "Checking" until the check lands.
 */
export function AssetForm({
  open,
  onClose,
  productId,
  productName,
  asset,
  meta,
  defaultKind,
}: {
  open: boolean
  onClose: () => void
  productId: string
  productName: string
  asset: TryAsset | null
  meta: TryMeta | undefined
  defaultKind?: AssetKind
}) {
  const enabled = meta?.settings.enabled_kinds ?? KIND_ORDER
  const firstKind = defaultKind && enabled.includes(defaultKind) ? defaultKind : (KIND_ORDER.find((k) => enabled.includes(k)) ?? 'glb')
  const [d, setD] = useState<Draft>(() => toDraft(asset, firstKind, meta))
  const [touched, setTouched] = useState(false)
  const [showAdvanced, setShowAdvanced] = useState(() => Boolean(asset?.metadata.offset || asset?.metadata.rotation))
  const { toast } = useToast()
  const invalidate = useInvalidateTry()
  const editing = Boolean(asset)
  const anchors = meta?.anchors[d.kind] ?? []
  const set = (patch: Partial<Draft>) => setD((x) => ({ ...x, ...patch }))

  const save = useOwletlyMutation(
    async (c, input: { metadata: AssetMetadata }) => {
      const poster = d.poster_url.trim()
      if (asset) {
        return tryOn.updateAsset(c, asset.id, {
          name: d.name.trim(),
          url: d.url.trim() !== asset.url ? d.url.trim() : undefined,
          poster_url: poster ? poster : asset.poster_url ? null : undefined,
          metadata: input.metadata,
          version: asset.version,
        })
      }
      return tryOn.createAsset(c, {
        product_id: productId,
        kind: d.kind,
        name: d.name.trim() || undefined,
        url: d.url.trim(),
        poster_url: poster || undefined,
        metadata: input.metadata,
      })
    },
    {
      onSuccess: (a) => {
        void invalidate()
        toast(
          a.status === 'processing'
            ? { tone: 'info', title: editing ? 'Asset saved' : 'Asset added', description: 'owletly is checking the file address. It goes live for customers once the check passes.' }
            : { tone: 'ok', title: editing ? 'Asset saved' : 'Asset added', description: a.status === 'ready' ? 'Customers see it on their try-on page.' : undefined },
        )
        onClose()
      },
    },
  )

  const urlErr = urlProblem(d.url)
  const extWarn = !urlErr && d.url && !extensionFits(d.kind, d.url) ? `This kind expects ${KIND[d.kind].ext.join(', ')}.` : null
  const posterErr = d.poster_url.trim() ? urlProblem(d.poster_url) : null
  const built = buildMetadata(d, anchors)
  const clientErrors = { url: urlErr ?? extWarn, poster: posterErr, ...built.errors }
  const blocked = Object.values(clientErrors).some(Boolean)
  const serverErr = save.error
  const showErr = (client: string | null | undefined, ...server: string[]) => (touched && client) || fieldError(serverErr, ...server) || undefined

  const submit = (e: FormEvent) => {
    e.preventDefault()
    setTouched(true)
    if (blocked) return
    save.mutate({ metadata: built.metadata })
  }

  const allowlist = meta?.settings.asset_host_allowlist ?? []
  const conflict = serverErr instanceof ProblemError && serverErr.code === 'version_conflict'

  return (
    <Drawer
      open={open}
      onClose={onClose}
      width={560}
      title={editing ? `Edit ${asset!.name || KIND[asset!.kind].short}` : 'Add a try-on asset'}
      description={productName}
      footer={
        <div className="flex w-full items-center justify-end gap-2">
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button type="submit" form="try-asset-form" loading={save.isPending}>
            {editing ? 'Save asset' : 'Add asset'}
          </Button>
        </div>
      }
    >
      <form id="try-asset-form" onSubmit={submit} noValidate className="flex flex-col gap-5 p-5">
        {serverErr && !conflict ? <ProblemNotice error={serverErr} compact /> : null}
        {conflict ? <ProblemNotice error={serverErr} title="Someone else changed this asset a moment ago" compact /> : null}

        {editing ? (
          <div className="rounded-md bg-surface-2 px-3 py-2 text-sm">
            <span className="font-medium text-fg">{KIND[d.kind].label}</span>
            <span className="block text-xs text-fg-muted">The kind cannot change. To use another kind, add a new asset and delete this one.</span>
          </div>
        ) : (
          <fieldset className="flex flex-col gap-2">
            <legend className="mb-1 text-sm font-medium text-fg">What kind of file is it?</legend>
            <div className="grid gap-2 sm:grid-cols-2">
              {KIND_ORDER.map((k) => {
                const on = d.kind === k
                const disabled = !enabled.includes(k)
                return (
                  <label
                    key={k}
                    className={cn(
                      'flex cursor-pointer flex-col gap-0.5 rounded-md border px-3 py-2 text-sm transition-colors has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-[var(--area-ink)]',
                      on ? 'border-[var(--area-ink)] bg-product-soft' : 'border-line hover:border-line-strong',
                      disabled && 'cursor-not-allowed opacity-50',
                    )}
                  >
                    <span className="flex items-center gap-2">
                      <input
                        type="radio"
                        name="kind"
                        value={k}
                        checked={on}
                        disabled={disabled}
                        onChange={() => set({ kind: k, anchor: meta?.anchors[k]?.[0] ?? '', frames: k === 'image360' ? d.frames : '', ar_scale: k === 'glb' || k === 'usdz' ? d.ar_scale : '' })}
                        className="accent-[var(--area-ink)]"
                      />
                      <span className="font-medium text-fg">{KIND[k].label}</span>
                    </span>
                    <span className="pl-5 text-xs text-fg-muted">{disabled ? 'Switched off for this workspace.' : KIND[k].detail}</span>
                  </label>
                )
              })}
            </div>
            {isOverlay(d.kind) && meta && !meta.flags['try.face_ar'] ? (
              <p className="text-xs text-fg-muted">Camera try-on is not switched on yet, so customers will not see this layer until it is. You can add it now.</p>
            ) : null}
          </fieldset>
        )}

        <Field label="File address" required error={showErr(clientErrors.url, 'url')} help={allowlist.length ? `Allowed hosts: ${allowlist.join(', ')}` : `https:// address of the file on your CDN. ${KIND[d.kind].ext.join(', ')}; at most ${meta?.settings.max_asset_mb ?? 20} MB.`}>
          <Input value={d.url} onChange={(e) => set({ url: e.target.value })} placeholder={`https://cdn.example.com/products/item${KIND[d.kind].ext[0]}`} inputMode="url" autoComplete="off" spellCheck={false} />
        </Field>

        <Field label="Name" help="Shown to your team only. Leave empty to use the file name." error={fieldError(serverErr, 'name')}>
          <Input value={d.name} onChange={(e) => set({ name: e.target.value })} maxLength={120} />
        </Field>

        {d.kind !== 'usdz' ? (
          <Field label="Cover picture address" help="Optional. Shown while the model loads (.jpg, .png, .webp or .avif)." error={showErr(clientErrors.poster, 'poster_url')}>
            <Input value={d.poster_url} onChange={(e) => set({ poster_url: e.target.value })} placeholder="https://cdn.example.com/products/item.jpg" inputMode="url" spellCheck={false} />
          </Field>
        ) : null}

        <div className="grid gap-4 sm:grid-cols-2">
          {anchors.length ? (
            <Field label="Placed on" error={fieldError(serverErr, 'metadata.anchor')}>
              <Select value={d.anchor} onChange={(e) => set({ anchor: e.target.value })} options={anchors.map((a) => ({ value: a, label: anchorLabel(a) }))} />
            </Field>
          ) : null}
          <Field label="Scale" help="1 is the file’s own size." error={showErr(built.errors.scale, 'metadata.scale')}>
            <Input value={d.scale} onChange={(e) => set({ scale: e.target.value })} inputMode="decimal" placeholder="1" />
          </Field>
          {d.kind === 'glb' || d.kind === 'usdz' ? (
            <Field label="Size in AR" error={fieldError(serverErr, 'metadata.ar_scale')}>
              <Select
                value={d.ar_scale}
                onChange={(e) => set({ ar_scale: e.target.value as Draft['ar_scale'] })}
                options={[
                  { value: '', label: 'Viewer default' },
                  { value: 'auto', label: 'Customer can resize' },
                  { value: 'fixed', label: 'True size only' },
                ]}
              />
            </Field>
          ) : null}
          {d.kind === 'image360' ? (
            <Field label="Frames in the strip" help="For a spin strip: how many photos around. Leave empty for a panorama." error={showErr(built.errors.frames, 'metadata.frames')}>
              <Input value={d.frames} onChange={(e) => set({ frames: e.target.value })} inputMode="numeric" placeholder="36" />
            </Field>
          ) : null}
        </div>

        <div className="rounded-md border border-line">
          <button
            type="button"
            aria-expanded={showAdvanced}
            onClick={() => setShowAdvanced((s) => !s)}
            className="flex w-full items-center justify-between px-3 py-2 text-left text-sm font-medium text-fg outline-none focus-visible:ring-2 focus-visible:ring-[var(--area-ink)]"
          >
            Position and credits
            <span className="text-xs font-normal text-fg-subtle">{showAdvanced ? 'Hide' : 'Show'}</span>
          </button>
          {showAdvanced ? (
            <div className="flex flex-col gap-4 border-t border-line px-3 py-3">
              <VecField label="Offset from the anchor (metres)" value={d.offset} onChange={(offset) => set({ offset })} error={showErr(built.errors.offset, 'metadata.offset')} />
              <VecField label="Rotation (degrees)" value={d.rotation} onChange={(rotation) => set({ rotation })} error={showErr(built.errors.rotation, 'metadata.rotation')} />
              <div className="grid gap-4 sm:grid-cols-2">
                <Field label="Credit" error={showErr(built.errors.credit, 'metadata.credit')}>
                  <Input value={d.credit} onChange={(e) => set({ credit: e.target.value })} maxLength={200} />
                </Field>
                <Field label="Licence" error={showErr(built.errors.license, 'metadata.license')}>
                  <Input value={d.license} onChange={(e) => set({ license: e.target.value })} maxLength={200} placeholder="CC BY 4.0" />
                </Field>
              </div>
              <Field label="Source" error={showErr(built.errors.source, 'metadata.source')}>
                <Input value={d.source} onChange={(e) => set({ source: e.target.value })} maxLength={200} />
              </Field>
              <Field label="Note for the team" error={showErr(built.errors.note, 'metadata.note')}>
                <Textarea value={d.note} onChange={(e) => set({ note: e.target.value })} maxLength={200} rows={2} />
              </Field>
            </div>
          ) : null}
        </div>
      </form>
    </Drawer>
  )
}

function VecField({ label, value, onChange, error }: { label: string; value: Draft['offset']; onChange: (v: Draft['offset']) => void; error?: string }) {
  return (
    <fieldset>
      <legend className="mb-1.5 text-sm font-medium text-fg">{label}</legend>
      <div className="grid grid-cols-3 gap-2">
        {(['x', 'y', 'z'] as const).map((k) => (
          <label key={k} className="flex items-center gap-1.5 text-xs text-fg-subtle">
            <span className="w-3 font-medium uppercase">{k}</span>
            <Input size="sm" value={value[k]} onChange={(e) => onChange({ ...value, [k]: e.target.value })} inputMode="decimal" placeholder="0" aria-label={`${label} ${k}`} aria-invalid={Boolean(error) || undefined} />
          </label>
        ))}
      </div>
      {error ? (
        <p className="mt-1 text-xs font-medium text-down" role="alert">
          {error}
        </p>
      ) : null}
    </fieldset>
  )
}
