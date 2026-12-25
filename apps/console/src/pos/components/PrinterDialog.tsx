import { useState } from 'react'
import { Button, Checkbox, Dialog, Field, Select } from '@owletly/ui'
import { kickBytes, testBytes, canvasRasterizer } from '../lib/escpos'
import { usePosCopy } from '../lib/i18n'
import { bluetoothApi, columnsFor, connectPrinter, savePrinterSettings, sendToPrinter, usePrinter, usbApi, type PrinterKind } from '../lib/printer'

/**
 * This till's receipt printer and cash drawer (lib/printer.ts): the system print dialog, or an ESC/POS printer over
 * USB or Bluetooth, the characters per line, and the drawer kick after a cash sale; a test print and "Open the drawer".
 */
export function PrinterDialog({ open, onClose, widthMm }: { open: boolean; onClose: () => void; widthMm: 58 | 80 }) {
  const t = usePosCopy()
  const c = t.printer
  const { settings, link } = usePrinter()
  const [error, setError] = useState('')
  const [note, setNote] = useState('')
  const [busy, setBusy] = useState(false)
  const supported = { usb: Boolean(usbApi()), bluetooth: Boolean(bluetoothApi()) }
  const kind = settings.kind
  const cols = columnsFor(settings, widthMm)

  const connect = async () => {
    if (kind === 'dialog') return
    setBusy(true)
    setError('')
    setNote('')
    try {
      await connectPrinter(kind)
    } catch (err) {
      // the cashier closed the browser's chooser: nothing to say
      if (!(err instanceof DOMException && err.name === 'NotFoundError')) setError(c.connectFailed)
    } finally {
      setBusy(false)
    }
  }
  const send = async (bytes: Uint8Array) => {
    setError('')
    setNote((await sendToPrinter(bytes)) ? c.sent : c.connectFailed)
  }

  return (
    <Dialog open={open} onClose={onClose} title={c.title} description={c.help} footer={<Button onClick={onClose}>{t.common.close}</Button>}>
      <div className="space-y-4">
        <fieldset className="space-y-2">
          <legend className="text-sm font-medium">{c.mode}</legend>
          {(['dialog', 'usb', 'bluetooth'] as PrinterKind[]).map((k) => (
            <label key={k} className="flex items-start gap-2 text-sm">
              <input
                type="radio"
                name="pos-printer"
                className="mt-1"
                checked={kind === k}
                disabled={k !== 'dialog' && !supported[k]}
                onChange={() => savePrinterSettings({ kind: k })}
              />
              <span>
                {k === 'dialog' ? c.dialog : k === 'usb' ? c.usb : c.bluetooth}
                {k !== 'dialog' && !supported[k] && <span className="block text-xs text-fg-subtle">{k === 'usb' ? c.unsupportedUsb : c.unsupportedBluetooth}</span>}
              </span>
            </label>
          ))}
        </fieldset>
        {kind !== 'dialog' && (
          <div className="flex flex-wrap items-center gap-3 rounded-md bg-sunken p-3 text-sm">
            <span role="status">{link ? c.connected(link.name) : c.notConnected}</span>
            <Button size="sm" loading={busy} onClick={() => void connect()}>
              {settings.device ? c.reconnect : c.connect}
            </Button>
          </div>
        )}
        <Field label={c.columns}>
          <Select
            value={String(cols)}
            onChange={(e) => savePrinterSettings({ columns: Number(e.target.value) })}
            options={[32, 42, 48].map((n) => ({ value: String(n), label: String(n) }))}
          />
        </Field>
        <Checkbox checked={settings.kick} onChange={(e) => savePrinterSettings({ kick: e.target.checked })} label={c.kick} />
        <div className="flex flex-wrap gap-2">
          <Button size="sm" disabled={!link || kind === 'dialog'} onClick={() => void send(testBytes(c.testText, { columns: cols, rasterize: canvasRasterizer() }))}>
            {c.testPrint}
          </Button>
          <Button size="sm" disabled={!link || kind === 'dialog'} onClick={() => void send(kickBytes())}>
            {c.openDrawer}
          </Button>
        </div>
        {(error || note) && (
          <p role={error ? 'alert' : 'status'} className={error ? 'text-sm text-down' : 'text-sm text-fg-subtle'}>
            {error || note}
          </p>
        )}
      </div>
    </Dialog>
  )
}
