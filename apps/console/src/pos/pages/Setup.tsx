import { useState } from 'react'
import { Link } from 'react-router'
import { ArrowLeft, Camera, Plus } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { useOwletlyClient, useOwletlyQuery } from '@owletly/sdk/react'
import { pos, posKeys, type PosMethod, type Register, type RegisterPatch } from '@owletly/sdk/modules/pos'
import { stock, stockKeys } from '@owletly/sdk/modules/stock'
import { Badge, Button, Checkbox, Dialog, EmptyState, Field, Input, OwlLoader, QrCode, Select, Switch, Textarea, buttonClass } from '@owletly/ui'
import { useQueryClient } from '@tanstack/react-query'
import { CameraScanner } from '../components/CameraScanner'
import { cameraAvailable } from '../lib/barcode'
import { usePosCopy } from '../lib/i18n'
import { useActiveBranch } from '../../shell/branch'

const METHODS: PosMethod[] = ['cash', 'merchant_bkash_qr', 'merchant_card_terminal', 'merchant_nagad']

/**
 * Registers (pos.register.manage; kb/runbooks/pos.md §1): one per till of a branch. The receipt's header and footer
 * and its paper (58 or 80 mm), the optional "Owletly" footer, the payment methods, the merchant's own bKash merchant
 * number and QR the till shows the customer (record-only, D-1679), and whether the register sells past its stock (each
 * such sale flagged to the manager, D-1680).
 */
export function Component() {
  const copy = usePosCopy()
  const c = copy.setup
  const [branch] = useActiveBranch()
  const regs = useOwletlyQuery(posKeys.registers(`setup:${branch}`), (c, { signal }) => pos.listRegisters(c, { branch_id: branch || undefined, archived: true }, { signal }))
  const branches = useOwletlyQuery(stockKeys.branches(), (c, { signal }) => stock.listBranches(c, undefined, { signal }), { staleTime: 5 * 60_000 })
  const [editing, setEditing] = useState<Register | 'new' | null>(null)
  const name = (id: string) => branches.data?.data.find((b) => b.id === id)?.name ?? ''
  return (
    <main className="mx-auto flex max-w-4xl flex-col gap-4 px-4 py-6">
      <header className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-3">
          <Link to="/pos" className={buttonClass({ variant: 'ghost', size: 'sm' })} aria-label={c.back}>
            <ArrowLeft />
          </Link>
          <h1 className="font-display text-xl font-semibold">{c.title}</h1>
        </div>
        <Button variant="accent" icon={<Plus />} onClick={() => setEditing('new')}>
          {c.new}
        </Button>
      </header>
      {regs.isPending ? (
        <OwlLoader label={c.loading} />
      ) : regs.isError ? (
        <EmptyState title={c.failed} description={regs.error.message} />
      ) : regs.data.data.length === 0 ? (
        <EmptyState title={c.none} description={c.noneHelp} />
      ) : (
        <ul className="divide-y divide-line rounded-xl border border-line bg-surface">
          {regs.data.data.map((r) => (
            <li key={r.id} className="flex flex-wrap items-center justify-between gap-3 p-4">
              <div>
                <p className="font-medium">
                  {r.name} <span className="text-fg-subtle">· {r.code}</span>
                </p>
                <p className="text-sm text-fg-subtle">
                  {name(r.branch_id)} · {r.payment_methods.map((m) => copy.method[m]).join(', ')} · {r.receipt_width_mm} mm
                </p>
              </div>
              <div className="flex items-center gap-2">
                {r.archived_at && <Badge tone="neutral">{c.archived}</Badge>}
                {r.allow_negative && <Badge tone="degraded">{c.sellsPast}</Badge>}
                <Button size="sm" onClick={() => setEditing(r)}>
                  {c.edit}
                </Button>
              </div>
            </li>
          ))}
        </ul>
      )}
      {editing && <RegisterForm register={editing === 'new' ? null : editing} branches={branches.data?.data ?? []} onClose={() => setEditing(null)} />}
    </main>
  )
}

