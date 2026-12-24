/**
 * The till's receipt printer and cash drawer (track B4, second step; D-1680). By default a receipt prints through the
 * system print dialog (window.print: any printer the device has). A till can instead connect its ESC/POS thermal
 * printer directly, so a receipt prints at once with no dialog, and the drawer plugged into the printer opens:
 *   - WebUSB (Chrome on a computer, on Android with USB OTG): the console's Permissions-Policy allows usb=(self) for
 *     this (web-hosting.md §1). The printer is picked once; Chrome remembers it, so the till reconnects by itself;
 *   - Web Bluetooth (Chrome on Android and computers): BLE printers; Chrome asks again after a restart unless it
 *     remembers the device (getDevices), so the till's bar offers "Reconnect".
 * The choice is this device's (localStorage `owletly.pos.printer`): a printer hangs off one till, not off the register
 * a manager sets up. The drawer kick (ESC p) is sent after a cash sale when the cashier turned it on.
 *
 * Owletly never sees the printer's data: the bytes go from this page to the device.
 */
import { useSyncExternalStore } from 'react'

export type PrinterKind = 'dialog' | 'usb' | 'bluetooth'

export interface PrinterSettings {
  kind: PrinterKind
  /** Characters per line (font A): 32 on 58 mm paper, 48 on 80 mm; 0 = from the register's paper. */
  columns: number
  /** Open the drawer after a cash sale. */
  kick: boolean
  /** The device last connected, to find it again (USB: vendor and product; Bluetooth: Chrome's id). */
  device?: { vendorId?: number; productId?: number; serialNumber?: string; id?: string; name: string }
}

export interface PrinterLink {
  kind: 'usb' | 'bluetooth'
  name: string
  write(bytes: Uint8Array): Promise<void>
}

const KEY = 'owletly.pos.printer'
export const DEFAULT_PRINTER: PrinterSettings = { kind: 'dialog', columns: 0, kick: false }

// --- the browser APIs this needs (not in TypeScript's DOM types) ---------------------------------------------------

interface UsbEndpoint {
  endpointNumber: number
  direction: 'in' | 'out'
  type: 'bulk' | 'interrupt' | 'isochronous'
}
interface UsbAlternate {
  interfaceClass: number
  endpoints: UsbEndpoint[]
}
interface UsbInterface {
  interfaceNumber: number
  alternate: UsbAlternate
  alternates?: UsbAlternate[]
}
export interface UsbDevice {
  vendorId: number
  productId: number
  serialNumber?: string
  productName?: string
  opened: boolean
  configuration: { interfaces: UsbInterface[] } | null
  open(): Promise<void>
  selectConfiguration(n: number): Promise<void>
  claimInterface(n: number): Promise<void>
  transferOut(endpoint: number, data: BufferSource): Promise<unknown>
}
export interface Usb {
  requestDevice(opts: { filters: { classCode?: number; vendorId?: number }[] }): Promise<UsbDevice>
  getDevices(): Promise<UsbDevice[]>
}

interface BtCharacteristic {
  properties: { write: boolean; writeWithoutResponse: boolean }
  writeValueWithoutResponse?: (v: BufferSource) => Promise<void>
  writeValueWithResponse?: (v: BufferSource) => Promise<void>
  writeValue?: (v: BufferSource) => Promise<void>
}
interface BtService {
  getCharacteristics(): Promise<BtCharacteristic[]>
}
export interface BtDevice {
  id: string
  name?: string
  gatt?: { connected: boolean; connect(): Promise<{ getPrimaryServices(): Promise<BtService[]> }> }
}
export interface Bluetooth {
  requestDevice(opts: { acceptAllDevices: boolean; optionalServices: string[] }): Promise<BtDevice>
  getDevices?: () => Promise<BtDevice[]>
}

/** The GATT services BLE receipt printers write through (the common thermal ones, the ISSC transparent UART, …). */
export const BT_SERVICES = [
  '000018f0-0000-1000-8000-00805f9b34fb',
  'e7810a71-73ae-499d-8c15-faa9aef0c3f2',
  '49535343-fe7d-4ae5-8fa9-9fafd205e455',
  '0000ff00-0000-1000-8000-00805f9b34fb',
  '0000fee7-0000-1000-8000-00805f9b34fb',
]

export function usbApi(nav: unknown = typeof navigator === 'undefined' ? undefined : navigator): Usb | null {
  return ((nav as { usb?: Usb } | undefined)?.usb as Usb | undefined) ?? null
}

export function bluetoothApi(nav: unknown = typeof navigator === 'undefined' ? undefined : navigator): Bluetooth | null {
  return ((nav as { bluetooth?: Bluetooth } | undefined)?.bluetooth as Bluetooth | undefined) ?? null
}

// --- transports ---------------------------------------------------------------------------------------------------

/** Opens a USB printer: its first bulk OUT endpoint, a printer-class interface (7) preferred. */
export async function openUsb(device: UsbDevice): Promise<PrinterLink> {
  if (!device.opened) await device.open()
  if (!device.configuration) await device.selectConfiguration(1)
  const ifaces = device.configuration?.interfaces ?? []
  const withOut = (i: UsbInterface) => (i.alternates ?? [i.alternate]).find((a) => a.endpoints.some((e) => e.direction === 'out' && e.type === 'bulk'))
  const iface = ifaces.find((i) => withOut(i)?.interfaceClass === 7) ?? ifaces.find((i) => withOut(i))
  const alt = iface && withOut(iface)
  const ep = alt?.endpoints.find((e) => e.direction === 'out' && e.type === 'bulk')
  if (!iface || !ep) throw new Error('This USB device has no printer output.')
  await device.claimInterface(iface.interfaceNumber)
  return {
    kind: 'usb',
    name: device.productName || 'USB printer',
    write: async (bytes) => {
      for (let i = 0; i < bytes.length; i += 4096) await device.transferOut(ep.endpointNumber, bytes.slice(i, i + 4096))
    },
  }
}