function RegisterForm({ register, branches, onClose }: { register: Register | null; branches: { id: string; code: string; name: string }[]; onClose: () => void }) {
  const copy = usePosCopy()
  const c = copy.setup
  const client = useOwletlyClient()
  const qc = useQueryClient()
  const [branchId, setBranchId] = useState(register?.branch_id ?? branches[0]?.id ?? '')
  const [code, setCode] = useState(register?.code ?? '')
  const [name, setName] = useState(register?.name ?? '')
  const [header, setHeader] = useState(register?.receipt_header ?? '')
  const [footer, setFooter] = useState(register?.receipt_footer ?? '')
  const [methods, setMethods] = useState<PosMethod[]>(register?.payment_methods ?? ['cash', 'merchant_bkash_qr', 'merchant_card_terminal'])
  const [allowNegative, setAllowNegative] = useState(register?.allow_negative ?? false)
  const [bkash, setBkash] = useState(register?.bkash_merchant_number ?? '')
  const [qr, setQr] = useState(register?.bkash_qr_payload ?? '')
  const [width, setWidth] = useState<58 | 80>(register?.receipt_width_mm ?? 80)
  const [owletly, setOwletly] = useState(register?.receipt_owletly_footer ?? false)
  const [archived, setArchived] = useState(Boolean(register?.archived_at))
  const [scan, setScan] = useState(false)
  const [errors, setErrors] = useState<Record<string, string>>({})
  const [busy, setBusy] = useState(false)

  const save = async () => {
    setBusy(true)
    setErrors({})
    const common: RegisterPatch = { name, receipt_header: header, receipt_footer: footer, payment_methods: methods, allow_negative: allowNegative,
      bkash_merchant_number: bkash, bkash_qr_payload: qr, receipt_width_mm: width, receipt_owletly_footer: owletly }
    try {
      if (register) await pos.updateRegister(client, register.id, { ...common, archived })
      else await pos.createRegister(client, { ...common, name, branch_id: branchId, code })
      await qc.invalidateQueries({ queryKey: posKeys.all })
      onClose()
    } catch (err) {
      setErrors(ProblemError.is(err) ? { ...err.fieldErrors(), $: err.errors.length ? '' : err.message } : { $: c.saveFailed })
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog
      open
      onClose={onClose}
      size="lg"
      title={register ? c.registerTitle(register.code) : c.new}
      footer={
        <>
          <Button onClick={onClose}>{copy.common.cancel}</Button>
          <Button variant="accent" loading={busy} onClick={() => void save()}>
            {register ? copy.common.save : c.create}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        {errors.$ && (
          <p role="alert" className="text-sm text-down">
            {errors.$}
          </p>
        )}
        <div className="grid gap-3 sm:grid-cols-3">
          <Field label={c.branch} required>
            <Select value={branchId} disabled={Boolean(register)} onChange={(e) => setBranchId(e.target.value)} options={branches.map((b) => ({ value: b.id, label: `${b.code} · ${b.name}` }))} />
          </Field>
          <Field label={c.code} required error={errors.code} help={c.codeHelp}>
            <Input value={code} disabled={Boolean(register)} onChange={(e) => setCode(e.target.value.toUpperCase())} placeholder="MIR-1" />
          </Field>
          <Field label={c.name} required error={errors.name}>
            <Input value={name} onChange={(e) => setName(e.target.value)} placeholder="Counter 1" />
          </Field>
        </div>
        <fieldset className="space-y-2">
          <legend className="text-sm font-medium">{c.methods}</legend>
          <div className="flex flex-wrap gap-4">
            {METHODS.map((m) => (
              <Checkbox
                key={m}
                label={copy.method[m]}
                checked={methods.includes(m)}
                onChange={(e) => setMethods((xs) => (e.target.checked ? [...xs, m] : xs.filter((x) => x !== m)))}
              />
            ))}
          </div>
          <p className="text-xs text-fg-subtle">{c.methodsHelp}</p>
        </fieldset>
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label={c.bkash} error={errors.bkash_merchant_number} help={c.bkashHelp}>
            <Input value={bkash} onChange={(e) => setBkash(e.target.value)} inputMode="tel" placeholder="01712345678" />
          </Field>
          <Field
            label={c.qr}
            error={errors.bkash_qr_payload}
            labelAside={
              cameraAvailable() ? (
                <Button type="button" size="sm" variant="ghost" icon={<Camera />} onClick={() => setScan(true)}>
                  {c.scanIt}
                </Button>
              ) : undefined
            }
            help={c.qrHelp}
          >
            <Textarea rows={2} value={qr} onChange={(e) => setQr(e.target.value)} />
          </Field>
        </div>
        {qr && <QrCode value={qr} size={120} label={c.qrPreview} />}
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label={c.header}>
            <Textarea rows={2} value={header} onChange={(e) => setHeader(e.target.value)} placeholder={c.headerPlaceholder} />
          </Field>
          <Field label={c.footer}>
            <Textarea rows={2} value={footer} onChange={(e) => setFooter(e.target.value)} placeholder={c.footerPlaceholder} />
          </Field>
        </div>
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label={c.paper} error={errors.receipt_width_mm}>
            <Select value={String(width)} onChange={(e) => setWidth(e.target.value === '58' ? 58 : 80)} options={[{ value: '80', label: c.roll(80) }, { value: '58', label: c.roll(58) }]} />
          </Field>
          <Checkbox checked={owletly} onChange={(e) => setOwletly(e.target.checked)} label={c.owletly} />
        </div>
        <Field inline label={c.sellPast} help={c.sellPastHelp}>
          <Switch checked={allowNegative} onCheckedChange={setAllowNegative} aria-label={c.sellPast} />
        </Field>
        {register && <Checkbox checked={archived} onChange={(e) => setArchived(e.target.checked)} label={c.archive} />}
      </div>
      <CameraScanner
        open={scan}
        title={c.scanQr}
        formats={['qr_code']}
        onClose={() => setScan(false)}
        onScan={(v) => {
          setQr(v)
          setScan(false)
        }}
      />
    </Dialog>
  )
}