/** Opens a BLE printer: the first characteristic it can write to. Writes go in 180-byte pieces (the BLE MTU). */
export async function openBluetooth(device: BtDevice): Promise<PrinterLink> {
  const server = await device.gatt?.connect()
  if (!server) throw new Error('This Bluetooth device cannot be connected.')
  for (const svc of await server.getPrimaryServices()) {
    for (const c of await svc.getCharacteristics()) {
      if (!c.properties.writeWithoutResponse && !c.properties.write) continue
      const send = (c.properties.writeWithoutResponse ? c.writeValueWithoutResponse : c.writeValueWithResponse) ?? c.writeValue
      if (!send) continue
      return {
        kind: 'bluetooth',
        name: device.name || 'Bluetooth printer',
        write: async (bytes) => {
          for (let i = 0; i < bytes.length; i += 180) await send.call(c, bytes.slice(i, i + 180))
        },
      }
    }
  }
  throw new Error('This Bluetooth device takes no print data.')
}

// --- the till's printer (one per page) ------------------------------------------------------------------------------

let link: PrinterLink | null = null
let settings: PrinterSettings | null = null
const listeners = new Set<() => void>()
const notify = () => listeners.forEach((l) => l())

export function printerSettings(): PrinterSettings {
  if (settings) return settings
  try {
    const raw = window.localStorage.getItem(KEY)
    settings = raw ? { ...DEFAULT_PRINTER, ...(JSON.parse(raw) as Partial<PrinterSettings>) } : DEFAULT_PRINTER
  } catch {
    settings = DEFAULT_PRINTER
  }
  return settings
}

export function savePrinterSettings(patch: Partial<PrinterSettings>): PrinterSettings {
  settings = { ...printerSettings(), ...patch }
  try {
    window.localStorage.setItem(KEY, JSON.stringify(settings))
  } catch {
    // blocked site data: the choice lasts while the page is open
  }
  notify()
  return settings
}

export function printerLink(): PrinterLink | null {
  return link
}

function setLink(l: PrinterLink | null) {
  link = l
  notify()
}

/** Asks the cashier to pick a printer (a click: the browser shows its chooser) and connects it. */
export async function connectPrinter(kind: 'usb' | 'bluetooth', nav: unknown = navigator): Promise<PrinterLink> {
  if (kind === 'usb') {
    const usb = usbApi(nav)
    if (!usb) throw new Error('WebUSB is not available in this browser.')
    // no filter: many receipt printers report a vendor class rather than the printer class
    const d = await usb.requestDevice({ filters: [] })
    const l = await openUsb(d)
    savePrinterSettings({ kind, device: { vendorId: d.vendorId, productId: d.productId, serialNumber: d.serialNumber, name: l.name } })
    setLink(l)
    return l
  }
  const bt = bluetoothApi(nav)
  if (!bt) throw new Error('Web Bluetooth is not available in this browser.')
  const d = await bt.requestDevice({ acceptAllDevices: true, optionalServices: BT_SERVICES })
  const l = await openBluetooth(d)
  savePrinterSettings({ kind, device: { id: d.id, name: l.name } })
  setLink(l)
  return l
}

/** Reconnects the printer this till used last, when the browser still allows it without asking (no click needed). */
export async function restorePrinter(nav: unknown = typeof navigator === 'undefined' ? undefined : navigator): Promise<PrinterLink | null> {
  const s = printerSettings()
  if (link || s.kind === 'dialog' || !s.device) return link
  try {
    if (s.kind === 'usb') {
      const d = (await usbApi(nav)?.getDevices())?.find(
        (x) => x.vendorId === s.device!.vendorId && x.productId === s.device!.productId && (!s.device!.serialNumber || x.serialNumber === s.device!.serialNumber),
      )
      if (d) setLink(await openUsb(d))
    } else {
      const d = (await bluetoothApi(nav)?.getDevices?.())?.find((x) => x.id === s.device!.id)
      if (d) setLink(await openBluetooth(d))
    }
  } catch {
    // unplugged, out of range or busy: the bar offers "Reconnect"; receipts print through the dialog meanwhile
  }
  return link
}

/** Forgets the connection (a write failed: the printer went away). */
export function dropPrinter() {
  setLink(null)
}

/** Sends bytes to the connected printer; false when there is none or it failed (the caller prints another way). */
export async function sendToPrinter(bytes: Uint8Array): Promise<boolean> {
  const l = link
  if (!l || printerSettings().kind === 'dialog') return false
  try {
    await l.write(bytes)
    return true
  } catch {
    dropPrinter()
    return false
  }
}

/** The printer's settings and connection as React state. */
export function usePrinter(): { settings: PrinterSettings; link: PrinterLink | null } {
  const s = useSyncExternalStore(
    (l) => {
      listeners.add(l)
      return () => listeners.delete(l)
    },
    printerSettings,
    () => DEFAULT_PRINTER,
  )
  const l = useSyncExternalStore(
    (cb) => {
      listeners.add(cb)
      return () => listeners.delete(cb)
    },
    printerLink,
    () => null,
  )
  return { settings: s, link: l }
}

/** Columns for the register's paper unless the cashier set them. */
export function columnsFor(s: PrinterSettings, widthMm: 58 | 80): number {
  return s.columns > 0 ? s.columns : widthMm === 58 ? 32 : 48
}

/** Tests only. */
export function resetPrinterForTests() {
  link = null
  settings = null
  listeners.clear()
}
